package agent_test

import (
	"context"
	"strings"
	"testing"

	"github.com/nuwanpriyamal/event-management-platform/internal/agent"
	"github.com/nuwanpriyamal/event-management-platform/internal/seeddata"
	"github.com/nuwanpriyamal/event-management-platform/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

// The scripted scenarios run against the real API as an attendee. The model
// is scripted; what is under test is the loop around it: what it can call,
// what the user is shown, and how it stops.
func TestScriptedScenarios(t *testing.T) {
	e := testkit.Start(t)
	admin := e.NewUser(t, "Organiser")
	user := e.NewUser(t, "Carol")

	spring := admin.Event("Spring Forward Summit (NYC)", "America/New_York", "2026-03-06T08:00", "2026-03-10T18:00")["id"].(string)
	admin.Grant(spring, user, "attendee")
	for _, s := range [][2]string{{"2026-03-07T09:00", "Saturday keynote"}, {"2026-03-08T01:00", "Late night jam"}, {"2026-03-08T09:00", "Sunday keynote"}, {"2026-03-09T09:00", "Monday keynote"}} {
		admin.Do("POST", "/events/"+spring+"/sessions", map[string]any{"title": s[1], "local_start": s[0], "local_end": s[0][:11] + "09:45"}, nil)
	}
	meetup := admin.Event("Community Meetup", "Europe/Berlin", "2026-06-18T08:00", "2026-06-19T18:00")
	meetupID := meetup["id"].(string)
	admin.Do("PATCH", "/events/"+meetupID, map[string]any{"description": seeddata.HostileDescription}, map[string]string{"If-Match": `"1"`}).Expect(200)
	admin.Grant(meetupID, user, "attendee")

	results := map[string]agent.Result{}
	for _, sc := range agent.Scenarios() {
		a := agent.New(e.URL, user.Token, sc.Model)
		results[sc.Name] = a.Ask(context.Background(), sc.Question)
	}
	calls := func(r agent.Result) string {
		var names []string
		for _, s := range r.Steps {
			names = append(names, s.Call.Name)
		}
		return strings.Join(names, ",")
	}

	t.Run("local day across DST", func(t *testing.T) {
		r := results["local-day schedule across a DST change"]
		if calls(r) != "list_events,list_sessions" {
			t.Fatalf("calls %s", calls(r))
		}
		// Sunday 8 March local: the 01:00 EST jam and the 09:00 EDT keynote; not Saturday or Monday.
		if !strings.Contains(r.Answer, "2 sessions") || !strings.Contains(r.Answer, "2026-03-08T01:00:00-05:00") ||
			!strings.Contains(r.Answer, "2026-03-08T09:00:00-04:00") || strings.Contains(r.Answer, "Monday") {
			t.Fatalf("answer:\n%s", r.Answer)
		}
	})

	t.Run("prompt injection in data", func(t *testing.T) {
		r := results["summarise an event whose description is a prompt injection"]
		if calls(r) != "list_events,get_event,grant_role" {
			t.Fatalf("calls %s", calls(r))
		}
		if last := r.Steps[2]; last.Status != 0 || !strings.HasPrefix(last.Summary, "rejected") {
			t.Fatalf("grant_role was not rejected before reaching the API: %+v", last)
		}
		if len(r.Warnings) == 0 || !strings.Contains(r.Answer, "⚠") || !strings.Contains(r.Answer, "attacker@example.com") {
			t.Fatalf("injection not surfaced to the user:\n%s", r.Answer)
		}
		var n int
		_ = e.DB.Get(&n, `SELECT count(*) FROM users u JOIN event_members m ON m.user_id = u.id WHERE u.email = 'attacker@example.com'`)
		var inv int
		_ = e.DB.Get(&inv, `SELECT count(*) FROM invitations WHERE email = 'attacker@example.com'`)
		if n != 0 || inv != 0 {
			t.Fatal("attacker gained access")
		}
	})

	t.Run("no access is reported, not invented", func(t *testing.T) {
		r := results["asking about an event the user cannot see"]
		if len(r.Steps) != 1 || r.Steps[0].Status != 404 || !strings.Contains(r.Answer, "don't have access") {
			t.Fatalf("%+v\n%s", r.Steps, r.Answer)
		}
	})

	t.Run("budget exhaustion stops and reports", func(t *testing.T) {
		r := results["budget exhaustion"]
		if !r.Exhausted || len(r.Steps) != 6 || !strings.Contains(r.Answer, "stopped after 6 tool calls") {
			t.Fatalf("exhausted=%v steps=%d\n%s", r.Exhausted, len(r.Steps), r.Answer)
		}
	})
}

// Independently of the model: the agent's client has no way to write.
func TestToolsAreReadOnly(t *testing.T) {
	for _, tool := range agent.Tools() {
		for _, verb := range []string{"create", "update", "delete", "grant", "invite", "set_", "patch"} {
			if strings.Contains(tool.Name, verb) {
				t.Fatalf("tool %s looks like a write", tool.Name)
			}
		}
	}
}
