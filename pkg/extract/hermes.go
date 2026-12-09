package extract

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/pkg/hermes"
	"github.com/selfship-ai/selfship/pkg/storage"
	_ "modernc.org/sqlite"
)

// HermesExtractor reads Hermes chat messages from ~/.hermes/state.db.
type HermesExtractor struct{}

func (e *HermesExtractor) Extract(sess *storage.Session, wm *storage.Watermark) (*Result, error) {
	if sess.SessionID == "" {
		return &Result{Status: "ok"}, nil
	}

	dbPath := hermesDBPath(sess)
	dsn := fmt.Sprintf("file:%s?mode=ro", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("hermes extract: open db: %w", err)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("hermes extract: ping db: %w", err)
	}

	cols, err := tableColumns(db, "messages")
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	var seenOrder []string
	if wm != nil && wm.SeenIDs != "" {
		seenOrder = storage.SeenIDs(wm.SeenIDs)
		for _, id := range seenOrder {
			seen[id] = true
		}
	}

	selectCols := []string{"id", "role", "content", "timestamp"}
	for _, c := range []string{"tool_call_id", "tool_calls", "tool_name", "reasoning", "reasoning_content", "active"} {
		if cols[c] {
			selectCols = append(selectCols, c)
		}
	}
	q := `SELECT ` + strings.Join(selectCols, ", ") + ` FROM messages WHERE session_id = ?`
	if cols["active"] {
		q += ` AND active = 1`
	}
	q += ` ORDER BY id ASC`

	rows, err := db.Query(q, sess.SessionID)
	if err != nil {
		return nil, fmt.Errorf("hermes extract: query messages: %w", err)
	}
	defer rows.Close()

	var msgs []storage.Message
	var lastTS string
	for rows.Next() {
		row, err := scanHermes(rows, selectCols)
		if err != nil {
			return nil, err
		}
		idStr := strconv.FormatInt(row.id, 10)
		if seen[idStr] {
			continue
		}
		createdAt := unixFloatToRFC3339(row.ts)
		msgs = append(msgs, hermesBlocks(sess.SessionID, idStr, createdAt, row)...)
		seen[idStr] = true
		seenOrder = append(seenOrder, idStr)
		lastTS = createdAt
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("hermes extract: iterate messages: %w", err)
	}

	return &Result{
		Messages: msgs,
		Status:   "ok",
		Watermark: storage.Watermark{
			Tool:         "hermes",
			SessionID:    sess.SessionID,
			LastSyncedAt: lastTS,
			SeenIDs:      storage.EncodeSeenIDs(seenOrder),
		},
	}, nil
}

type hermesRow struct {
	id               int64
	role             string
	content          string
	ts               float64
	toolCallID       string
	toolCalls        string
	toolName         string
	reasoning        string
	reasoningContent string
}

func scanHermes(rows *sql.Rows, cols []string) (hermesRow, error) {
	var row hermesRow
	dest := make([]any, len(cols))
	var active sql.NullInt64
	holders := map[string]any{
		"id":                &row.id,
		"role":              &row.role,
		"content":           &sql.NullString{},
		"timestamp":         &row.ts,
		"tool_call_id":      &sql.NullString{},
		"tool_calls":        &sql.NullString{},
		"tool_name":         &sql.NullString{},
		"reasoning":         &sql.NullString{},
		"reasoning_content": &sql.NullString{},
		"active":            &active,
	}
	for i, c := range cols {
		h, ok := holders[c]
		if !ok {
			var discard any
			dest[i] = &discard
			continue
		}
		dest[i] = h
	}
	if err := rows.Scan(dest...); err != nil {
		return row, fmt.Errorf("hermes extract: scan message: %w", err)
	}
	row.content = nullString(holders["content"])
	row.toolCallID = nullString(holders["tool_call_id"])
	row.toolCalls = nullString(holders["tool_calls"])
	row.toolName = nullString(holders["tool_name"])
	row.reasoning = nullString(holders["reasoning"])
	row.reasoningContent = nullString(holders["reasoning_content"])
	return row, nil
}

func nullString(v any) string {
	ns, ok := v.(*sql.NullString)
	if !ok || ns == nil || !ns.Valid {
		return ""
	}
	return ns.String
}

