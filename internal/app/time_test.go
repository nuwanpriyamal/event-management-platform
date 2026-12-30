package app_test

import (
	"testing"

	"github.com/nuwanpriyamal/event-management-platform/internal/testkit"
)

func TestLocalTimesAcrossDST(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	id := admin.Event("NY DST", "America/New_York", "2026-03-07T08:00", "2026-11-02T18:00")["id"].(string)
	post := func(body map[string]any) *testkit.Resp {
		body["title"] = "s"
		return admin.Do("POST", "/events/"+id+"/sessions", body, nil)
	}

	// 02:30 on 8 March does not exist in New York. time.Date would quietly
	// move it to 03:30; the API refuses instead.
	r := post(map[string]any{"local_start": "2026-03-08T02:30", "local_end": "2026-03-08T03:30"}).Expect(422)
	if r.Code() != "nonexistent_local_time" {
		t.Fatal(r.Code())
	}

	// 01:30 on 1 November happens twice. The API returns both candidates.
	r = post(map[string]any{"local_start": "2026-11-01T01:30", "local_end": "2026-11-01T03:00"}).Expect(422)
	if r.Code() != "ambiguous_local_time" {
		t.Fatal(r.Code())
	}
	cands := r.Map()["details"].(map[string]any)["candidates"].([]any)
	if len(cands) != 2 || cands[0] != "2026-11-01T01:30:00-04:00" || cands[1] != "2026-11-01T01:30:00-05:00" {
		t.Fatalf("candidates %v", cands)
	}
	// The client picks one and resends it as an instant.
	s := post(map[string]any{"starts_at": "2026-11-01T01:30:00-05:00", "local_end": "2026-11-01T03:00"}).Expect(201).Map()
	if s["starts_at"] != "2026-11-01T06:30:00Z" || s["starts_at_local"] != "2026-11-01T01:30:00-05:00" {
		t.Fatalf("got %v / %v", s["starts_at"], s["starts_at_local"])
	}

	// 09:00 local on either side of the change: same wall time, UTC differs by an hour.
	before := post(map[string]any{"local_start": "2026-03-07T09:00", "local_end": "2026-03-07T10:00"}).Expect(201).Map()
	after := post(map[string]any{"local_start": "2026-03-09T09:00", "local_end": "2026-03-09T10:00"}).Expect(201).Map()
	if before["starts_at"] != "2026-03-07T14:00:00Z" || after["starts_at"] != "2026-03-09T13:00:00Z" {
		t.Fatalf("before %v after %v", before["starts_at"], after["starts_at"])
	}

	// A session through the gap is an hour shorter in real time than on the wall.
	through := post(map[string]any{"local_start": "2026-03-08T01:00", "local_end": "2026-03-08T04:00"}).Expect(201).Map()
	if through["starts_at"] != "2026-03-08T06:00:00Z" || through["ends_at"] != "2026-03-08T08:00:00Z" {
		t.Fatalf("through gap %v-%v", through["starts_at"], through["ends_at"])
	}
}

func TestEventZoneValidation(t *testing.T) {
	e := testkit.Start(t)
	u := e.NewUser(t, "U")
	u.Do("POST", "/events", map[string]any{"title": "x", "timezone": "Mars/Olympus", "local_start": "2026-01-01T09:00", "local_end": "2026-01-01T10:00"}, nil).Expect(422)
	u.Do("POST", "/events", map[string]any{"title": "x", "timezone": "Local", "local_start": "2026-01-01T09:00", "local_end": "2026-01-01T10:00"}, nil).Expect(422)
	ev := u.Event("Kathmandu", "Asia/Kathmandu", "2026-05-12T09:00", "2026-05-12T17:00")
	if ev["starts_at"] != "2026-05-12T03:15:00Z" || ev["starts_at_local"] != "2026-05-12T09:00:00+05:45" {
		t.Fatalf("%v %v", ev["starts_at"], ev["starts_at_local"])
	}
}

func TestSessionMustFitInEvent(t *testing.T) {
	e := testkit.Start(t)
	u := e.NewUser(t, "U")
	id := u.Event("Bounds", "UTC", "2026-01-01T09:00", "2026-01-01T17:00")["id"].(string)
	r := u.Do("POST", "/events/"+id+"/sessions", map[string]any{"title": "late", "local_start": "2026-01-01T16:30", "local_end": "2026-01-01T17:30"}, nil).Expect(422)
	if r.Code() != "outside_event" {
		t.Fatal(r.Code())
	}
}
