package extract

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/pkg/hermes"
	"github.com/selfship-ai/selfship/pkg/storage"
	"github.com/selfship-ai/selfship/pkg/sync/cursor"
)

// HistorySource tells ImportTool where each tool keeps chats.
// Empty paths use the tool's usual home. ListCursor replaces the Cursor
// database read; a nil func opens the local Cursor store.
type HistorySource struct {
	ClaudeHome    string
	CodexHome     string
	HermesRoot    string
	OpenHandsHome string
	GooseDB       string
	ListCursor    func() ([]cursor.Composer, error)
}

// HistoryStats is one tool's import.
type HistoryStats struct {
	Tool     string
	Chats    int
	Messages int
	Failed   int
	Err      error
}

// ImportTool reads that tool's existing chats into the store.
// An unknown tool is reported as an error and imports nothing.
func ImportTool(store *storage.Store, tool string, src HistorySource) HistoryStats {
	stats := HistoryStats{Tool: tool}
	sessions, err := listHistory(tool, src)
	if err != nil {
		stats.Err = err
		return stats
	}
	for _, sess := range sessions {
		n, err := Commit(store, sess)
		if err != nil {
			stats.Failed++
			if stats.Err == nil {
				stats.Err = err
			}
			continue
		}
		stats.Chats++
		stats.Messages += n
	}
	return stats
}

func listHistory(tool string, src HistorySource) ([]storage.Session, error) {
	switch tool {
	case "claude_code":
		return listClaudeSessions(claudeHome(src))
	case "cursor":
		return listCursorSessions(src.ListCursor)
	case "codex":
		return listCodexSessions(codexHome(src))
	case "hermes":
		return listHermesSessions(hermesRoot(src))
	case "goose":
		return listGooseSessions(gooseDB(src))
	case "openhands":
		return listOpenHandsSessions(openHandsHome(src))
	default:
		return nil, fmt.Errorf("unknown tool %q", tool)
	}
}

