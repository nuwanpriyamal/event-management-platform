package copilot

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/nuwanpriyamal/event-management-platform/internal/agent"
)

// OfflinePlanner is a deterministic stand-in for a language model. It
// understands a few command shapes, so the approval / denial / interruption /
// conflict-recovery machinery can be exercised without an API key. It is not
// a language model and does not pretend to be one: anything else gets a reply
// listing what it understands.
//
//	move <title> to [YYYY-MM-DD] HH:MM [in <room>] [and shift everything after it]
//	delete <title>
//	what's on [YYYY-MM-DD]
//
// Follow-ups sent mid-run such as "use Room B" or "make it 10:30" are applied
// to the plan in progress.
type OfflinePlanner struct{}

// Next implements agent.Model. It is stateless: it re-derives its position
// from the transcript on every call.
func (OfflinePlanner) Next(_ context.Context, _ string, tr []agent.Message, _ []agent.ToolSpec) (agent.Reply, error) {
	eventID := ""
	if m := regexp.MustCompile(`Current event id: ([0-9a-f-]{36})`).FindStringSubmatch(tr[0].Text); m != nil {
		eventID = m[1]
	}
	if eventID == "" {
		return agent.Reply{Text: "Open an event first; I work within one event."}, nil
	}
	in := parseIntent(userTexts(tr))
	sessions, rooms := latestJSON(tr, "list_sessions"), latestJSON(tr, "list_rooms")

	// 1. Gather facts (once: if the reads did not parse, say so rather than loop).
	if sessions == nil || rooms == nil {
		if countCalls(tr, "list_sessions") > 0 {
			return agent.Reply{Text: "I couldn't read the schedule, so I've stopped without changing anything."}, nil
		}
		return agent.Reply{Text: "Looking at the schedule and rooms.", ToolCalls: []agent.ToolCall{
			{ID: callID(tr, "s"), Name: "list_sessions", Input: map[string]string{"event_id": eventID}},
			{ID: callID(tr, "r"), Name: "list_rooms", Input: map[string]string{"event_id": eventID}},
		}}, nil
	}

	// 2. React to the outcome of the last proposal, if any.
	last := lastToolTexts(tr)
	if len(last) > 0 && !lastIsUser(tr) {
		switch {
		case allPrefix(last, "APPLIED"):
			return agent.Reply{Text: "Done: " + in.describe(true) + "."}, nil
		case anyPrefix(last, "DENIED"):
			return agent.Reply{Text: "Understood, I won't make that change. Tell me what to do instead (for example \"use Room B\" or \"make it 10:30\") in a new request."}, nil
		case anyPrefix(last, "REJECTED"):
			return agent.Reply{Text: "You already declined that change, so I've stopped. Tell me what you'd like instead."}, nil
		case anyPrefix(last, "FAILED"):
			if free := freeRoomFrom(last); free != nil && in.room == "" && !in.triedFreeRoom(tr) {
				in.room = free["name"].(string)
				in.recovered = true
			} else {
				return agent.Reply{Text: "The change was rejected by the server: " + firstLine(last) + ". Nothing else was applied."}, nil
			}
		}
	}

	// 3. Plan.
	items := listItems(sessions)
	switch in.kind {
	case "list":
		var lines []string
		for _, s := range items {
			if in.date == "" || strings.HasPrefix(str(s, "starts_at_local"), in.date) {
				lines = append(lines, fmt.Sprintf("%s  %s", str(s, "starts_at_local")[:16], str(s, "title")))
			}
		}
		if len(lines) == 0 {
			return agent.Reply{Text: "Nothing scheduled then."}, nil
		}
		if len(lines) > 15 {
			lines = append(lines[:15], fmt.Sprintf("… and %d more", len(lines)-15))
		}
		return agent.Reply{Text: strings.Join(lines, "\n")}, nil
	case "unknown":
		return agent.Reply{Text: "I'm the offline planner (no LLM key configured). I understand:\n" +
			"  move <session title> to [YYYY-MM-DD] HH:MM [in <room>] [and shift everything after it]\n" +
			"  delete <session title>\n  what's on [YYYY-MM-DD]"}, nil
	}

	matches := findSessions(items, in.title)
	if in.from != "" {
		var at []map[string]any
		for _, m := range matches {
			if strings.HasPrefix(str(m, "starts_at_local"), in.from) {
				at = append(at, m)
			}
		}
		matches = at
	}
	switch len(matches) {
	case 0:
		return agent.Reply{Text: fmt.Sprintf("I couldn't find a session matching %q.", in.title)}, nil
	case 1:
	default:
		var names []string
		for _, s := range matches {
			if len(names) == 6 {
				break
			}
			names = append(names, fmt.Sprintf("%q at %s", str(s, "title"), str(s, "starts_at_local")[:16]))
		}
		return agent.Reply{Text: fmt.Sprintf("%d sessions match %q: %s. Which one? Ask again naming its start, e.g. \"move %s from %s to …\".", len(matches), in.title, strings.Join(names, "; "), in.title, strings.Replace(str(matches[0], "starts_at_local")[:16], "T", " ", 1))}, nil
	}
	target := matches[0]

	if in.kind == "delete" {
		return agent.Reply{Text: "This will delete the session.", ToolCalls: []agent.ToolCall{{ID: callID(tr, "d"), Name: "delete_session",
			Input: map[string]string{"event_id": eventID, "session_id": str(target, "id")}}}}, nil
	}

	// move
	oldStart, oldEnd := wall(str(target, "starts_at_local")), wall(str(target, "ends_at_local"))
	date := in.date
	if date == "" {
		date = oldStart.Format("2006-01-02")
	}
	newStart, err := time.Parse("2006-01-02 15:04", date+" "+in.clock)
	if err != nil {
		return agent.Reply{Text: "I couldn't read that time; use HH:MM, e.g. 10:30."}, nil
	}
	delta := newStart.Sub(oldStart)
	input := map[string]string{"event_id": eventID, "session_id": str(target, "id"),
		"local_start": newStart.Format("2006-01-02T15:04"), "local_end": oldEnd.Add(delta).Format("2006-01-02T15:04")}
	if in.room != "" {
		id := roomID(rooms, in.room)
		if id == "" {
			return agent.Reply{Text: fmt.Sprintf("There is no room called %q in this event.", in.room)}, nil
		}
		input["room_id"] = id
	}
	calls := []agent.ToolCall{{ID: callID(tr, "u"), Name: "update_session", Input: input}}
	if in.shift {
		// Shift everything after the original start on the same local day, by the same amount.
		day := oldStart.Format("2006-01-02")
		var later []map[string]any
		for _, s := range items {
			st := wall(str(s, "starts_at_local"))
			if str(s, "id") != str(target, "id") && st.Format("2006-01-02") == day && !st.Before(oldStart) {
				later = append(later, s)
			}
		}
		// Move the latest first when shifting later, so no step collides with a not-yet-moved neighbour.
		sort.Slice(later, func(i, j int) bool {
			a, b := str(later[i], "starts_at_local"), str(later[j], "starts_at_local")
			if delta > 0 {
				return a > b
			}
			return a < b
		})
		for i, s := range later {
			calls = append(calls, agent.ToolCall{ID: fmt.Sprintf("%s-%d", callID(tr, "x"), i), Name: "update_session", Input: map[string]string{
				"event_id": eventID, "session_id": str(s, "id"),
				"local_start": wall(str(s, "starts_at_local")).Add(delta).Format("2006-01-02T15:04"),
				"local_end":   wall(str(s, "ends_at_local")).Add(delta).Format("2006-01-02T15:04"),
			}})
		}
		if delta > 0 {
			calls = append(calls[1:], calls[0]) // target last: its new slot is freed by the others first
		}
	}
	text := "Proposed for your approval: " + in.describe(false) + "."
	if in.recovered {
		text = fmt.Sprintf("That room was taken; %s is free at that time, so I'm proposing it instead.", in.room)
	}
	return agent.Reply{Text: text, ToolCalls: calls}, nil
}

