package extract

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/selfship-ai/selfship/pkg/hermes"
	"github.com/selfship-ai/selfship/pkg/storage"
	_ "modernc.org/sqlite"
)

func TestHermesExtractor_Extract(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		CREATE TABLE messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			role TEXT NOT NULL,
			content TEXT,
			timestamp REAL NOT NULL,
			active INTEGER NOT NULL DEFAULT 1
		);
		INSERT INTO messages (session_id, role, content, timestamp, active) VALUES
			('sess-1', 'user', 'hello', 1784140866.11515, 1),
			('sess-1', 'assistant', 'hi there', 1784140872.43991, 1),
			('sess-1', 'tool', '{"output":"ignored"}', 1784140875.0, 1),
			('sess-1', 'assistant', '', 1784140879.31317, 1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HERMES_HOME", dir)

	ext := &HermesExtractor{}
	sess := &storage.Session{SessionID: "sess-1"}
	result, err := ext.Extract(sess, nil)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if len(result.Messages) != 3 {
		t.Fatalf("messages = %d, want 3", len(result.Messages))
	}
	if result.Messages[0].Kind != "user_text" || result.Messages[0].Text != "hello" {
		t.Fatalf("first message = %+v", result.Messages[0])
	}
	if result.Messages[2].Kind != "tool_result" || result.Messages[2].Text != `{"output":"ignored"}` {
		t.Fatalf("tool message = %+v", result.Messages[2])
	}
	if result.Messages[0].SourceMessageID == "" {
		t.Fatal("expected source_message_id")
	}
	if result.Watermark.SeenIDs == "" {
		t.Fatal("expected watermark seen ids")
	}

	result2, err := ext.Extract(sess, &result.Watermark)
	if err != nil {
		t.Fatalf("second extract: %v", err)
	}
	if len(result2.Messages) != 0 {
		t.Fatalf("expected no new messages, got %d", len(result2.Messages))
	}
}

func TestHermesExtractorUsesTranscriptPath(t *testing.T) {
	profile := t.TempDir()
	other := t.TempDir()
	writeHermesDB(t, profile, "from-profile", "profile hello")
	writeHermesDB(t, other, "from-profile", "wrong hello")
	t.Setenv("HERMES_HOME", other)

	ext := &HermesExtractor{}
	sess := &storage.Session{
		SessionID:      "from-profile",
		TranscriptPath: filepath.Join(profile, "state.db"),
	}
	result, err := ext.Extract(sess, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Messages) != 1 || result.Messages[0].Text != "profile hello" {
		t.Fatalf("messages = %+v", result.Messages)
	}
}

func TestNormalizeHermesProfile(t *testing.T) {
	home := t.TempDir()
	sess := NormalizeSession("hermes", map[string]any{
		"session_id":      "s1",
		"cwd":             "/work",
		"hook_event_name": "post_llm_call",
		"hermes_home":     home,
		"profile":         "investor",
		"extra":           map[string]any{"model": "m1"},
	})
	if sess.TranscriptPath != filepath.Join(home, "state.db") {
		t.Fatalf("transcript = %q", sess.TranscriptPath)
	}
	if sess.Model != "m1" || sess.HookEvent != "post_llm_call" || sess.Workspace != "/work" {
		t.Fatalf("session = %+v", sess)
	}

	byName := NormalizeSession("hermes", map[string]any{
		"session_id": "s2",
		"profile":    "investor",
	})
	want := filepath.Join(hermes.DefaultRoot(), "profiles", "investor", "state.db")
	if byName.TranscriptPath != want {
		t.Fatalf("transcript = %q, want %q", byName.TranscriptPath, want)
	}
}

func writeHermesDB(t *testing.T, dir, sessionID, text string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			role TEXT NOT NULL,
			content TEXT,
			timestamp REAL NOT NULL,
			active INTEGER NOT NULL DEFAULT 1
		);
		INSERT INTO messages (session_id, role, content, timestamp, active) VALUES (?, 'user', ?, 1784140866, 1);
	`, sessionID, text)
	if err != nil {
		t.Fatal(err)
	}
}

func TestHermesHome(t *testing.T) {
	t.Setenv("HERMES_HOME", "/tmp/custom-hermes")
	if got := hermesHome(); got != "/tmp/custom-hermes" {
		t.Fatalf("hermesHome() = %q, want /tmp/custom-hermes", got)
	}
	t.Setenv("HERMES_HOME", "")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".hermes")
	if got := hermesHome(); got != want {
		t.Fatalf("hermesHome() = %q, want %q", got, want)
	}
}
