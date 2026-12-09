package cursor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

type bubbleJSON struct {
	Text              string           `json:"text"`
	Type              int              `json:"type"`
	CreatedAt         string           `json:"createdAt"`
	CodeBlocks        []map[string]any `json:"codeBlocks"`
	ToolResults       []map[string]any `json:"toolResults"`
	AllThinkingBlocks []map[string]any `json:"allThinkingBlocks"`
	Grouping          map[string]any   `json:"grouping"`
}

type toolFormerData struct {
	ToolCallID     string          `json:"toolCallId"`
	Status         string          `json:"status"`
	Name           string          `json:"name"`
	RawArgs        string          `json:"rawArgs"`
	Params         string          `json:"params"`
	Result         string          `json:"result"`
	AdditionalData json.RawMessage `json:"additionalData"`
}

// FetchBubbleBlocks returns every canonical block in a bubble: prose, thinking,
// and the tool call paired with its result. Tool-only bubbles are included.
func FetchBubbleBlocks(db *DB, composerID string, header BubbleHeader) ([]Message, error) {
	key := fmt.Sprintf("bubbleId:%s:%s", composerID, header.BubbleID)
	raw, err := db.GetKV(key)
	if err != nil {
		return nil, err
	}
	if trim := bytes.TrimSpace(raw); len(trim) > 0 && (trim[0] != '{' || !json.Valid(trim)) {
		return nil, fmt.Errorf("cursor bubble: parse %s: expected object", header.BubbleID)
	}
	return BlocksFromBubble(header, raw), nil
}

// BlocksFromBubble parses one bubble JSON value into canonical messages.
func BlocksFromBubble(header BubbleHeader, raw []byte) []Message {
	base := Message{
		ID:        header.BubbleID,
		Role:      roleFromType(header.Type),
		CreatedAt: header.CreatedAt,
		Source:    "sqlite",
	}
	if len(raw) == 0 {
		if header.Grouping != nil {
			if t := textFromGrouping(header.Grouping); t != "" {
				base.Kind = "tool_call"
				base.Role = RoleAssistant
				base.Text = t
				return []Message{base}
			}
		}
		return nil
	}

	var b bubbleJSON
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil
	}
	if b.Type > 0 {
		base.Role = roleFromType(b.Type)
	}
	if b.CreatedAt != "" && base.CreatedAt.IsZero() {
		base.CreatedAt = parseTime(b.CreatedAt)
	}

	var extra struct {
		ToolFormerData *toolFormerData `json:"toolFormerData"`
		Thinking       json.RawMessage `json:"thinking"`
	}
	_ = json.Unmarshal(raw, &extra)

	var out []Message
	text := strings.TrimSpace(b.Text)
	if text != "" {
		msg := base
		msg.Kind = kindForRole(base.Role)
		msg.Text = text
		out = append(out, msg)
	}

	for i, block := range b.AllThinkingBlocks {
		t, _ := block["text"].(string)
		if t == "" {
			t, _ = block["thinking"].(string)
		}
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		msg := base
		msg.ID = header.BubbleID + ":thinking:" + fmt.Sprint(i)
		msg.Role = RoleAssistant
		msg.Kind = "thinking"
		msg.Text = t
		out = append(out, msg)
	}
	if think := thinkingText(extra.Thinking); think != "" && len(b.AllThinkingBlocks) == 0 {
		msg := base
		msg.ID = header.BubbleID + ":thinking"
		msg.Role = RoleAssistant
		msg.Kind = "thinking"
		msg.Text = think
		out = append(out, msg)
	}

	if text == "" {
		for i, cb := range b.CodeBlocks {
			content, _ := cb["content"].(string)
			content = strings.TrimSpace(content)
			if content == "" {
				continue
			}
			msg := base
			msg.ID = header.BubbleID + ":code:" + fmt.Sprint(i)
			msg.Role = RoleAssistant
			msg.Kind = "assistant_text"
			msg.Text = content
			out = append(out, msg)
		}
	}

	if extra.ToolFormerData != nil {
		out = append(out, toolFormerMessages(base, header.BubbleID, extra.ToolFormerData)...)
	} else {
		for i, tr := range b.ToolResults {
			content, _ := tr["content"].(string)
			name, _ := tr["name"].(string)
			callID, _ := tr["toolCallId"].(string)
			if callID == "" {
				callID, _ = tr["tool_call_id"].(string)
			}
			msg := base
			msg.ID = header.BubbleID + ":tool_result:" + fmt.Sprint(i)
			msg.Role = RoleTool
			msg.Kind = "tool_result"
			msg.ToolName = name
			msg.ToolCallID = callID
			msg.Text = strings.TrimSpace(content)
			if msg.Text == "" && name != "" {
				msg.Text = "[tool:" + name + "]"
			}
			if msg.Text == "" && name == "" {
				continue
			}
			out = append(out, msg)
		}
	}

	if len(out) == 0 && header.Grouping != nil {
		if t := textFromGrouping(header.Grouping); t != "" {
			msg := base
			msg.Role = RoleAssistant
			msg.Kind = "tool_call"
			msg.Text = t
			out = append(out, msg)
		}
	}
	return out
}

