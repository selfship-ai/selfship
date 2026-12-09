package storage

import "encoding/json"

// Canonical block kinds. Every agent extractor writes one of these so a
// messages row can be read without knowing which tool produced it.
const (
	KindUserText      = "user_text"
	KindAssistantText = "assistant_text"
	KindThinking      = "thinking"
	KindToolCall      = "tool_call"
	KindToolResult    = "tool_result"
	KindSystem        = "system"
)

// BlockPayload is the JSON document stored in messages.payload (SQLite JSONB).
// Columns kind, role, text, tool_name, and tool_call_id are a projection of this
// object so the row is understandable without parsing JSON.
type BlockPayload struct {
	Kind       string          `json:"kind"`
	Role       string          `json:"role"`
	Text       string          `json:"text,omitempty"`
	ToolName   string          `json:"tool_name,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	IsError    bool            `json:"is_error,omitempty"`
	Input      json.RawMessage `json:"input,omitempty"`
	Output     json.RawMessage `json:"output,omitempty"`
	ParentID   string          `json:"parent_id,omitempty"`
	Encrypted  bool            `json:"encrypted,omitempty"`
}

// IsUserText reports a human-authored prompt, not a tool result that some
// agents store on the user role.
func (m Message) IsUserText() bool {
	if m.Kind == KindUserText {
		return true
	}
	return m.Kind == "" && m.Role == "user"
}

// IsDialogue reports spoken user or assistant text. Thinking and tool rows
// are excluded so outcome heuristics do not read shell output.
func (m Message) IsDialogue() bool {
	switch m.Kind {
	case KindUserText, KindAssistantText:
		return true
	case "":
		return m.Role == "user" || m.Role == "assistant"
	default:
		return false
	}
}

func (m *Message) ensureCanonical() {
	if m.Kind == "" {
		switch m.Role {
		case "user":
			m.Kind = KindUserText
		case "tool":
			m.Kind = KindToolResult
		case "system":
			m.Kind = KindSystem
		default:
			if m.Role == "" {
				m.Role = "assistant"
			}
			m.Kind = KindAssistantText
		}
	}
	if m.Role == "" {
		switch m.Kind {
		case KindUserText:
			m.Role = "user"
		case KindToolResult:
			m.Role = "tool"
		case KindSystem:
			m.Role = "system"
		default:
			m.Role = "assistant"
		}
	}
	if !json.Valid([]byte(m.Payload)) {
		p := BlockPayload{
			Kind:       m.Kind,
			Role:       m.Role,
			Text:       m.Text,
			ToolName:   m.ToolName,
			ToolCallID: m.ToolCallID,
			IsError:    m.IsError,
		}
		b, err := json.Marshal(p)
		if err != nil {
			m.Payload = `{}`
			return
		}
		m.Payload = string(b)
	}
}
