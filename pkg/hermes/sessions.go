package hermes

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/pkg/storage"
	_ "modernc.org/sqlite"
)

// SourceSession is one chat row in a profile's state.db.
type SourceSession struct {
	ID        string
	Title     string
	CWD       string
	Model     string
	StartedAt string
	Ended     bool
}

// ToStorage builds the Selfship session row for this chat.
// TranscriptPath is that profile's state.db, which is what the extractor opens.
func (s SourceSession) ToStorage(h Home) storage.Session {
	status := "open"
	if s.Ended {
		status = "completed"
	}
	meta, _ := json.Marshal(map[string]any{
		"profile":     h.Name,
		"hermes_home": h.Path,
		"title":       s.Title,
		"source":      "sweep",
	})
	return storage.Session{
		Tool:           "hermes",
		SessionID:      s.ID,
		Workspace:      s.CWD,
		TranscriptPath: h.StateDB,
		Model:          s.Model,
		Status:         status,
		HookEvent:      "sweep",
		CreatedAt:      s.StartedAt,
		RawMetadata:    string(meta),
	}
}

// ListSessions returns chats in stateDB that have at least one message.
func ListSessions(stateDB string) ([]SourceSession, error) {
	db, err := sql.Open("sqlite", "file:"+stateDB+"?mode=ro")
	if err != nil {
		return nil, fmt.Errorf("hermes: open %s: %w", stateDB, err)
	}
	defer db.Close()

	msgCols, err := columns(db, "messages")
	if err != nil || !msgCols["session_id"] {
		return nil, fmt.Errorf("hermes: messages table in %s: %w", stateDB, err)
	}
	rows, err := db.Query(`SELECT DISTINCT session_id FROM messages WHERE session_id IS NOT NULL AND session_id != ''`)
	if err != nil {
		return nil, fmt.Errorf("hermes: list session ids: %w", err)
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	sessCols, _ := columns(db, "sessions")
	var out []SourceSession
	for _, id := range ids {
		src := SourceSession{ID: id}
		fillSession(&src, db, sessCols)
		out = append(out, src)
	}
	return out, nil
}

func fillSession(src *SourceSession, db *sql.DB, cols map[string]bool) {
	if !cols["id"] {
		return
	}
	selectCols := []string{"id"}
	for _, c := range []string{"title", "cwd", "model", "started_at", "ended_at"} {
		if cols[c] {
			selectCols = append(selectCols, c)
		}
	}
	q := `SELECT ` + strings.Join(selectCols, ", ") + ` FROM sessions WHERE id = ?`
	row := db.QueryRow(q, src.ID)
	dest := make([]any, len(selectCols))
	var id string
	var title, cwd, model sql.NullString
	var started, ended sql.NullFloat64
	for i, c := range selectCols {
		switch c {
		case "id":
			dest[i] = &id
		case "title":
			dest[i] = &title
		case "cwd":
			dest[i] = &cwd
		case "model":
			dest[i] = &model
		case "started_at":
			dest[i] = &started
		case "ended_at":
			dest[i] = &ended
		default:
			var discard any
			dest[i] = &discard
		}
	}
	if err := row.Scan(dest...); err != nil {
		return
	}
	src.Title = title.String
	src.CWD = cwd.String
	src.Model = model.String
	src.StartedAt = unixFloat(started.Float64)
	src.Ended = ended.Valid && ended.Float64 > 0
}

// SessionInDB reports whether stateDB holds any message for sessionID.
func SessionInDB(stateDB, sessionID string) bool {
	if stateDB == "" || sessionID == "" {
		return false
	}
	db, err := sql.Open("sqlite", "file:"+stateDB+"?mode=ro")
	if err != nil {
		return false
	}
	defer db.Close()
	var one int
	err = db.QueryRow(`SELECT 1 FROM messages WHERE session_id = ? LIMIT 1`, sessionID).Scan(&one)
	return err == nil
}

// FindSessionDB searches root's homes for the database that stores sessionID.
func FindSessionDB(root, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	for _, h := range Discover(root) {
		if SessionInDB(h.StateDB, sessionID) {
			return h.StateDB
		}
	}
	return ""
}

func columns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, err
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

func unixFloat(ts float64) string {
	if ts <= 0 {
		return ""
	}
	sec := int64(ts)
	nsec := int64((ts - float64(sec)) * 1e9)
	return time.Unix(sec, nsec).UTC().Format(time.RFC3339)
}
