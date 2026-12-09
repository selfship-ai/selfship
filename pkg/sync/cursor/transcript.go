package cursor

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// TranscriptFileState tracks read progress for a JSONL transcript.
type TranscriptFileState struct {
	Path       string `json:"path"`
	LineOffset int    `json:"lineOffset"`
	FileSize   int64  `json:"fileSize"`
}

type transcriptLine struct {
	Role    string `json:"role"`
	Type    string `json:"type"`
	Message *struct {
		Content []struct {
			Type     string          `json:"type"`
			Text     string          `json:"text"`
			Thinking string          `json:"thinking"`
			Name     string          `json:"name"`
			ID       string          `json:"id"`
			Input    json.RawMessage `json:"input"`
		} `json:"content"`
	} `json:"message"`
}

// ReadTranscript reads new lines from a composer transcript JSONL file.
func ReadTranscript(path string, state *TranscriptFileState, opts FetchOptions) ([]Message, *TranscriptFileState, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, state, nil
		}
		return nil, state, err
	}

	if state == nil {
		state = &TranscriptFileState{Path: path}
	}
	if state.Path == "" {
		state.Path = path
	}

	// File was truncated or replaced — reset offset.
	if info.Size() < state.FileSize {
		state.LineOffset = 0
	}
	// No growth and we've read it all.
	if info.Size() == state.FileSize && state.LineOffset > 0 {
		return nil, state, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, state, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 1024*1024), 10*1024*1024)

	lineNum := 0
	var messages []Message
	for scanner.Scan() {
		lineNum++
		if lineNum <= state.LineOffset {
			continue
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		blocks, err := parseTranscriptBlocks(line, lineNum)
		if err != nil {
			return nil, state, err
		}
		for _, msg := range blocks {
			if !opts.Since.IsZero() && !msg.CreatedAt.IsZero() && msg.CreatedAt.Before(opts.Since) {
				continue
			}
			if !opts.Until.IsZero() && !msg.CreatedAt.IsZero() && msg.CreatedAt.After(opts.Until) {
				continue
			}
			messages = append(messages, msg)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, state, fmt.Errorf("cursor transcript: scan %s: %w", path, err)
	}

	state.LineOffset = lineNum
	state.FileSize = info.Size()
	return messages, state, nil
}

func parseTranscriptLine(line string, lineNum int) (Message, bool, error) {
	blocks, err := parseTranscriptBlocks(line, lineNum)
	if err != nil || len(blocks) == 0 {
		return Message{}, false, err
	}
	return blocks[0], true, nil
}

func parseTranscriptBlocks(line string, lineNum int) ([]Message, error) {
	var doc transcriptLine
	if err := json.Unmarshal([]byte(line), &doc); err != nil {
		return nil, fmt.Errorf("cursor transcript: line %d: %w", lineNum, err)
	}
	if doc.Type == "turn_ended" || doc.Role == "" || doc.Message == nil {
		return nil, nil
	}

	role := Role(doc.Role)
	if role != RoleUser && role != RoleAssistant && role != RoleTool {
		role = RoleSystem
	}

	var out []Message
	for i, c := range doc.Message.Content {
		id := fmt.Sprintf("transcript-line-%d-%d", lineNum, i)
		switch c.Type {
		case "text":
			text := strings.TrimSpace(c.Text)
			if text == "" {
				continue
			}
			kind := "assistant_text"
			switch role {
			case RoleUser:
				kind = "user_text"
			case RoleSystem:
				kind = "system"
			}
			out = append(out, Message{ID: id, Role: role, Kind: kind, Text: text, Source: "transcript"})
		case "thinking":
			text := strings.TrimSpace(c.Thinking)
			if text == "" {
				text = strings.TrimSpace(c.Text)
			}
			if text == "" {
				continue
			}
			out = append(out, Message{ID: id, Role: RoleAssistant, Kind: "thinking", Text: text, Source: "transcript"})
		case "tool_use":
			callID := c.ID
			if callID == "" {
				callID = id
			}
			out = append(out, Message{
				ID: id, Role: RoleAssistant, Kind: "tool_call",
				ToolName: c.Name, ToolCallID: callID, Input: c.Input,
				Text: strings.TrimSpace(string(c.Input)), Source: "transcript",
			})
		case "tool_result":
			text := strings.TrimSpace(c.Text)
			out = append(out, Message{
				ID: id, Role: RoleTool, Kind: "tool_result",
				ToolCallID: c.ID, Text: text, Source: "transcript",
			})
		}
	}
	return out, nil
}

// FindTranscriptPath locates the JSONL transcript for a composer in a workspace.
func FindTranscriptPath(paths Paths, workspacePath, composerID string) string {
	dir := paths.AgentTranscriptsDir(workspacePath)
	candidates := []string{
		filepath.Join(dir, composerID, composerID+".jsonl"),
	}
	matches, _ := filepath.Glob(filepath.Join(dir, composerID, "*.jsonl"))
	candidates = append(candidates, matches...)

	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// ListTranscriptFiles returns all JSONL transcript files for a workspace.
func ListTranscriptFiles(paths Paths, workspacePath string) ([]string, error) {
	dir := paths.AgentTranscriptsDir(workspacePath)
	return filepath.Glob(filepath.Join(dir, "*", "*.jsonl"))
}

// ComposerIDFromTranscriptPath extracts composer ID from transcript path.
func ComposerIDFromTranscriptPath(path string) string {
	base := filepath.Base(path)
	return strings.TrimSuffix(base, filepath.Ext(base))
}
