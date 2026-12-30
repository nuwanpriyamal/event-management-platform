// Package authz is the single authorization chokepoint.
//
// Policy is data: the role_permissions table maps roles to permission names.
// Routes declare the permission they need (Require), and response structs
// declare, with `perm:"..."` field tags, which permission is needed to see a
// field. Respond strips every field the caller's role does not grant before
// serialising. Adding a role is an INSERT; no handler changes.
package authz

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"sync"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/nuwanpriyamal/event-management-platform/internal/authn"
	"github.com/nuwanpriyamal/event-management-platform/internal/httpx"
)

// Perms is a set of permission names.
type Perms map[string]bool

// Has reports whether p contains perm.
func (p Perms) Has(perm string) bool { return p[perm] }

// Grant is what the caller may do within one event.
type Grant struct {
	EventID string
	UserID  string
	Role    string
	Perms   Perms
}

type grantKey struct{}

// GrantFrom returns the caller's grant for the event in the request path.
func GrantFrom(ctx context.Context) (Grant, bool) {
	g, ok := ctx.Value(grantKey{}).(Grant)
	return g, ok
}

// Policy caches role -> permissions loaded from the database.
type Policy struct {
	db    *sqlx.DB
	mu    sync.RWMutex
	roles map[string]Perms
}

// NewPolicy loads the policy.
func NewPolicy(ctx context.Context, db *sqlx.DB) (*Policy, error) {
	p := &Policy{db: db}
	return p, p.Reload(ctx)
}

// Reload re-reads role_permissions.
func (p *Policy) Reload(ctx context.Context) error {
	rows, err := p.db.QueryxContext(ctx, `SELECT role, permission FROM role_permissions`)
	if err != nil {
		return fmt.Errorf("load policy: %w", err)
	}
	defer rows.Close()
	roles := map[string]Perms{}
	for rows.Next() {
		var role, perm string
		if err := rows.Scan(&role, &perm); err != nil {
			return err
		}
		if roles[role] == nil {
			roles[role] = Perms{}
		}
		roles[role][perm] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	p.roles = roles
	p.mu.Unlock()
	return nil
}

// PermsFor returns the permissions of role.
func (p *Policy) PermsFor(role string) Perms {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.roles[role]
}

// RoleExists reports whether role is defined.
func (p *Policy) RoleExists(role string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	_, ok := p.roles[role]
	return ok
}

// EventScope resolves the caller's role on {eventID}. Non-members get 404, not
// 403: they should not learn the event exists.
func (p *Policy) EventScope(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		eventID := chi.URLParam(r, "eventID")
		u, ok := authn.FromContext(r.Context())
		if !ok {
			httpx.WriteProblem(w, r, httpx.Unauthenticated())
			return
		}
		if _, err := uuid.Parse(eventID); err != nil {
			httpx.WriteProblem(w, r, httpx.NotFound("event"))
			return
		}
		var role string
		err := p.db.QueryRowxContext(r.Context(),
			`SELECT role FROM event_members WHERE event_id = $1 AND user_id = $2`, eventID, u.ID).Scan(&role)
		if err != nil {
			httpx.WriteProblem(w, r, httpx.NotFound("event"))
			return
		}
		g := Grant{EventID: eventID, UserID: u.ID, Role: role, Perms: p.PermsFor(role)}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), grantKey{}, g)))
	})
}

// Require returns middleware that demands perm on the scoped event.
func Require(perm string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := Check(r.Context(), perm); err != nil {
				httpx.WriteProblem(w, r, err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// Check is the in-handler form of Require, for permissions that depend on the
// request body (e.g. which role an invitation grants).
func Check(ctx context.Context, perm string) error {
	g, ok := GrantFrom(ctx)
	if !ok || !g.Perms.Has(perm) {
		return httpx.Forbidden(perm)
	}
	return nil
}

// Respond is the only way handlers write success bodies. It removes fields
// the caller may not see, then encodes.
func Respond(w http.ResponseWriter, r *http.Request, status int, v any) {
	var perms Perms
	if g, ok := GrantFrom(r.Context()); ok {
		perms = g.Perms
	}
	body := Redact(v, perms)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// Redact returns a copy of v with every `perm`-tagged field zeroed unless perms
// grants it. Zeroed fields must be omitempty pointers/slices so they vanish
// from the JSON rather than appearing as empty values.
func Redact(v any, perms Perms) any {
	if v == nil {
		return nil
	}
	rv := reflect.ValueOf(v)
	cp := reflect.New(rv.Type()).Elem()
	cp.Set(deepCopy(rv))
	redact(cp, perms)
	return cp.Interface()
}

func redact(v reflect.Value, perms Perms) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			redact(v.Elem(), perms)
		}
	case reflect.Struct:
		t := v.Type()
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			if perm, ok := f.Tag.Lookup("perm"); ok && !perms.Has(perm) {
				v.Field(i).Set(reflect.Zero(f.Type))
				continue
			}
			redact(v.Field(i), perms)
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			redact(v.Index(i), perms)
		}
	}
}

// deepCopy copies slices and pointers so redaction never mutates the caller's data.
func deepCopy(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		n := reflect.New(v.Elem().Type())
		n.Elem().Set(deepCopy(v.Elem()))
		return n
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		n := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			n.Index(i).Set(deepCopy(v.Index(i)))
		}
		return n
	case reflect.Struct:
		n := reflect.New(v.Type()).Elem()
		n.Set(v)
		for i := 0; i < v.NumField(); i++ {
			if n.Field(i).CanSet() {
				n.Field(i).Set(deepCopy(v.Field(i)))
			}
		}
		return n
	default:
		return v
	}
}
