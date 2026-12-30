package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/doug-martin/goqu/v9"
	"github.com/jmoiron/sqlx"

	"github.com/nuwanpriyamal/event-management-platform/internal/authz"
	"github.com/nuwanpriyamal/event-management-platform/internal/db"
	"github.com/nuwanpriyamal/event-management-platform/internal/httpx"
)

// Invitation is a pending (or answered) offer of a role on an event.
type Invitation struct {
	ID        string    `json:"id" db:"id"`
	EventID   string    `json:"event_id" db:"event_id"`
	Email     *string   `json:"email,omitempty" db:"email" perm:"member.email.read"`
	Role      string    `json:"role" db:"role"`
	Status    string    `json:"status" db:"status"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
}

// InvitationPage is a page of invitations that can be walked in both
// directions, so a link can open in the middle of 50k rows and scroll either way.
type InvitationPage struct {
	Items      []Invitation `json:"items"`
	NextCursor *string      `json:"next_cursor"`
	PrevCursor *string      `json:"prev_cursor"`
	Total      int          `json:"total"`
}

// listInvitations: filters status, role, q (email prefix); keyset on the
// uuidv7 id. cursor = "rows after this id", before = "rows before this id".
func (a *App) listInvitations(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	limit, err := pageLimit(r)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	q := r.URL.Query()
	after, err := decodeCursor(q.Get("cursor"))
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	before, err := decodeCursor(q.Get("before"))
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	if after != nil && before != nil {
		httpx.WriteProblem(w, r, httpx.BadRequest("give cursor or before, not both"))
		return
	}
	ds := db.Dialect.From("invitations").Prepared(true).
		Select("id", "event_id", "email", "role", "status", "created_at").
		Where(goqu.C("event_id").Eq(g.EventID))
	if v := q.Get("status"); v != "" {
		ds = ds.Where(goqu.C("status").Eq(v))
	}
	if v := q.Get("role"); v != "" {
		ds = ds.Where(goqu.C("role").Eq(v))
	}
	if v := strings.ToLower(strings.TrimSpace(q.Get("q"))); v != "" {
		esc := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(v)
		ds = ds.Where(goqu.L("lower(email) LIKE ?", esc+"%"))
	}
	countSQL, countArgs, err := ds.Select(goqu.COUNT("*")).ToSQL()
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	page := InvitationPage{Items: []Invitation{}}
	if err := a.DB.GetContext(ctx, &page.Total, countSQL, countArgs...); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	backward := before != nil
	switch {
	case after != nil:
		ds = ds.Where(goqu.C("id").Gt(after.ID)).Order(goqu.C("id").Asc())
	case backward:
		ds = ds.Where(goqu.C("id").Lt(before.ID)).Order(goqu.C("id").Desc())
	default:
		ds = ds.Order(goqu.C("id").Asc())
	}
	sql, args, err := ds.Limit(uint(limit + 1)).ToSQL()
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	var rows []Invitation
	if err := a.DB.SelectContext(ctx, &rows, sql, args...); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	if backward {
		for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
			rows[i], rows[j] = rows[j], rows[i]
		}
	}
	if len(rows) > 0 {
		page.Items = rows
		first, last := rows[0].ID, rows[len(rows)-1].ID
		// Forward: more after the last row if we over-fetched, or if we came from "before".
		if (!backward && more) || backward {
			page.NextCursor = encodeCursor(cursor{ID: last})
		}
		// Backward: more before the first row if we over-fetched backwards, or came via a cursor.
		if (backward && more) || after != nil {
			page.PrevCursor = encodeCursor(cursor{ID: first})
		}
	}
	authz.Respond(w, r, 200, page)
}

type bulkInviteInput struct {
	Invitations []struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	} `json:"invitations"`
}

// BulkInviteItem is the outcome of one requested invitation.
type BulkInviteItem struct {
	Index        int     `json:"index"`
	Email        string  `json:"email"`
	Status       string  `json:"status"` // created | already_invited | already_member | duplicate_in_request | invalid | forbidden
	InvitationID *string `json:"invitation_id,omitempty"`
	Error        *string `json:"error,omitempty"`
}

// BulkInviteResult is the full answer for a bulk request, stored and replayed.
type BulkInviteResult struct {
	Summary map[string]int   `json:"summary"`
	Results []BulkInviteItem `json:"results"`
}

// bulkInvite semantics (see docs/adr/0003):
//   - Idempotency-Key is required. The key row, every invitation, every outbox
//     email and the stored response commit in ONE transaction. A crash before
//     commit leaves nothing behind; a retry after commit replays the stored
//     response and sends nothing. No window exists where emails are queued
//     but the key is not recorded, or vice versa.
//   - Items are independent: an invalid or forbidden item does not block the
//     others. The response lists the outcome of every item. "Half succeeded"
//     therefore means "some items were rejected for a stated reason", never
//     "the server stopped partway".
//   - Reusing a key with a different body is a client bug: 422.
//   - Two concurrent requests with the same key: the second blocks on the key
//     row until the first commits, then replays its response.
func (a *App) bulkInvite(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g, _ := authz.GrantFrom(ctx)
	canInvite := false
	for p := range g.Perms {
		if strings.HasPrefix(p, "invitation.create.") {
			canInvite = true
		}
	}
	if !canInvite {
		httpx.WriteProblem(w, r, httpx.Forbidden("invitation.create.*"))
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if len(key) < 8 || len(key) > 200 {
		httpx.WriteProblem(w, r, httpx.NewProblem(400, "idempotency_key_required", "Idempotency-Key header (8-200 chars) is required"))
		return
	}
	var in bulkInviteInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	if len(in.Invitations) == 0 || len(in.Invitations) > 500 {
		httpx.WriteProblem(w, r, httpx.Validation("invitations must contain 1-500 items"))
		return
	}
	canonical, _ := json.Marshal(in)
	sum := sha256.Sum256(append([]byte(g.EventID+"\n"), canonical...))
	hash := hex.EncodeToString(sum[:])

	var result BulkInviteResult
	replayed := false
	err := db.InTx(ctx, a.DB, g.UserID, func(tx *sqlx.Tx) error {
		var claimed bool
		err := tx.QueryRowxContext(ctx, `INSERT INTO idempotency_keys (user_id, key, request_hash, status_code, response)
			VALUES ($1, $2, $3, 0, '{}') ON CONFLICT (user_id, key) DO NOTHING RETURNING true`,
			g.UserID, key, hash).Scan(&claimed)
		if db.IsNoRows(err) {
			// Someone (possibly a concurrent copy of this request) already
			// committed this key. Replay what they stored.
			var storedHash string
			var stored []byte
			if err := tx.QueryRowxContext(ctx, `SELECT request_hash, response FROM idempotency_keys WHERE user_id = $1 AND key = $2`,
				g.UserID, key).Scan(&storedHash, &stored); err != nil {
				return err
			}
			if storedHash != hash {
				return httpx.NewProblem(422, "idempotency_key_reused", "this Idempotency-Key was used for a different request")
			}
			replayed = true
			return json.Unmarshal(stored, &result)
		}
		if err != nil {
			return err
		}

		emails := make([]string, 0, len(in.Invitations))
		for _, it := range in.Invitations {
			emails = append(emails, strings.ToLower(strings.TrimSpace(it.Email)))
		}
		var memberEmails []string
		if err := tx.SelectContext(ctx, &memberEmails, `SELECT lower(u.email) FROM event_members m JOIN users u ON u.id = m.user_id
			WHERE m.event_id = $1 AND lower(u.email) = ANY($2::text[])`, g.EventID, emails); err != nil {
			return err
		}
		isMember := map[string]bool{}
		for _, e := range memberEmails {
			isMember[e] = true
		}

		result = BulkInviteResult{Summary: map[string]int{}, Results: []BulkInviteItem{}}
		seen := map[string]bool{}
		for i, it := range in.Invitations {
			email := emails[i]
			item := BulkInviteItem{Index: i, Email: email}
			fail := func(status, msg string) { item.Status = status; item.Error = &msg }
			switch {
			case len(email) < 3 || len(email) > 254 || strings.Count(email, "@") != 1 || strings.HasPrefix(email, "@") || strings.HasSuffix(email, "@"):
				fail("invalid", "not a valid email address")
			case !a.Policy.RoleExists(it.Role):
				fail("invalid", "unknown role "+it.Role)
			case authz.Check(ctx, "invitation.create."+it.Role) != nil:
				fail("forbidden", "your role cannot invite people as "+it.Role)
			case seen[email]:
				fail("duplicate_in_request", "email appears earlier in this request")
			case isMember[email]:
				item.Status = "already_member"
			default:
				var id string
				err := tx.QueryRowxContext(ctx, `INSERT INTO invitations (event_id, email, role, invited_by) VALUES ($1, $2, $3, $4)
					ON CONFLICT (event_id, lower(email)) DO NOTHING RETURNING id`, g.EventID, email, it.Role, g.UserID).Scan(&id)
				if db.IsNoRows(err) {
					item.Status = "already_invited"
					break
				}
				if err != nil {
					return err
				}
				payload, _ := json.Marshal(map[string]string{"invitation_id": id, "event_id": g.EventID, "email": email, "role": it.Role})
				if _, err := tx.ExecContext(ctx, `INSERT INTO outbox (kind, dedupe_key, payload) VALUES ('invitation_email', $1, $2)
					ON CONFLICT (dedupe_key) DO NOTHING`, "invitation:"+id, payload); err != nil {
					return err
				}
				item.Status = "created"
				item.InvitationID = &id
			}
			seen[email] = true
			result.Summary[item.Status]++
			result.Results = append(result.Results, item)
		}
		stored, _ := json.Marshal(result)
		_, err = tx.ExecContext(ctx, `UPDATE idempotency_keys SET status_code = 200, response = $3 WHERE user_id = $1 AND key = $2`,
			g.UserID, key, stored)
		return err
	})
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	if replayed {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	// Respond always has a grant here; emails in the result were supplied by
	// the caller, so they are not redacted.
	authz.Respond(w, r, 200, result)
}

func (a *App) acceptInvitation(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := caller(ctx)
	id, err := pathUUID(r, "invitationID", "invitation")
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	var inv Invitation
	err = db.InTx(ctx, a.DB, u.ID, func(tx *sqlx.Tx) error {
		err := tx.GetContext(ctx, &inv, `SELECT id, event_id, email, role, status, created_at FROM invitations
			WHERE id = $1 AND lower(email) = lower($2) FOR UPDATE`, id, u.Email)
		if db.IsNoRows(err) {
			return httpx.NotFound("invitation")
		}
		if err != nil {
			return err
		}
		switch inv.Status {
		case "accepted":
			return nil // idempotent
		case "revoked":
			return httpx.NewProblem(409, "invitation_revoked", "this invitation was revoked")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO event_members (event_id, user_id, role) VALUES ($1, $2, $3)
			ON CONFLICT (event_id, user_id) DO NOTHING`, inv.EventID, u.ID, inv.Role); err != nil {
			return err
		}
		inv.Status = "accepted"
		_, err = tx.ExecContext(ctx, `UPDATE invitations SET status = 'accepted', responded_at = now() WHERE id = $1`, id)
		return err
	})
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	authz.Respond(w, r, 200, inv)
}
