package hermes

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestDiscoverSkipsDeletedAndIncomplete(t *testing.T) {
	root := t.TempDir()
	writeHome(t, root, "default-chat")
	writeHome(t, filepath.Join(root, "profiles", "investor"), "ipo-chat")
	if err := os.MkdirAll(filepath.Join(root, "profiles", ".deleted", "old"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeHome(t, filepath.Join(root, "profiles", ".deleted", "old"), "gone")
	if err := os.MkdirAll(filepath.Join(root, "profiles", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	homes := Discover(root)
	if len(homes) != 2 {
		t.Fatalf("homes = %+v, want default and investor", homes)
	}
	names := map[string]bool{}
	for _, h := range homes {
		names[h.Name] = true
	}
	if !names["default"] || !names["investor"] {
		t.Fatalf("names = %v", names)
	}
}

func TestEnsureHooksReplacesLegacyAndKeepsOthers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	in := "model: local\nhooks:\n  pre_tool_call:\n    - command: /usr/bin/other\n  on_session_end:\n    - command: /Users/me/.selfship/sship-oss/hooks/sslearn-bridge hermes\nprompt: keep\n"
	if err := os.WriteFile(path, []byte(in), 0o644); err != nil {
		t.Fatal(err)
	}
	command := "/Users/me/.selfship/sship-oss/hooks/selfship-bridge hermes " + dir
	if err := ensureHooks(path, command); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if strings.Contains(text, "sslearn-bridge") {
		t.Fatalf("legacy bridge remained:\n%s", text)
	}
	if !strings.Contains(text, "pre_tool_call") || !strings.Contains(text, "/usr/bin/other") {
		t.Fatalf("other hook removed:\n%s", text)
	}
	if !strings.Contains(text, "prompt: keep") || !strings.Contains(text, "model: local") {
		t.Fatalf("surrounding config removed:\n%s", text)
	}
	if strings.Count(text, command) != 2 {
		t.Fatalf("want command on both events:\n%s", text)
	}
	if err := ensureHooks(path, command); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(path)
	if string(again) != text {
		t.Fatalf("second install rewrote config:\n%s", again)
	}
}

func TestReconcileRegistersThenForgetsDeletedProfile(t *testing.T) {
	root := t.TempDir()
	writeHome(t, root, "main-chat")
	profile := filepath.Join(root, "profiles", "investor")
	writeHome(t, profile, "ipo-chat")
	reg := filepath.Join(t.TempDir(), "hermes_profiles.json")
	bridge := filepath.Join(t.TempDir(), "selfship-bridge")

	var seen []string
	res, err := Reconcile(Config{
		Root: root, BridgePath: bridge, RegistryPath: reg,
		Ingest: func(src SourceSession, h Home) error {
			seen = append(seen, h.Name+":"+src.ID)
			if h.StateDB == "" || src.CWD == "" && src.ID == "ipo-chat" {
				t.Fatalf("missing path for %+v %+v", src, h)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Added) != 2 || res.Swept != 2 {
		t.Fatalf("result = %+v, seen %v", res, seen)
	}
	cfg, err := os.ReadFile(filepath.Join(profile, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfg), bridge+" hermes "+profile) {
		t.Fatalf("hook missing:\n%s", cfg)
	}
	allow, err := os.ReadFile(filepath.Join(profile, "shell-hooks-allowlist.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(allow), "post_llm_call") || !strings.Contains(string(allow), "on_session_end") {
		t.Fatalf("allowlist:\n%s", allow)
	}

	if err := os.RemoveAll(profile); err != nil {
		t.Fatal(err)
	}
	seen = nil
	res, err = Reconcile(Config{
		Root: root, BridgePath: bridge, RegistryPath: reg,
		Ingest: func(src SourceSession, h Home) error {
			seen = append(seen, h.Name+":"+src.ID)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 1 || res.Removed[0] != "investor" {
		t.Fatalf("removed = %v", res.Removed)
	}
	if len(seen) != 0 {
		t.Fatalf("deleted profile was swept: %v", seen)
	}
	loaded, err := LoadRegistry(reg)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range loaded.Homes {
		if h.Name == "investor" {
			t.Fatalf("removed profile still registered: %+v", loaded)
		}
	}
}

func writeHome(t *testing.T, dir, sessionID string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("model: local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE sessions (id TEXT PRIMARY KEY, title TEXT, cwd TEXT, model TEXT, started_at REAL, ended_at REAL);
		CREATE TABLE messages (id INTEGER PRIMARY KEY, session_id TEXT, role TEXT, content TEXT, timestamp REAL);
		INSERT INTO sessions (id, title, cwd, model, started_at) VALUES (?, 'title', '/work', 'm', 1780000000);
		INSERT INTO messages (session_id, role, content, timestamp) VALUES (?, 'user', 'hello', 1780000001);
	`, sessionID, sessionID)
	if err != nil {
		t.Fatal(err)
	}
}
