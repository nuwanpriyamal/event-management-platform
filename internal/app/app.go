// Package app implements the HTTP API.
package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/nuwanpriyamal/event-management-platform/api"
	"github.com/nuwanpriyamal/event-management-platform/internal/authn"
	"github.com/nuwanpriyamal/event-management-platform/internal/authz"
	"github.com/nuwanpriyamal/event-management-platform/internal/copilot"
	"github.com/nuwanpriyamal/event-management-platform/internal/httpx"
	"github.com/nuwanpriyamal/event-management-platform/internal/timex"
)

// Authenticator resolves the caller. Production uses Ory Kratos.
type Authenticator interface {
	Middleware(http.Handler) http.Handler
}

// App wires dependencies.
type App struct {
	DB     *sqlx.DB
	Auth   Authenticator
	Policy *authz.Policy

	// Copilot runs the human-in-the-loop agent. Nil disables /agent routes.
	Copilot *copilot.Manager

	// RaceHook is nil in production. Tests set it to hold requests at a
	// named point (between a read and the write that depends on it) so that
	// concurrent requests deterministically interleave there. Without it a
	// "race test" mostly runs the requests one after another and passes even
	// when the guard it claims to test is missing.
	RaceHook func(point string)
}

func (a *App) hook(point string) {
	if a.RaceHook != nil {
		a.RaceHook(point)
	}
}

// Router builds the HTTP handler. Every route under /events/{eventID} passes
// through EventScope (membership -> grant) and declares its permission here,
// in one table, rather than inside handlers.
func (a *App) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.Recoverer)

	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := a.DB.PingContext(r.Context()); err != nil {
			httpx.WriteProblem(w, r, httpx.NewProblem(503, "unavailable", "database unreachable"))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	r.Get("/openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(api.Spec)
	})

	r.Group(func(r chi.Router) {
		r.Use(a.Auth.Middleware)
		r.Get("/me", a.getMe)
		r.Get("/events", a.listEvents)
		r.Post("/events", a.createEvent)
		r.Post("/invitations/{invitationID}/accept", a.acceptInvitation)

		r.Post("/agent/runs", a.startRun)
		r.Get("/agent/runs/{runID}", a.getRun)
		r.Get("/agent/runs/{runID}/stream", a.streamRun)
		r.Post("/agent/runs/{runID}/messages", a.sendRunMessage)
		r.Post("/agent/runs/{runID}/decisions", a.decideRun)
		r.Post("/agent/runs/{runID}/cancel", a.cancelRun)

		r.Route("/events/{eventID}", func(r chi.Router) {
			r.Use(a.Policy.EventScope)
			need := authz.Require

			r.With(need("event.read")).Get("/", a.getEvent)
			r.With(need("event.update")).Patch("/", a.patchEvent)
			r.With(need("event.delete")).Delete("/", a.deleteEvent)

			r.With(need("member.read")).Get("/members", a.listMembers)
			r.With(need("member.manage")).Put("/members/{userID}", a.putMember)
			r.With(need("member.manage")).Delete("/members/{userID}", a.deleteMember)

			r.With(need("room.read")).Get("/rooms", a.listRooms)
			r.With(need("room.read")).Get("/rooms/availability", a.roomAvailability)
			r.With(need("room.write")).Post("/rooms", a.createRoom)
			r.With(need("room.write")).Delete("/rooms/{roomID}", a.deleteRoom)

			r.With(need("session.read")).Get("/sessions", a.listSessions)
			r.With(need("session.write")).Post("/sessions", a.createSession)
			r.With(need("session.read")).Get("/sessions/{sessionID}", a.getSession)
			r.With(need("session.write")).Patch("/sessions/{sessionID}", a.patchSession)
			r.With(need("session.write")).Delete("/sessions/{sessionID}", a.deleteSession)

			r.With(need("session.write")).Post("/series", a.createSeries)
			r.With(need("session.read")).Get("/series/{seriesID}", a.getSeries)
			r.With(need("session.write")).Post("/series/{seriesID}/revisions", a.reviseSeries)
			r.With(need("session.write")).Post("/series/{seriesID}/exceptions", a.addSeriesException)

			r.With(need("invitation.read")).Get("/invitations", a.listInvitations)
			// Permission depends on the role being granted per item: checked in the handler via authz.Check.
			r.Post("/invitations/bulk", a.bulkInvite)

			r.With(need("audit.read")).Get("/audit", a.listAudit)
		})
	})
	return r
}

// ---------------------------------------------------------------------------
// Small helpers
// ---------------------------------------------------------------------------

func caller(ctx context.Context) authn.User {
	u, _ := authn.FromContext(ctx)
	return u
}

