package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/nuwanpriyamal/event-management-platform/internal/app"
	"github.com/nuwanpriyamal/event-management-platform/internal/httpx"
	"github.com/nuwanpriyamal/event-management-platform/internal/testkit"
)

// Go side: the struct can tell absent, null and value apart.
func TestOptionalDistinguishesAbsentNullValue(t *testing.T) {
	var p struct {
		A httpx.Optional[string] `json:"a"`
		B httpx.Optional[string] `json:"b"`
		C httpx.Optional[string] `json:"c"`
	}
	if err := json.Unmarshal([]byte(`{"b": null, "c": "x"}`), &p); err != nil {
		t.Fatal(err)
	}
	if p.A.Set || !p.B.Set || !p.B.Null || !p.C.Present() || p.C.Value != "x" {
		t.Fatalf("%+v", p)
	}
}

// API side: {} changes nothing, {"description": null} clears, a non-nullable
// field cannot be nulled.
func TestPatchAbsentVersusNull(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	id := admin.Event("Patch", "UTC", "2026-10-01T08:00", "2026-10-01T20:00")["id"].(string)
	room := admin.Room(id, "R")
	r := admin.Do("POST", "/events/"+id+"/sessions", map[string]any{
		"title": "t", "description": "keep me", "room_id": room, "local_start": "2026-10-01T09:00", "local_end": "2026-10-01T10:00",
	}, nil).Expect(201)
	path := "/events/" + id + "/sessions/" + r.Map()["id"].(string)
	etag := r.Header.Get("ETag")

	r = admin.Do("PATCH", path, map[string]any{"title": "renamed"}, map[string]string{"If-Match": etag}).Expect(200)
	if m := r.Map(); m["description"] != "keep me" || m["room_id"] != room {
		t.Fatalf("absent fields changed: %v", m)
	}
	r = admin.Do("PATCH", path, []byte(`{"description": null, "room_id": null}`), map[string]string{"If-Match": r.Header.Get("ETag")}).Expect(200)
	if m := r.Map(); m["description"] != nil || m["room_id"] != nil || m["title"] != "renamed" {
		t.Fatalf("null did not clear: %v", m)
	}
	admin.SkipRequestValidation = true // deliberately violate the contract
	admin.Do("PATCH", path, []byte(`{"title": null}`), map[string]string{"If-Match": r.Header.Get("ETag")}).Expect(422)
	admin.Do("PATCH", path, []byte(`{"surprise": 1}`), map[string]string{"If-Match": r.Header.Get("ETag")}).Expect(400)
}

func bulk(c *testkit.Client, eventID, key string, items ...[2]string) *testkit.Resp {
	var inv []map[string]string
	for _, it := range items {
		inv = append(inv, map[string]string{"email": it[0], "role": it[1]})
	}
	return c.Do("POST", "/events/"+eventID+"/invitations/bulk", map[string]any{"invitations": inv}, map[string]string{"Idempotency-Key": key})
}

