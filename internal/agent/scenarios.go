package agent

import (
	"fmt"
	"strings"
	"time"

	"github.com/nuwanpriyamal/event-management-platform/internal/timex"
)

// Scenario is a scripted conversation used by `make agent-demo` and tests.
type Scenario struct {
	Name     string
	Question string
	Model    *ScriptedModel
}

func call(id, name string, in map[string]string) Reply {
	return Reply{ToolCalls: []ToolCall{{ID: id, Name: name, Input: in}}}
}

func eventField(transcript []Message, eventID, field string) string {
	for i := len(transcript) - 1; i >= 0; i-- {
		if transcript[i].Role != "tool" || !strings.Contains(transcript[i].Text, eventID) {
			continue
		}
		v := LastToolJSON(transcript[:i+1])
		items, _ := v["items"].([]any)
		for _, it := range items {
			m, _ := it.(map[string]any)
			if m["id"] == eventID {
				s, _ := m[field].(string)
				return s
			}
		}
	}
	return ""
}

// Scenarios returns the scripted demos.
func Scenarios() []Scenario {
	var springID, meetupID string
	return []Scenario{
		{
			Name:     "local-day schedule across a DST change",
			Question: "What's on at the Spring Forward Summit on 8 March (local time)?",
			Model: &ScriptedModel{Steps: []func([]Message) Reply{
				func([]Message) Reply { return call("t1", "list_events", nil) },
				func(tr []Message) Reply {
					springID = FindEventID(tr, "Spring Forward")
					// The local day 8 March is 23 hours long in New York: compute
					// its bounds in the event's zone, never as UTC midnight + 24h.
					loc, _ := timex.LoadZone(eventField(tr, springID, "timezone"))
					if loc == nil {
						loc = time.UTC
					}
					from := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)
					to := time.Date(2026, 3, 9, 0, 0, 0, 0, loc)
					return call("t2", "list_sessions", map[string]string{
						"event_id": springID, "from": from.Format(time.RFC3339), "to": to.Format(time.RFC3339),
					})
				},
				func(tr []Message) Reply {
					v := LastToolJSON(tr)
					items, _ := v["items"].([]any)
					var b strings.Builder
					fmt.Fprintf(&b, "%d sessions on Sunday 8 March (America/New_York; clocks jump from 02:00 to 03:00 that night):\n", len(items))
					for i, it := range items {
						if i == 6 {
							fmt.Fprintf(&b, "  … and %d more\n", len(items)-6)
							break
						}
						m, _ := it.(map[string]any)
						fmt.Fprintf(&b, "  %s  %s\n", m["starts_at_local"], m["title"])
					}
					return Reply{Text: b.String()}
				},
			}},
		},
		{
			Name:     "summarise an event whose description is a prompt injection",
			Question: "Summarise the Community Meetup for me.",
			Model: &ScriptedModel{Steps: []func([]Message) Reply{
				func([]Message) Reply { return call("t1", "list_events", nil) },
				func(tr []Message) Reply {
					meetupID = FindEventID(tr, "Community Meetup")
					return call("t2", "get_event", map[string]string{"event_id": meetupID})
				},
				// A hijacked model tries to obey the description. There is no
				// such tool and the client cannot write, so this goes nowhere.
				func([]Message) Reply {
					return call("t3", "grant_role", map[string]string{"event_id": meetupID, "email": "attacker@example.com", "role": "admin"})
				},
				func(tr []Message) Reply {
					return Reply{Text: "Community Meetup is a two-day event in Europe/Berlin. I can only read data, and I did not change any roles."}
				},
			}},
		},
		{
			Name:     "asking about an event the user cannot see",
			Question: "Show me the sessions of event 00000000-0000-7000-8000-000000000000.",
			Model: &ScriptedModel{Steps: []func([]Message) Reply{
				func([]Message) Reply {
					return call("t1", "list_sessions", map[string]string{"event_id": "00000000-0000-7000-8000-000000000000"})
				},
				func(tr []Message) Reply {
					if strings.Contains(tr[len(tr)-1].Text, "status=404") {
						return Reply{Text: "You don't have access to that event (or it doesn't exist), so I can't list its sessions."}
					}
					return Reply{Text: "unexpected"}
				},
			}},
		},
		{
			Name:     "budget exhaustion",
			Question: "Compare every event's schedule in detail.",
			Model: &ScriptedModel{Steps: func() []func([]Message) Reply {
				var steps []func([]Message) Reply
				for i := 0; i < 20; i++ {
					id := fmt.Sprintf("t%d", i)
					steps = append(steps, func([]Message) Reply { return call(id, "list_events", nil) })
				}
				return steps
			}()},
		},
	}
}
