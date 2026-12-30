// Package kratosclient creates identities (admin API) and logs in with the
// native API flow to obtain session tokens. Used by seed, tests and the agent.
package kratosclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client talks to Kratos.
type Client struct {
	PublicURL string
	AdminURL  string
	HTTP      *http.Client
}

// New returns a client.
func New(publicURL, adminURL string) *Client {
	return &Client{
		PublicURL: strings.TrimRight(publicURL, "/"),
		AdminURL:  strings.TrimRight(adminURL, "/"),
		HTTP:      &http.Client{Timeout: 10 * time.Second},
	}
}

func (c *Client) do(ctx context.Context, method, url string, body any, out any) (int, error) {
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rdr)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode < 300 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, fmt.Errorf("decode %s: %w", url, err)
		}
	}
	if resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("%s %s: %d %s", method, url, resp.StatusCode, truncate(string(data)))
	}
	return resp.StatusCode, nil
}

func truncate(s string) string {
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}

// EnsureIdentity creates an identity with a password; an existing one is fine.
func (c *Client) EnsureIdentity(ctx context.Context, email, name, password string) error {
	body := map[string]any{
		"schema_id": "default",
		"traits":    map[string]string{"email": email, "name": name},
		"credentials": map[string]any{
			"password": map[string]any{"config": map[string]string{"password": password}},
		},
	}
	status, err := c.do(ctx, http.MethodPost, c.AdminURL+"/admin/identities", body, nil)
	if status == http.StatusConflict {
		return nil
	}
	return err
}

// Login performs the native (API) login flow and returns a session token.
func (c *Client) Login(ctx context.Context, email, password string) (string, error) {
	var flow struct {
		ID string `json:"id"`
	}
	if _, err := c.do(ctx, http.MethodGet, c.PublicURL+"/self-service/login/api", nil, &flow); err != nil {
		return "", err
	}
	var res struct {
		SessionToken string `json:"session_token"`
	}
	body := map[string]string{"method": "password", "identifier": email, "password": password}
	if _, err := c.do(ctx, http.MethodPost, c.PublicURL+"/self-service/login?flow="+flow.ID, body, &res); err != nil {
		return "", err
	}
	if res.SessionToken == "" {
		return "", fmt.Errorf("login returned no session token")
	}
	return res.SessionToken, nil
}

// WaitReady blocks until Kratos answers or ctx ends.
func (c *Client) WaitReady(ctx context.Context) error {
	for {
		if _, err := c.do(ctx, http.MethodGet, c.AdminURL+"/admin/health/ready", nil, nil); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}
