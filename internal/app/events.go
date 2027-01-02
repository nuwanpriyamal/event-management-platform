package app

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/nuwanpriyamal/event-management-platform/internal/authz"
	"github.com/nuwanpriyamal/event-management-platform/internal/db"
	"github.com/nuwanpriyamal/event-management-platform/internal/httpx"
	"github.com/nuwanpriyamal/event-management-platform/internal/timex"
)

// Person is anyone shown in a response. Email is visible only with
// member.email.read; authz.Respond removes it otherwise.
type Person struct {
	ID          string  `json:"id"`
	DisplayName string  `json:"display_name"`
	Email       *string `json:"email,omitempty" perm:"member.email.read"`
}

// Member is a roster entry.
type Member struct {
	Person
	Role     string    `json:"role"`
	JoinedAt time.Time `json:"joined_at"`
}

// Event is the event representation.
type Event struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	Description   *string   `json:"description"`
	Timezone      string    `json:"timezone"`
	StartsAt      time.Time `json:"starts_at"`
	EndsAt        time.Time `json:"ends_at"`
	StartsAtLocal string    `json:"starts_at_local"`
	EndsAtLocal   string    `json:"ends_at_local"`
	MyRole        string    `json:"my_role"`
	// MyPermissions is what the caller may do on this event, from the same
	// role_permissions table the server enforces. Clients use it to decide
	// which actions to offer, so a new role needs no client change either.
	MyPermissions []string  `json:"my_permissions"`
	Version       int       `json:"version"`
	CreatedAt     time.Time `json:"created_at"`

	// Optional expansions (?include=members,rooms,sessions).
	Members  []Member  `json:"members,omitempty" perm:"member.read"`
	Rooms    []Room    `json:"rooms,omitempty" perm:"room.read"`
	Sessions []Session `json:"sessions,omitempty" perm:"session.read"`
}

type eventRow struct {
	ID          string    `db:"id"`
	Title       string    `db:"title"`
	Description *string   `db:"description"`
	Timezone    string    `db:"timezone"`
	StartsAt    time.Time `db:"starts_at"`
	EndsAt      time.Time `db:"ends_at"`
	Version     int       `db:"version"`
	CreatedAt   time.Time `db:"created_at"`
	Role        string    `db:"role"`
}

const eventCols = `e.id, e.title, e.description, e.timezone, e.starts_at, e.ends_at, e.version, e.created_at`

func (row eventRow) toAPI() Event {
	loc, _ := timex.LoadZone(row.Timezone)
	if loc == nil {
		loc = time.UTC
	}
	return Event{
		ID: row.ID, Title: row.Title, Description: row.Description, Timezone: row.Timezone,
		StartsAt: row.StartsAt.UTC(), EndsAt: row.EndsAt.UTC(),
		StartsAtLocal: timex.FormatLocal(row.StartsAt, loc), EndsAtLocal: timex.FormatLocal(row.EndsAt, loc),
		MyRole: row.Role, Version: row.Version, CreatedAt: row.CreatedAt.UTC(),
	}
}

func (a *App) eventAPI(row eventRow) Event {
	ev := row.toAPI()
	ev.MyPermissions = []string{}
	for p, ok := range a.Policy.PermsFor(row.Role) {
		if ok {
			ev.MyPermissions = append(ev.MyPermissions, p)
		}
	}
	sort.Strings(ev.MyPermissions)
	return ev
}

// loadEvent reads the event plus the caller's role on it.
func loadEvent(ctx context.Context, q sqlx.QueryerContext, eventID, userID string) (eventRow, error) {
	var row eventRow
	err := sqlx.GetContext(ctx, q, &row, `SELECT `+eventCols+`, m.role
		FROM events e JOIN event_members m ON m.event_id = e.id AND m.user_id = $2
		WHERE e.id = $1`, eventID, userID)
	if db.IsNoRows(err) {
		return row, httpx.NotFound("event")
	}
	return row, err
}

