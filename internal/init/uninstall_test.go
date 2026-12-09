package init

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStripHooksKeepsOtherEntries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	body := `{
  "theme": "dark",
  "hooks": {
    "Stop": [
      {"hooks": [{"type": "http", "url": "http://127.0.0.1:45117/webhook/claude_code"}]},
      {"hooks": [{"type": "command", "command": "/usr/bin/other"}]}
    ]
  }
}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := stripHooksFile(path); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if strings.Contains(text, "claude_code") {
		t.Fatalf("aptys hook remained:\n%s", text)
	}
	if !strings.Contains(text, "/usr/bin/other") || !strings.Contains(text, `"theme": "dark"`) {
		t.Fatalf("other settings were removed:\n%s", text)
	}
}

func TestStripHooksRemovesFileWhenOnlySelfshipRemains(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")
	body := `{
  "version": 1,
  "hooks": {
    "stop": [{"command": "/Users/me/.selfship/sship-oss/hooks/selfship-bridge cursor"}]
  }
}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := stripHooksFile(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("file still exists: %v", err)
	}
}

func TestStripMCPKeepsOtherServers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	body := `{
  "mcpServers": {
    "selfship": {"url": "http://127.0.0.1:45118/mcp"},
    "other": {"url": "http://127.0.0.1:9999/mcp"}
  }
}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := stripMCPFile(path); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if strings.Contains(text, "selfship") || strings.Contains(text, "45118") {
		t.Fatalf("selfship server remained:\n%s", text)
	}
	if !strings.Contains(text, "other") {
		t.Fatalf("other server was removed:\n%s", text)
	}
}

func TestStripSelfshipBlocksKeepsSurroundingConfig(t *testing.T) {
	in := "model: local\n\n# selfship hooks\nhooks:\n  on_session_end:\n    - command: \"/Users/me/.selfship/sship-oss/hooks/selfship-bridge hermes\"\n\n# selfship mcp\nmcp_servers:\n  selfship:\n    url: \"http://127.0.0.1:45118/mcp\"\n\nprompt: keep\n"
	got := stripSelfshipBlocks(in)
	if strings.Contains(got, "selfship") {
		t.Fatalf("block remained:\n%s", got)
	}
	if !strings.Contains(got, "model: local") || !strings.Contains(got, "prompt: keep") {
		t.Fatalf("user config was removed:\n%s", got)
	}
}

func TestStripCodexTOMLBlock(t *testing.T) {
	in := "model = \"gpt\"\n\n# selfship mcp\n[mcp_servers.selfship]\nurl = \"http://127.0.0.1:45118/mcp\"\n"
	got := stripSelfshipBlocks(in)
	if strings.Contains(got, "selfship") || strings.Contains(got, "45118") {
		t.Fatalf("toml block remained:\n%s", got)
	}
	if !strings.Contains(got, `model = "gpt"`) {
		t.Fatalf("user config was removed:\n%s", got)
	}
}

func TestStripShellPathBlock(t *testing.T) {
	in := "export EDITOR=vim\n\n# selfship command\ncase \":$PATH:\" in *\":$HOME/.local/bin:\"*) ;; *) export PATH=\"$HOME/.local/bin:$PATH\" ;; esac\n\nalias ll='ls'\n"
	got := stripShellPathBlock(in)
	if strings.Contains(got, "selfship") || strings.Contains(got, ".local/bin") {
		t.Fatalf("path snippet remained:\n%s", got)
	}
	if !strings.Contains(got, "EDITOR=vim") || !strings.Contains(got, "alias ll") {
		t.Fatalf("shell config was removed:\n%s", got)
	}
}

func TestRemoveInstalledConfigLeavesOtherApprovals(t *testing.T) {
	home := t.TempDir()
	hermes := filepath.Join(home, ".hermes")
	if err := os.MkdirAll(hermes, 0o755); err != nil {
		t.Fatal(err)
	}
	allow := `{
  "approvals": [
    {"event": "on_session_end", "command": "/Users/me/.selfship/sship-oss/hooks/selfship-bridge hermes", "approved_at": "2026-01-01T00:00:00Z"},
    {"event": "on_session_end", "command": "/usr/bin/other", "approved_at": "2026-01-01T00:00:00Z"}
  ]
}`
	if err := os.WriteFile(filepath.Join(hermes, "shell-hooks-allowlist.json"), []byte(allow), 0o644); err != nil {
		t.Fatal(err)
	}
	plugin := filepath.Join(home, ".agents", "plugins", "selfship", "hooks")
	if err := os.MkdirAll(plugin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugin, "hooks.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if warnings := RemoveInstalledConfig(home); len(warnings) != 0 {
		t.Fatal(warnings)
	}
	got, err := os.ReadFile(filepath.Join(hermes, "shell-hooks-allowlist.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "selfship-bridge") || !strings.Contains(string(got), "/usr/bin/other") {
		t.Fatalf("allowlist:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "plugins", "selfship")); !os.IsNotExist(err) {
		t.Fatalf("goose plugin still exists: %v", err)
	}
}

func TestRemoveInstalledConfigStripsProfileHooks(t *testing.T) {
	home := t.TempDir()
	profile := filepath.Join(home, ".hermes", "profiles", "investor")
	if err := os.MkdirAll(profile, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "model: local\nhooks:\n  pre_tool_call:\n    - command: /usr/bin/other\n  on_session_end:\n    - command: \"/Users/me/.selfship/sship-oss/hooks/selfship-bridge hermes /profiles/investor\"\nprompt: keep\n"
	if err := os.WriteFile(filepath.Join(profile, "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if warnings := RemoveInstalledConfig(home); len(warnings) != 0 {
		t.Fatal(warnings)
	}
	got, err := os.ReadFile(filepath.Join(profile, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if strings.Contains(text, "selfship-bridge") {
		t.Fatalf("profile hook remained:\n%s", text)
	}
	if !strings.Contains(text, "/usr/bin/other") || !strings.Contains(text, "prompt: keep") {
		t.Fatalf("profile config damaged:\n%s", text)
	}
}