func outboxCount(t *testing.T, e *testkit.Env, eventID string) int {
	var n int
	if err := e.DB.Get(&n, `SELECT count(*) FROM outbox WHERE payload->>'event_id' = $1`, eventID); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestBulkInviteRetryDoesNotDoubleSend(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	id := admin.Event("Invites", "UTC", "2026-10-01T08:00", "2026-10-01T20:00")["id"].(string)
	items := [][2]string{{"a@x.example", "attendee"}, {"b@x.example", "contributor"}}

	first := bulk(admin, id, "retry-key-0001", items...).Expect(200)
	if first.Header.Get("Idempotent-Replayed") != "" {
		t.Fatal("first call marked replayed")
	}
	second := bulk(admin, id, "retry-key-0001", items...).Expect(200)
	if second.Header.Get("Idempotent-Replayed") != "true" || string(first.Body) != string(second.Body) {
		t.Fatalf("retry was not a replay:\n%s\n%s", first.Body, second.Body)
	}
	if n := outboxCount(t, e, id); n != 2 {
		t.Fatalf("emails queued = %d, want 2", n)
	}
	// Same key, different body: a client bug, refused.
	r := bulk(admin, id, "retry-key-0001", [2]string{"c@x.example", "attendee"}).Expect(422)
	if r.Code() != "idempotency_key_reused" {
		t.Fatal(r.Code())
	}
	// New key, same people: no new invitations, no new email.
	r = bulk(admin, id, "retry-key-0002", items...).Expect(200)
	if !strings.Contains(string(r.Body), `"already_invited":2`) || outboxCount(t, e, id) != 2 {
		t.Fatalf("second key re-sent: %s", r.Body)
	}
	if _, err := app.DispatchOnce(context.Background(), e.DB, app.LogMailer{}, 100); err != nil {
		t.Fatal(err)
	}
}

// The same request retried concurrently (a client timing out and retrying
// while the first is still running) yields one set of invitations.
func TestBulkInviteConcurrentRetries(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	id := admin.Event("Invite race", "UTC", "2026-10-01T08:00", "2026-10-01T20:00")["id"].(string)
	var items [][2]string
	for i := 0; i < 40; i++ {
		items = append(items, [2]string{fmt.Sprintf("p%02d@race.example", i), "attendee"})
	}
	rs := race(8, func(int) *testkit.Resp { return bulk(admin, id, "concurrent-key-1", items...) })
	for _, r := range rs {
		r.Expect(200)
		if string(r.Body) != string(rs[0].Body) {
			t.Fatalf("responses differ:\n%s\n%s", r.Body, rs[0].Body)
		}
	}
	var invites int
	_ = e.DB.Get(&invites, `SELECT count(*) FROM invitations WHERE event_id = $1`, id)
	if invites != 40 || outboxCount(t, e, id) != 40 {
		t.Fatalf("invitations %d, emails %d", invites, outboxCount(t, e, id))
	}
}

// Partial failure has a defined answer: every item gets an outcome, valid
// items are committed, the rest are reported with a reason.
func TestBulkInvitePartialFailure(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	member := e.NewUser(t, "Member")
	id := admin.Event("Partial", "UTC", "2026-10-01T08:00", "2026-10-01T20:00")["id"].(string)
	admin.Grant(id, member, "attendee")
	r := bulk(admin, id, "partial-key-01",
		[2]string{"ok@p.example", "attendee"},
		[2]string{"not-an-email", "attendee"},
		[2]string{"OK@p.example", "attendee"},
		[2]string{member.Email, "attendee"},
		[2]string{"x@p.example", "overlord"},
	).Expect(200).Map()
	var statuses []string
	for _, it := range r["results"].([]any) {
		statuses = append(statuses, it.(map[string]any)["status"].(string))
	}
	want := []string{"created", "invalid", "duplicate_in_request", "already_member", "invalid"}
	if fmt.Sprint(statuses) != fmt.Sprint(want) {
		t.Fatalf("statuses %v, want %v", statuses, want)
	}
	admin.SkipRequestValidation = true                                         // deliberately violate the contract
	bulk(admin, id, "short", [2]string{"z@p.example", "attendee"}).Expect(400) // key required and sane
}

func TestAuditIsAppendOnlyAndAttributed(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	id := admin.Event("Audit", "UTC", "2026-10-01T08:00", "2026-10-01T20:00")["id"].(string)
	r := admin.Do("POST", "/events/"+id+"/sessions", map[string]any{"title": "before", "local_start": "2026-10-01T09:00", "local_end": "2026-10-01T10:00"}, nil).Expect(201)
	sid := r.Map()["id"].(string)
	admin.Do("PATCH", "/events/"+id+"/sessions/"+sid, map[string]any{"title": "after"}, map[string]string{"If-Match": r.Header.Get("ETag")}).Expect(200)

	log := admin.Do("GET", "/events/"+id+"/audit", nil, nil).Expect(200).Map()["items"].([]any)
	var found bool
	for _, it := range log {
		m := it.(map[string]any)
		if m["entity"] == "sessions" && m["action"] == "update" && m["entity_id"] == sid {
			found = true
			if m["actor_id"] != admin.UserID ||
				m["before"].(map[string]any)["title"] != "before" || m["after"].(map[string]any)["title"] != "after" {
				t.Fatalf("audit entry %v", m)
			}
		}
	}
	if !found {
		t.Fatal("no audit entry for the update")
	}
	for _, stmt := range []string{`UPDATE audit_log SET actor_id = NULL`, `DELETE FROM audit_log`, `TRUNCATE audit_log`} {
		if _, err := e.DB.Exec(stmt); err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
}
