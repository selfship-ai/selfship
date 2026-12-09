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
