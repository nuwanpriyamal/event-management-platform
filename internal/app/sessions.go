package app

import (
	"context"
	"log/slog"
	"net/http"
	"sort"
	"time"

	"github.com/doug-martin/goqu/v9"
	"github.com/jmoiron/sqlx"

	"github.com/nuwanpriyamal/event-management-platform/internal/authz"
	"github.com/nuwanpriyamal/event-management-platform/internal/db"
	"github.com/nuwanpriyamal/event-management-platform/internal/httpx"
	"github.com/nuwanpriyamal/event-management-platform/internal/timex"
)

// Session is the session representation.
type Session struct {
	ID              string    `json:"id"`
	EventID         string    `json:"event_id"`
	Title           string    `json:"title"`
	Description     *string   `json:"description"`
	RoomID          *string   `json:"room_id"`
	SeriesID        *string   `json:"series_id"`
	OccurrenceLocal *string   `json:"occurrence_local"`
	StartsAt        time.Time `json:"starts_at"`
	EndsAt          time.Time `json:"ends_at"`
	StartsAtLocal   string    `json:"starts_at_local"`
	EndsAtLocal     string    `json:"ends_at_local"`
	Timezone        string    `json:"timezone"`
	SpeakerIDs      []string  `json:"speaker_ids"`
	DependsOn       []string  `json:"depends_on"`
	Version         int       `json:"version"`

	Room     *Room    `json:"room,omitempty"`
	Speakers []Person `json:"speakers,omitempty"`
}

type sessionRow struct {
	ID              string     `db:"id"`
	EventID         string     `db:"event_id"`
	Title           string     `db:"title"`
	Description     *string    `db:"description"`
	RoomID          *string    `db:"room_id"`
	SeriesID        *string    `db:"series_id"`
	OccurrenceLocal *time.Time `db:"occurrence_local"`
	StartsAt        time.Time  `db:"starts_at"`
	EndsAt          time.Time  `db:"ends_at"`
	Version         int        `db:"version"`
}

var sessionCols = []any{"id", "event_id", "title", "description", "room_id", "series_id", "occurrence_local", "starts_at", "ends_at", "version"}

type sessionFilter struct {
	EventID string
	ID      string
	From    *time.Time
	To      *time.Time
	After   *cursor
	Limit   int
	Lock    bool
}

// querySessions is the one place sessions are read; filters compose with goqu.
func (a *App) querySessions(ctx context.Context, q sqlx.QueryerContext, f sessionFilter) ([]sessionRow, error) {
	ds := db.Dialect.From("sessions").Prepared(true).Select(sessionCols...).
		Where(goqu.C("event_id").Eq(f.EventID)).
		Order(goqu.C("starts_at").Asc(), goqu.C("id").Asc())
	if f.ID != "" {
		ds = ds.Where(goqu.C("id").Eq(f.ID))
	}
	if f.From != nil {
		ds = ds.Where(goqu.C("ends_at").Gt(*f.From))
	}
	if f.To != nil {
		ds = ds.Where(goqu.C("starts_at").Lt(*f.To))
	}
	if f.After != nil && f.After.T != nil {
		ds = ds.Where(goqu.L("(starts_at, id) > (?, ?)", *f.After.T, f.After.ID))
	}
	if f.Limit > 0 {
		ds = ds.Limit(uint(f.Limit))
	}
	if f.Lock {
		ds = ds.ForUpdate(goqu.Wait)
	}
	sql, args, err := ds.ToSQL()
	if err != nil {
		return nil, err
	}
	var rows []sessionRow
	return rows, sqlx.SelectContext(ctx, q, &rows, sql, args...)
}

