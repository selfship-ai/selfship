package init

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/internal/apphome"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMigrateHomeMovesLegacyDirectory(t *testing.T) {
	home := t.TempDir()
	legacy := filepath.Join(home, ".aptsy")
	current := apphome.In(home)
	writeFile(t, filepath.Join(legacy, "config.yml"), "# aptsy configuration\nwebserver:\n  data_dir: "+filepath.Join(legacy, "ingest_data")+"\n")
	writeFile(t, filepath.Join(legacy, "credentials.json"), "{}")
	writeFile(t, filepath.Join(legacy, "ingest_data", "aptsy.db"), "db")
	writeFile(t, filepath.Join(legacy, "hooks", "aptsy-bridge"), "old")

	notes, err := migrateHome(home, legacy, current)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 0 {
		t.Fatalf("notes = %v", notes)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("~/.aptsy still exists: %v", err)
	}
	cfg := readFile(t, filepath.Join(current, "config.yml"))
	if !strings.Contains(cfg, "data_dir: "+filepath.Join(current, "ingest_data")) || strings.Contains(cfg, ".aptsy") {
		t.Fatalf("config.yml not retargeted:\n%s", cfg)
	}
	if !strings.HasPrefix(cfg, "# selfship configuration") {
		t.Fatalf("config header not renamed:\n%s", cfg)
	}
	if readFile(t, filepath.Join(current, "credentials.json")) != "{}" {
		t.Fatal("credentials not moved")
	}
	if _, err := os.Stat(filepath.Join(current, "hooks", "aptsy-bridge")); !os.IsNotExist(err) {
		t.Fatalf("old bridge should be removed: %v", err)
	}
}

func TestShareCredentialsMovesLoginToSelfshipRoot(t *testing.T) {
	home := t.TempDir()
	writeFile(t, apphome.In(home, "credentials.json"), "old")
	if err := shareCredentials(home); err != nil {
		t.Fatal(err)
	}
	if readFile(t, apphome.InRoot(home, "credentials.json")) != "old" {
		t.Fatal("credentials not moved to ~/.selfship")
	}
	if _, err := os.Stat(apphome.In(home, "credentials.json")); !os.IsNotExist(err) {
		t.Fatalf("product copy still exists: %v", err)
	}
}

func TestShareCredentialsKeepsExistingSharedLogin(t *testing.T) {
	home := t.TempDir()
	writeFile(t, apphome.In(home, "credentials.json"), "old")
	writeFile(t, apphome.InRoot(home, "credentials.json"), "shared")
	if err := shareCredentials(home); err != nil {
		t.Fatal(err)
	}
	if readFile(t, apphome.InRoot(home, "credentials.json")) != "shared" {
		t.Fatal("shared login was replaced")
	}
}

func TestMigrateHomeMergesIntoExistingDirectory(t *testing.T) {
	home := t.TempDir()
	legacy := filepath.Join(home, ".aptsy")
	current := apphome.In(home)
	// The installer puts the new bridge and its log in place before migrating.
	writeFile(t, filepath.Join(current, "hooks", "selfship-bridge"), "new")
	writeFile(t, filepath.Join(current, "install.log"), "new log")
	writeFile(t, filepath.Join(legacy, "hooks", "aptsy-bridge"), "old")
	writeFile(t, filepath.Join(legacy, "install.log"), "old log")
	writeFile(t, filepath.Join(legacy, "credentials.json"), "{}")
	writeFile(t, filepath.Join(legacy, "ingest_data", "aptsy.db"), "db")

	notes, err := migrateHome(home, legacy, current)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 0 {
		t.Fatalf("notes = %v", notes)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("~/.aptsy still exists: %v", err)
	}
	if readFile(t, filepath.Join(current, "install.log")) != "new log" {
		t.Fatal("existing install.log was replaced")
	}
	if readFile(t, filepath.Join(current, "ingest_data", "aptsy.db")) != "db" {
		t.Fatal("data not moved")
	}
	if readFile(t, filepath.Join(current, "hooks", "selfship-bridge")) != "new" {
		t.Fatal("new bridge changed")
	}
}

func TestMigrateHomeKeepsConflictingLegacyFiles(t *testing.T) {
	home := t.TempDir()
	legacy := filepath.Join(home, ".aptsy")
	current := apphome.In(home)
	writeFile(t, filepath.Join(current, "config.yml"), "new")
	writeFile(t, filepath.Join(legacy, "config.yml"), "old")

	notes, err := migrateHome(home, legacy, current)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "config.yml") {
		t.Fatalf("notes = %v", notes)
	}
	if readFile(t, filepath.Join(legacy, "config.yml")) != "old" || readFile(t, filepath.Join(current, "config.yml")) != "new" {
		t.Fatal("conflicting files were changed")
	}
}

