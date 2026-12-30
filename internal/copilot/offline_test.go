package copilot

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// Real events return more than fits in the model budget. The shrunk result
// must still be valid JSON, keep the fields the planner uses, and say what
// it left out.
func TestForModelKeepsJSONValidOnLargeLists(t *testing.T) {
	var items []string
	for i := 0; i < 400; i++ {
		items = append(items, fmt.Sprintf(`{"id":"%036d","title":"Session %d","starts_at_local":"2027-03-02T09:00:00+01:00","ends_at_local":"2027-03-02T10:00:00+01:00","room_id":"r","speaker_ids":[],"depends_on":[],"version":1,"room":{"id":"r","name":"Room A","capacity":40,"event_id":"e"},"description":%q}`, i, i, strings.Repeat("x", 200)))
	}
	body := `{"items":[` + strings.Join(items, ",") + `],"next_cursor":null}`
	out := forModel(body, 24000)
	var v struct {
		Items   []map[string]any `json:"items"`
		Omitted int              `json:"omitted_items"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if len(out) > 24000 || v.Omitted == 0 || len(v.Items)+v.Omitted != 400 {
		t.Fatalf("len=%d items=%d omitted=%d", len(out), len(v.Items), v.Omitted)
	}
	if _, ok := v.Items[0]["room"]; ok {
		t.Fatal("nested room not projected away")
	}
	if v.Items[0]["starts_at_local"] == nil {
		t.Fatal("planner field dropped")
	}
}
