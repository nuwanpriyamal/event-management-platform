package app_test

import (
	"testing"

	"github.com/nuwanpriyamal/event-management-platform/internal/testkit"
)

func occurrences(m map[string]any) []map[string]any {
	var out []map[string]any
	for _, o := range m["occurrences"].([]any) {
		out = append(out, o.(map[string]any))
	}
	return out
}

func TestSeriesKeepsLocalTimeAcrossDST(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	id := admin.Event("Season", "America/New_York", "2026-02-01T08:00", "2026-03-31T18:00")["id"].(string)
	room := admin.Room(id, "Studio")
	r := admin.Do("POST", "/events/"+id+"/series", map[string]any{
		"title": "Design review", "room_id": room, "rrule": "FREQ=WEEKLY;BYDAY=TU;COUNT=6",
		"local_start": "2026-02-24T09:00", "duration_minutes": 45,
	}, nil).Expect(201)
	s := r.Map()
	occ := occurrences(s)
	if len(occ) != 6 {
		t.Fatalf("occurrences %d", len(occ))
	}
	// Every occurrence is 09:00 local; UTC moves after 8 March.
	wantUTC := []string{"2026-02-24T14:00:00Z", "2026-03-03T14:00:00Z", "2026-03-10T13:00:00Z", "2026-03-17T13:00:00Z", "2026-03-24T13:00:00Z", "2026-03-31T13:00:00Z"}
	for i, o := range occ {
		if o["starts_at"] != wantUTC[i] || o["starts_at_local"].(string)[11:19] != "09:00:00" {
			t.Fatalf("occurrence %d: %v %v", i, o["starts_at"], o["starts_at_local"])
		}
	}
	seriesPath := "/events/" + id + "/series/" + s["id"].(string)

	// Cancel one occurrence: an exception, not a deleted rule.
	r = admin.Do("POST", seriesPath+"/exceptions", map[string]any{"occurrence_local": "2026-03-10T09:00:00", "kind": "cancelled"}, nil).Expect(200)
	if len(occurrences(r.Map())) != 5 {
		t.Fatal("cancel did not remove the occurrence")
	}

	// Move one occurrence by editing its session: recorded as 'modified'.
	var mar17 map[string]any
	for _, o := range occurrences(r.Map()) {
		if o["occurrence_local"] == "2026-03-17T09:00:00" {
			mar17 = o
		}
	}
	sp := "/events/" + id + "/sessions/" + mar17["id"].(string)
	got := admin.Do("GET", sp, nil, nil).Expect(200)
	admin.Do("PATCH", sp, map[string]any{"local_start": "2026-03-17T11:00", "local_end": "2026-03-17T11:45"}, map[string]string{"If-Match": got.Header.Get("ETag")}).Expect(200)

	// From 24 March on, the review moves to 10:00. History keeps both rules;
	// earlier occurrences, the cancellation and the manual move survive.
	cur := admin.Do("GET", seriesPath, nil, nil).Expect(200)
	r = admin.Do("POST", seriesPath+"/revisions", map[string]any{
		"effective_from": "2026-03-20T00:00", "local_start": "2026-02-24T10:00",
	}, map[string]string{"If-Match": cur.Header.Get("ETag")}).Expect(200)
	s = r.Map()
	if revs := s["revisions"].([]any); len(revs) != 2 {
		t.Fatalf("revisions %d", len(revs))
	}
	byLocal := map[string]string{}
	for _, o := range occurrences(s) {
		byLocal[o["occurrence_local"].(string)] = o["starts_at_local"].(string)
	}
	want := map[string]string{
		"2026-02-24T09:00:00": "2026-02-24T09:00:00-05:00",
		"2026-03-03T09:00:00": "2026-03-03T09:00:00-05:00",
		"2026-03-17T09:00:00": "2026-03-17T11:00:00-04:00", // manually moved, untouched by the revision
		"2026-03-24T10:00:00": "2026-03-24T10:00:00-04:00", // new rule
		"2026-03-31T10:00:00": "2026-03-31T10:00:00-04:00",
	}
	if len(byLocal) != len(want) {
		t.Fatalf("occurrences %v", byLocal)
	}
	for k, v := range want {
		if byLocal[k] != v {
			t.Fatalf("occurrence %s = %q, want %q (all: %v)", k, byLocal[k], v, byLocal)
		}
	}
	// Stale revision attempt.
	admin.Do("POST", seriesPath+"/revisions", map[string]any{"effective_from": "2026-03-28T00:00", "duration_minutes": 30},
		map[string]string{"If-Match": cur.Header.Get("ETag")}).Expect(412)
}

func TestSeriesConflictNamesTheOccurrence(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	id := admin.Event("Clash", "Europe/London", "2026-03-01T08:00", "2026-04-30T18:00")["id"].(string)
	room := admin.Room(id, "Hall")
	admin.Do("POST", "/events/"+id+"/sessions", map[string]any{"title": "one-off", "room_id": room, "local_start": "2026-04-02T09:30", "local_end": "2026-04-02T10:30"}, nil).Expect(201)
	r := admin.Do("POST", "/events/"+id+"/series", map[string]any{
		"title": "standup", "room_id": room, "rrule": "FREQ=WEEKLY;BYDAY=TH", "local_start": "2026-03-05T09:00", "duration_minutes": 60,
	}, nil).Expect(409)
	d := r.Map()["details"].(map[string]any)
	if r.Code() != "room_conflict" || d["occurrence_local"] != "2026-04-02T09:00:00" {
		t.Fatalf("%s", r.Body)
	}
	// Nothing was half-created.
	var n int
	_ = e.DB.Get(&n, `SELECT count(*) FROM session_series WHERE event_id = $1`, id)
	if n != 0 {
		t.Fatalf("series rows left behind: %d", n)
	}
}
