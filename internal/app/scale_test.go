package app_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nuwanpriyamal/event-management-platform/internal/db"
	"github.com/nuwanpriyamal/event-management-platform/internal/testkit"
)

// countQueries runs one request in-process and counts the SQL statements it issued.
func countQueries(t *testing.T, e *testkit.Env, c *testkit.Client, path string) int64 {
	t.Helper()
	var qc db.QueryCounter
	req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(db.WithQueryCounter(context.Background(), &qc))
	req.Header.Set("X-Session-Token", c.Token)
	rec := httptest.NewRecorder()
	e.Handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
	}
	return qc.Count()
}

func seedSessions(t *testing.T, admin *testkit.Client, eventID string, n int, rooms []string, speakers []string) {
	t.Helper()
	for i := 0; i < n; i++ {
		start := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * 30 * time.Minute)
		admin.Do("POST", "/events/"+eventID+"/sessions", map[string]any{
			"title": fmt.Sprintf("S%03d", i), "room_id": rooms[i%len(rooms)],
			"starts_at": start.Format(time.RFC3339), "ends_at": start.Add(25 * time.Minute).Format(time.RFC3339),
			"speaker_ids": []string{speakers[i%len(speakers)]},
		}, nil).Expect(201)
	}
}

// Fetching sessions with their rooms and speakers costs the same number of
// queries for 3 rows as for 120.
func TestQueryCountIndependentOfResultSize(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	mk := func(title string, n int) string {
		id := admin.Event(title, "UTC", "2026-09-01T00:00", "2026-09-10T00:00")["id"].(string)
		rooms := []string{admin.Room(id, "A"), admin.Room(id, "B"), admin.Room(id, "C")}
		var speakers []string
		for i := 0; i < 3; i++ {
			s := e.NewUser(t, fmt.Sprintf("Sp%d", i))
			admin.Grant(id, s, "attendee")
			speakers = append(speakers, s.UserID)
		}
		seedSessions(t, admin, id, n, rooms, speakers)
		return id
	}
	small, large := mk("Small", 3), mk("Large", 120)

	// Warm the session-token cache so authentication is not part of the count.
	countQueries(t, e, admin, "/me")
	smallQ := countQueries(t, e, admin, "/events/"+small+"/sessions?limit=200&include=room,speakers")
	largeQ := countQueries(t, e, admin, "/events/"+large+"/sessions?limit=200&include=room,speakers")
	if smallQ != largeQ {
		t.Fatalf("query count depends on result size: 3 rows -> %d queries, 120 rows -> %d", smallQ, largeQ)
	}
	evSmall := countQueries(t, e, admin, "/events/"+small+"?include=members,rooms,sessions")
	evLarge := countQueries(t, e, admin, "/events/"+large+"?include=members,rooms,sessions")
	if evSmall != evLarge {
		t.Fatalf("event expansion: %d vs %d queries", evSmall, evLarge)
	}
	t.Logf("sessions list: %d queries; event with expansions: %d queries", largeQ, evLarge)
}

// Walk a collection page by page while other writers insert rows both before
// and after the cursor. Every row that existed at the start is seen exactly
// once. (OFFSET would duplicate a row each time one is inserted behind it.)
func TestKeysetPaginationStableUnderInserts(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	id := admin.Event("Paging", "UTC", "2026-09-01T00:00", "2026-09-30T00:00")["id"].(string)
	room := admin.Room(id, "Only")
	sp := e.NewUser(t, "Sp")
	admin.Grant(id, sp, "attendee")
	seedSessions(t, admin, id, 150, []string{room}, []string{sp.UserID})

	original := map[string]bool{}
	var page map[string]any
	for path := "/events/" + id + "/sessions?limit=200"; ; {
		page = admin.Do("GET", path, nil, nil).Expect(200).Map()
		for _, it := range page["items"].([]any) {
			original[it.(map[string]any)["id"].(string)] = true
		}
		if page["next_cursor"] == nil {
			break
		}
		path = "/events/" + id + "/sessions?limit=200&cursor=" + url.QueryEscape(page["next_cursor"].(string))
	}
	if len(original) != 150 {
		t.Fatalf("setup: %d", len(original))
	}

	seen := map[string]int{}
	inserted := 0
	path := "/events/" + id + "/sessions?limit=17"
	for {
		page = admin.Do("GET", path, nil, nil).Expect(200).Map()
		for _, it := range page["items"].([]any) {
			seen[it.(map[string]any)["id"].(string)]++
		}
		// Concurrent writers: one row far behind the cursor, one far ahead
		// (no room, so they never conflict).
		for _, day := range []int{2, 25} {
			start := time.Date(2026, 9, day, 0, 0, 0, 0, time.UTC).Add(time.Duration(inserted) * time.Minute)
			admin.Do("POST", "/events/"+id+"/sessions", map[string]any{
				"title": "late", "starts_at": start.Format(time.RFC3339), "ends_at": start.Add(time.Minute).Format(time.RFC3339),
			}, nil).Expect(201)
			inserted++
		}
		if page["next_cursor"] == nil {
			break
		}
		path = "/events/" + id + "/sessions?limit=17&cursor=" + url.QueryEscape(page["next_cursor"].(string))
	}
	for sid := range original {
		if seen[sid] != 1 {
			t.Fatalf("original row %s seen %d times", sid, seen[sid])
		}
	}
	for sid, n := range seen {
		if n > 1 {
			t.Fatalf("row %s seen %d times", sid, n)
		}
	}
}

// Deep pages are an index seek, not a scan of everything before them.
func TestDeepPageUsesIndex(t *testing.T) {
	e := testkit.Start(t)
	ctx := context.Background()
	var plan string
	// On the near-empty test table the planner may rightly prefer a full scan
	// (it did, after autovacuum refreshed the statistics: a flaky test). What
	// this asserts is that the keyset query shape can be served by the index,
	// so full scans are disabled for this one EXPLAIN, inside a transaction.
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.QueryContext(ctx, `EXPLAIN SELECT id FROM invitations
		WHERE event_id = '00000000-0000-7000-8000-000000000000' AND id > '01900000-0000-7000-8000-000000000000'
		ORDER BY id LIMIT 50`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var line string
		_ = rows.Scan(&line)
		plan += line + "\n"
	}
	if !strings.Contains(plan, "invitations_event_id") {
		t.Fatalf("expected index scan on invitations_event_id:\n%s", plan)
	}
}
