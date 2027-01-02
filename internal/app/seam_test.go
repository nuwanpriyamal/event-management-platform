package app_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/nuwanpriyamal/event-management-platform/internal/testkit"
)

// The client can only recover from a rejected optimistic move if the error
// says why in a form it can act on. These tests pin that contract.

func TestStaleEditReturnsTheCurrentSession(t *testing.T) {
	env := testkit.Start(t)
	admin := env.NewUser(t, "seam-admin")
	ev := admin.Event("Seam", "America/New_York", "2027-04-01T08:00", "2027-04-03T20:00")["id"].(string)
	s := admin.Do("POST", "/events/"+ev+"/sessions", map[string]any{"title": "Talk", "local_start": "2027-04-01T09:00", "local_end": "2027-04-01T10:00"}, nil).Expect(201)
	id, etag := s.Map()["id"].(string), s.Header.Get("ETag")
	path := "/events/" + ev + "/sessions/" + id
	admin.Do("PATCH", path, map[string]any{"title": "Their edit"}, map[string]string{"If-Match": etag}).Expect(200)

	p := admin.Do("PATCH", path, map[string]any{"local_start": "2027-04-01T11:00", "local_end": "2027-04-01T12:00"}, map[string]string{"If-Match": etag}).Expect(412).Map()
	d := p["details"].(map[string]any)
	cur := d["current"].(map[string]any)
	if cur["title"] != "Their edit" || d["current_etag"] == "" || int(d["current_version"].(float64)) != int(cur["version"].(float64)) {
		t.Fatalf("details = %v", d)
	}
	// The client re-applies the user's move on top of the current version.
	admin.Do("PATCH", path, map[string]any{"local_start": "2027-04-01T11:00", "local_end": "2027-04-01T12:00"}, map[string]string{"If-Match": d["current_etag"].(string)}).Expect(200)
}

func TestRoomConflictSuggestsFreeRooms(t *testing.T) {
	env := testkit.Start(t)
	admin := env.NewUser(t, "seam-admin2")
	ev := admin.Event("Seam2", "Europe/London", "2027-04-01T08:00", "2027-04-03T20:00")["id"].(string)
	a, b, c := admin.Room(ev, "A"), admin.Room(ev, "B"), admin.Room(ev, "C")
	mk := func(title, room string) string {
		return admin.Do("POST", "/events/"+ev+"/sessions", map[string]any{"title": title, "local_start": "2027-04-01T09:00", "local_end": "2027-04-01T10:00", "room_id": room}, nil).Expect(201).Map()["id"].(string)
	}
	mk("in A", a)
	mk("in B", b)
	p := admin.Do("POST", "/events/"+ev+"/sessions", map[string]any{"title": "clash", "local_start": "2027-04-01T09:30", "local_end": "2027-04-01T10:30", "room_id": a}, nil).Expect(409).Map()
	d := p["details"].(map[string]any)
	free := d["free_rooms"].([]any)
	if len(d["conflicts"].([]any)) != 1 || len(free) != 1 || free[0].(map[string]any)["id"] != c {
		t.Fatalf("details = %v", d)
	}
}

func TestDependenciesRejectCyclesAndRoundTrip(t *testing.T) {
	env := testkit.Start(t)
	admin := env.NewUser(t, "seam-admin3")
	ev := admin.Event("Seam3", "Asia/Tokyo", "2027-04-01T08:00", "2027-04-03T20:00")["id"].(string)
	mk := func(title, start string, deps []string) (string, string) {
		r := admin.Do("POST", "/events/"+ev+"/sessions", map[string]any{"title": title, "local_start": start, "local_end": start[:11] + fmt.Sprintf("%02d", atoi(start[11:13])+1) + ":00", "depends_on": deps}, nil).Expect(201)
		return r.Map()["id"].(string), r.Header.Get("ETag")
	}
	a, etagA := mk("A", "2027-04-01T09:00", []string{})
	b, _ := mk("B", "2027-04-01T10:00", []string{a})
	c, _ := mk("C", "2027-04-01T11:00", []string{b})
	got := admin.Do("GET", "/events/"+ev+"/sessions/"+c, nil, nil).Expect(200).Map()["depends_on"].([]any)
	if len(got) != 1 || got[0] != b {
		t.Fatalf("depends_on = %v", got)
	}
	// A -> C would close the loop C -> B -> A -> C.
	if code := admin.Do("PATCH", "/events/"+ev+"/sessions/"+a, map[string]any{"depends_on": []string{c}}, map[string]string{"If-Match": etagA}).Expect(422).Code(); code != "dependency_cycle" {
		t.Fatal(code)
	}
	admin.Do("PATCH", "/events/"+ev+"/sessions/"+a, map[string]any{"depends_on": []string{a}}, map[string]string{"If-Match": etagA}).Expect(422)
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
	}
	return n
}