func TestMigrateFromAptsyDoesNothingWithoutLegacyHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cursor := filepath.Join(home, ".cursor", "hooks.json")
	body := `{"hooks":{"stop":[{"command":"/x/.aptsy/hooks/aptsy-bridge cursor"}]},"version":1}`
	writeFile(t, cursor, body)
	notes, err := MigrateFromAptsy()
	if err != nil || len(notes) != 0 {
		t.Fatalf("notes=%v err=%v", notes, err)
	}
	if readFile(t, cursor) != body {
		t.Fatal("tool config edited without a legacy home")
	}
}

func TestRetargetCommand(t *testing.T) {
	bridge := "/Users/me/.selfship/sship-oss/hooks/selfship-bridge"
	cases := map[string]string{
		"/Users/me/.aptsy/hooks/aptsy-bridge cursor":            bridge + " cursor",
		`"/Users/me/.aptsy/hooks/aptsy-bridge" codex`:           `"` + bridge + `" codex`,
		`C:\Users\me\.aptsy\hooks\aptsy-bridge.exe goose`:       bridge + " goose",
		"/Users/me/.aptsy/hooks/aptsy-bridge hermes /h/profile": bridge + " hermes /h/profile",
	}
	for in, want := range cases {
		got, ok := retargetCommand(in, bridge)
		if !ok || got != want {
			t.Errorf("retargetCommand(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	if _, ok := retargetCommand("/usr/bin/other stop", bridge); ok {
		t.Error("an unrelated command was retargeted")
	}
}

func TestRetargetLegacyToolConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	bridge := apphome.In(home, "hooks", "selfship-bridge")
	old := filepath.Join(home, ".aptsy", "hooks", "aptsy-bridge")

	cursor := filepath.Join(home, ".cursor", "hooks.json")
	writeFile(t, cursor, `{"hooks":{"stop":[{"command":"`+old+` cursor"},{"command":"/usr/bin/other"}],"sessionEnd":[{"command":"`+old+` cursor"}]},"version":1}`)
	codexHooks := filepath.Join(home, ".codex", "hooks.json")
	writeFile(t, codexHooks, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"`+old+` codex"}]}]}}`)
	claudeJSON := filepath.Join(home, ".claude.json")
	writeFile(t, claudeJSON, `{"mcpServers":{"aptsy":{"url":"http://127.0.0.1:45118/mcp"},"other":{"url":"x"}},"projects":{"/src/cmd/aptsy-bridge":{}}}`)
	codexToml := filepath.Join(home, ".codex", "config.toml")
	writeFile(t, codexToml, "model = \"o3\"\n\n# aptsy mcp\n[mcp_servers.aptsy]\nurl = \"http://127.0.0.1:45118/mcp\"\n")
	goose := filepath.Join(home, ".config", "goose", "config.yaml")
	writeFile(t, goose, "provider: x\n\n# aptsy mcp\nextensions:\n  aptsy:\n    url: \"http://127.0.0.1:45118/mcp\"\n")
	writeFile(t, filepath.Join(home, ".agents", "plugins", "aptsy", "hooks", "hooks.json"), "{}")
	zshrc := filepath.Join(home, ".zshrc")
	writeFile(t, zshrc, "export A=1\n\n# aptsy command\nexport PATH=\"$HOME/.local/bin:$PATH\"\n")

	if warnings := retargetLegacyToolConfig(home, bridge); len(warnings) != 0 {
		t.Fatalf("warnings: %v", warnings)
	}

	var cursorDoc struct {
		Hooks map[string][]map[string]any `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(readFile(t, cursor)), &cursorDoc); err != nil {
		t.Fatal(err)
	}
	if got := cursorDoc.Hooks["stop"][0]["command"]; got != bridge+" cursor" {
		t.Fatalf("cursor stop hook = %v", got)
	}
	if got := cursorDoc.Hooks["stop"][1]["command"]; got != "/usr/bin/other" {
		t.Fatalf("other cursor hook changed: %v", got)
	}
	if !strings.Contains(readFile(t, codexHooks), bridge+" codex") {
		t.Fatalf("codex hook not retargeted:\n%s", readFile(t, codexHooks))
	}

	claude := readFile(t, claudeJSON)
	var claudeDoc struct {
		MCPServers map[string]any `json:"mcpServers"`
		Projects   map[string]any `json:"projects"`
	}
	if err := json.Unmarshal([]byte(claude), &claudeDoc); err != nil {
		t.Fatal(err)
	}
	if _, ok := claudeDoc.MCPServers["aptsy"]; ok {
		t.Fatal("aptsy MCP entry kept")
	}
	if _, ok := claudeDoc.MCPServers["selfship"]; !ok {
		t.Fatal("selfship MCP entry missing")
	}
	if _, ok := claudeDoc.Projects["/src/cmd/aptsy-bridge"]; !ok {
		t.Fatal("unrelated project paths must not be rewritten")
	}

	toml := readFile(t, codexToml)
	if !strings.Contains(toml, "# selfship mcp\n[mcp_servers.selfship]\n") || strings.Contains(toml, "aptsy") || !strings.HasPrefix(toml, "model = \"o3\"") {
		t.Fatalf("codex config.toml:\n%s", toml)
	}
	g := readFile(t, goose)
	if !strings.Contains(g, "# selfship mcp\nextensions:\n  selfship:\n") || strings.Contains(g, "aptsy") {
		t.Fatalf("goose config.yaml:\n%s", g)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "plugins", "aptsy")); !os.IsNotExist(err) {
		t.Fatal("old goose plugin kept")
	}
	if !strings.Contains(readFile(t, filepath.Join(home, ".agents", "plugins", "selfship", "hooks", "hooks.json")), bridge+" goose") {
		t.Fatal("goose plugin not installed under the new name")
	}
	if rc := readFile(t, zshrc); !strings.Contains(rc, "# selfship command\nexport PATH") {
		t.Fatalf("shell marker:\n%s", rc)
	}
}