// hydrateSessions converts rows to API objects, loading related rooms and
// speakers with one query each regardless of how many sessions there are.
func (a *App) hydrateSessions(ctx context.Context, q sqlx.QueryerContext, rows []sessionRow, loc *time.Location, inc map[string]bool) ([]Session, error) {
	out := make([]Session, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(rows))
	roomIDs := []string{}
	for _, s := range rows {
		ids = append(ids, s.ID)
		if s.RoomID != nil {
			roomIDs = append(roomIDs, *s.RoomID)
		}
	}

	type speakerRow struct {
		SessionID   string `db:"session_id"`
		UserID      string `db:"user_id"`
		DisplayName string `db:"display_name"`
		Email       string `db:"email"`
	}
	var speakers []speakerRow
	if err := sqlx.SelectContext(ctx, q, &speakers, `
		SELECT ss.session_id, u.id AS user_id, u.display_name, u.email
		FROM session_speakers ss JOIN users u ON u.id = ss.user_id
		WHERE ss.session_id = ANY($1::uuid[])
		ORDER BY ss.session_id, u.display_name, u.id`, ids); err != nil {
		return nil, err
	}
	bySession := map[string][]speakerRow{}
	for _, sp := range speakers {
		bySession[sp.SessionID] = append(bySession[sp.SessionID], sp)
	}

	type depRow struct {
		SessionID   string `db:"session_id"`
		DependsOnID string `db:"depends_on_id"`
	}
	var deps []depRow
	if err := sqlx.SelectContext(ctx, q, &deps, `SELECT session_id, depends_on_id FROM session_dependencies
		WHERE session_id = ANY($1::uuid[]) ORDER BY session_id, depends_on_id`, ids); err != nil {
		return nil, err
	}
	depsBySession := map[string][]string{}
	for _, d := range deps {
		depsBySession[d.SessionID] = append(depsBySession[d.SessionID], d.DependsOnID)
	}

	rooms := map[string]Room{}
	if inc["room"] && len(roomIDs) > 0 {
		var rr []Room
		if err := sqlx.SelectContext(ctx, q, &rr, `SELECT id, event_id, name, capacity FROM rooms WHERE id = ANY($1::uuid[])`, roomIDs); err != nil {
			return nil, err
		}
		for _, r := range rr {
			rooms[r.ID] = r
		}
	}

	for _, s := range rows {
		api := Session{
			ID: s.ID, EventID: s.EventID, Title: s.Title, Description: s.Description,
			RoomID: s.RoomID, SeriesID: s.SeriesID,
			StartsAt: s.StartsAt.UTC(), EndsAt: s.EndsAt.UTC(),
			StartsAtLocal: timex.FormatLocal(s.StartsAt, loc), EndsAtLocal: timex.FormatLocal(s.EndsAt, loc),
			Timezone: loc.String(), Version: s.Version, SpeakerIDs: []string{}, DependsOn: []string{},
		}
		if d := depsBySession[s.ID]; d != nil {
			api.DependsOn = d
		}
		if s.OccurrenceLocal != nil {
			api.OccurrenceLocal = strPtr(s.OccurrenceLocal.Format(timex.LocalLayout))
		}
		for _, sp := range bySession[s.ID] {
			api.SpeakerIDs = append(api.SpeakerIDs, sp.UserID)
			if inc["speakers"] {
				email := sp.Email
				api.Speakers = append(api.Speakers, Person{ID: sp.UserID, DisplayName: sp.DisplayName, Email: &email})
			}
		}
		if s.RoomID != nil {
			if room, ok := rooms[*s.RoomID]; ok {
				api.Room = &room
			}
		}
		out = append(out, api)
	}
	return out, nil
}

func (a *App) eventZone(ctx context.Context, q sqlx.QueryerContext, eventID string) (*time.Location, time.Time, time.Time, error) {
	var tz string
	var s, e time.Time
	if err := q.QueryRowxContext(ctx, `SELECT timezone, starts_at, ends_at FROM events WHERE id = $1`, eventID).Scan(&tz, &s, &e); err != nil {
		if db.IsNoRows(err) {
			return nil, s, e, httpx.NotFound("event")
		}
		return nil, s, e, err
	}
	loc, err := timex.LoadZone(tz)
	return loc, s, e, err
}

func (a *App) listSessions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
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
	loc, _, _, err := a.eventZone(ctx, a.DB, g.EventID)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	f := sessionFilter{EventID: g.EventID, After: cur, Limit: limit + 1}
	for name, dst := range map[string]**time.Time{"from": &f.From, "to": &f.To} {
		if v := r.URL.Query().Get(name); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				httpx.WriteProblem(w, r, httpx.BadRequest(name+" must be RFC 3339"))
				return
			}
			*dst = &t
		}
	}
	rows, err := a.querySessions(ctx, a.DB, f)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	page := Page[Session]{}
	if len(rows) > limit {
		last := rows[limit-1]
		page.NextCursor = encodeCursor(cursor{T: &last.StartsAt, ID: last.ID})
		rows = rows[:limit]
	}
	if page.Items, err = a.hydrateSessions(ctx, a.DB, rows, loc, includes(r)); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	authz.Respond(w, r, 200, page)
}

func (a *App) getSession(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	id, err := pathUUID(r, "sessionID", "session")
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	s, err := a.loadSession(ctx, a.DB, g.EventID, id, false, includes(r))
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	w.Header().Set("ETag", etag(s.Version))
	authz.Respond(w, r, 200, s)
}

