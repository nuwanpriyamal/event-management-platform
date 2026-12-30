// Package testkit runs the real API in-process against a throwaway Postgres
// database and the real Kratos, and gives tests an HTTP client that checks
// every request and response against the OpenAPI contract.
package testkit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/legacy"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/nuwanpriyamal/event-management-platform/api"
	"github.com/nuwanpriyamal/event-management-platform/internal/app"
	"github.com/nuwanpriyamal/event-management-platform/internal/authn"
	"github.com/nuwanpriyamal/event-management-platform/internal/authz"
	"github.com/nuwanpriyamal/event-management-platform/internal/db"
	"github.com/nuwanpriyamal/event-management-platform/internal/kratosclient"
)

// Env is a running server.
type Env struct {
	URL     string
	DB      *sqlx.DB
	App     *app.App
	Handler http.Handler
	Kratos  *kratosclient.Client
	Spec    *openapi3.T
	router  routers.Router

	adminURL string
	dbName   string
}

var (
	once    sync.Once
	shared  *Env
	initErr error
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// Main wraps testing.M: runs tests, then drops the throwaway database.
func Main(m *testing.M) {
	code := m.Run()
	if shared != nil {
		shared.DB.Close()
		if admin, err := db.Open(context.Background(), shared.adminURL); err == nil {
			_, _ = admin.Exec(`DROP DATABASE IF EXISTS ` + shared.dbName + ` WITH (FORCE)`)
			admin.Close()
		}
	}
	os.Exit(code)
}

// Start returns the shared environment for this test binary, creating it on first use.
func Start(t testing.TB) *Env {
	t.Helper()
	once.Do(func() { shared, initErr = start() })
	if initErr != nil {
		t.Fatalf("test environment: %v", initErr)
	}
	return shared
}

func start() (*Env, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	adminURL := env("TEST_DATABASE_ADMIN_URL", "postgres://postgres:postgres@localhost:55432/postgres?sslmode=disable")
	admin, err := db.Open(ctx, adminURL)
	if err != nil {
		return nil, fmt.Errorf("connect admin db (is `make up` running?): %w", err)
	}
	defer admin.Close()
	name := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	if _, err := admin.ExecContext(ctx, `CREATE DATABASE `+name); err != nil {
		return nil, err
	}
	url := strings.Replace(adminURL, "/postgres?", "/"+name+"?", 1)
	database, err := db.Open(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := db.Migrate(database); err != nil {
		return nil, err
	}
	policy, err := authz.NewPolicy(ctx, database)
	if err != nil {
		return nil, err
	}
	kc := kratosclient.New(env("KRATOS_PUBLIC_URL", "http://localhost:4433"), env("KRATOS_ADMIN_URL", "http://localhost:4434"))
	if err := kc.WaitReady(ctx); err != nil {
		return nil, fmt.Errorf("kratos not ready: %w", err)
	}
	a := &app.App{DB: database, Auth: authn.NewKratos(kc.PublicURL, database), Policy: policy}
	h := a.Router()
	srv := httptest.NewServer(h)

	loader := openapi3.NewLoader()
	spec, err := loader.LoadFromData(api.Spec)
	if err != nil {
		return nil, err
	}
	if err := spec.Validate(ctx); err != nil {
		return nil, fmt.Errorf("openapi document invalid: %w", err)
	}
	spec.Servers = nil // match any host
	r, err := legacy.NewRouter(spec)
	if err != nil {
		return nil, err
	}
	return &Env{URL: srv.URL, DB: database, App: a, Handler: h, Kratos: kc, Spec: spec, router: r, adminURL: adminURL, dbName: name}, nil
}

// Client is an authenticated API client for one user.
type Client struct {
	t      testing.TB
	env    *Env
	Token  string
	UserID string
	Email  string
	// SkipRequestValidation lets a test send a request the contract forbids,
	// to check the server rejects it. Responses are always validated.
	SkipRequestValidation bool
}

// NewUser registers a fresh identity in Kratos, logs in and returns a client.
func (e *Env) NewUser(t testing.TB, name string) *Client {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("%s-%s@test.example.com", strings.ToLower(strings.ReplaceAll(name, " ", "")), uuid.NewString()[:8])
	if err := e.Kratos.EnsureIdentity(ctx, email, name, "test-password-123"); err != nil {
		t.Fatal(err)
	}
	token, err := e.Kratos.Login(ctx, email, "test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{t: t, env: e, Token: token, Email: email}
	var me struct {
		ID string `json:"id"`
	}
	c.Do("GET", "/me", nil, nil).Decode(&me)
	c.UserID = me.ID
	return c
}

// Anonymous returns a client without a session.
func (e *Env) Anonymous(t testing.TB) *Client { return &Client{t: t, env: e} }

// Resp is a decoded response.
type Resp struct {
	t      testing.TB
	Status int
	Header http.Header
	Body   []byte
}

// Decode unmarshals the body.
func (r *Resp) Decode(v any) *Resp {
	r.t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		r.t.Fatalf("decode %s: %v", r.Body, err)
	}
	return r
}

// Map decodes into a generic map.
func (r *Resp) Map() map[string]any {
	var m map[string]any
	r.Decode(&m)
	return m
}

// Expect fails the test unless the status matches.
func (r *Resp) Expect(status int) *Resp {
	r.t.Helper()
	if r.Status != status {
		r.t.Fatalf("status %d, want %d: %s", r.Status, status, r.Body)
	}
	return r
}

// Code returns the problem code of an error response.
func (r *Resp) Code() string {
	var p struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(r.Body, &p)
	return p.Code
}

// Do sends a request; body is JSON-encoded unless it is []byte. Safe for concurrent use.
func (c *Client) Do(method, path string, body any, headers map[string]string) *Resp {
	c.t.Helper()
	var raw []byte
	switch b := body.(type) {
	case nil:
	case []byte:
		raw = b
	default:
		raw, _ = json.Marshal(b)
	}
	newReq := func() *http.Request {
		var rdr io.Reader
		if raw != nil {
			rdr = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, c.env.URL+path, rdr)
		if err != nil {
			c.t.Fatal(err)
		}
		if raw != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if c.Token != "" {
			req.Header.Set("X-Session-Token", c.Token)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		return req
	}

	ctx := context.Background()
	route, params, err := c.env.router.FindRoute(newReq())
	if err != nil {
		c.t.Errorf("contract: %s %s is not in the OpenAPI document: %v", method, path, err)
	}
	reqInput := &openapi3filter.RequestValidationInput{
		Request: newReq(), PathParams: params, Route: route,
		Options: &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
	}
	if route != nil && !c.SkipRequestValidation {
		if err := openapi3filter.ValidateRequest(ctx, reqInput); err != nil {
			c.t.Errorf("contract: request %s %s violates the spec: %v", method, path, err)
		}
	}

	resp, err := http.DefaultClient.Do(newReq())
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if route != nil {
		reqInput.Options = &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc, IncludeResponseStatus: true}
		if err := openapi3filter.ValidateResponse(ctx, &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqInput, Status: resp.StatusCode, Header: resp.Header,
			Body: io.NopCloser(bytes.NewReader(data)), Options: reqInput.Options,
		}); err != nil {
			c.t.Errorf("contract: response %d to %s %s violates the spec: %v\nbody: %.500s", resp.StatusCode, method, path, err, data)
		}
	}
	return &Resp{t: c.t, Status: resp.StatusCode, Header: resp.Header, Body: data}
}

// ---------------------------------------------------------------------------
// Fixtures
// ---------------------------------------------------------------------------

// Event creates an event owned (admin) by c.
func (c *Client) Event(title, tz, localStart, localEnd string) map[string]any {
	c.t.Helper()
	return c.Do("POST", "/events", map[string]any{
		"title": title, "timezone": tz, "local_start": localStart, "local_end": localEnd,
	}, nil).Expect(201).Map()
}

// Room creates a room.
func (c *Client) Room(eventID, name string) string {
	c.t.Helper()
	return c.Do("POST", "/events/"+eventID+"/rooms", map[string]any{"name": name}, nil).Expect(201).Map()["id"].(string)
}

// Grant gives user a role on the event (c must be an admin there).
func (c *Client) Grant(eventID string, user *Client, role string) {
	c.t.Helper()
	c.Do("PUT", "/events/"+eventID+"/members/"+user.UserID, map[string]any{"role": role}, nil).Expect(200)
}