type intent struct {
	kind, title, date, clock, room string
	from                           string // optional "YYYY-MM-DD HH:MM" picking one of several same-titled sessions
	shift, recovered               bool
}

func (in intent) describe(done bool) string {
	verb := map[bool]string{true: "moved ", false: "move "}[done]
	switch in.kind {
	case "delete":
		return map[bool]string{true: "deleted ", false: "delete "}[done] + in.title
	case "move":
		s := verb + in.title + " to "
		if in.date != "" {
			s += in.date + " "
		}
		s += in.clock
		if in.room != "" {
			s += " in " + in.room
		}
		if in.shift {
			s += ", shifting the sessions after it"
		}
		return s
	}
	return "done"
}

func (in intent) triedFreeRoom(tr []agent.Message) bool {
	for _, m := range tr {
		if m.Role == "assistant" && strings.Contains(m.Text, "is free at that time") {
			return true
		}
	}
	return false
}

var (
	reMove   = regexp.MustCompile(`(?i)^\s*(?:move|reschedule)\s+(?:the\s+)?(.+?)\s+to\s+(?:(\d{4}-\d{2}-\d{2})\s*(?:at\s+)?)?(\d{1,2}(?::\d{2})?\s*(?:am|pm)?)(?:\s+in\s+(.+?))?(\s+and\s+shift.*)?\s*\.?$`)
	reDelete = regexp.MustCompile(`(?i)^\s*(?:delete|remove|cancel)\s+(?:the\s+)?(.+?)\s*\.?$`)
	reFrom   = regexp.MustCompile(`^(.+?)\s+(?:from|at)\s+(\d{4}-\d{2}-\d{2})[ T](\d{2}:\d{2})$`)
	reList   = regexp.MustCompile(`(?i)what'?s on(?:\s+(\d{4}-\d{2}-\d{2}))?`)
	reRoom   = regexp.MustCompile(`(?i)(?:use|in|into)\s+(room\s+\S+|[a-z0-9 ]+?room)\b`)
	reClock  = regexp.MustCompile(`(?i)(?:make it|at|to)\s+(\d{1,2}(?::\d{2})?\s*(?:am|pm)?)\b`)
)

