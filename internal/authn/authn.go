// Package authn resolves the caller from an Ory Kratos session token.
// Credentials, sessions and token formats belong to Kratos; this package only
// asks Kratos "who is this?" and maps the identity to a local user row.
package authn

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/nuwanpriyamal/event-management-platform/internal/httpx"
)

// User is the authenticated caller.
type User struct {
	ID    string
	Email string
	Name  string
}

type ctxKey struct{}

// FromContext returns the authenticated user.
func FromContext(ctx context.Context) (User, bool) {
	u, ok := ctx.Value(ctxKey{}).(User)
	return u, ok
}

// WithUser stores u in ctx.
func WithUser(ctx context.Context, u User) context.Context {
	return context.WithValue(ctx, ctxKey{}, u)
}

// Kratos validates session tokens against the Kratos public API.
type Kratos struct {
	PublicURL string
	DB        *sqlx.DB
	Client    *http.Client
	TTL       time.Duration // how long a validated token is trusted without re-asking

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	user    User
	expires time.Time
}

// NewKratos builds an authenticator.
func NewKratos(publicURL string, db *sqlx.DB) *Kratos {
	return &Kratos{
		PublicURL: strings.TrimRight(publicURL, "/"),
		DB:        db,
		Client:    &http.Client{Timeout: 5 * time.Second},
		TTL:       30 * time.Second,
		cache:     map[string]cached{},
	}
}

// Middleware rejects requests without a valid session.
func (k *Kratos) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := TokenFrom(r)
		if token == "" {
			httpx.WriteProblem(w, r, httpx.Unauthenticated())
			return
		}
		u, err := k.Authenticate(r.Context(), token)
		if err != nil {
			httpx.WriteProblem(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(WithUser(r.Context(), u)))
	})
}

// TokenFrom extracts the session token from a request.
func TokenFrom(r *http.Request) string {
	if t := r.Header.Get("X-Session-Token"); t != "" {
		return t
	}
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	return ""
}

type whoami struct {
	Active   bool `json:"active"`
	Identity struct {
		ID     string `json:"id"`
		Traits struct {
			Email string `json:"email"`
			Name  string `json:"name"`
		} `json:"traits"`
	} `json:"identity"`
}

// Authenticate resolves a token to a local user, creating the row on first login.
func (k *Kratos) Authenticate(ctx context.Context, token string) (User, error) {
	k.mu.Lock()
	if c, ok := k.cache[token]; ok && time.Now().Before(c.expires) {
		k.mu.Unlock()
		return c.user, nil
	}
	k.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.PublicURL+"/sessions/whoami", nil)
	if err != nil {
		return User{}, err
	}
	req.Header.Set("X-Session-Token", token)
	resp, err := k.Client.Do(req)
	if err != nil {
		return User{}, fmt.Errorf("kratos whoami: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return User{}, httpx.Unauthenticated()
	}
	if resp.StatusCode != http.StatusOK {
		return User{}, fmt.Errorf("kratos whoami: status %d", resp.StatusCode)
	}
	var who whoami
	if err := json.NewDecoder(resp.Body).Decode(&who); err != nil {
		return User{}, fmt.Errorf("kratos whoami decode: %w", err)
	}
	if !who.Active || who.Identity.Traits.Email == "" {
		return User{}, httpx.Unauthenticated()
	}
	name := who.Identity.Traits.Name
	if name == "" {
		name = strings.Split(who.Identity.Traits.Email, "@")[0]
	}
	// Users may exist before they ever log in (invited by email, or seeded);
	// link the identity on first sight.
	var u User
	err = k.DB.QueryRowxContext(ctx, `
		INSERT INTO users (email, display_name, identity_id) VALUES ($1, $2, $3)
		ON CONFLICT ((lower(email))) DO UPDATE SET identity_id = EXCLUDED.identity_id
		RETURNING id, email, display_name`,
		who.Identity.Traits.Email, name, who.Identity.ID).Scan(&u.ID, &u.Email, &u.Name)
	if err != nil {
		return User{}, fmt.Errorf("upsert user: %w", err)
	}
	k.mu.Lock()
	if len(k.cache) > 10000 {
		k.cache = map[string]cached{}
	}
	k.cache[token] = cached{user: u, expires: time.Now().Add(k.TTL)}
	k.mu.Unlock()
	return u, nil
}