func (a *App) getMe(w http.ResponseWriter, r *http.Request) {
	u := caller(r.Context())
	// A caller may always see their own email; there is no event scope here.
	authz.Respond(w, r, 200, map[string]string{"id": u.ID, "email": u.Email, "display_name": u.Name})
}

func (a *App) listEvents(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	limit, err := pageLimit(r)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	cur, err := decodeCursor(r.URL.Query().Get("cursor"))
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	args := []any{caller(ctx).ID, limit + 1}
	where := ""
	if cur != nil && cur.T != nil {
		where = ` AND (e.starts_at, e.id) > ($3, $4)`
		args = append(args, *cur.T, cur.ID)
	}
	var rows []eventRow
	err = a.DB.SelectContext(ctx, &rows, `SELECT `+eventCols+`, m.role
		FROM event_members m JOIN events e ON e.id = m.event_id
		WHERE m.user_id = $1`+where+`
		ORDER BY e.starts_at, e.id LIMIT $2`, args...)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	page := Page[Event]{Items: []Event{}}
	for i, row := range rows {
		if i == limit {
			last := rows[limit-1]
			page.NextCursor = encodeCursor(cursor{T: &last.StartsAt, ID: last.ID})
			break
		}
		page.Items = append(page.Items, a.eventAPI(row))
	}
	authz.Respond(w, r, 200, page)
}

type eventInput struct {
	Title       string  `json:"title"`
	Description *string `json:"description"`
	Timezone    string  `json:"timezone"`
	StartsAt    *string `json:"starts_at"`
	EndsAt      *string `json:"ends_at"`
	LocalStart  *string `json:"local_start"`
	LocalEnd    *string `json:"local_end"`
}

func (a *App) createEvent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in eventInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	if in.Title == "" || len(in.Title) > 200 {
		httpx.WriteProblem(w, r, httpx.Validation("title must be 1-200 characters"))
		return
	}
	loc, err := loadZone(in.Timezone)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	start, err := resolveTime("starts_at", timeInput{in.StartsAt, in.LocalStart}, loc)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	end, err := resolveTime("ends_at", timeInput{in.EndsAt, in.LocalEnd}, loc)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	if !end.After(start) {
		httpx.WriteProblem(w, r, httpx.Validation("ends_at must be after starts_at"))
		return
	}
	u := caller(ctx)
	var row eventRow
	err = db.InTx(ctx, a.DB, u.ID, func(tx *sqlx.Tx) error {
		var id string
		if err := tx.QueryRowxContext(ctx, `INSERT INTO events (title, description, timezone, starts_at, ends_at, created_by)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
			in.Title, in.Description, loc.String(), start, end, u.ID).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO event_members (event_id, user_id, role) VALUES ($1, $2, 'admin')`, id, u.ID); err != nil {
			return err
		}
		row, err = loadEvent(ctx, tx, id, u.ID)
		return err
	})
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	w.Header().Set("ETag", etag(row.Version))
	w.Header().Set("Location", "/events/"+row.ID)
	authz.Respond(w, r, 201, a.eventAPI(row))
}

func (a *App) getEvent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	row, err := loadEvent(ctx, a.DB, g.EventID, g.UserID)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	ev := a.eventAPI(row)
	inc := includes(r)
	// Expansions are only fetched when the role could see them: redaction
	// in Respond is the guarantee, skipping the query is the optimisation.
	if inc["members"] && g.Perms.Has("member.read") {
		if ev.Members, err = a.members(ctx, g.EventID, nil, 0); err != nil {
			httpx.WriteProblem(w, r, err)
			return
		}
	}
	if inc["rooms"] && g.Perms.Has("room.read") {
		if ev.Rooms, err = a.rooms(ctx, g.EventID); err != nil {
			httpx.WriteProblem(w, r, err)
			return
		}
	}
	if inc["sessions"] && g.Perms.Has("session.read") {
		loc, _ := timex.LoadZone(row.Timezone)
		rows, err := a.querySessions(ctx, a.DB, sessionFilter{EventID: g.EventID, Limit: 1000})
		if err == nil {
			ev.Sessions, err = a.hydrateSessions(ctx, a.DB, rows, loc, map[string]bool{"room": true, "speakers": true})
		}
		if err != nil {
			httpx.WriteProblem(w, r, err)
			return
		}
	}
	w.Header().Set("ETag", etag(row.Version))
	authz.Respond(w, r, 200, ev)
}