func toolFormerMessages(base Message, bubbleID string, tf *toolFormerData) []Message {
	var out []Message
	call := base
	call.ID = bubbleID + ":tool_call"
	call.Role = RoleAssistant
	call.Kind = "tool_call"
	call.ToolName = tf.Name
	call.ToolCallID = tf.ToolCallID
	args := tf.RawArgs
	if strings.TrimSpace(args) == "" {
		args = tf.Params
	}
	call.Input = jsonText(args)
	call.Text = strings.TrimSpace(args)
	out = append(out, call)

	result := strings.TrimSpace(tf.Result)
	var output json.RawMessage
	if result != "" {
		output = jsonText(result)
	} else if len(tf.AdditionalData) > 0 && string(tf.AdditionalData) != "null" {
		output = tf.AdditionalData
		result = string(tf.AdditionalData)
	}
	if result == "" && tf.Status != "error" && tf.Status != "failed" {
		return out
	}
	res := base
	res.ID = bubbleID + ":tool_result"
	res.Role = RoleTool
	res.Kind = "tool_result"
	res.ToolName = tf.Name
	res.ToolCallID = tf.ToolCallID
	res.Text = result
	res.Output = output
	res.IsError = tf.Status == "error" || tf.Status == "failed"
	out = append(out, res)
	return out
}

func kindForRole(role Role) string {
	switch role {
	case RoleUser:
		return "user_text"
	case RoleSystem:
		return "system"
	case RoleTool:
		return "tool_result"
	default:
		return "assistant_text"
	}
}

func thinkingText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var obj struct {
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		if strings.TrimSpace(obj.Text) != "" {
			return strings.TrimSpace(obj.Text)
		}
		return strings.TrimSpace(obj.Thinking)
	}
	return ""
}

func jsonText(s string) json.RawMessage {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if json.Valid([]byte(s)) {
		return json.RawMessage(s)
	}
	b, err := json.Marshal(s)
	if err != nil {
		return nil
	}
	return b
}

func roleFromType(t int) Role {
	switch t {
	case 1:
		return RoleUser
	case 2:
		return RoleAssistant
	default:
		return RoleSystem
	}
}

func textFromGrouping(g map[string]any) string {
	var parts []string
	if path, ok := g["toolDisplayPath"].(string); ok && path != "" {
		tool := "tool"
		if name, ok := g["toolFormerTool"].(string); ok && name != "" {
			tool = name
		} else if name, ok := g["readToolCall"].(string); ok && name != "" {
			tool = name
		}
		parts = append(parts, fmt.Sprintf("[%s: %s]", tool, path))
	}
	if tool, ok := g["toolCallCase"].(string); ok && tool != "" {
		parts = append(parts, "["+tool+"]")
	}
	return strings.Join(parts, " ")
}
