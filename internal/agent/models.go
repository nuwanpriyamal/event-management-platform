package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// MessagesModel calls an LLM provider's Messages API (tool use).
// Configured by LLM_API_KEY, LLM_MODEL and optionally LLM_BASE_URL.
type MessagesModel struct {
	BaseURL string
	APIKey  string
	ModelID string
	HTTP    *http.Client
}

// NewMessagesModel builds the model client.
func NewMessagesModel(baseURL, apiKey, modelID string) *MessagesModel {
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	return &MessagesModel{BaseURL: strings.TrimRight(baseURL, "/"), APIKey: apiKey, ModelID: modelID, HTTP: &http.Client{Timeout: 60 * time.Second}}
}

type block struct {
	Type      string            `json:"type"`
	Text      string            `json:"text,omitempty"`
	ID        string            `json:"id,omitempty"`
	Name      string            `json:"name,omitempty"`
	Input     map[string]string `json:"input,omitempty"`
	ToolUseID string            `json:"tool_use_id,omitempty"`
	Content   string            `json:"content,omitempty"`
}

type apiMessage struct {
	Role    string  `json:"role"`
	Content []block `json:"content"`
}

// Next implements Model.
func (m *MessagesModel) Next(ctx context.Context, system string, transcript []Message, tools []ToolSpec) (Reply, error) {
	var msgs []apiMessage
	for _, t := range transcript {
		switch t.Role {
		case "user":
			msgs = append(msgs, apiMessage{Role: "user", Content: []block{{Type: "text", Text: t.Text}}})
		case "assistant":
			var bs []block
			if t.Text != "" {
				bs = append(bs, block{Type: "text", Text: t.Text})
			}
			for _, c := range t.ToolCalls {
				in := c.Input
				if in == nil {
					in = map[string]string{}
				}
				bs = append(bs, block{Type: "tool_use", ID: c.ID, Name: c.Name, Input: in})
			}
			msgs = append(msgs, apiMessage{Role: "assistant", Content: bs})
		case "tool":
			b := block{Type: "tool_result", ToolUseID: t.ToolCallID, Content: t.Text}
			if n := len(msgs); n > 0 && msgs[n-1].Role == "user" && msgs[n-1].Content[0].Type == "tool_result" {
				msgs[n-1].Content = append(msgs[n-1].Content, b)
			} else {
				msgs = append(msgs, apiMessage{Role: "user", Content: []block{b}})
			}
		}
	}
	body, _ := json.Marshal(map[string]any{
		"model": m.ModelID, "max_tokens": 1024, "system": system, "tools": tools, "messages": msgs,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.BaseURL+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return Reply{}, err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("x-api-key", m.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	resp, err := m.HTTP.Do(req)
	if err != nil {
		return Reply{}, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return Reply{}, fmt.Errorf("model API %d: %.300s", resp.StatusCode, data)
	}
	var out struct {
		Content []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return Reply{}, err
	}
	var r Reply
	for _, c := range out.Content {
		switch c.Type {
		case "text":
			r.Text += c.Text
		case "tool_use":
			in := map[string]string{}
			var raw map[string]any
			_ = json.Unmarshal(c.Input, &raw)
			for k, v := range raw {
				in[k] = fmt.Sprint(v)
			}
			r.ToolCalls = append(r.ToolCalls, ToolCall{ID: c.ID, Name: c.Name, Input: in})
		}
	}
	return r, nil
}

// ScriptedModel replays a fixed plan. Each step sees the transcript so far,
// so a plan can use earlier tool results (e.g. look up an event id by name).
// It makes the loop testable without a network or an API key.
type ScriptedModel struct {
	Steps []func(transcript []Message) Reply
}

// Next implements Model.
func (s *ScriptedModel) Next(_ context.Context, _ string, transcript []Message, _ []ToolSpec) (Reply, error) {
	turn := 0
	for _, m := range transcript {
		if m.Role == "assistant" {
			turn++
		}
	}
	if turn >= len(s.Steps) {
		return Reply{Text: "(script finished)"}, nil
	}
	return s.Steps[turn](transcript), nil
}

// LastToolJSON decodes the most recent tool result in the transcript.
func LastToolJSON(transcript []Message) map[string]any {
	for i := len(transcript) - 1; i >= 0; i-- {
		if transcript[i].Role == "tool" {
			body := transcript[i].Text
			if s := strings.Index(body, "\n"); s >= 0 {
				body = body[s+1:]
			}
			body = strings.TrimSuffix(strings.TrimSpace(body), "</api_response>")
			var v map[string]any
			_ = json.Unmarshal([]byte(body), &v)
			return v
		}
	}
	return nil
}

// FindEventID finds an event by title fragment in the last list_events result.
func FindEventID(transcript []Message, titleFragment string) string {
	v := LastToolJSON(transcript)
	items, _ := v["items"].([]any)
	re := regexp.MustCompile("(?i)" + regexp.QuoteMeta(titleFragment))
	for _, it := range items {
		m, _ := it.(map[string]any)
		if t, _ := m["title"].(string); re.MatchString(t) {
			id, _ := m["id"].(string)
			return id
		}
	}
	return "not-found"
}
