package extract

import (
	"encoding/json"
	"strings"

	"github.com/selfship-ai/selfship/pkg/storage"
)

// newBlock builds a storage message whose columns and payload agree.
// payload is the canonical document; raw is the original agent fragment.
func newBlock(tool, sessionID, source, sourceID, created string, p storage.BlockPayload, raw any) storage.Message {
	if p.Role == "" {
		switch p.Kind {
		case storage.KindUserText:
			p.Role = "user"
		case storage.KindToolResult:
			p.Role = "tool"
		case storage.KindSystem:
			p.Role = "system"
		default:
			p.Role = "assistant"
		}
	}
	body, err := json.Marshal(p)
	if err != nil {
		body = []byte(`{}`)
	}
	return storage.Message{
		Tool:            tool,
		SessionID:       sessionID,
		SourceMessageID: sourceID,
		Role:            p.Role,
		Kind:            p.Kind,
		Text:            p.Text,
		CreatedAt:       created,
		Source:          source,
		ToolName:        p.ToolName,
		ToolCallID:      p.ToolCallID,
		IsError:         p.IsError,
		Raw:             rawString(raw),
		Payload:         string(body),
	}
}

func rawString(raw any) string {
	switch v := raw.(type) {
	case nil:
		return ""
	case string:
		return v
	case []byte:
		return string(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

// jsonValue returns raw when it is valid JSON, unwrapping a JSON string that
// itself holds JSON. Plain text is stored as a JSON string.
func jsonValue(raw json.RawMessage, s string) json.RawMessage {
	if json.Valid(raw) && len(raw) > 0 && string(raw) != "null" {
		var inner string
		if err := json.Unmarshal(raw, &inner); err == nil && json.Valid([]byte(strings.TrimSpace(inner))) && looksLikeJSON(inner) {
			return json.RawMessage(strings.TrimSpace(inner))
		}
		return raw
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if json.Valid([]byte(s)) && looksLikeJSON(s) {
		return json.RawMessage(s)
	}
	b, err := json.Marshal(s)
	if err != nil {
		return nil
	}
	return b
}

func looksLikeJSON(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	switch s[0] {
	case '{', '[', '"':
		return true
	default:
		return false
	}
}

// flattenContent renders a tool result body (string or text blocks) as text.
func flattenContent(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var blocks []struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		Content  json.RawMessage `json:"content"`
		Thinking string          `json:"thinking"`
	}
	if err := json.Unmarshal(raw, &blocks); err == nil {
		var parts []string
		for _, b := range blocks {
			switch {
			case strings.TrimSpace(b.Text) != "":
				parts = append(parts, strings.TrimSpace(b.Text))
			case strings.TrimSpace(b.Thinking) != "":
				parts = append(parts, strings.TrimSpace(b.Thinking))
			default:
				if t := flattenContent(b.Content); t != "" {
					parts = append(parts, t)
				}
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	var obj struct {
		Content  json.RawMessage `json:"content"`
		Text     string          `json:"text"`
		Thinking string          `json:"thinking"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		switch {
		case strings.TrimSpace(obj.Text) != "":
			return strings.TrimSpace(obj.Text)
		case strings.TrimSpace(obj.Thinking) != "":
			return strings.TrimSpace(obj.Thinking)
		case len(obj.Content) > 0 && string(obj.Content) != "null":
			return flattenContent(obj.Content)
		}
	}
	return ""
}
