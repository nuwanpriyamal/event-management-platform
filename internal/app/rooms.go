package app

import (
	"context"
	"net/http"

	"github.com/jmoiron/sqlx"

	"github.com/nuwanpriyamal/event-management-platform/internal/authz"
	"github.com/nuwanpriyamal/event-management-platform/internal/db"
	"github.com/nuwanpriyamal/event-management-platform/internal/httpx"
)

// Room is a bookable space within an event.
type Room struct {
	ID       string `json:"id" db:"id"`
	EventID  string `json:"event_id" db:"event_id"`
	Name     string `json:"name" db:"name"`
	Capacity *int   `json:"capacity" db:"capacity"`
}

func (a *App) rooms(ctx context.Context, eventID string) ([]Room, error) {
	out := []Room{}
	return out, a.DB.SelectContext(ctx, &out, `SELECT id, event_id, name, capacity FROM rooms WHERE event_id = $1 ORDER BY name, id`, eventID)
}

func (a *App) listRooms(w http.ResponseWriter, r *http.Request) {
	g, _ := authz.GrantFrom(r.Context())
	rooms, err := a.rooms(r.Context(), g.EventID)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	authz.Respond(w, r, 200, Page[Room]{Items: rooms})
}

type roomInput struct {
	Name     string `json:"name"`
	Capacity *int   `json:"capacity"`
}

func (a *App) createRoom(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	var in roomInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	if in.Name == "" || len(in.Name) > 100 {
		httpx.WriteProblem(w, r, httpx.Validation("name must be 1-100 characters"))
		return
	}
	if in.Capacity != nil && *in.Capacity < 1 {
		httpx.WriteProblem(w, r, httpx.Validation("capacity must be positive"))
		return
	}
	var room Room
	err := db.InTx(ctx, a.DB, g.UserID, func(tx *sqlx.Tx) error {
		return tx.GetContext(ctx, &room, `INSERT INTO rooms (event_id, name, capacity) VALUES ($1, $2, $3)
			RETURNING id, event_id, name, capacity`, g.EventID, in.Name, in.Capacity)
	})
	if db.IsUniqueViolation(err) {
		err = httpx.NewProblem(409, "duplicate_room", "a room with that name already exists in this event")
	}
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	authz.Respond(w, r, 201, room)
}

func (a *App) deleteRoom(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	id, err := pathUUID(r, "roomID", "room")
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	err = db.InTx(ctx, a.DB, g.UserID, func(tx *sqlx.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM rooms WHERE id = $1 AND event_id = $2`, id, g.EventID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return httpx.NotFound("room")
		}
		return nil
	})
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// RoomAvailability says whether a room is free for a requested slot.
type RoomAvailability struct {
	Room
	Free bool `json:"free"`
}

// roomAvailability answers "which rooms are free from X to Y". Advisory only:
// the booking itself is what the constraint protects, so a room shown free
// can still be taken by a concurrent writer and the POST will say so.
func (a *App) roomAvailability(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	loc, _, _, err := a.eventZone(ctx, a.DB, g.EventID)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	q := r.URL.Query()
	opt := func(k string) *string {
		if v := q.Get(k); v != "" {
			return &v
		}
		return nil
	}
	start, err := resolveTime("starts_at", timeInput{opt("starts_at"), opt("local_start")}, loc)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	end, err := resolveTime("ends_at", timeInput{opt("ends_at"), opt("local_end")}, loc)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	if !end.After(start) {
		httpx.WriteProblem(w, r, httpx.Validation("ends_at must be after starts_at"))
		return
	}
	type row struct {
		Room
		Busy bool `db:"busy"`
	}
	var rows []row
	if err := a.DB.SelectContext(ctx, &rows, `
		SELECT r.id, r.event_id, r.name, r.capacity,
		       EXISTS (SELECT 1 FROM sessions s WHERE s.room_id = r.id AND s.during && tstzrange($2, $3, '[)')) AS busy
		FROM rooms r WHERE r.event_id = $1 ORDER BY r.name, r.id`, g.EventID, start, end); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	out := Page[RoomAvailability]{Items: []RoomAvailability{}}
	for _, rr := range rows {
		out.Items = append(out.Items, RoomAvailability{Room: rr.Room, Free: !rr.Busy})
	}
	authz.Respond(w, r, 200, out)
}
