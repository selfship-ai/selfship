package init

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func readStop(t *testing.T, path string) []any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	hooks, _ := doc["hooks"].(map[string]any)
	stop, _ := hooks["Stop"].([]any)
	return stop
}

// Running init again must leave the nested Claude Code and Codex hooks in
// place, once each, and keep hooks that belong to other tools.
func TestInstallHooksIsIdempotentForNestedEntries(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	claudeHome := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeHome, 0o755); err != nil {
		t.Fatal(err)
	}
	other := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"/usr/bin/other"}]}]}}`
	settings := filepath.Join(claudeHome, "settings.json")
	if err := os.WriteFile(settings, []byte(other), 0o644); err != nil {
		t.Fatal(err)
	}

	tools := []Tool{
		{Name: "claude_code", HomeDir: claudeHome, HookType: "http", Enabled: true},
		{Name: "codex", HomeDir: filepath.Join(home, ".codex"), HookType: "bridge", Enabled: true},
	}
	for run := 1; run <= 3; run++ {
		if err := InstallHooks(tools, "127.0.0.1:45117", "/bridge"); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if got := readStop(t, settings); len(got) != 2 {
			t.Fatalf("run %d: claude Stop has %d entries, want 2 (other + selfship): %v", run, len(got), got)
		}
		if got := readStop(t, filepath.Join(home, ".codex", "hooks.json")); len(got) != 1 {
			t.Fatalf("run %d: codex Stop has %d entries, want 1: %v", run, len(got), got)
		}
	}
}

func TestDedupeHookEntriesKeepsUnknownAndDropsRepeats(t *testing.T) {
	selfship := map[string]any{"hooks": []any{map[string]any{"type": "http", "url": "http://127.0.0.1:45117/webhook/claude_code"}}}
	unknown := map[string]any{"hooks": []any{map[string]any{"type": "prompt"}}}
	got := dedupeHookEntries([]any{selfship, unknown, selfship, unknown})
	if len(got) != 3 {
		t.Fatalf("got %d entries, want 3 (one selfship, both unknown): %v", len(got), got)
	}
}