func pathUUID(r *http.Request, name, what string) (string, error) {
	v := chi.URLParam(r, name)
	if _, err := uuid.Parse(v); err != nil {
		return "", httpx.NotFound(what)
	}
	return v, nil
}

func isUUID(s string) bool { _, err := uuid.Parse(s); return err == nil }

// Page is the envelope of every list response.
type Page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// Keyset pagination: the cursor is the sort key of the last row returned,
// so a page is "rows strictly after this key". Unlike OFFSET, rows inserted
// behind the reader do not shift later pages, and depth costs an index seek.
type cursor struct {
	T  *time.Time `json:"t,omitempty"`
	ID string     `json:"id"`
}

func encodeCursor(c cursor) *string {
	b, _ := json.Marshal(c)
	s := base64.RawURLEncoding.EncodeToString(b)
	return &s
}

func decodeCursor(s string) (*cursor, error) {
	if s == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, httpx.BadRequest("invalid cursor")
	}
	var c cursor
	if err := json.Unmarshal(b, &c); err != nil || !isUUID(c.ID) {
		return nil, httpx.BadRequest("invalid cursor")
	}
	return &c, nil
}

func pageLimit(r *http.Request) (int, error) {
	s := r.URL.Query().Get("limit")
	if s == "" {
		return 50, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 200 {
		return 0, httpx.BadRequest("limit must be between 1 and 200")
	}
	return n, nil
}

func includes(r *http.Request) map[string]bool {
	out := map[string]bool{}
	for _, part := range strings.Split(r.URL.Query().Get("include"), ",") {
		if p := strings.TrimSpace(part); p != "" {
			out[p] = true
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Optimistic concurrency
// ---------------------------------------------------------------------------

func etag(version int) string { return `"` + strconv.Itoa(version) + `"` }

// ifMatch returns the version the client last saw. Writes to versioned
// resources must carry it, otherwise a stale client silently overwrites.
func ifMatch(r *http.Request) (int, error) {
	h := strings.TrimSpace(r.Header.Get("If-Match"))
	if h == "" {
		return 0, httpx.NewProblem(428, "precondition_required", "If-Match header with the resource ETag is required")
	}
	h = strings.TrimPrefix(h, "W/")
	v, err := strconv.Atoi(strings.Trim(h, `"`))
	if err != nil {
		return 0, httpx.NewProblem(412, "version_mismatch", "If-Match does not match any version of this resource")
	}
	return v, nil
}

// ---------------------------------------------------------------------------
// Time input: an instant with an explicit offset, or an event-local wall time.
// ---------------------------------------------------------------------------

type timeInput struct {
	Instant *string // RFC 3339 with offset
	Local   *string // wall time in the event zone, no offset
}

func (ti timeInput) given() bool { return ti.Instant != nil || ti.Local != nil }

func resolveTime(field string, ti timeInput, loc *time.Location) (time.Time, error) {
	switch {
	case ti.Instant != nil && ti.Local != nil:
		return time.Time{}, httpx.Validation("give either " + field + " or local_" + strings.TrimSuffix(field, "s_at") + ", not both")
	case ti.Instant != nil:
		t, err := time.Parse(time.RFC3339, *ti.Instant)
		if err != nil {
			return time.Time{}, httpx.Validation(field + " must be RFC 3339 with an explicit offset")
		}
		return t.UTC(), nil
	case ti.Local != nil:
		wall, err := timex.ParseLocal(*ti.Local)
		if err != nil {
			return time.Time{}, httpx.Validation(err.Error())
		}
		t, err := timex.ResolveLocal(wall, loc)
		var amb *timex.AmbiguousError
		switch {
		case errors.Is(err, timex.ErrNonexistent):
			return time.Time{}, httpx.NewProblem(422, "nonexistent_local_time",
				*ti.Local+" does not exist in "+loc.String()+" (clocks skip it); choose another time").
				WithDetails(map[string]any{"field": field, "timezone": loc.String()})
		case errors.As(err, &amb):
			cands := []string{}
			for _, c := range amb.Candidates {
				cands = append(cands, timex.FormatLocal(c, loc))
			}
			return time.Time{}, httpx.NewProblem(422, "ambiguous_local_time",
				*ti.Local+" occurs twice in "+loc.String()+"; resend as "+field+" with one of the candidate offsets").
				WithDetails(map[string]any{"field": field, "timezone": loc.String(), "candidates": cands})
		case err != nil:
			return time.Time{}, err
		}
		return t, nil
	}
	return time.Time{}, httpx.Validation(field + " is required")
}

func loadZone(name string) (*time.Location, error) {
	loc, err := timex.LoadZone(name)
	if err != nil {
		return nil, httpx.Validation(err.Error())
	}
	return loc, nil
}

func strPtr(s string) *string { return &s }
