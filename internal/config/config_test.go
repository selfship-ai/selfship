package config_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/selfship-ai/selfship/internal/config"
)

func TestParseDefaults(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg, err := config.Parse(nil)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if cfg.WebServerAddr != "127.0.0.1:45117" {
		t.Fatalf("WebServerAddr = %q", cfg.WebServerAddr)
	}
	if cfg.MCPAddr != "127.0.0.1:45118" {
		t.Fatalf("MCPAddr = %q", cfg.MCPAddr)
	}
	if cfg.DataDir == "" {
		t.Fatalf("DataDir is empty")
	}
}

func TestParseIgnoresAmbientOpenAIKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "sk-ambient")
	t.Setenv("OPENROUTER_API_KEY", "sk-router")
	t.Setenv("OPENAI_CHAT_MODEL", "gpt-4.1-mini")
	if _, err := config.Parse(nil); err != nil {
		t.Fatal(err)
	}
}

func TestParseFlags(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg, err := config.Parse([]string{"-webserver-addr=127.0.0.1:9999"})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if cfg.WebServerAddr != "127.0.0.1:9999" {
		t.Fatalf("WebServerAddr = %q", cfg.WebServerAddr)
	}
}

func TestLoadNestedConfig(t *testing.T) {
	home := t.TempDir()
	path := home + "/config.yml"
	body := []byte("version: 1\nnote: keep-me\nwebserver_addr: 127.0.0.1:1\nwebserver:\n  addr: 127.0.0.1:45119\n  data_dir: /data\nmcp:\n  addr: 127.0.0.1:45120\ntools:\n  cursor:\n    enabled: true\n    home: /tmp/cursor\n    hook_type: bridge\nlearn_enabled: false\nretrieval_enabled: true\npromotion_enabled: false\nobsidian_vault: /old-vault\nevidence_enabled: true\nexport_enabled: true\ngithub:\n  repos:\n    - acme/widgets\n")
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WebServerAddr != "127.0.0.1:45119" || cfg.MCPAddr != "127.0.0.1:45120" || cfg.DataDir != "/data" {
		t.Fatalf("nested config = %+v", cfg)
	}

	doc, err := config.LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Tools) != 1 || !doc.Tools[0].Enabled || doc.Tools[0].HookType != "bridge" {
		t.Fatalf("loaded tools = %+v", doc.Tools)
	}
	doc.WebServerAddr = "127.0.0.1:45121"
	doc.Tools[0].Enabled = false
	if err := config.SaveDocument(path, doc, nil); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(text, []byte("note: keep-me")) || !bytes.Contains(text, []byte("127.0.0.1:45121")) {
		t.Fatalf("file lost a key or the new address:\n%s", text)
	}
	if bytes.Contains(text, []byte("webserver_addr:")) {
		t.Fatalf("flat address survived:\n%s", text)
	}
	if bytes.Contains(text, []byte("obsidian_vault")) || bytes.Contains(text, []byte("evidence_enabled")) || bytes.Contains(text, []byte("export_enabled")) || bytes.Contains(text, []byte("learn_enabled")) || bytes.Contains(text, []byte("retrieval_enabled")) || bytes.Contains(text, []byte("promotion_enabled")) || bytes.Contains(text, []byte("github:")) || bytes.Contains(text, []byte("acme/widgets")) {
		t.Fatalf("removed settings survived:\n%s", text)
	}
	again, err := config.LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if again.WebServerAddr != "127.0.0.1:45121" {
		t.Fatalf("reloaded = %+v", again)
	}
	if len(again.Tools) != 1 || again.Tools[0].Enabled || again.Tools[0].Home != "/tmp/cursor" || again.Tools[0].HookType != "bridge" {
		t.Fatalf("tools = %+v", again.Tools)
	}
}

func TestLegacyListenersReadAsCurrentPorts(t *testing.T) {
	home := t.TempDir()
	path := home + "/config.yml"
	body := []byte("# selfship configuration\nversion: 1\nwebserver:\n  addr: 127.0.0.1:8787\n  data_dir: /data\nmcp:\n  addr: 127.0.0.1:8788\ntools:\n  cursor:\n    enabled: yes\n    home: /tmp/cursor\n    hook_type: bridge\n")
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := config.LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if doc.WebServerAddr != "127.0.0.1:45117" || doc.MCPAddr != "127.0.0.1:45118" || !doc.Tools[0].Enabled {
		t.Fatalf("doc = %+v tools=%+v", doc, doc.Tools)
	}
	doc.DataDir = "/data2"
	if err := config.SaveDocument(path, doc, nil); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(text, []byte("8787")) || bytes.Contains(text, []byte("8788")) {
		t.Fatalf("retired ports were written back:\n%s", text)
	}
	if !bytes.Contains(text, []byte("# selfship configuration")) || !bytes.Contains(text, []byte("enabled: true")) {
		t.Fatalf("header or tool flag was dropped:\n%s", text)
	}
}