func (a *App) loadSession(ctx context.Context, q sqlx.QueryerContext, eventID, id string, lock bool, inc map[string]bool) (Session, error) {
	loc, _, _, err := a.eventZone(ctx, q, eventID)
	if err != nil {
		return Session{}, err
	}
	rows, err := a.querySessions(ctx, q, sessionFilter{EventID: eventID, ID: id, Lock: lock})
	if err != nil {
		return Session{}, err
	}
	if len(rows) == 0 {
		return Session{}, httpx.NotFound("session")
	}
	out, err := a.hydrateSessions(ctx, q, rows, loc, inc)
	if err != nil {
		return Session{}, err
	}
	return out[0], nil
}

type sessionInput struct {
	Title       string   `json:"title"`
	Description *string  `json:"description"`
	RoomID      *string  `json:"room_id"`
	StartsAt    *string  `json:"starts_at"`
	EndsAt      *string  `json:"ends_at"`
	LocalStart  *string  `json:"local_start"`
	LocalEnd    *string  `json:"local_end"`
	SpeakerIDs  []string `json:"speaker_ids"`
	DependsOn   []string `json:"depends_on"`
}

func (a *App) createSession(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	var in sessionInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	var out Session
	var start, end time.Time
	err := db.InTx(ctx, a.DB, g.UserID, func(tx *sqlx.Tx) error {
		loc, evStart, evEnd, err := a.eventZone(ctx, tx, g.EventID)
		if err != nil {
			return err
		}
		if in.Title == "" || len(in.Title) > 200 {
			return httpx.Validation("title must be 1-200 characters")
		}
		if start, err = resolveTime("starts_at", timeInput{in.StartsAt, in.LocalStart}, loc); err != nil {
			return err
		}
		if end, err = resolveTime("ends_at", timeInput{in.EndsAt, in.LocalEnd}, loc); err != nil {
			return err
		}
		if err := validateWindow(start, end, evStart, evEnd); err != nil {
			return err
		}
		if in.RoomID != nil && !isUUID(*in.RoomID) {
			return httpx.Validation("room_id is not a valid id")
		}
		if err := lockBookables(ctx, tx, in.RoomID, in.SpeakerIDs); err != nil {
			return err
		}
		var id string
		if err := tx.QueryRowxContext(ctx, `INSERT INTO sessions (event_id, room_id, title, description, starts_at, ends_at)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
			g.EventID, in.RoomID, in.Title, in.Description, start, end).Scan(&id); err != nil {
			return err
		}
		if err := a.setSpeakers(ctx, tx, g.EventID, id, in.SpeakerIDs); err != nil {
			return err
		}
		if err := a.setDependencies(ctx, tx, g.EventID, id, in.DependsOn); err != nil {
			return err
		}
		out, err = a.loadSession(ctx, tx, g.EventID, id, false, nil)
		return err
	})
	if err != nil {
		httpx.WriteProblem(w, r, a.mapScheduleErr(ctx, err, g.EventID, in.RoomID, in.SpeakerIDs, start, end, ""))
		return
	}
	w.Header().Set("ETag", etag(out.Version))
	w.Header().Set("Location", "/events/"+g.EventID+"/sessions/"+out.ID)
	authz.Respond(w, r, 201, out)
}

func validateWindow(start, end, evStart, evEnd time.Time) error {
	if !end.After(start) {
		return httpx.Validation("ends_at must be after starts_at")
	}
	if start.Before(evStart) || end.After(evEnd) {
		return httpx.NewProblem(422, "outside_event", "session must fall within the event's start and end")
	}
	return nil
}

// setSpeakers replaces the speaker list. Speakers must be members of the event.
func (a *App) setSpeakers(ctx context.Context, tx *sqlx.Tx, eventID, sessionID string, speakerIDs []string) error {
	if speakerIDs == nil {
		return nil
	}
	uniq := map[string]bool{}
	for _, id := range speakerIDs {
		if !isUUID(id) {
			return httpx.Validation("speaker_ids contains an invalid id")
		}
		uniq[id] = true
	}
	ids := make([]string, 0, len(uniq))
	for id := range uniq {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var members int
	if err := tx.QueryRowxContext(ctx, `SELECT count(*) FROM event_members WHERE event_id = $1 AND user_id = ANY($2::uuid[])`,
		eventID, ids).Scan(&members); err != nil {
		return err
	}
	if members != len(ids) {
		return httpx.Validation("every speaker must be a member of the event")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_speakers WHERE session_id = $1 AND NOT (user_id = ANY($2::uuid[]))`, sessionID, ids); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO session_speakers (session_id, user_id, event_id, during)
		SELECT s.id, u, s.event_id, s.during FROM sessions s, unnest($2::uuid[]) AS u
		WHERE s.id = $1
		ON CONFLICT (session_id, user_id) DO NOTHING`, sessionID, ids)
	return err
}

// Conflict describes another session that blocks the requested slot.
type Conflict struct {
	SessionID string    `json:"session_id" db:"session_id"`
	Title     string    `json:"title" db:"title"`
	StartsAt  time.Time `json:"starts_at" db:"starts_at"`
	EndsAt    time.Time `json:"ends_at" db:"ends_at"`
	RoomID    *string   `json:"room_id,omitempty" db:"room_id"`
	SpeakerID *string   `json:"speaker_id,omitempty" db:"speaker_id"`
}

// mapScheduleErr turns constraint violations into 409s that tell the client
// exactly what is in the way, so it can pick another room or time.
func (a *App) mapScheduleErr(ctx context.Context, err error, eventID string, roomID *string, speakers []string, start, end time.Time, selfID string) error {
	switch {
	case db.IsConstraint(err, "sessions_room_no_overlap"):
		cs := []Conflict{}
		if qerr := a.DB.SelectContext(ctx, &cs, `SELECT id AS session_id, title, starts_at, ends_at, room_id FROM sessions
			WHERE room_id = $1 AND during && tstzrange($2, $3, '[)') AND id::text <> $4 ORDER BY starts_at LIMIT 10`,
			roomID, start, end, selfID); qerr != nil {
			slog.WarnContext(ctx, "load room conflicts", "err", qerr)
		}
		return httpx.NewProblem(409, "room_conflict", "the room is already booked for part of that time").
			WithDetails(map[string]any{"conflicts": cs, "free_rooms": a.freeRooms(ctx, eventID, start, end, selfID)})
	case db.IsConstraint(err, "session_speakers_no_overlap"):
		cs := []Conflict{}
		if qerr := a.DB.SelectContext(ctx, &cs, `SELECT s.id AS session_id, s.title, s.starts_at, s.ends_at, ss.user_id AS speaker_id
			FROM session_speakers ss JOIN sessions s ON s.id = ss.session_id
			WHERE (ss.user_id = ANY($1::uuid[])
			       OR ss.user_id IN (SELECT user_id FROM session_speakers WHERE session_id::text = $4))
			  AND ss.during && tstzrange($2, $3, '[)') AND s.id::text <> $4
			ORDER BY s.starts_at LIMIT 10`, speakers, start, end, selfID); qerr != nil {
			slog.WarnContext(ctx, "load speaker conflicts", "err", qerr)
		}
		return httpx.NewProblem(409, "speaker_conflict", "a speaker is already booked for part of that time").
			WithDetails(map[string]any{"conflicts": cs})
	case db.IsForeignKey(err, "sessions_event_id_room_id"):
		return httpx.Validation("room_id does not belong to this event")
	}
	return err
}

type sessionPatch struct {
	Title       httpx.Optional[string]   `json:"title"`
	Description httpx.Optional[string]   `json:"description"`
	RoomID      httpx.Optional[string]   `json:"room_id"`
	StartsAt    httpx.Optional[string]   `json:"starts_at"`
	EndsAt      httpx.Optional[string]   `json:"ends_at"`
	LocalStart  httpx.Optional[string]   `json:"local_start"`
	LocalEnd    httpx.Optional[string]   `json:"local_end"`
	SpeakerIDs  httpx.Optional[[]string] `json:"speaker_ids"`
	DependsOn   httpx.Optional[[]string] `json:"depends_on"`
}

// patchSession applies a JSON Merge Patch guarded by If-Match. The UPDATE
// re-checks the version in its WHERE clause, so a writer that read version N
// cannot overwrite version N+1 even if both passed the read check.
func (a *App) patchSession(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	id, err := pathUUID(r, "sessionID", "session")
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	version, err := ifMatch(r)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	var p sessionPatch
	if err := httpx.DecodeJSON(r, &p); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	var out Session
	var start, end time.Time
	var roomID *string
	var speakers []string
	err = db.InTx(ctx, a.DB, g.UserID, func(tx *sqlx.Tx) error {
		loc, evStart, evEnd, err := a.eventZone(ctx, tx, g.EventID)
		if err != nil {
			return err
		}
		rows, err := a.querySessions(ctx, tx, sessionFilter{EventID: g.EventID, ID: id})
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return httpx.NotFound("session")
		}
		cur := rows[0]
		if cur.Version != version {
			return versionMismatch(cur.Version)
		}
		// This early check only gives a nicer error. The guarantee is the
		// version predicate on the UPDATE below: under READ COMMITTED a
		// concurrent writer can commit between this read and our write.
		a.hook("session.patch.after_read")
		upd := map[string]any{}
		if p.Title.Set {
			if p.Title.Null || p.Title.Value == "" || len(p.Title.Value) > 200 {
				return httpx.Validation("title cannot be cleared and must be 1-200 characters")
			}
			upd["title"] = p.Title.Value
		}
		if p.Description.Set {
			upd["description"] = nullable(p.Description)
		}
		roomID = cur.RoomID
		if p.RoomID.Set {
			if p.RoomID.Present() && !isUUID(p.RoomID.Value) {
				return httpx.Validation("room_id is not a valid id")
			}
			roomID = optPtr(p.RoomID)
			upd["room_id"] = nullable(p.RoomID)
		}
		start, end = cur.StartsAt, cur.EndsAt
		if p.StartsAt.Null || p.EndsAt.Null || p.LocalStart.Null || p.LocalEnd.Null {
			return httpx.Validation("session times cannot be cleared")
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
		if err := validateWindow(start, end, evStart, evEnd); err != nil {
			return err
		}
		if p.SpeakerIDs.Set && p.SpeakerIDs.Null {
			p.SpeakerIDs.Value = []string{}
		}
		speakers = p.SpeakerIDs.Value
		if len(upd) > 0 || p.SpeakerIDs.Set {
			// The session's existing speaker bookings move with it, so queue on those too.
			cur, err := currentSpeakers(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := lockBookables(ctx, tx, roomID, append(cur, speakers...)); err != nil {
				return err
			}
		}
		if len(upd) > 0 || p.SpeakerIDs.Set || p.DependsOn.Set {
			upd["version"] = goquLit("version + 1")
			upd["updated_at"] = goquLit("now()")
			sql, args, err := db.Dialect.Update("sessions").Prepared(true).Set(upd).
				Where(goquEx("id", id), goquEx("version", version)).ToSQL()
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
		if p.SpeakerIDs.Set {
			if err := a.setSpeakers(ctx, tx, g.EventID, id, p.SpeakerIDs.Value); err != nil {
				return err
			}
		}
		if p.DependsOn.Set {
			deps := p.DependsOn.Value
			if deps == nil {
				deps = []string{}
			}
			if err := a.setDependencies(ctx, tx, g.EventID, id, deps); err != nil {
				return err
			}
		}
		// Editing one occurrence of a series records it as an exception so
		// that regenerating the series later does not undo the edit.
		if cur.SeriesID != nil && (p.StartsAt.Set || p.LocalStart.Set || p.EndsAt.Set || p.LocalEnd.Set || p.RoomID.Set) {
			if _, err := tx.ExecContext(ctx, `INSERT INTO series_exceptions (series_id, occurrence_local, kind, created_by)
				VALUES ($1, $2, 'modified', $3)
				ON CONFLICT (series_id, occurrence_local) DO UPDATE SET kind = 'modified'`,
				cur.SeriesID, cur.OccurrenceLocal, g.UserID); err != nil {
				return err
			}
		}
		out, err = a.loadSession(ctx, tx, g.EventID, id, false, nil)
		return err
	})
	if err != nil {
		httpx.WriteProblem(w, r, a.withCurrent(ctx, a.mapScheduleErr(ctx, err, g.EventID, roomID, speakers, start, end, id), g.EventID, id))
		return
	}
	w.Header().Set("ETag", etag(out.Version))
	authz.Respond(w, r, 200, out)
}

func nullable(o httpx.Optional[string]) any {
	if o.Null {
		return nil
	}
	return o.Value
}

func (a *App) deleteSession(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	id, err := pathUUID(r, "sessionID", "session")
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	version, err := ifMatch(r)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	err = db.InTx(ctx, a.DB, g.UserID, func(tx *sqlx.Tx) error {
		var seriesID *string
		var occ *time.Time
		var v int
		err := tx.QueryRowxContext(ctx, `SELECT series_id, occurrence_local, version FROM sessions WHERE id = $1 AND event_id = $2 FOR UPDATE`,
			id, g.EventID).Scan(&seriesID, &occ, &v)
		if db.IsNoRows(err) {
			return httpx.NotFound("session")
		}
		if err != nil {
			return err
		}
		if v != version {
			return versionMismatch(v)
		}
		if seriesID != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO series_exceptions (series_id, occurrence_local, kind, created_by)
				VALUES ($1, $2, 'cancelled', $3)
				ON CONFLICT (series_id, occurrence_local) DO UPDATE SET kind = 'cancelled'`, seriesID, occ, g.UserID); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM sessions WHERE id = $1`, id)
		return err
	})
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
