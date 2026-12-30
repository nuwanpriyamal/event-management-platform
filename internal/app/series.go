package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/teambition/rrule-go"

	"github.com/nuwanpriyamal/event-management-platform/internal/authz"
	"github.com/nuwanpriyamal/event-management-platform/internal/db"
	"github.com/nuwanpriyamal/event-management-platform/internal/httpx"
	"github.com/nuwanpriyamal/event-management-platform/internal/timex"
)

// Recurring sessions.
//
// A series is a list of revisions. Each revision is an RRULE anchored at a
// local wall-clock DTSTART and applies from its effective_from until the next
// revision's. Changing the rule "from next week on" appends a revision rather
// than editing the old one, so the history of the schedule is the revision
// list. Exceptions (cancelled / modified occurrences) are keyed by the
// occurrence's ORIGINAL local start, so they survive regeneration.
//
// Occurrences are materialised into sessions, so the room and speaker
// constraints apply to them exactly as to one-off sessions.
//
// Expansion happens in wall-clock time: "every Tuesday 09:00" stays at 09:00
// local across a DST change (the UTC instant moves by an hour). An occurrence
// that falls in a DST gap is shifted forward by the gap and one in an overlap
// takes the earlier instant, as RFC 5545 specifies. This is deliberately more
// lenient than one-off sessions (which reject such times): a rule cannot be
// asked which instant it meant.

const maxOccurrences = 500

// Series is a recurring session with its history.
type Series struct {
	ID          string            `json:"id"`
	EventID     string            `json:"event_id"`
	Title       string            `json:"title"`
	Version     int               `json:"version"`
	Revisions   []SeriesRevision  `json:"revisions"`
	Exceptions  []SeriesException `json:"exceptions"`
	Occurrences []Session         `json:"occurrences"`
}

// SeriesRevision is one entry of the schedule history.
type SeriesRevision struct {
	Revision        int       `json:"revision" db:"revision"`
	EffectiveFrom   string    `json:"effective_from" db:"effective_from"`
	RRule           string    `json:"rrule" db:"rrule"`
	LocalStart      string    `json:"local_start" db:"local_start"`
	DurationMinutes int       `json:"duration_minutes" db:"duration_minutes"`
	RoomID          *string   `json:"room_id" db:"room_id"`
	Title           string    `json:"title" db:"title"`
	Description     *string   `json:"description" db:"description"`
	ChangedBy       *string   `json:"changed_by" db:"changed_by"`
	ChangedAt       time.Time `json:"changed_at" db:"changed_at"`
}

// SeriesException overrides one occurrence.
type SeriesException struct {
	OccurrenceLocal string `json:"occurrence_local" db:"occurrence_local"`
	Kind            string `json:"kind" db:"kind"`
}

type seriesInput struct {
	Title           string  `json:"title"`
	Description     *string `json:"description"`
	RoomID          *string `json:"room_id"`
	RRule           string  `json:"rrule"`
	LocalStart      string  `json:"local_start"`
	DurationMinutes int     `json:"duration_minutes"`
}

func parseRule(s string) (*rrule.ROption, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "RRULE:")
	if strings.Contains(strings.ToUpper(s), "DTSTART") {
		return nil, httpx.Validation("rrule must not contain DTSTART; use local_start")
	}
	opt, err := rrule.StrToROption(s)
	if err != nil {
		return nil, httpx.Validation("invalid rrule: " + err.Error())
	}
	if opt.Freq == rrule.SECONDLY || opt.Freq == rrule.MINUTELY {
		return nil, httpx.Validation("rrule frequency must be HOURLY or coarser")
	}
	return opt, nil
}