// A shared link carries a cursor; opening it must show the same rows, and
// paging backward from there must reach exactly the rows before it.
func TestInvitationPagingBothWaysWithFilters(t *testing.T) {
	env := testkit.Start(t)
	admin := env.NewUser(t, "seam-admin4")
	ev := admin.Event("Seam4", "UTC", "2027-04-01T08:00", "2027-04-03T20:00")["id"].(string)
	var invites []map[string]any
	for i := 0; i < 23; i++ {
		role := "attendee"
		if i%4 == 0 {
			role = "contributor"
		}
		invites = append(invites, map[string]any{"email": fmt.Sprintf("guest%02d@example.com", i), "role": role})
	}
	admin.Do("POST", "/events/"+ev+"/invitations/bulk", map[string]any{"invitations": invites}, map[string]string{"Idempotency-Key": "seam-" + ev}).Expect(200)

	base := "/events/" + ev + "/invitations?limit=5"
	type page struct {
		Items []struct {
			ID    string `json:"id"`
			Email string `json:"email"`
		} `json:"items"`
		Next  *string `json:"next_cursor"`
		Prev  *string `json:"prev_cursor"`
		Total int     `json:"total"`
	}
	get := func(q string) page {
		var p page
		admin.Do("GET", base+q, nil, nil).Expect(200).Decode(&p)
		return p
	}
	var forward []string
	var pages []page
	p := get("")
	if p.Prev != nil || p.Total != 23 {
		t.Fatalf("first page prev=%v total=%d", p.Prev, p.Total)
	}
	for {
		pages = append(pages, p)
		for _, it := range p.Items {
			forward = append(forward, it.ID)
		}
		if p.Next == nil {
			break
		}
		p = get("&cursor=" + url.QueryEscape(*p.Next))
	}
	if len(forward) != 23 {
		t.Fatalf("forward walk saw %d", len(forward))
	}
	// Walk back from the last page using prev_cursor: same rows, reverse page order.
	var backward []string
	p = pages[len(pages)-1]
	for p.Prev != nil {
		p = get("&before=" + url.QueryEscape(*p.Prev))
		ids := []string{}
		for _, it := range p.Items {
			ids = append(ids, it.ID)
		}
		backward = append(ids, backward...)
	}
	for _, it := range pages[len(pages)-1].Items {
		backward = append(backward, it.ID)
	}
	if fmt.Sprint(backward) != fmt.Sprint(forward) {
		t.Fatalf("backward walk differs:\n%v\n%v", backward, forward)
	}
	if p.Prev != nil || len(p.Items) != 5 || p.Items[0].ID != forward[0] {
		t.Fatalf("back at start: %+v", p)
	}

	// Filters compose with the cursor.
	f := get("&role=contributor")
	if f.Total != 6 {
		t.Fatalf("contributors = %d", f.Total)
	}
	q := get("&q=GUEST1")
	if q.Total != 10 {
		t.Fatalf("prefix guest1 = %d", q.Total)
	}
	if lit := get("&q=" + url.QueryEscape("guest_")); lit.Total != 0 {
		t.Fatalf("underscore treated as wildcard: %d", lit.Total)
	}
}

// The client decides which actions to offer from my_permissions; it must be
// exactly the caller's role's permissions on that event.
func TestEventListsTheCallersPermissions(t *testing.T) {
	env := testkit.Start(t)
	admin := env.NewUser(t, "perm-admin")
	att := env.NewUser(t, "perm-attendee")
	ev := admin.Event("Perms", "UTC", "2027-04-01T08:00", "2027-04-02T20:00")["id"].(string)
	admin.Grant(ev, att, "attendee")
	perms := func(c *testkit.Client) string {
		return fmt.Sprint(c.Do("GET", "/events/"+ev, nil, nil).Expect(200).Map()["my_permissions"])
	}
	if got := perms(att); got != "[event.read room.read session.read]" {
		t.Fatalf("attendee perms = %s", got)
	}
	if got := perms(admin); !strings.Contains(got, "event.delete") || !strings.Contains(got, "member.manage") {
		t.Fatalf("admin perms = %s", got)
	}
}
