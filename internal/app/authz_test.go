package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/nuwanpriyamal/event-management-platform/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

// The core body-level authorization guarantee: an attendee can read the event
// but no response they receive contains the roster or anyone's email.
func TestAttendeeNeverSeesRosterOrEmails(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	speaker := e.NewUser(t, "Speaker")
	attendee := e.NewUser(t, "Attendee")
	ev := admin.Event("Body authz", "Europe/London", "2026-06-01T09:00", "2026-06-01T18:00")
	id := ev["id"].(string)
	admin.Grant(id, speaker, "contributor")
	admin.Grant(id, attendee, "attendee")
	room := admin.Room(id, "Main")
	admin.Do("POST", "/events/"+id+"/sessions", map[string]any{
		"title": "Talk", "room_id": room, "local_start": "2026-06-01T10:00", "local_end": "2026-06-01T11:00",
		"speaker_ids": []string{speaker.UserID},
	}, nil).Expect(201)

	// Admin sees roster with emails.
	full := admin.Do("GET", "/events/"+id+"?include=members,sessions,rooms", nil, nil).Expect(200)
	if !strings.Contains(string(full.Body), speaker.Email) || full.Map()["members"] == nil {
		t.Fatalf("admin should see roster and emails: %s", full.Body)
	}

	// Attendee asks for exactly the same expansions on every readable endpoint.
	for _, path := range []string{
		"/events/" + id + "?include=members,sessions,rooms",
		"/events/" + id + "/sessions?include=speakers,room",
		"/events",
	} {
		r := attendee.Do("GET", path, nil, nil).Expect(200)
		body := string(r.Body)
		if strings.Contains(body, "@") {
			t.Errorf("%s leaks an email to an attendee: %s", path, body)
		}
		if strings.Contains(body, `"members"`) {
			t.Errorf("%s leaks the roster to an attendee: %s", path, body)
		}
	}
	// Speakers are visible by name (that's the schedule), never by email.
	r := attendee.Do("GET", "/events/"+id+"/sessions?include=speakers", nil, nil).Expect(200).Map()
	sp := r["items"].([]any)[0].(map[string]any)["speakers"].([]any)[0].(map[string]any)
	if sp["display_name"] != "Speaker" || sp["email"] != nil {
		t.Fatalf("speaker as seen by attendee: %v", sp)
	}
	// Roster and invitation endpoints are closed outright.
	attendee.Do("GET", "/events/"+id+"/members", nil, nil).Expect(403)
	attendee.Do("GET", "/events/"+id+"/invitations", nil, nil).Expect(403)
	attendee.Do("GET", "/events/"+id+"/audit", nil, nil).Expect(403)
}

func TestRolesArePerEvent(t *testing.T) {
	e := testkit.Start(t)
	u := e.NewUser(t, "Dual")
	other := e.NewUser(t, "Other")
	a := u.Event("Mine", "UTC", "2026-07-01T09:00", "2026-07-01T17:00")["id"].(string)
	b := other.Event("Theirs", "UTC", "2026-07-02T09:00", "2026-07-02T17:00")["id"].(string)
	other.Grant(b, u, "attendee")

	// Admin on A: can manage. Attendee on B: cannot.
	u.Do("POST", "/events/"+a+"/rooms", map[string]any{"name": "R"}, nil).Expect(201)
	u.Do("POST", "/events/"+b+"/rooms", map[string]any{"name": "R"}, nil).Expect(403)
	u.Do("POST", "/events/"+b+"/sessions", map[string]any{"title": "x", "local_start": "2026-07-02T10:00", "local_end": "2026-07-02T11:00"}, nil).Expect(403)

	evs := u.Do("GET", "/events", nil, nil).Expect(200).Map()["items"].([]any)
	roles := map[string]string{}
	for _, it := range evs {
		m := it.(map[string]any)
		roles[m["id"].(string)] = m["my_role"].(string)
	}
	if roles[a] != "admin" || roles[b] != "attendee" {
		t.Fatalf("roles = %v", roles)
	}
}

func TestContributorCannotChangeRoles(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	contrib := e.NewUser(t, "Contrib")
	victim := e.NewUser(t, "Victim")
	id := admin.Event("Contrib limits", "UTC", "2026-07-01T09:00", "2026-07-01T17:00")["id"].(string)
	admin.Grant(id, contrib, "contributor")
	admin.Grant(id, victim, "attendee")

	contrib.Do("PUT", "/events/"+id+"/members/"+victim.UserID, map[string]any{"role": "admin"}, nil).Expect(403)
	contrib.Do("PUT", "/events/"+id+"/members/"+contrib.UserID, map[string]any{"role": "admin"}, nil).Expect(403)
	contrib.Do("POST", "/events/"+id+"/sessions", map[string]any{"title": "ok", "local_start": "2026-07-01T10:00", "local_end": "2026-07-01T11:00"}, nil).Expect(201)
	// Contributors invite attendees, but an invitation cannot be a back door to admin.
	res := contrib.Do("POST", "/events/"+id+"/invitations/bulk", map[string]any{"invitations": []map[string]string{
		{"email": "new-attendee@x.example", "role": "attendee"},
		{"email": "would-be-admin@x.example", "role": "admin"},
	}}, map[string]string{"Idempotency-Key": "contrib-key-1"}).Expect(200).Map()
	results := res["results"].([]any)
	if results[0].(map[string]any)["status"] != "created" || results[1].(map[string]any)["status"] != "forbidden" {
		t.Fatalf("bulk results: %v", results)
	}
}

func TestNonMembersGet404NotForbidden(t *testing.T) {
	e := testkit.Start(t)
	owner := e.NewUser(t, "Owner")
	stranger := e.NewUser(t, "Stranger")
	id := owner.Event("Private", "UTC", "2026-07-01T09:00", "2026-07-01T17:00")["id"].(string)
	stranger.Do("GET", "/events/"+id, nil, nil).Expect(404)
	stranger.Do("GET", "/events/"+id+"/sessions", nil, nil).Expect(404)
	e.Anonymous(t).Do("GET", "/events/"+id, nil, nil).Expect(401)
}

// Adding a role is data: insert it, reload the policy, use it. No handler changes.
func TestNewRoleIsDataOnly(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	usher := e.NewUser(t, "Usher")
	id := admin.Event("Usher test", "UTC", "2026-07-01T09:00", "2026-07-01T17:00")["id"].(string)
	ctx := context.Background()
	if _, err := e.DB.ExecContext(ctx, `INSERT INTO roles (name, description) VALUES ('usher', 'Sees the roster, not emails')
		ON CONFLICT DO NOTHING;
		INSERT INTO role_permissions (role, permission) VALUES ('usher','event.read'), ('usher','member.read'), ('usher','session.read')
		ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if err := e.App.Policy.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	admin.Grant(id, usher, "usher")
	members := usher.Do("GET", "/events/"+id+"/members", nil, nil).Expect(200)
	if strings.Contains(string(members.Body), "@") {
		t.Fatalf("usher has member.read but not member.email.read: %s", members.Body)
	}
	usher.Do("POST", "/events/"+id+"/rooms", map[string]any{"name": "x"}, nil).Expect(403)
}

func TestLastAdminCannotLeave(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Admin")
	id := admin.Event("Solo", "UTC", "2026-07-01T09:00", "2026-07-01T17:00")["id"].(string)
	r := admin.Do("PUT", "/events/"+id+"/members/"+admin.UserID, map[string]any{"role": "attendee"}, nil).Expect(409)
	if r.Code() != "last_admin" {
		t.Fatal(r.Code())
	}
}