func (a *App) createSeries(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	var in seriesInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	var id string
	err := db.InTx(ctx, a.DB, g.UserID, func(tx *sqlx.Tx) error {
		if in.Title == "" || len(in.Title) > 200 {
			return httpx.Validation("title must be 1-200 characters")
		}
		if in.DurationMinutes < 1 || in.DurationMinutes > 24*60 {
			return httpx.Validation("duration_minutes must be 1-1440")
		}
		if _, err := parseRule(in.RRule); err != nil {
			return err
		}
		start, err := timex.ParseLocal(in.LocalStart)
		if err != nil {
			return httpx.Validation(err.Error())
		}
		if in.RoomID != nil && !isUUID(*in.RoomID) {
			return httpx.Validation("room_id is not a valid id")
		}
		if err := tx.QueryRowxContext(ctx, `INSERT INTO session_series (event_id, title, created_by) VALUES ($1, $2, $3) RETURNING id`,
			g.EventID, in.Title, g.UserID).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO series_revisions
			(series_id, revision, effective_from, rrule, local_start, duration, room_id, title, description, changed_by)
			VALUES ($1, 1, $2, $3, $2, make_interval(mins => $4), $5, $6, $7, $8)`,
			id, start, in.RRule, in.DurationMinutes, in.RoomID, in.Title, in.Description, g.UserID); err != nil {
			return err
		}
		return a.materialize(ctx, tx, g.EventID, id, start)
	})
	if err != nil {
		httpx.WriteProblem(w, r, a.mapSeriesErr(ctx, err, g.EventID))
		return
	}
	a.respondSeries(w, r, g.EventID, id, 201)
}

type seriesRevisionInput struct {
	EffectiveFrom   string                 `json:"effective_from"`
	RRule           httpx.Optional[string] `json:"rrule"`
	LocalStart      httpx.Optional[string] `json:"local_start"`
	DurationMinutes httpx.Optional[int]    `json:"duration_minutes"`
	RoomID          httpx.Optional[string] `json:"room_id"`
	Title           httpx.Optional[string] `json:"title"`
	Description     httpx.Optional[string] `json:"description"`
}

// reviseSeries changes the rule from effective_from onwards. Earlier
// occurrences, and the earlier revisions, are untouched.
func (a *App) reviseSeries(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	id, err := pathUUID(r, "seriesID", "series")
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	version, err := ifMatch(r)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	var in seriesRevisionInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	err = db.InTx(ctx, a.DB, g.UserID, func(tx *sqlx.Tx) error {
		var curVersion int
		err := tx.QueryRowxContext(ctx, `SELECT version FROM session_series WHERE id = $1 AND event_id = $2 FOR UPDATE`, id, g.EventID).Scan(&curVersion)
		if db.IsNoRows(err) {
			return httpx.NotFound("series")
		}
		if err != nil {
			return err
		}
		if curVersion != version {
			return versionMismatch(curVersion)
		}
		eff, err := timex.ParseLocal(in.EffectiveFrom)
		if err != nil {
			return httpx.Validation(err.Error())
		}
		var last struct {
			Revision      int        `db:"revision"`
			EffectiveFrom time.Time  `db:"effective_from"`
			RRule         string     `db:"rrule"`
			LocalStart    time.Time  `db:"local_start"`
			Minutes       int        `db:"duration_minutes"`
			RoomID        *string    `db:"room_id"`
			Title         string     `db:"title"`
			Description   *string    `db:"description"`
		}
		if err := tx.GetContext(ctx, &last, `SELECT revision, effective_from, rrule, local_start,
				(extract(epoch FROM duration) / 60)::int AS duration_minutes, room_id, title, description
			FROM series_revisions WHERE series_id = $1 ORDER BY revision DESC LIMIT 1`, id); err != nil {
			return err
		}
		if !eff.After(last.EffectiveFrom) {
			return httpx.Validation("effective_from must be after the latest revision's effective_from (" + last.EffectiveFrom.Format(timex.LocalLayout) + ")")
		}
		if in.RRule.Present() {
			if _, err := parseRule(in.RRule.Value); err != nil {
				return err
			}
			last.RRule = in.RRule.Value
		}
		if in.LocalStart.Present() {
			if last.LocalStart, err = timex.ParseLocal(in.LocalStart.Value); err != nil {
				return httpx.Validation(err.Error())
			}
		}
		if in.DurationMinutes.Present() {
			if in.DurationMinutes.Value < 1 || in.DurationMinutes.Value > 1440 {
				return httpx.Validation("duration_minutes must be 1-1440")
			}
			last.Minutes = in.DurationMinutes.Value
		}
		if in.RoomID.Set {
			if in.RoomID.Present() && !isUUID(in.RoomID.Value) {
				return httpx.Validation("room_id is not a valid id")
			}
			last.RoomID = optPtr(in.RoomID)
		}
		if in.Title.Present() {
			last.Title = in.Title.Value
		}
		if in.Description.Set {
			last.Description = optPtr(in.Description)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO series_revisions
			(series_id, revision, effective_from, rrule, local_start, duration, room_id, title, description, changed_by)
			VALUES ($1, $2, $3, $4, $5, make_interval(mins => $6), $7, $8, $9, $10)`,
			id, last.Revision+1, eff, last.RRule, last.LocalStart, last.Minutes, last.RoomID, last.Title, last.Description, g.UserID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE session_series SET version = version + 1, title = $2 WHERE id = $1`, id, last.Title); err != nil {
			return err
		}
		return a.materialize(ctx, tx, g.EventID, id, eff)
	})
	if err != nil {
		httpx.WriteProblem(w, r, a.mapSeriesErr(ctx, err, g.EventID))
		return
	}
	a.respondSeries(w, r, g.EventID, id, 200)
}

type seriesExceptionInput struct {
	OccurrenceLocal string `json:"occurrence_local"`
	Kind            string `json:"kind"`
}

// addSeriesException cancels one occurrence. (Modifying one is done by
// PATCHing its session, which records a "modified" exception.)
func (a *App) addSeriesException(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	id, err := pathUUID(r, "seriesID", "series")
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	var in seriesExceptionInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	err = db.InTx(ctx, a.DB, g.UserID, func(tx *sqlx.Tx) error {
		if in.Kind != "cancelled" {
			return httpx.Validation(`kind must be "cancelled"; modify an occurrence by PATCHing its session`)
		}
		occ, err := timex.ParseLocal(in.OccurrenceLocal)
		if err != nil {
			return httpx.Validation(err.Error())
		}
		var n int
		if err := tx.QueryRowxContext(ctx, `SELECT count(*) FROM session_series WHERE id = $1 AND event_id = $2`, id, g.EventID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return httpx.NotFound("series")
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE series_id = $1 AND occurrence_local = $2`, id, occ)
		if err != nil {
			return err
		}
		if k, _ := res.RowsAffected(); k == 0 {
			return httpx.NotFound("occurrence")
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO series_exceptions (series_id, occurrence_local, kind, created_by)
			VALUES ($1, $2, 'cancelled', $3) ON CONFLICT (series_id, occurrence_local) DO UPDATE SET kind = 'cancelled'`, id, occ, g.UserID)
		return err
	})
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	a.respondSeries(w, r, g.EventID, id, 200)
}

func (a *App) getSeries(w http.ResponseWriter, r *http.Request) {
	g, _ := authz.GrantFrom(r.Context())
	id, err := pathUUID(r, "seriesID", "series")
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	a.respondSeries(w, r, g.EventID, id, 200)
}

func (a *App) respondSeries(w http.ResponseWriter, r *http.Request, eventID, id string, status int) {
	s, err := a.loadSeries(r.Context(), eventID, id)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	w.Header().Set("ETag", etag(s.Version))
	authz.Respond(w, r, status, s)
}

func (a *App) loadSeries(ctx context.Context, eventID, id string) (Series, error) {
	var s Series
	err := a.DB.QueryRowxContext(ctx, `SELECT id, event_id, title, version FROM session_series WHERE id = $1 AND event_id = $2`, id, eventID).
		Scan(&s.ID, &s.EventID, &s.Title, &s.Version)
	if db.IsNoRows(err) {
		return s, httpx.NotFound("series")
	}
	if err != nil {
		return s, err
	}
	s.Revisions = []SeriesRevision{}
	if err := a.DB.SelectContext(ctx, &s.Revisions, `SELECT revision,
			to_char(effective_from, 'YYYY-MM-DD"T"HH24:MI:SS') AS effective_from, rrule,
			to_char(local_start, 'YYYY-MM-DD"T"HH24:MI:SS') AS local_start,
			(extract(epoch FROM duration) / 60)::int AS duration_minutes, room_id, title, description, changed_by, changed_at
		FROM series_revisions WHERE series_id = $1 ORDER BY revision`, id); err != nil {
		return s, err
	}
	s.Exceptions = []SeriesException{}
	if err := a.DB.SelectContext(ctx, &s.Exceptions, `SELECT to_char(occurrence_local, 'YYYY-MM-DD"T"HH24:MI:SS') AS occurrence_local, kind
		FROM series_exceptions WHERE series_id = $1 ORDER BY occurrence_local`, id); err != nil {
		return s, err
	}
	loc, _, _, err := a.eventZone(ctx, a.DB, eventID)
	if err != nil {
		return s, err
	}
	var rows []sessionRow
	if err := a.DB.SelectContext(ctx, &rows, `SELECT id, event_id, title, description, room_id, series_id, occurrence_local, starts_at, ends_at, version
		FROM sessions WHERE series_id = $1 ORDER BY starts_at, id`, id); err != nil {
		return s, err
	}
	s.Occurrences, err = a.hydrateSessions(ctx, a.DB, rows, loc, nil)
	return s, err
}

// occurrenceConflict carries which occurrence could not be placed.
type occurrenceConflict struct {
	Local      time.Time
	Start, End time.Time
	RoomID     *string
	Err        error
}

func (e *occurrenceConflict) Error() string { return "occurrence " + e.Local.Format(timex.LocalLayout) + ": " + e.Err.Error() }
func (e *occurrenceConflict) Unwrap() error { return e.Err }

func (a *App) mapSeriesErr(ctx context.Context, err error, eventID string) error {
	var oc *occurrenceConflict
	if !errors.As(err, &oc) {
		return err
	}
	mapped := a.mapScheduleErr(ctx, oc.Err, eventID, oc.RoomID, nil, oc.Start, oc.End, "")
	var p *httpx.Problem
	if errors.As(mapped, &p) {
		d, _ := p.Details.(map[string]any)
		if d == nil {
			d = map[string]any{}
		}
		d["occurrence_local"] = oc.Local.Format(timex.LocalLayout)
		p.Details = d
		p.Detail = fmt.Sprintf("occurrence on %s: %s", oc.Local.Format(timex.LocalLayout), p.Detail)
	}
	return mapped
}

// materialize regenerates the series' sessions whose original local start is
// at or after from. Modified occurrences are left alone; cancelled ones are
// not recreated.
func (a *App) materialize(ctx context.Context, tx *sqlx.Tx, eventID, seriesID string, from time.Time) error {
	loc, evStart, evEnd, err := a.eventZone(ctx, tx, eventID)
	if err != nil {
		return err
	}
	type rev struct {
		EffectiveFrom time.Time `db:"effective_from"`
		RRule         string    `db:"rrule"`
		LocalStart    time.Time `db:"local_start"`
		Minutes       int       `db:"duration_minutes"`
		RoomID        *string   `db:"room_id"`
		Title         string    `db:"title"`
		Description   *string   `db:"description"`
	}
	var revs []rev
	if err := tx.SelectContext(ctx, &revs, `SELECT effective_from, rrule, local_start,
			(extract(epoch FROM duration) / 60)::int AS duration_minutes, room_id, title, description
		FROM series_revisions WHERE series_id = $1 ORDER BY effective_from`, seriesID); err != nil {
		return err
	}
	type exc struct {
		Local time.Time `db:"occurrence_local"`
		Kind  string    `db:"kind"`
	}
	var excs []exc
	if err := tx.SelectContext(ctx, &excs, `SELECT occurrence_local, kind FROM series_exceptions WHERE series_id = $1`, seriesID); err != nil {
		return err
	}
	// Keyed by formatted wall time: time.Time map keys also compare *Location.
	exceptions := map[string]string{}
	for _, e := range excs {
		exceptions[e.Local.Format(timex.LocalLayout)] = e.Kind
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions s WHERE s.series_id = $1 AND s.occurrence_local >= $2
		AND NOT EXISTS (SELECT 1 FROM series_exceptions e WHERE e.series_id = s.series_id
		                AND e.occurrence_local = s.occurrence_local AND e.kind = 'modified')`, seriesID, from); err != nil {
		return err
	}

	// Wall-clock bounds of the event, as naive times for comparison with rule output.
	naive := func(t time.Time) time.Time {
		l := t.In(loc)
		return time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), l.Minute(), l.Second(), 0, time.UTC)
	}
	evStartWall, evEndWall := naive(evStart), naive(evEnd)

	count := 0
	for i, rv := range revs {
		windowStart := rv.EffectiveFrom
		if from.After(windowStart) {
			windowStart = from
		}
		windowEnd := evEndWall
		if i+1 < len(revs) && revs[i+1].EffectiveFrom.Before(windowEnd) {
			windowEnd = revs[i+1].EffectiveFrom
		}
		if !windowStart.Before(windowEnd) {
			continue
		}
		opt, err := parseRule(rv.RRule)
		if err != nil {
			return err
		}
		// The rule runs on naive wall-clock times (zone UTC stands for "no zone").
		opt.Dtstart = time.Date(rv.LocalStart.Year(), rv.LocalStart.Month(), rv.LocalStart.Day(),
			rv.LocalStart.Hour(), rv.LocalStart.Minute(), rv.LocalStart.Second(), 0, time.UTC)
		rule, err := rrule.NewRRule(*opt)
		if err != nil {
			return httpx.Validation("invalid rrule: " + err.Error())
		}
		for _, wall := range rule.Between(windowStart, windowEnd, true) {
			if !wall.Before(windowEnd) || wall.Before(evStartWall) {
				continue
			}
			if _, skip := exceptions[wall.Format(timex.LocalLayout)]; skip {
				continue
			}
			count++
			if count > maxOccurrences {
				return httpx.Validation(fmt.Sprintf("series would create more than %d occurrences", maxOccurrences))
			}
			start := occurrenceInstant(wall, loc)
			end := start.Add(time.Duration(rv.Minutes) * time.Minute)
			if start.Before(evStart) || end.After(evEnd) {
				continue // an occurrence that would spill past the event end is not created
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO sessions (event_id, room_id, series_id, occurrence_local, title, description, starts_at, ends_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (series_id, occurrence_local) DO NOTHING`,
				eventID, rv.RoomID, seriesID, wall, rv.Title, rv.Description, start, end)
			if err != nil {
				return &occurrenceConflict{Local: wall, Start: start, End: end, RoomID: rv.RoomID, Err: err}
			}
		}
	}
	return nil
}

// occurrenceInstant applies RFC 5545 rules for rule-generated local times:
// a time in a gap is read with the offset in force before the gap (so it
// lands after the gap); a repeated time takes its first occurrence.
func occurrenceInstant(wall time.Time, loc *time.Location) time.Time {
	c := timex.Candidates(wall, loc)
	if len(c) > 0 {
		return c[0]
	}
	_, before := wall.Add(-26 * time.Hour).In(loc).Zone()
	naive := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), 0, time.UTC)
	return naive.Add(-time.Duration(before) * time.Second).UTC()
}
