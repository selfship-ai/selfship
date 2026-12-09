package extract

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/pkg/storage"
	"github.com/selfship-ai/selfship/pkg/sync/cursor"
	_ "modernc.org/sqlite"
)

func TestImportToolReadsPreviousChats(t *testing.T) {
	root := t.TempDir()
	claude := filepath.Join(root, "claude")
	sessionDir := filepath.Join(claude, "projects", "-work-app")
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sessionDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	claudeBody := `{"type":"user","uuid":"u1","timestamp":"2026-01-01T00:00:00Z","cwd":"/work/app","message":{"role":"user","content":"ship it"}}` + "\n"
	if err := os.WriteFile(filepath.Join(sessionDir, "chat-1.jsonl"), []byte(claudeBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessionDir, "nested", "side.jsonl"), []byte(claudeBody), 0o644); err != nil {
		t.Fatal(err)
	}

	codexDir := filepath.Join(root, "codex", "sessions", "2026", "01", "01")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codexBody := `{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"id":"codex-1","cwd":"/work/codex"}}
{"timestamp":"2026-01-01T00:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"fix the bug"}]}}
`
	if err := os.WriteFile(filepath.Join(codexDir, "rollout-2026-01-01T00-00-00-codex-1.jsonl"), []byte(codexBody), 0o644); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(codexDir, "rollout-2026-01-02T00-00-00-from-name.jsonl")
	if err := os.WriteFile(bare, []byte(`{"timestamp":"2026-01-02T00:00:00Z","type":"response_item","payload":{"type":"message","role":"user","content":"again"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	hermesHome := filepath.Join(root, "hermes")
	if err := os.MkdirAll(hermesHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hermesHome, "config.yaml"), []byte("model: test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeHermesDB(t, hermesHome, "hermes-1", "hello")

	gooseDB := filepath.Join(root, "goose", "sessions.db")
	if err := os.MkdirAll(filepath.Dir(gooseDB), 0o755); err != nil {
		t.Fatal(err)
	}
	writeGooseDB(t, gooseDB)
	t.Setenv("GOOSE_SESSIONS_DB", gooseDB)

	events := filepath.Join(root, "openhands", "conversations", "oh-1", "events")
	if err := os.MkdirAll(events, 0o755); err != nil {
		t.Fatal(err)
	}
	event := `{"kind":"MessageEvent","source":"user","timestamp":"2026-01-01T00:00:00Z","content":"hello"}`
	if err := os.WriteFile(filepath.Join(events, "event-1.json"), []byte(event), 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := storage.Open(filepath.Join(root, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	src := HistorySource{
		ClaudeHome:    claude,
		CodexHome:     filepath.Join(root, "codex"),
		HermesRoot:    hermesHome,
		OpenHandsHome: filepath.Join(root, "openhands"),
		GooseDB:       gooseDB,
	}
	want := map[string]struct{ chats, messages int }{
		"claude_code": {1, 1},
		"codex":       {2, 2},
		"hermes":      {1, 1},
		"goose":       {1, 1},
		"openhands":   {1, 1},
	}
	for tool, wantStats := range want {
		stats := ImportTool(store, tool, src)
		if stats.Err != nil || stats.Failed != 0 {
			t.Fatalf("%s: %+v", tool, stats)
		}
		if stats.Chats != wantStats.chats || stats.Messages != wantStats.messages {
			t.Fatalf("%s chats=%d messages=%d, want %+v", tool, stats.Chats, stats.Messages, wantStats)
		}
	}

	again := ImportTool(store, "claude_code", src)
	if again.Err != nil || again.Chats != 1 || again.Messages != 0 {
		t.Fatalf("second import = %+v", again)
	}

	sessions, err := store.ListSessions(20)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 6 {
		t.Fatalf("sessions = %d, want 6", len(sessions))
	}
	for _, sess := range sessions {
		if sess.Tool == "claude_code" && sess.Workspace != "/work/app" {
			t.Fatalf("claude workspace = %q", sess.Workspace)
		}
		if sess.Tool == "codex" && sess.SessionID == "codex-1" && sess.Workspace != "/work/codex" {
			t.Fatalf("codex workspace = %q", sess.Workspace)
		}
		if sess.Tool == "goose" && sess.Workspace != "/work/goose" {
			t.Fatalf("goose workspace = %q", sess.Workspace)
		}
	}
}

func TestImportToolCursorListError(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	stats := ImportTool(store, "cursor", HistorySource{
		ListCursor: func() ([]cursor.Composer, error) {
			return nil, fmt.Errorf("db missing")
		},
	})
	if stats.Err == nil || stats.Chats != 0 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestCursorSessionsFromComposers(t *testing.T) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	got := cursorSessions([]cursor.Composer{
		{ID: "c1", Workspace: "/w", UnifiedMode: "agent", CreatedAt: created},
		{ID: ""},
	})
	if len(got) != 1 || got[0].SessionID != "c1" || got[0].Workspace != "/w" || got[0].PhaseHint != "agent" {
		t.Fatalf("sessions = %+v", got)
	}
	if got[0].CreatedAt != "2026-01-02T03:04:05Z" {
		t.Fatalf("created = %q", got[0].CreatedAt)
	}
}

func TestCodexIDFromName(t *testing.T) {
	if got := codexIDFromName("rollout-2026-01-02T00-00-00-from-name.jsonl"); got != "from-name" {
		t.Fatalf("id = %q", got)
	}
}

func writeGooseDB(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE sessions (id TEXT PRIMARY KEY, working_dir TEXT);
		CREATE TABLE messages (
			id INTEGER PRIMARY KEY,
			session_id TEXT,
			role TEXT,
			content_json TEXT,
			created_timestamp INTEGER
		);
		INSERT INTO sessions VALUES ('goose-1', '/work/goose');
		INSERT INTO messages VALUES (
			1, 'goose-1', 'user', '[{"type":"text","text":"hi"}]', 100
		);
	`)
	if err != nil {
		t.Fatal(err)
	}
}
