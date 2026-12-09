package extract

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/selfship-ai/selfship/pkg/storage"
	_ "modernc.org/sqlite"
)

// GooseExtractor reads Goose sessions.db content blocks.
type GooseExtractor struct{}

func (e *GooseExtractor) Extract(sess *storage.Session, wm *storage.Watermark) (*Result, error) {
	if sess.SessionID == "" {
		return &Result{Status: "ok"}, nil
	}
	dbPath := gooseDBPath()
	if dbPath == "" {
		return &Result{Status: "ok"}, nil
	}
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=ro", dbPath))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("goose extract: ping: %w", err)
	}

	cols, err := tableColumns(db, "messages")
	if err != nil {
		return nil, err
	}
	contentCol := "content_json"
	if !cols[contentCol] {
		if cols["content"] {
			contentCol = "content"
		} else {
			return nil, fmt.Errorf("goose extract: messages has no content column")
		}
	}
	tsCol := "created_timestamp"
	if !cols[tsCol] {
		if cols["timestamp"] {
			tsCol = "timestamp"
		} else {
			tsCol = ""
		}
	}
	idCol := "id"
	q := `SELECT ` + idCol + `, role, ` + contentCol
	if tsCol != "" {
		q += `, ` + tsCol
	}
	q += ` FROM messages WHERE session_id = ? ORDER BY ` + idCol + ` ASC`

	rows, err := db.Query(q, sess.SessionID)
	if err != nil {
		return nil, fmt.Errorf("goose extract: query: %w", err)
	}
	defer rows.Close()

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
	for rows.Next() {
		var id int64
		var role string
		var content sql.NullString
		var ts any
		var err error
		if tsCol != "" {
			err = rows.Scan(&id, &role, &content, &ts)
		} else {
			err = rows.Scan(&id, &role, &content)
		}
		if err != nil {
			return nil, err
		}
		idStr := strconv.FormatInt(id, 10)
		if seen[idStr] {
			continue
		}
		created := ""
		if ts != nil {
			created = fmt.Sprint(ts)
		}
		msgs = append(msgs, gooseBlocks(sess.SessionID, idStr, role, content.String, created)...)
		seenOrder = append(seenOrder, idStr)
		lastTS = created
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &Result{
		Messages: msgs,
		Status:   "ok",
		Watermark: storage.Watermark{
			Tool: "goose", SessionID: sess.SessionID, LastSyncedAt: lastTS,
			SeenIDs: storage.EncodeSeenIDs(seenOrder),
		},
	}, nil
}

func gooseBlocks(sessionID, id, role, content, created string) []storage.Message {
	var blocks []map[string]any
	if err := json.Unmarshal([]byte(content), &blocks); err != nil {
		text := strings.TrimSpace(content)
		if text == "" {
			return nil
		}
		kind := storage.KindAssistantText
		if role == "user" {
			kind = storage.KindUserText
		}
		return []storage.Message{newBlock("goose", sessionID, "sqlite", id+":"+kind, created, storage.BlockPayload{
			Kind: kind, Text: text,
		}, content)}
	}
	var out []storage.Message
	for i, b := range blocks {
		bid := id + ":" + strconv.Itoa(i)
		typ, _ := b["type"].(string)
		switch typ {
		case "text":
			text := strings.TrimSpace(strAny(b["text"]))
			if text == "" {
				continue
			}
			kind := storage.KindAssistantText
			if role == "user" {
				kind = storage.KindUserText
			}
			out = append(out, newBlock("goose", sessionID, "sqlite", bid+":"+kind, created, storage.BlockPayload{
				Kind: kind, Text: text,
			}, b))
		case "thinking":
			text := strings.TrimSpace(strAny(b["thinking"]))
			if text == "" {
				text = strings.TrimSpace(strAny(b["text"]))
			}
			if text == "" {
				continue
			}
			out = append(out, newBlock("goose", sessionID, "sqlite", bid+":thinking", created, storage.BlockPayload{
				Kind: storage.KindThinking, Text: text,
			}, b))
		case "redactedThinking":
			out = append(out, newBlock("goose", sessionID, "sqlite", bid+":thinking", created, storage.BlockPayload{
				Kind: storage.KindThinking, Text: "[redacted]",
			}, b))
		case "toolRequest":
			name, callID, args := gooseToolCall(b)
			out = append(out, newBlock("goose", sessionID, "sqlite", bid+":tool_call", created, storage.BlockPayload{
				Kind: storage.KindToolCall, ToolName: name, ToolCallID: callID, Input: args,
			}, b))
		case "toolResponse":
			name, callID, text, isErr, output := gooseToolResult(b)
			out = append(out, newBlock("goose", sessionID, "sqlite", bid+":tool_result", created, storage.BlockPayload{
				Kind: storage.KindToolResult, ToolName: name, ToolCallID: callID, Text: text, IsError: isErr, Output: output,
			}, b))
		case "image":
			mime := strAny(b["mimeType"])
			text := "[image]"
			if mime != "" {
				text = "[image " + mime + "]"
			}
			out = append(out, newBlock("goose", sessionID, "sqlite", bid+":system", created, storage.BlockPayload{
				Kind: storage.KindSystem, Text: text,
			}, map[string]any{"type": "image", "mimeType": mime}))
		}
	}
	return out
}

func gooseToolCall(b map[string]any) (name, id string, args json.RawMessage) {
	id = strAny(b["id"])
	call := b["toolCall"]
	if m, ok := call.(map[string]any); ok {
		if v, ok := m["value"].(map[string]any); ok {
			m = v
		}
		name = strAny(m["name"])
		args = argsField(m["arguments"])
	}
	return name, id, args
}

func gooseToolResult(b map[string]any) (name, id, text string, isErr bool, output json.RawMessage) {
	id = strAny(b["id"])
	res := b["toolResult"]
	m, ok := res.(map[string]any)
	if !ok {
		return "", id, flattenContent(mustJSON(res)), false, mustJSON(res)
	}
	if v, ok := m["value"].(map[string]any); ok {
		m = v
	}
	if status, _ := m["status"].(string); status == "error" {
		isErr = true
		text = strAny(m["error"])
	}
	if v, ok := m["isError"].(bool); ok && v {
		isErr = true
	}
	if text == "" {
		text = flattenContent(mustJSON(m["content"]))
	}
	output = mustJSON(m)
	return name, id, text, isErr, output
}

func gooseDBPath() string {
	if p := os.Getenv("GOOSE_SESSIONS_DB"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	candidates := []string{
		filepath.Join(home, ".local", "share", "goose", "sessions", "sessions.db"),
		filepath.Join(home, "Library", "Application Support", "Block", "goose", "sessions", "sessions.db"),
		filepath.Join(home, ".config", "goose", "sessions", "sessions.db"),
	}
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		candidates = append([]string{filepath.Join(xdg, "goose", "sessions", "sessions.db")}, candidates...)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func strAny(v any) string {
	s, _ := v.(string)
	return s
}

func mustJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}
