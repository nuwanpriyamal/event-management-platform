package app

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/nuwanpriyamal/event-management-platform/internal/authz"
	"github.com/nuwanpriyamal/event-management-platform/internal/httpx"
)

// AuditEntry is one append-only audit record.
type AuditEntry struct {
	ID       int64           `json:"id" db:"id"`
	At       time.Time       `json:"at" db:"at"`
	ActorID  *string         `json:"actor_id" db:"actor_id"`
	Entity   string          `json:"entity" db:"entity"`
	EntityID string          `json:"entity_id" db:"entity_id"`
	Action   string          `json:"action" db:"action"`
	Before   json.RawMessage `json:"before" db:"before"`
	After    json.RawMessage `json:"after" db:"after"`
}

// listAudit returns newest first. The cursor is the last id seen.
func (a *App) listAudit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	limit, err := pageLimit(r)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	var before *int64
	if c := r.URL.Query().Get("cursor"); c != "" {
		n, err := strconv.ParseInt(c, 10, 64)
		if err != nil {
			httpx.WriteProblem(w, r, httpx.BadRequest("invalid cursor"))
			return
		}
		before = &n
	}
	var rows []AuditEntry
	if err := a.DB.SelectContext(ctx, &rows, `SELECT id, at, actor_id, entity, entity_id, action,
			coalesce(before, 'null'::jsonb) AS before, coalesce(after, 'null'::jsonb) AS after
		FROM audit_log WHERE event_id = $1 AND ($2::bigint IS NULL OR id < $2)
		ORDER BY id DESC LIMIT $3`, g.EventID, before, limit+1); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	page := Page[AuditEntry]{Items: rows}
	if page.Items == nil {
		page.Items = []AuditEntry{}
	}
	if len(rows) > limit {
		page.Items = rows[:limit]
		next := strconv.FormatInt(rows[limit-1].ID, 10)
		page.NextCursor = &next
	}
	authz.Respond(w, r, 200, page)
}
