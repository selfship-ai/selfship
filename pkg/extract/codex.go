package extract

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/selfship-ai/selfship/pkg/storage"
)

// CodexExtractor reads Codex rollout JSONL into canonical blocks.
type CodexExtractor struct{}

func (e *CodexExtractor) Extract(sess *storage.Session, wm *storage.Watermark) (*Result, error) {
	path := sess.TranscriptPath
	if path == "" {
		path = findCodexRollout(sess.SessionID)
	}
	if path == "" {
		return &Result{Status: "ok"}, nil
	}

	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Result{Status: "ok"}, nil
		}
		return nil, err
	}
	defer f.Close()
	info, _ := f.Stat()

	offset := 0
	if wm != nil {
		offset = wm.TranscriptOffset
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 1024*1024), 32*1024*1024)

	lineNum := 0
	var msgs []storage.Message
	var lastTS string
	for scanner.Scan() {
		lineNum++
		if lineNum <= offset {
			continue
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var env struct {
			Timestamp string          `json:"timestamp"`
			Type      string          `json:"type"`
			Payload   json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			continue
		}
		if env.Timestamp != "" {
			lastTS = env.Timestamp
		}
		if env.Type != "response_item" {
			continue
		}
		msgs = append(msgs, codexResponseItem(sess.SessionID, lineNum, env.Timestamp, env.Payload, line)...)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	var fileSize int64
	if info != nil {
		fileSize = info.Size()
	}
	return &Result{
		Messages: msgs,
		Status:   "ok",
		Watermark: storage.Watermark{
			Tool:               "codex",
			SessionID:          sess.SessionID,
			LastSyncedAt:       lastTS,
			TranscriptOffset:   lineNum,
			TranscriptFileSize: fileSize,
		},
	}, nil
}

func codexResponseItem(sessionID string, lineNum int, ts string, payload json.RawMessage, raw string) []storage.Message {
	var item struct {
		Type             string          `json:"type"`
		Role             string          `json:"role"`
		Name             string          `json:"name"`
		CallID           string          `json:"call_id"`
		Arguments        json.RawMessage `json:"arguments"`
		Output           json.RawMessage `json:"output"`
		Content          json.RawMessage `json:"content"`
		Summary          json.RawMessage `json:"summary"`
		EncryptedContent string          `json:"encrypted_content"`
	}
	if err := json.Unmarshal(payload, &item); err != nil {
		return nil
	}
	id := "codex:" + itoa(lineNum)
	switch item.Type {
	case "message":
		text := flattenContent(item.Content)
		if text == "" {
			return nil
		}
		kind := storage.KindAssistantText
		switch item.Role {
		case "user":
			kind = storage.KindUserText
		case "developer", "system":
			kind = storage.KindSystem
		}
		return []storage.Message{newBlock("codex", sessionID, "jsonl", id+":"+kind, ts, storage.BlockPayload{
			Kind: kind, Text: text,
		}, raw)}
	case "function_call", "custom_tool_call", "tool_search_call":
		return []storage.Message{newBlock("codex", sessionID, "jsonl", id+":tool_call", ts, storage.BlockPayload{
			Kind:       storage.KindToolCall,
			ToolName:   item.Name,
			ToolCallID: item.CallID,
			Input:      unwrapJSON(item.Arguments),
			Text:       flattenContent(item.Arguments),
		}, raw)}
	case "function_call_output", "tool_search_output":
		text := flattenContent(item.Output)
		return []storage.Message{newBlock("codex", sessionID, "jsonl", id+":tool_result", ts, storage.BlockPayload{
			Kind:       storage.KindToolResult,
			ToolCallID: item.CallID,
			Text:       text,
			Output:     jsonValue(item.Output, text),
		}, raw)}
	case "reasoning":
		text := flattenContent(item.Summary)
		if text == "" {
			text = flattenContent(item.Content)
		}
		encrypted := false
		if text == "" && item.EncryptedContent != "" {
			text = "[encrypted]"
			encrypted = true
		}
		if text == "" {
			return nil
		}
		return []storage.Message{newBlock("codex", sessionID, "jsonl", id+":thinking", ts, storage.BlockPayload{
			Kind: storage.KindThinking, Text: text, Encrypted: encrypted,
		}, raw)}
	default:
		return nil
	}
}

func unwrapJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return jsonValue(nil, s)
	}
	if json.Valid(raw) {
		return raw
	}
	return nil
}

func findCodexRollout(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		home = filepath.Join(user, ".codex")
	}
	matches, _ := filepath.Glob(filepath.Join(home, "sessions", "*", "*", "*", "rollout-*.jsonl"))
	for _, m := range matches {
		if strings.Contains(filepath.Base(m), sessionID) {
			return m
		}
	}
	return ""
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [16]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