func hermesBlocks(sessionID, id, created string, row hermesRow) []storage.Message {
	var out []storage.Message
	raw := map[string]any{"id": row.id, "role": row.role}

	think := strings.TrimSpace(row.reasoning)
	if think == "" {
		think = strings.TrimSpace(row.reasoningContent)
	}
	if think != "" {
		out = append(out, newBlock("hermes", sessionID, "sqlite", id+":thinking", created, storage.BlockPayload{
			Kind: storage.KindThinking, Text: think,
		}, raw))
	}

	content := strings.TrimSpace(row.content)
	switch row.role {
	case "tool":
		out = append(out, newBlock("hermes", sessionID, "sqlite", id+":tool_result", created, storage.BlockPayload{
			Kind:       storage.KindToolResult,
			ToolName:   row.toolName,
			ToolCallID: row.toolCallID,
			Text:       content,
			Output:     jsonValue(nil, content),
		}, raw))
	case "user", "assistant", "system":
		if content != "" {
			kind := storage.KindAssistantText
			switch row.role {
			case "user":
				kind = storage.KindUserText
			case "system":
				kind = storage.KindSystem
			}
			out = append(out, newBlock("hermes", sessionID, "sqlite", id+":"+kind, created, storage.BlockPayload{
				Kind: kind, Text: content,
			}, raw))
		}
	default:
		if content != "" {
			out = append(out, newBlock("hermes", sessionID, "sqlite", id+":system", created, storage.BlockPayload{
				Kind: storage.KindSystem, Text: content,
			}, raw))
		}
	}

	for i, call := range parseHermesToolCalls(row.toolCalls) {
		out = append(out, newBlock("hermes", sessionID, "sqlite", id+":tool_call:"+strconv.Itoa(i), created, storage.BlockPayload{
			Kind:       storage.KindToolCall,
			ToolName:   call.name,
			ToolCallID: call.id,
			Input:      call.args,
		}, raw))
	}
	return out
}

type hermesCall struct {
	id   string
	name string
	args json.RawMessage
}

func parseHermesToolCalls(raw string) []hermesCall {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return nil
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil
	}
	var out []hermesCall
	for _, item := range items {
		call := hermesCall{id: strField(item, "id"), name: strField(item, "name")}
		if fn, ok := item["function"].(map[string]any); ok {
			if call.name == "" {
				call.name = strField(fn, "name")
			}
			call.args = argsField(fn["arguments"])
		}
		if call.args == nil {
			call.args = argsField(item["arguments"])
		}
		if call.args == nil {
			call.args = argsField(item["input"])
		}
		if call.id == "" && call.name == "" && len(call.args) == 0 {
			continue
		}
		out = append(out, call)
	}
	return out
}

func strField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if ok {
		return s
	}
	return fmt.Sprint(v)
}

func argsField(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	switch t := v.(type) {
	case string:
		return jsonValue(nil, t)
	default:
		b, err := json.Marshal(t)
		if err != nil {
			return nil
		}
		return b
	}
}

func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, fmt.Errorf("hermes extract: pragma %s: %w", table, err)
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

// hermesDBPath opens the profile database this session was captured from.
// A stored transcript path wins. Otherwise the session id is looked up across
// every ready profile, then HERMES_HOME, then ~/.hermes.
func hermesDBPath(sess *storage.Session) string {
	if sess != nil {
		if p := existingStateDB(sess.TranscriptPath); p != "" && hermes.SessionInDB(p, sess.SessionID) {
			return p
		}
		if p := hermes.FindSessionDB(hermes.DefaultRoot(), sess.SessionID); p != "" {
			return p
		}
		if p := existingStateDB(sess.TranscriptPath); p != "" {
			return p
		}
	}
	if p := existingStateDB(hermesHome()); p != "" && (sess == nil || sess.SessionID == "" || hermes.SessionInDB(p, sess.SessionID)) {
		return p
	}
	if env := os.Getenv("HERMES_HOME"); env != "" {
		if p := existingStateDB(env); p != "" {
			return p
		}
	}
	return filepath.Join(hermesHome(), "state.db")
}

func existingStateDB(path string) string {
	if path == "" {
		return ""
	}
	if strings.HasSuffix(path, "state.db") {
		if st, err := os.Stat(path); err == nil && !st.IsDir() {
			return path
		}
		return ""
	}
	candidate := filepath.Join(path, "state.db")
	if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
		return candidate
	}
	return ""
}

func hermesHome() string {
	if h := os.Getenv("HERMES_HOME"); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".hermes")
}

func unixFloatToRFC3339(ts float64) string {
	if ts <= 0 {
		return ""
	}
	sec := int64(ts)
	nsec := int64((ts - float64(sec)) * 1e9)
	return time.Unix(sec, nsec).UTC().Format(time.RFC3339)
}