func claudeHome(src HistorySource) string {
	if src.ClaudeHome != "" {
		return src.ClaudeHome
	}
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

func codexHome(src HistorySource) string {
	if src.CodexHome != "" {
		return src.CodexHome
	}
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

func hermesRoot(src HistorySource) string {
	if src.HermesRoot != "" {
		return src.HermesRoot
	}
	return hermes.DefaultRoot()
}

func openHandsHome(src HistorySource) string {
	if src.OpenHandsHome != "" {
		return src.OpenHandsHome
	}
	if dir := os.Getenv("OPENHANDS_HOME"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".openhands")
}

func gooseDB(src HistorySource) string {
	if src.GooseDB != "" {
		return src.GooseDB
	}
	return gooseDBPath()
}

func listClaudeSessions(home string) ([]storage.Session, error) {
	projects := filepath.Join(home, "projects")
	entries, err := os.ReadDir(projects)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []storage.Session
	for _, proj := range entries {
		if !proj.IsDir() {
			continue
		}
		dir := filepath.Join(projects, proj.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			name := f.Name()
			if f.IsDir() || !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			path := filepath.Join(dir, name)
			cwd, created := claudeFileMeta(path)
			out = append(out, storage.Session{
				Tool:           "claude_code",
				SessionID:      strings.TrimSuffix(name, ".jsonl"),
				Workspace:      cwd,
				TranscriptPath: path,
				Status:         "synced",
				HookEvent:      "import",
				CreatedAt:      created,
			})
		}
	}
	return out, nil
}

func claudeFileMeta(path string) (cwd, created string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for i := 0; i < 40 && sc.Scan(); i++ {
		var line struct {
			CWD       string `json:"cwd"`
			Timestamp string `json:"timestamp"`
		}
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			continue
		}
		if cwd == "" {
			cwd = line.CWD
		}
		if created == "" {
			created = line.Timestamp
		}
		if cwd != "" && created != "" {
			break
		}
	}
	return cwd, created
}

func listCursorSessions(list func() ([]cursor.Composer, error)) ([]storage.Session, error) {
	if list == nil {
		list = func() ([]cursor.Composer, error) {
			client, err := cursor.NewClient()
			if err != nil {
				return nil, err
			}
			defer client.Close()
			return client.List(cursor.ListOptions{})
		}
	}
	composers, err := list()
	if err != nil {
		return nil, err
	}
	return cursorSessions(composers), nil
}

func cursorSessions(composers []cursor.Composer) []storage.Session {
	out := make([]storage.Session, 0, len(composers))
	for _, c := range composers {
		if c.ID == "" {
			continue
		}
		out = append(out, storage.Session{
			Tool:          "cursor",
			SessionID:     c.ID,
			Workspace:     c.Workspace,
			Status:        "synced",
			HookEvent:     "import",
			PhaseHint:     c.UnifiedMode,
			CreatedAt:     formatHistoryTime(c.CreatedAt),
			LastUpdatedAt: formatHistoryTime(c.LastUpdatedAt),
		})
	}
	return out
}

func formatHistoryTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func listCodexSessions(home string) ([]storage.Session, error) {
	root := filepath.Join(home, "sessions")
	var out []storage.Session
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(name, ".jsonl") {
			return nil
		}
		id, cwd, created := codexFileMeta(path)
		if id == "" {
			id = codexIDFromName(name)
		}
		if id == "" {
			return nil
		}
		out = append(out, storage.Session{
			Tool:           "codex",
			SessionID:      id,
			Workspace:      cwd,
			TranscriptPath: path,
			Status:         "synced",
			HookEvent:      "import",
			CreatedAt:      created,
		})
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return out, nil
}

func codexFileMeta(path string) (id, cwd, created string) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for i := 0; i < 20 && sc.Scan(); i++ {
		var line struct {
			Timestamp string          `json:"timestamp"`
			Type      string          `json:"type"`
			Payload   json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil || line.Type != "session_meta" {
			continue
		}
		var payload struct {
			ID  string `json:"id"`
			CWD string `json:"cwd"`
		}
		_ = json.Unmarshal(line.Payload, &payload)
		return payload.ID, payload.CWD, line.Timestamp
	}
	return "", "", ""
}

func codexIDFromName(name string) string {
	base := strings.TrimSuffix(name, ".jsonl")
	const prefix = len("rollout-2006-01-02T15-04-05-")
	if len(base) <= prefix || !strings.HasPrefix(base, "rollout-") {
		return ""
	}
	return base[prefix:]
}

func listHermesSessions(root string) ([]storage.Session, error) {
	homes := hermes.Discover(root)
	var out []storage.Session
	for _, h := range homes {
		found, err := hermes.ListSessions(h.StateDB)
		if err != nil {
			return nil, fmt.Errorf("hermes %s: %w", h.Name, err)
		}
		for _, src := range found {
			sess := src.ToStorage(h)
			sess.HookEvent = "import"
			sess.Status = "synced"
			out = append(out, sess)
		}
	}
	return out, nil
}

func listGooseSessions(dbPath string) ([]storage.Session, error) {
	if dbPath == "" {
		return nil, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=ro", dbPath))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	cols, err := tableColumns(db, "messages")
	if err != nil {
		return nil, err
	}
	if !cols["session_id"] {
		return nil, fmt.Errorf("goose: messages has no session_id")
	}
	rows, err := db.Query(`SELECT DISTINCT session_id FROM messages WHERE session_id IS NOT NULL AND session_id != ''`)
	if err != nil {
		return nil, err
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
	workspaces := gooseWorkspaces(db)
	out := make([]storage.Session, 0, len(ids))
	for _, id := range ids {
		out = append(out, storage.Session{
			Tool:      "goose",
			SessionID: id,
			Workspace: workspaces[id],
			Status:    "synced",
			HookEvent: "import",
		})
	}
	return out, nil
}

func gooseWorkspaces(db *sql.DB) map[string]string {
	cols, err := tableColumns(db, "sessions")
	if err != nil || !cols["id"] {
		return nil
	}
	workCol := ""
	for _, name := range []string{"working_dir", "working_directory", "cwd"} {
		if cols[name] {
			workCol = name
			break
		}
	}
	if workCol == "" {
		return nil
	}
	rows, err := db.Query(`SELECT id, ` + workCol + ` FROM sessions`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id string
		var dir sql.NullString
		if err := rows.Scan(&id, &dir); err != nil {
			return out
		}
		if dir.Valid {
			out[id] = dir.String
		}
	}
	return out
}

func listOpenHandsSessions(home string) ([]storage.Session, error) {
	root := filepath.Join(home, "conversations")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []storage.Session
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		events := filepath.Join(dir, "events")
		st, err := os.Stat(events)
		if err != nil || !st.IsDir() {
			continue
		}
		out = append(out, storage.Session{
			Tool:           "openhands",
			SessionID:      e.Name(),
			TranscriptPath: dir,
			Status:         "synced",
			HookEvent:      "import",
		})
	}
	return out, nil
}
