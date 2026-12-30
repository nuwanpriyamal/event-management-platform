package app

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/nuwanpriyamal/event-management-platform/internal/httpx"
)

// setDependencies replaces the sessions this one depends on. Dependencies are
// within one event and must not form a cycle. Whether the schedule currently
// honours them (B starts after A ends) is not enforced: a violation is shown,
// not refused, because organisers routinely move things through an
// inconsistent state on the way to a consistent one.
func (a *App) setDependencies(ctx context.Context, tx *sqlx.Tx, eventID, sessionID string, dependsOn []string) error {
	if dependsOn == nil {
		return nil
	}
	uniq := map[string]bool{}
	for _, id := range dependsOn {
		if !isUUID(id) {
			return httpx.Validation("depends_on contains an invalid id")
		}
		if id == sessionID {
			return httpx.Validation("a session cannot depend on itself")
		}
		uniq[id] = true
	}
	ids := make([]string, 0, len(uniq))
	for id := range uniq {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var found int
	if err := tx.QueryRowxContext(ctx, `SELECT count(*) FROM sessions WHERE event_id = $1 AND id = ANY($2::uuid[])`, eventID, ids).Scan(&found); err != nil {
		return err
	}
	if found != len(ids) {
		return httpx.Validation("depends_on must reference sessions of the same event")
	}
	// Cycle check: would any new prerequisite (transitively) depend on this session?
	var cycle bool
	if err := tx.QueryRowxContext(ctx, `
		WITH RECURSIVE up(id) AS (
			SELECT unnest($2::uuid[])
			UNION
			SELECT d.depends_on_id FROM session_dependencies d JOIN up ON d.session_id = up.id
		)
		SELECT EXISTS (SELECT 1 FROM up WHERE id = $1)`, sessionID, ids).Scan(&cycle); err != nil {
		return err
	}
	if cycle {
		return httpx.NewProblem(422, "dependency_cycle", "that dependency would create a cycle")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_dependencies WHERE session_id = $1 AND NOT (depends_on_id = ANY($2::uuid[]))`, sessionID, ids); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO session_dependencies (session_id, depends_on_id, event_id)
		SELECT $1, d, $3 FROM unnest($2::uuid[]) AS d ON CONFLICT DO NOTHING`, sessionID, ids, eventID)
	return err
}

// freeRooms lists rooms of the event with nothing booked in [start, end),
// ignoring the session being moved. Returned with room conflicts so a client
// can offer "put it in Room C instead" without another round trip.
func (a *App) freeRooms(ctx context.Context, eventID string, start, end time.Time, selfID string) []Room {
	out := []Room{}
	_ = a.DB.SelectContext(ctx, &out, `SELECT r.id, r.event_id, r.name, r.capacity FROM rooms r
		WHERE r.event_id = $1 AND NOT EXISTS (
			SELECT 1 FROM sessions s WHERE s.room_id = r.id AND s.during && tstzrange($2, $3, '[)') AND s.id::text <> $4)
		ORDER BY r.name, r.id`, eventID, start, end, selfID)
	return out
}

// withCurrent attaches the session as it is now to a 412, so the client can
// show "someone changed this" next to the user's own edit and offer to reapply.
func (a *App) withCurrent(ctx context.Context, err error, eventID, sessionID string) error {
	var p *httpx.Problem
	if !errors.As(err, &p) || p.Code != "version_mismatch" {
		return err
	}
	cur, lerr := a.loadSession(ctx, a.DB, eventID, sessionID, false, nil)
	if lerr != nil {
		return err
	}
	d, _ := p.Details.(map[string]any)
	if d == nil {
		d = map[string]any{}
	}
	d["current"] = cur
	d["current_version"] = cur.Version
	d["current_etag"] = etag(cur.Version)
	p.Details = d
	return p
}
