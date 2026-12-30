package app_test

import (
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/nuwanpriyamal/event-management-platform/internal/testkit"
)

// race fires n copies of f at the same instant and returns their statuses.
func race(n int, f func(i int) *testkit.Resp) []*testkit.Resp {
	var wg sync.WaitGroup
	start := make(chan struct{})
	out := make([]*testkit.Resp, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			out[i] = f(i)
		}(i)
	}
	close(start)
	wg.Wait()
	return out
}

// holdAt makes requests reaching the named point wait until n of them are
// there (or a short timeout passes), forcing the interleaving a test is about.
func holdAt(t *testing.T, e *testkit.Env, point string, n int) {
	var mu sync.Mutex
	arrived := 0
	release := make(chan struct{})
	e.App.RaceHook = func(p string) {
		if p != point {
			return
		}
		mu.Lock()
		arrived++
		if arrived == n {
			close(release)
		}
		mu.Unlock()
		select {
		case <-release:
		case <-time.After(500 * time.Millisecond): // a request blocked on a lock never arrives; don't wait forever
		}
	}
	t.Cleanup(func() { e.App.RaceHook = nil })
}

func tally(rs []*testkit.Resp) map[int]int {
	m := map[int]int{}
	for _, r := range rs {
		m[r.Status]++
	}
	return m
}

// Many overlapping bookings of one room submitted concurrently: exactly one wins.
// No application-level check exists to race past: the database constraint
// (UNIQUE ... WITHOUT OVERLAPS) is the arbiter.
func TestRoomDoubleBookingRace(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	id := admin.Event("Race", "UTC", "2026-08-01T08:00", "2026-08-01T20:00")["id"].(string)
	room := admin.Room(id, "Contested")

	const n = 25
	rs := race(n, func(i int) *testkit.Resp {
		// Different but overlapping windows: 10:00-11:00, 10:01-11:01, ...
		start := fmt.Sprintf("2026-08-01T10:%02d", i)
		end := fmt.Sprintf("2026-08-01T11:%02d", i)
		return admin.Do("POST", "/events/"+id+"/sessions", map[string]any{
			"title": "S" + strconv.Itoa(i), "room_id": room, "local_start": start, "local_end": end,
		}, nil)
	})
	got := tally(rs)
	if got[201] != 1 || got[409] != n-1 {
		t.Fatalf("want exactly one 201 and %d 409s, got %v", n-1, got)
	}
	for _, r := range rs {
		if r.Status == 409 {
			if r.Code() != "room_conflict" {
				t.Fatalf("code %q", r.Code())
			}
			d := r.Map()["details"].(map[string]any)["conflicts"].([]any)
			if len(d) == 0 {
				t.Fatalf("409 should name the blocking session: %s", r.Body)
			}
		}
	}
	// Back-to-back is not a conflict: ranges are half-open.
	admin.Do("POST", "/events/"+id+"/sessions", map[string]any{
		"title": "after", "room_id": room, "local_start": "2026-08-01T12:00", "local_end": "2026-08-01T13:00",
	}, nil).Expect(201)
}

func TestSpeakerDoubleBookingRace(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	speaker := e.NewUser(t, "Busy Speaker")
	id := admin.Event("Speaker race", "UTC", "2026-08-02T08:00", "2026-08-02T20:00")["id"].(string)
	admin.Grant(id, speaker, "attendee")
	rooms := []string{admin.Room(id, "A"), admin.Room(id, "B"), admin.Room(id, "C"), admin.Room(id, "D")}

	rs := race(len(rooms), func(i int) *testkit.Resp {
		return admin.Do("POST", "/events/"+id+"/sessions", map[string]any{
			"title": "talk", "room_id": rooms[i], "local_start": "2026-08-02T14:00", "local_end": "2026-08-02T15:00",
			"speaker_ids": []string{speaker.UserID},
		}, nil)
	})
	got := tally(rs)
	if got[201] != 1 || got[409] != len(rooms)-1 {
		t.Fatalf("want one success, got %v", got)
	}
	for _, r := range rs {
		if r.Status == 409 && r.Code() != "speaker_conflict" {
			t.Fatalf("code %q", r.Code())
		}
	}
}