// parseIntent reads the first message as the request and later ones as corrections.
func parseIntent(texts []string) intent {
	if len(texts) == 0 {
		return intent{kind: "unknown"}
	}
	first := texts[0]
	if i := strings.Index(first, "\n"); i >= 0 {
		first = first[i+1:]
	}
	var in intent
	switch {
	case reMove.MatchString(first):
		m := reMove.FindStringSubmatch(first)
		in = intent{kind: "move", title: m[1], date: m[2], clock: clock24(m[3]), room: strings.TrimSpace(m[4]), shift: m[5] != ""}
		if f := reFrom.FindStringSubmatch(in.title); f != nil {
			in.title, in.from = f[1], f[2]+"T"+f[3]
		}
	case reList.MatchString(first):
		in = intent{kind: "list", date: reList.FindStringSubmatch(first)[1]}
	case reDelete.MatchString(first):
		in = intent{kind: "delete", title: reDelete.FindStringSubmatch(first)[1]}
	default:
		return intent{kind: "unknown"}
	}
	for _, t := range texts[1:] {
		if m := reRoom.FindStringSubmatch(t); m != nil {
			in.room = strings.TrimSpace(m[1])
		}
		if m := reClock.FindStringSubmatch(t); m != nil && in.kind == "move" {
			in.clock = clock24(m[1])
		}
	}
	return in
}

func clock24(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, " ", ""))
	pm := strings.HasSuffix(s, "pm")
	s = strings.TrimSuffix(strings.TrimSuffix(s, "pm"), "am")
	h, m := 0, 0
	if strings.Contains(s, ":") {
		fmt.Sscanf(s, "%d:%d", &h, &m)
	} else {
		fmt.Sscanf(s, "%d", &h)
	}
	if pm && h < 12 {
		h += 12
	}
	return fmt.Sprintf("%02d:%02d", h, m)
}

