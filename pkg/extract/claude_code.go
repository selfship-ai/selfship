package extract

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/selfship-ai/selfship/pkg/storage"
)

// ClaudeCodeExtractor reads Claude Code JSONL transcripts into canonical blocks.
type ClaudeCodeExtractor struct{}

func (e *ClaudeCodeExtractor) Extract(sess *storage.Session, wm *storage.Watermark) (*Result, error) {
	if sess.TranscriptPath == "" {
		return &Result{Status: "ok"}, nil
	}

	msgs, lastTS, lineNum, fileSize, err := readClaudeFile(sess.TranscriptPath, sess.SessionID, "", wmOffset(wm))
	if err != nil {
		return nil, err
	}

	for _, side := range claudeSideFiles(sess.TranscriptPath, sess.SessionID) {
		sideMsgs, _, _, _, err := readClaudeFile(side, sess.SessionID, sess.SessionID, 0)
		if err != nil {
			continue
		}
		msgs = append(msgs, sideMsgs...)
	}

	return &Result{
		Messages: msgs,
		Status:   "ok",
		Watermark: storage.Watermark{
			Tool:               "claude_code",
			SessionID:          sess.SessionID,
			LastSyncedAt:       lastTS,
			TranscriptOffset:   lineNum,
			TranscriptFileSize: fileSize,
		},
	}, nil
}

func wmOffset(wm *storage.Watermark) int {
	if wm == nil {
		return 0
	}
	return wm.TranscriptOffset
}

func claudeSideFiles(transcript, sessionID string) []string {
	dir := filepath.Dir(transcript)
	patterns := []string{
		filepath.Join(dir, sessionID, "subagents", "*.jsonl"),
		filepath.Join(dir, "subagents", "*.jsonl"),
	}
	var out []string
	seen := map[string]bool{transcript: true}
	for _, p := range patterns {
		matches, _ := filepath.Glob(p)
		for _, m := range matches {
			if seen[m] {
				continue
			}
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}

type claudeLine struct {
	Type          string          `json:"type"`
	UUID          string          `json:"uuid"`
	Timestamp     string          `json:"timestamp"`
	Summary       string          `json:"summary"`
	ToolUseResult json.RawMessage `json:"toolUseResult"`
	Message       *struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func readClaudeFile(path, sessionID, parentID string, offset int) ([]storage.Message, string, int, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", 0, 0, err
	}
	defer f.Close()

	info, _ := f.Stat()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 1024*1024), 32*1024*1024)

	prefix := ""
	if parentID != "" {
		prefix = "sub:" + filepath.Base(path) + ":"
	}

	lineNum := 0
	var msgs []storage.Message
	var lastTS string
	for scanner.Scan() {
		lineNum++
		if parentID == "" && lineNum <= offset {
			continue
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var entry claudeLine
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		if entry.Timestamp != "" {
			lastTS = entry.Timestamp
		}
		idBase := entry.UUID
		if idBase == "" {
			idBase = strconv.Itoa(lineNum)
		}
		idBase = prefix + idBase
		msgs = append(msgs, claudeBlocks(sessionID, idBase, entry, line, parentID)...)
	}

	var fileSize int64
	if info != nil {
		fileSize = info.Size()
	}
	return msgs, lastTS, lineNum, fileSize, scanner.Err()
}

func claudeBlocks(sessionID, idBase string, entry claudeLine, rawLine, parentID string) []storage.Message {
	switch entry.Type {
	case "file-history-snapshot", "queue-operation", "attachment", "permission-mode", "custom-title", "agent-name", "progress":
		return nil
	}

	if entry.Message == nil {
		text := strings.TrimSpace(entry.Summary)
		if text == "" {
			return nil
		}
		return []storage.Message{newBlock("claude_code", sessionID, "jsonl", idBase+":system", entry.Timestamp, storage.BlockPayload{
			Kind:     storage.KindSystem,
			Text:     text,
			ParentID: parentID,
		}, rawLine)}
	}

	role := entry.Message.Role
	var blocks []claudeBlock
	content := entry.Message.Content
	if len(content) == 0 || string(content) == "null" {
		return nil
	}
	if content[0] == '"' {
		var s string
		if err := json.Unmarshal(content, &s); err == nil && strings.TrimSpace(s) != "" {
			kind := storage.KindAssistantText
			if role == "user" {
				kind = storage.KindUserText
			} else if role == "system" {
				kind = storage.KindSystem
			}
			return []storage.Message{newBlock("claude_code", sessionID, "jsonl", idBase+":"+kind, entry.Timestamp, storage.BlockPayload{
				Kind: kind, Text: strings.TrimSpace(s), ParentID: parentID,
			}, rawLine)}
		}
	}
	if err := json.Unmarshal(content, &blocks); err != nil {
		return nil
	}

	var out []storage.Message
	for i, b := range blocks {
		id := idBase + ":" + strconv.Itoa(i)
		switch b.Type {
		case "text":
			text := strings.TrimSpace(b.Text)
			if text == "" {
				continue
			}
			kind := storage.KindAssistantText
			if role == "user" {
				kind = storage.KindUserText
			} else if role != "assistant" && role != "" {
				kind = storage.KindSystem
			}
			out = append(out, newBlock("claude_code", sessionID, "jsonl", id+":"+kind, entry.Timestamp, storage.BlockPayload{
				Kind: kind, Text: text, ParentID: parentID,
			}, rawLine))
		case "thinking":
			text := strings.TrimSpace(b.Thinking)
			if text == "" {
				text = strings.TrimSpace(b.Text)
			}
			if text == "" {
				continue
			}
			out = append(out, newBlock("claude_code", sessionID, "jsonl", id+":thinking", entry.Timestamp, storage.BlockPayload{
				Kind: storage.KindThinking, Text: text, ParentID: parentID,
			}, rawLine))
		case "redacted_thinking":
			out = append(out, newBlock("claude_code", sessionID, "jsonl", id+":thinking", entry.Timestamp, storage.BlockPayload{
				Kind: storage.KindThinking, Text: "[redacted]", ParentID: parentID,
			}, rawLine))
		case "tool_use":
			out = append(out, newBlock("claude_code", sessionID, "jsonl", id+":tool_call", entry.Timestamp, storage.BlockPayload{
				Kind:       storage.KindToolCall,
				ToolName:   b.Name,
				ToolCallID: b.ID,
				Input:      jsonValue(b.Input, ""),
				ParentID:   parentID,
			}, rawLine))
		case "tool_result":
			text := flattenContent(b.Content)
			out = append(out, newBlock("claude_code", sessionID, "jsonl", id+":tool_result", entry.Timestamp, storage.BlockPayload{
				Kind:       storage.KindToolResult,
				ToolCallID: b.ToolUseID,
				Text:       text,
				IsError:    b.IsError,
				Output:     jsonValue(b.Content, text),
				ParentID:   parentID,
			}, rawLine))
		}
	}
	return out
}