type eventPatch struct {
	Title       httpx.Optional[string] `json:"title"`
	Description httpx.Optional[string] `json:"description"`
	StartsAt    httpx.Optional[string] `json:"starts_at"`
	EndsAt      httpx.Optional[string] `json:"ends_at"`
	LocalStart  httpx.Optional[string] `json:"local_start"`
	LocalEnd    httpx.Optional[string] `json:"local_end"`
}

func optPtr(o httpx.Optional[string]) *string {
	if o.Present() {
		v := o.Value
		return &v
	}
	return nil
}

func (a *App) patchEvent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	version, err := ifMatch(r)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	var p eventPatch
	if err := httpx.DecodeJSON(r, &p); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	var row eventRow
	err = db.InTx(ctx, a.DB, g.UserID, func(tx *sqlx.Tx) error {
		cur, err := loadEvent(ctx, tx, g.EventID, g.UserID)
		if err != nil {
			return err
		}
		if cur.Version != version {
			return versionMismatch(cur.Version)
		}
		loc, _ := timex.LoadZone(cur.Timezone)
		upd := map[string]any{}
		if p.Title.Set {
			if p.Title.Null || p.Title.Value == "" || len(p.Title.Value) > 200 {
				return httpx.Validation("title cannot be cleared and must be 1-200 characters")
			}
			upd["title"] = p.Title.Value
		}
		if p.Description.Set {
			if p.Description.Null {
				upd["description"] = nil
			} else {
				upd["description"] = p.Description.Value
			}
		}
		start, end := cur.StartsAt, cur.EndsAt
		if p.StartsAt.Null || p.EndsAt.Null || p.LocalStart.Null || p.LocalEnd.Null {
			return httpx.Validation("event times cannot be cleared")
		}
		if p.StartsAt.Set || p.LocalStart.Set {
			if start, err = resolveTime("starts_at", timeInput{optPtr(p.StartsAt), optPtr(p.LocalStart)}, loc); err != nil {
				return err
			}
			upd["starts_at"] = start
		}
		if p.EndsAt.Set || p.LocalEnd.Set {
			if end, err = resolveTime("ends_at", timeInput{optPtr(p.EndsAt), optPtr(p.LocalEnd)}, loc); err != nil {
				return err
			}
			upd["ends_at"] = end
		}
		if !end.After(start) {
			return httpx.Validation("ends_at must be after starts_at")
		}
		if len(upd) > 0 {
			upd["version"] = goquLit("version + 1")
			upd["updated_at"] = goquLit("now()")
			sql, args, err := db.Dialect.Update("events").Prepared(true).Set(upd).
				Where(goquEx("id", g.EventID), goquEx("version", version)).ToSQL()
			if err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, sql, args...)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return versionMismatch(-1)
			}
		}
		row, err = loadEvent(ctx, tx, g.EventID, g.UserID)
		return err
	})
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	w.Header().Set("ETag", etag(row.Version))
	authz.Respond(w, r, 200, a.eventAPI(row))
}

func (a *App) deleteEvent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	version, err := ifMatch(r)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	err = db.InTx(ctx, a.DB, g.UserID, func(tx *sqlx.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM events WHERE id = $1 AND version = $2`, g.EventID, version)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return versionMismatch(-1)
		}
		return nil
	})
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func versionMismatch(current int) error {
	p := httpx.NewProblem(412, "version_mismatch", "the resource was changed by someone else; re-read it and reapply your change")
	if current >= 0 {
		p.WithDetails(map[string]any{"current_version": current, "current_etag": etag(current)})
	}
	return p
}