// Moving a session onto a speaker's other session is caught too: the speaker
// rows follow the session's time via trigger.
func TestMovingSessionIntoSpeakerConflict(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	sp := e.NewUser(t, "Speaker")
	id := admin.Event("Move", "UTC", "2026-08-03T08:00", "2026-08-03T20:00")["id"].(string)
	admin.Grant(id, sp, "attendee")
	admin.Do("POST", "/events/"+id+"/sessions", map[string]any{"title": "one", "local_start": "2026-08-03T09:00", "local_end": "2026-08-03T10:00", "speaker_ids": []string{sp.UserID}}, nil).Expect(201)
	two := admin.Do("POST", "/events/"+id+"/sessions", map[string]any{"title": "two", "local_start": "2026-08-03T11:00", "local_end": "2026-08-03T12:00", "speaker_ids": []string{sp.UserID}}, nil).Expect(201)
	r := admin.Do("PATCH", "/events/"+id+"/sessions/"+two.Map()["id"].(string), map[string]any{"local_start": "2026-08-03T09:30"},
		map[string]string{"If-Match": two.Header.Get("ETag")}).Expect(409)
	if r.Code() != "speaker_conflict" {
		t.Fatal(r.Code())
	}
}

// Two editors who both read version 1: the first write wins, the second is
// told (412) instead of silently overwriting.
func TestConcurrentEditsAreDetected(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	id := admin.Event("Edits", "UTC", "2026-08-04T08:00", "2026-08-04T20:00")["id"].(string)
	created := admin.Do("POST", "/events/"+id+"/sessions", map[string]any{"title": "orig", "local_start": "2026-08-04T09:00", "local_end": "2026-08-04T10:00"}, nil).Expect(201)
	sid := created.Map()["id"].(string)
	path := "/events/" + id + "/sessions/" + sid
	etag := created.Header.Get("ETag")

	admin.Do("PATCH", path, map[string]any{"title": "alice's edit"}, map[string]string{"If-Match": etag}).Expect(200)
	stale := admin.Do("PATCH", path, map[string]any{"title": "bob's edit"}, map[string]string{"If-Match": etag}).Expect(412)
	if stale.Code() != "version_mismatch" {
		t.Fatal(stale.Code())
	}
	if got := admin.Do("GET", path, nil, nil).Map()["title"]; got != "alice's edit" {
		t.Fatalf("title = %v", got)
	}
	// No If-Match at all is refused, not treated as "overwrite whatever is there".
	admin.Do("PATCH", path, map[string]any{"title": "blind"}, nil).Expect(428)

	// Truly simultaneous writers holding the same version: exactly one wins.
	cur := admin.Do("GET", path, nil, nil).Header.Get("ETag")
	holdAt(t, e, "session.patch.after_read", 10) // all ten have passed the read check before anyone writes
	rs := race(10, func(i int) *testkit.Resp {
		return admin.Do("PATCH", path, map[string]any{"title": fmt.Sprintf("writer %d", i)}, map[string]string{"If-Match": cur})
	})
	if got := tally(rs); got[200] != 1 || got[412] != 9 {
		t.Fatalf("want 1x200 9x412, got %v", got)
	}
}

// Two admins demoting each other at the same moment must not leave the event
// without an admin.
func TestMutualDemotionRace(t *testing.T) {
	e := testkit.Start(t)
	a := e.NewUser(t, "A")
	b := e.NewUser(t, "B")
	id := a.Event("Coup", "UTC", "2026-08-05T08:00", "2026-08-05T20:00")["id"].(string)
	a.Grant(id, b, "admin")
	holdAt(t, e, "member.guard.after_count", 2) // both would have counted "one other admin" without the lock
	rs := race(2, func(i int) *testkit.Resp {
		if i == 0 {
			return a.Do("PUT", "/events/"+id+"/members/"+b.UserID, map[string]any{"role": "attendee"}, nil)
		}
		return b.Do("PUT", "/events/"+id+"/members/"+a.UserID, map[string]any{"role": "attendee"}, nil)
	})
	var admins int
	if err := e.DB.Get(&admins, `SELECT count(*) FROM event_members WHERE event_id = $1 AND role = 'admin'`, id); err != nil {
		t.Fatal(err)
	}
	if admins != 1 {
		t.Fatalf("admins left = %d (statuses %v)", admins, tally(rs))
	}
}
