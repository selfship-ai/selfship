package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/selfship-ai/selfship/pkg/storage"
)

// OpenHandsExtractor reads OpenHands event JSON files.
type OpenHandsExtractor struct{}

func (e *OpenHandsExtractor) Extract(sess *storage.Session, wm *storage.Watermark) (*Result, error) {
	if sess.SessionID == "" {
		return &Result{Status: "ok"}, nil
	}
	dir := openHandsEventsDir(sess)
	if dir == "" {
		return &Result{Status: "ok"}, nil
	}
	matches, err := filepath.Glob(filepath.Join(dir, "event-*.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(matches)

	seen := map[string]bool{}
	var seenOrder []string
	if wm != nil {
		seenOrder = storage.SeenIDs(wm.SeenIDs)
		for _, id := range seenOrder {
			seen[id] = true
		}
	}

	var msgs []storage.Message
	var lastTS string
	for _, path := range matches {
		name := filepath.Base(path)
		if seen[name] {
			continue
		}
		body, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		blocks, ts := openHandsEvent(sess.SessionID, name, body)
		msgs = append(msgs, blocks...)
		if ts != "" {
			lastTS = ts
		}
		seenOrder = append(seenOrder, name)
	}
	return &Result{
		Messages: msgs,
		Status:   "ok",
		Watermark: storage.Watermark{
			Tool: "openhands", SessionID: sess.SessionID, LastSyncedAt: lastTS,
			SeenIDs: storage.EncodeSeenIDs(seenOrder),
		},
	}, nil
}

func openHandsEventsDir(sess *storage.Session) string {
	if sess.TranscriptPath != "" {
		if st, err := os.Stat(sess.TranscriptPath); err == nil && st.IsDir() {
			if _, err := os.Stat(filepath.Join(sess.TranscriptPath, "events")); err == nil {
				return filepath.Join(sess.TranscriptPath, "events")
			}
			return sess.TranscriptPath
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	base := os.Getenv("OPENHANDS_HOME")
	if base == "" {
		base = filepath.Join(home, ".openhands")
	}
	dir := filepath.Join(base, "conversations", sess.SessionID, "events")
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		return dir
	}
	return ""
}

func openHandsEvent(sessionID, name string, body []byte) ([]storage.Message, string) {
	var ev struct {
		Kind             string          `json:"kind"`
		Timestamp        string          `json:"timestamp"`
		Source           string          `json:"source"`
		ToolName         string          `json:"tool_name"`
		ToolCallID       string          `json:"tool_call_id"`
		Thought          json.RawMessage `json:"thought"`
		ThinkingBlocks   json.RawMessage `json:"thinking_blocks"`
		ReasoningContent string          `json:"reasoning_content"`
		ToolCall         json.RawMessage `json:"tool_call"`
		Content          json.RawMessage `json:"content"`
		LLMMessage       json.RawMessage `json:"llm_message"`
		Observation      json.RawMessage `json:"observation"`
		Error            string          `json:"error"`
		Summary          string          `json:"summary"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return nil, ""
	}
	kind := ev.Kind
	id := strings.TrimSuffix(name, ".json")
	var out []storage.Message

	switch {
	case strings.Contains(kind, "ActionEvent"):
		if text := strings.TrimSpace(ev.ReasoningContent); text != "" {
			out = append(out, newBlock("openhands", sessionID, "json", id+":thinking", ev.Timestamp, storage.BlockPayload{
				Kind: storage.KindThinking, Text: text,
			}, body))
		} else if text := flattenContent(ev.ThinkingBlocks); text != "" {
			out = append(out, newBlock("openhands", sessionID, "json", id+":thinking", ev.Timestamp, storage.BlockPayload{
				Kind: storage.KindThinking, Text: text,
			}, body))
		}
		if text := flattenContent(ev.Thought); text != "" {
			out = append(out, newBlock("openhands", sessionID, "json", id+":assistant_text", ev.Timestamp, storage.BlockPayload{
				Kind: storage.KindAssistantText, Text: text,
			}, body))
		}
		input := ev.ToolCall
		out = append(out, newBlock("openhands", sessionID, "json", id+":tool_call", ev.Timestamp, storage.BlockPayload{
			Kind: storage.KindToolCall, ToolName: ev.ToolName, ToolCallID: ev.ToolCallID, Input: input,
		}, body))
	case strings.Contains(kind, "MessageEvent"):
		text := flattenContent(ev.LLMMessage)
		if text == "" {
			text = flattenContent(ev.Content)
		}
		if text == "" {
			return nil, ev.Timestamp
		}
		k := storage.KindAssistantText
		if ev.Source == "user" {
			k = storage.KindUserText
		} else if ev.Source == "environment" {
			k = storage.KindSystem
		}
		out = append(out, newBlock("openhands", sessionID, "json", id+":"+k, ev.Timestamp, storage.BlockPayload{
			Kind: k, Text: text,
		}, body))
		if t := strings.TrimSpace(ev.ReasoningContent); t != "" {
			out = append(out, newBlock("openhands", sessionID, "json", id+":thinking", ev.Timestamp, storage.BlockPayload{
				Kind: storage.KindThinking, Text: t,
			}, body))
		}
	case strings.Contains(kind, "ObservationEvent"), strings.Contains(kind, "UserRejectObservation"), strings.Contains(kind, "AgentErrorEvent"):
		text := flattenContent(ev.Observation)
		if text == "" {
			text = flattenContent(ev.Content)
		}
		if text == "" {
			text = strings.TrimSpace(ev.Error)
		}
		isErr := strings.Contains(kind, "Error") || strings.Contains(kind, "Reject")
		out = append(out, newBlock("openhands", sessionID, "json", id+":tool_result", ev.Timestamp, storage.BlockPayload{
			Kind: storage.KindToolResult, ToolName: ev.ToolName, ToolCallID: ev.ToolCallID,
			Text: text, IsError: isErr, Output: jsonValue(ev.Observation, text),
		}, body))
	case strings.Contains(kind, "SystemPromptEvent"):
		text := flattenContent(ev.Content)
		if text == "" {
			return nil, ev.Timestamp
		}
		out = append(out, newBlock("openhands", sessionID, "json", id+":system", ev.Timestamp, storage.BlockPayload{
			Kind: storage.KindSystem, Text: text,
		}, body))
	case strings.Contains(kind, "CondensationSummaryEvent"):
		text := strings.TrimSpace(ev.Summary)
		if text == "" {
			text = flattenContent(ev.Content)
		}
		if text == "" {
			return nil, ev.Timestamp
		}
		out = append(out, newBlock("openhands", sessionID, "json", id+":system", ev.Timestamp, storage.BlockPayload{
			Kind: storage.KindSystem, Text: text,
		}, body))
	}
	return out, ev.Timestamp
}