func TestRemoveInstalledConfigRemovesLegacyEntries(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".cursor", "hooks.json"), `{"hooks":{"stop":[{"command":"/x/.aptsy/hooks/aptsy-bridge cursor"},{"command":"/usr/bin/other"}]},"version":1}`)
	writeFile(t, filepath.Join(home, ".cursor", "mcp.json"), `{"mcpServers":{"aptsy":{"url":"u"},"selfship":{"url":"u"}}}`)
	writeFile(t, filepath.Join(home, ".codex", "config.toml"), "model = \"o3\"\n\n# aptsy mcp\n[mcp_servers.aptsy]\nurl = \"u\"\n")
	writeFile(t, filepath.Join(home, ".agents", "plugins", "aptsy", "hooks.json"), "{}")
	writeFile(t, filepath.Join(home, ".zshrc"), "export A=1\n\n# aptsy command\nexport PATH=\"$HOME/.local/bin:$PATH\"\n")

	if warnings := RemoveInstalledConfig(home); len(warnings) != 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	if got := readFile(t, filepath.Join(home, ".cursor", "hooks.json")); strings.Contains(got, "aptsy") || !strings.Contains(got, "/usr/bin/other") {
		t.Fatalf("cursor hooks:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".cursor", "mcp.json")); !os.IsNotExist(err) {
		t.Fatalf("mcp.json should be removed once both entries are gone: %v", err)
	}
	if got := readFile(t, filepath.Join(home, ".codex", "config.toml")); strings.Contains(got, "aptsy") {
		t.Fatalf("codex config:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "plugins", "aptsy")); !os.IsNotExist(err) {
		t.Fatal("legacy goose plugin kept")
	}
	if got := readFile(t, filepath.Join(home, ".zshrc")); strings.Contains(got, "aptsy") || strings.Contains(got, ".local/bin") {
		t.Fatalf("zshrc:\n%s", got)
	}
}

func TestRetargetKeepsPrivateFileMode(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude.json")
	writeFile(t, path, `{"mcpServers":{"aptsy":{"url":"u"}}}`)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := editJSON(path, renameLegacyMCPServer); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestRetargetMarkedContentMovesBridgeUnderProductFolder(t *testing.T) {
	in := "hooks:\n  on_session_end:\n    - command: \"/Users/me/.aptsy/hooks/aptsy-bridge hermes\"\n"
	want := "hooks:\n  on_session_end:\n    - command: \"/Users/me/.selfship/sship-oss/hooks/selfship-bridge hermes\"\n"
	if got := retargetMarkedContent(in); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
