package app

import (
	"context"
	"net/http"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/nuwanpriyamal/event-management-platform/internal/authz"
	"github.com/nuwanpriyamal/event-management-platform/internal/db"
	"github.com/nuwanpriyamal/event-management-platform/internal/httpx"
)

type memberRow struct {
	UserID      string    `db:"user_id"`
	DisplayName string    `db:"display_name"`
	Email       string    `db:"email"`
	Role        string    `db:"role"`
	JoinedAt    time.Time `db:"created_at"`
}

func (m memberRow) toAPI() Member {
	email := m.Email
	return Member{Person: Person{ID: m.UserID, DisplayName: m.DisplayName, Email: &email}, Role: m.Role, JoinedAt: m.JoinedAt.UTC()}
}

// members returns the roster ordered by user id, after the given id.
func (a *App) members(ctx context.Context, eventID string, after *string, limit int) ([]Member, error) {
	q := `SELECT m.user_id, u.display_name, u.email, m.role, m.created_at
		FROM event_members m JOIN users u ON u.id = m.user_id
		WHERE m.event_id = $1 AND ($2::uuid IS NULL OR m.user_id > $2::uuid)
		ORDER BY m.user_id`
	args := []any{eventID, after}
	if limit > 0 {
		q += ` LIMIT $3`
		args = append(args, limit)
	}
	var rows []memberRow
	if err := a.DB.SelectContext(ctx, &rows, q, args...); err != nil {
		return nil, err
	}
	out := make([]Member, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.toAPI())
	}
	return out, nil
}

func (a *App) listMembers(w http.ResponseWriter, r *http.Request) {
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
	var after *string
	if cur != nil {
		after = &cur.ID
	}
	items, err := a.members(ctx, g.EventID, after, limit+1)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	page := Page[Member]{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		page.NextCursor = encodeCursor(cursor{ID: items[limit-1].ID})
	}
	authz.Respond(w, r, 200, page)
}

type memberInput struct {
	Role string `json:"role"`
}

// putMember sets a member's role. Demoting or removing an admin locks the
// event row first: without it, two admins demoting each other concurrently
// both see "one other admin remains" and the event ends up with none.
func (a *App) putMember(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	userID, err := pathUUID(r, "userID", "user")
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	var in memberInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	if !a.Policy.RoleExists(in.Role) {
		httpx.WriteProblem(w, r, httpx.Validation("unknown role "+in.Role))
		return
	}
	var out memberRow
	err = db.InTx(ctx, a.DB, g.UserID, func(tx *sqlx.Tx) error {
		if err := a.guardLastAdmin(ctx, tx, g.EventID, userID, in.Role); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO event_members (event_id, user_id, role) VALUES ($1, $2, $3)
			ON CONFLICT (event_id, user_id) DO UPDATE SET role = EXCLUDED.role`, g.EventID, userID, in.Role)
		if db.IsForeignKey(err, "event_members_user_id") {
			return httpx.NotFound("user")
		}
		if err != nil {
			return err
		}
		return tx.GetContext(ctx, &out, `SELECT m.user_id, u.display_name, u.email, m.role, m.created_at
			FROM event_members m JOIN users u ON u.id = m.user_id WHERE m.event_id = $1 AND m.user_id = $2`, g.EventID, userID)
	})
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	authz.Respond(w, r, 200, out.toAPI())
}

func (a *App) deleteMember(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	userID, err := pathUUID(r, "userID", "user")
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	err = db.InTx(ctx, a.DB, g.UserID, func(tx *sqlx.Tx) error {
		if err := a.guardLastAdmin(ctx, tx, g.EventID, userID, ""); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM event_members WHERE event_id = $1 AND user_id = $2`, g.EventID, userID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return httpx.NotFound("member")
		}
		return nil
	})
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// guardLastAdmin refuses a change that would leave the event without an
// admin. newRole "" means removal.
func (a *App) guardLastAdmin(ctx context.Context, tx *sqlx.Tx, eventID, userID, newRole string) error {
	if newRole == "admin" {
		return nil
	}
	// Serialise all role changes on this event.
	if _, err := tx.ExecContext(ctx, `SELECT 1 FROM events WHERE id = $1 FOR UPDATE`, eventID); err != nil {
		return err
	}
	var otherAdmins int
	var targetIsAdmin bool
	if err := tx.QueryRowxContext(ctx, `SELECT
			count(*) FILTER (WHERE role = 'admin' AND user_id <> $2),
			coalesce(bool_or(role = 'admin' AND user_id = $2), false)
		FROM event_members WHERE event_id = $1`, eventID, userID).Scan(&otherAdmins, &targetIsAdmin); err != nil {
		return err
	}
	a.hook("member.guard.after_count")
	if targetIsAdmin && otherAdmins == 0 {
		return httpx.NewProblem(409, "last_admin", "an event must keep at least one admin")
	}
	return nil
}
