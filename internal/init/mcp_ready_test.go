package init

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/internal/apphome"
	"gopkg.in/yaml.v3"
)

func TestConfiguredTools(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	tools := []Tool{{
		Name:     "cursor",
		HomeDir:  filepath.Join(home, "cursor"),
		HookType: "bridge",
		Enabled:  true,
	}}
	if err := WriteConfig(tools, "127.0.0.1:45117", "127.0.0.1:45118", filepath.Join(home, "data")); err != nil {
		t.Fatal(err)
	}
	addr, got, err := ConfiguredTools()
	if err != nil {
		t.Fatal(err)
	}
	if addr != "127.0.0.1:45118" {
		t.Fatalf("addr %q", addr)
	}
	if len(got) != 1 || got[0].Name != "cursor" || !got[0].Enabled {
		t.Fatalf("tools %+v", got)
	}
}

func TestWriteConfigKeepsPeople(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := apphome.In(home, "config.yml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	old := "version: 1\nlog_json: true\npeople:\n  - name: Ana\n    emails: [ana@work.example]\n    unknown: true\n"
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	tools := []Tool{{Name: "cursor", HomeDir: filepath.Join(home, "cursor"), HookType: "bridge", Enabled: true}}
	if err := WriteConfig(tools, "127.0.0.1:45117", "127.0.0.1:45118", filepath.Join(home, "data")); err != nil {
		t.Fatal(err)
	}
	var got struct {
		LogJSON bool `yaml:"log_json"`
		People  []struct {
			Name    string   `yaml:"name"`
			Emails  []string `yaml:"emails"`
			Unknown bool     `yaml:"unknown"`
		} `yaml:"people"`
		Tools map[string]any `yaml:"tools"`
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(b, &got); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if len(got.People) != 1 || got.People[0].Name != "Ana" || !got.People[0].Unknown || len(got.People[0].Emails) != 1 {
		t.Fatalf("people not kept:\n%s", b)
	}
	if got.Tools["cursor"] == nil {
		t.Fatalf("tools missing:\n%s", b)
	}
	if got.LogJSON {
		t.Fatalf("only people should be carried over:\n%s", b)
	}
}

func TestWriteConfigReplacesUnreadableOldConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := apphome.In(home, "config.yml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	broken := "people: [\n"
	if err := os.WriteFile(path, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteConfig(nil, "127.0.0.1:45117", "127.0.0.1:45118", filepath.Join(home, "data")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path + ".bak"); string(b) != broken {
		t.Fatalf("backup %q", b)
	}
	if _, _, err := ConfiguredTools(); err != nil {
		t.Fatalf("new config does not read: %v", err)
	}
}

func TestInstallMCPWhenListening(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	tools := []Tool{{Name: "cursor", Enabled: true}}

	down, err := InstallMCPWhenListening("127.0.0.1:1", tools, 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if down {
		t.Fatal("wrote MCP entries while the server was down")
	}
	if _, err := os.Stat(filepath.Join(home, ".cursor", "mcp.json")); !os.IsNotExist(err) {
		t.Fatalf("mcp.json exists after a down server: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	up, err := InstallMCPWhenListening(u.Host, tools, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !up {
		t.Fatal("did not write MCP entries while the server was up")
	}
	path := filepath.Join(home, ".cursor", "mcp.json")
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	again, err := InstallMCPWhenListening(u.Host, tools, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !again {
		t.Fatal("second install reported the server as down")
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatalf("mcp.json changed:\n%s\n%s", first, second)
	}
}

func TestRetargetLegacyListeners(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(apphome.In(home), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "webserver:\n  addr: 127.0.0.1:8787\nmcp:\n  addr: 127.0.0.1:8788\ntools:\n  cursor:\n    enabled: true\n    home: " + home + "\n    hook_type: bridge\n"
	if err := os.WriteFile(apphome.In(home, "config.yml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	hook := `{"hooks":{"Stop":[{"hooks":[{"type":"http","url":"http://127.0.0.1:8787/webhook/claude_code"}]}]}}`
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(hook), 0o644); err != nil {
		t.Fatal(err)
	}
	mcp := `{"mcpServers":{"selfship":{"url":"http://127.0.0.1:8788/mcp"},"other":{"url":"http://127.0.0.1:9999/mcp"}}}`
	if err := os.WriteFile(filepath.Join(home, ".cursor", "mcp.json"), []byte(mcp), 0o644); err != nil {
		t.Fatal(err)
	}

	addr, _, err := ConfiguredTools()
	if err != nil {
		t.Fatal(err)
	}
	if addr != "127.0.0.1:45118" {
		t.Fatalf("stale mcp addr %q", addr)
	}
	if err := RetargetLegacyListeners(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		apphome.In(home, "config.yml"),
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".cursor", "mcp.json"),
	} {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "8787") || strings.Contains(string(body), "8788") {
			t.Fatalf("%s still has the old port:\n%s", path, body)
		}
	}
	mcpBody, _ := os.ReadFile(filepath.Join(home, ".cursor", "mcp.json"))
	if !strings.Contains(string(mcpBody), "127.0.0.1:9999") {
		t.Fatalf("unrelated server was rewritten:\n%s", mcpBody)
	}
}