func userTexts(tr []agent.Message) []string {
	var out []string
	for _, m := range tr {
		if m.Role == "user" {
			out = append(out, m.Text)
		}
	}
	return out
}

func lastIsUser(tr []agent.Message) bool { return tr[len(tr)-1].Role == "user" }

func lastToolTexts(tr []agent.Message) []string {
	var out []string
	for i := len(tr) - 1; i >= 0 && tr[i].Role == "tool"; i-- {
		out = append([]string{tr[i].Text}, out...)
	}
	return out
}

func allPrefix(ts []string, p string) bool {
	for _, t := range ts {
		if !strings.HasPrefix(t, p) {
			return false
		}
	}
	return len(ts) > 0
}

func anyPrefix(ts []string, p string) bool {
	for _, t := range ts {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func firstLine(ts []string) string {
	for _, t := range ts {
		if strings.HasPrefix(t, "FAILED") {
			var p struct {
				Detail string `json:"detail"`
			}
			if i := strings.Index(t, "{"); i >= 0 {
				_ = json.Unmarshal([]byte(t[i:]), &p)
			}
			if p.Detail != "" {
				return p.Detail
			}
			return t
		}
	}
	return ts[0]
}

func freeRoomFrom(ts []string) map[string]any {
	for _, t := range ts {
		if !strings.HasPrefix(t, "FAILED") || !strings.Contains(t, "room_conflict") {
			continue
		}
		i := strings.Index(t, "{")
		var p struct {
			Details struct {
				FreeRooms []map[string]any `json:"free_rooms"`
			} `json:"details"`
		}
		if i >= 0 && json.Unmarshal([]byte(strings.TrimSuffix(t[i:], "…(truncated)")), &p) == nil && len(p.Details.FreeRooms) > 0 {
			return p.Details.FreeRooms[0]
		}
	}
	return nil
}

// latestJSON returns the body of the most recent successful call to tool.
func latestJSON(tr []agent.Message, tool string) map[string]any {
	ids := map[string]bool{}
	for _, m := range tr {
		for _, c := range m.ToolCalls {
			if c.Name == tool {
				ids[c.ID] = true
			}
		}
	}
	for i := len(tr) - 1; i >= 0; i-- {
		if tr[i].Role == "tool" && ids[tr[i].ToolCallID] {
			body := tr[i].Text
			if j := strings.Index(body, "\n"); j >= 0 {
				body = body[j+1:]
			}
			body = strings.TrimSuffix(strings.TrimSpace(body), "</api_response>")
			var v map[string]any
			if json.Unmarshal([]byte(body), &v) == nil {
				return v
			}
		}
	}
	return nil
}

func listItems(v map[string]any) []map[string]any {
	var out []map[string]any
	items, _ := v["items"].([]any)
	for _, it := range items {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func findSessions(items []map[string]any, title string) []map[string]any {
	t := strings.ToLower(strings.TrimSpace(title))
	var exact, partial []map[string]any
	for _, s := range items {
		n := strings.ToLower(str(s, "title"))
		if n == t {
			exact = append(exact, s)
		} else if strings.Contains(n, t) {
			partial = append(partial, s)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return partial
}

func roomID(rooms map[string]any, name string) string {
	for _, r := range listItems(rooms) {
		if strings.EqualFold(str(r, "name"), strings.TrimSpace(name)) {
			return str(r, "id")
		}
	}
	return ""
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

// wall extracts the wall-clock reading from an RFC 3339 local time.
func wall(s string) time.Time {
	if len(s) < 16 {
		return time.Time{}
	}
	t, _ := time.Parse("2006-01-02T15:04", s[:16])
	return t
}

func countCalls(tr []agent.Message, name string) int {
	n := 0
	for _, m := range tr {
		for _, c := range m.ToolCalls {
			if c.Name == name {
				n++
			}
		}
	}
	return n
}

func callID(tr []agent.Message, prefix string) string {
	return fmt.Sprintf("%s%d", prefix, len(tr))
}
