package evaluation

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/internal/apphome"

	initpkg "github.com/selfship-ai/selfship/internal/init"
	"github.com/selfship-ai/selfship/pkg/inference"
)

func TestSaveKeepsToolsAndOmitsKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := apphome.In(home, "config.yml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	original := "version: 1\n\ntools:\n  cursor:\n    enabled: true\n    home: /tmp/cursor\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	secret := "sk-test-evaluation-key"
	keyPath, err := WriteAPIKey(secret)
	if err != nil {
		t.Fatal(err)
	}
	err = Save(Settings{
		Mode:   ModeOpenAI,
		OpenAI: OpenAIConfig{BaseURL: "https://example.test/v1", Model: "demo", APIKeyFile: keyPath},
	})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if strings.Contains(text, secret) {
		t.Fatal("api key was written into config.yml")
	}
	if !strings.Contains(text, "enabled: true") || !strings.Contains(text, "cursor:") {
		t.Fatalf("tools section was dropped:\n%s", text)
	}
	if !strings.Contains(text, "mode: openai") || !strings.Contains(text, "https://example.test/v1") {
		t.Fatalf("evaluation section missing:\n%s", text)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Resolve(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ChatModel != "demo" || cfg.BaseURL != "https://example.test/v1" || cfg.APIKey != secret {
		t.Fatalf("resolved model=%q url=%q", cfg.ChatModel, cfg.BaseURL)
	}
}

func TestHermesAgentResolvesItsOwnEndpoint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	restoreLookPath(t, func(name string) (string, error) {
		if name == "hermes-acp" {
			return "", exec.ErrNotFound
		}
		return exec.LookPath(name)
	})
	hermes := filepath.Join(home, ".hermes")
	if err := os.MkdirAll(hermes, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "model:\n  default: moonshotai/kimi-k3\n  provider: openrouter\n  base_url: https://openrouter.ai/api/v1\n"
	if err := os.WriteFile(filepath.Join(hermes, "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hermes, ".env"), []byte("OPENROUTER_API_KEY=sk-hermes-test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	agents := Agents(map[string][]string{"hermes": {"qwen/qwen3.6-plus"}})
	var found Agent
	for _, agent := range agents {
		if agent.ID == "hermes" {
			found = agent
		}
	}
	if !found.Callable {
		t.Fatalf("hermes not callable: %+v", found)
	}
	if !has(found.Models, "moonshotai/kimi-k3") || !has(found.Models, "qwen/qwen3.6-plus") {
		t.Fatalf("models = %v", found.Models)
	}
	resolved, err := Resolve(Settings{Mode: ModeTool, Tool: "hermes", Model: "qwen/qwen3.6-plus"})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.BaseURL != "https://openrouter.ai/api/v1" || resolved.ChatModel != "qwen/qwen3.6-plus" || resolved.APIKey != "sk-hermes-test" {
		t.Fatalf("base=%q model=%q", resolved.BaseURL, resolved.ChatModel)
	}
}

func TestCursorIsListedButNotCallable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	restoreLookPath(t, func(string) (string, error) {
		return "", exec.ErrNotFound
	})
	cursor := filepath.Join(home, ".config", "Cursor", "User")
	if runtime.GOOS == "darwin" {
		cursor = filepath.Join(home, "Library", "Application Support", "Cursor", "User")
	}
	if err := os.MkdirAll(cursor, 0o755); err != nil {
		t.Fatal(err)
	}
	agents := Agents(map[string][]string{"cursor": {"grok-4.7-high"}})
	var found Agent
	for _, agent := range agents {
		if agent.ID == "cursor" {
			found = agent
		}
	}
	if found.ID == "" || found.Callable || !has(found.Models, "grok-4.7-high") {
		t.Fatalf("cursor = %+v", found)
	}
	if _, err := Resolve(Settings{Mode: ModeTool, Tool: "cursor", Model: "grok-4.7-high"}); err == nil {
		t.Fatal("expected cursor selection to be rejected")
	}
}

func TestAgentCLIs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	binDir := t.TempDir()
	argv := filepath.Join(binDir, "argv")
	t.Setenv("SELFSHIP_TEST_ARGV", argv)
	script := `#!/bin/sh
printf '%s\n' "$@" > "$SELFSHIP_TEST_ARGV"
printf '%s\n' "$SELFSHIP_EVALUATION" >> "$SELFSHIP_TEST_ARGV"
name=$(basename "$0")
if [ "$name" = "codex" ]; then
  out=""
  prev=""
  for a in "$@"; do
    if [ "$prev" = "-o" ]; then out="$a"; fi
    prev="$a"
  done
  printf '%s' '{"ok":true}' > "$out"
  exit 0
fi
printf '%s' '{"type":"result","result":"{\"ok\":true}"}'
`
	for _, name := range []string{"claude", "codex"} {
		path := filepath.Join(binDir, name)
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	restoreLookPath(t, func(name string) (string, error) {
		path := filepath.Join(binDir, name)
		if _, err := os.Stat(path); err != nil {
			return "", exec.ErrNotFound
		}
		return path, nil
	})

	cursorHome := filepath.Join(home, ".config", "Cursor", "User")
	if runtime.GOOS == "darwin" {
		cursorHome = filepath.Join(home, "Library", "Application Support", "Cursor", "User")
	}
	if err := os.MkdirAll(cursorHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"model":"opus"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteAgentKey("claude_code", "test-setup-token"); err != nil {
		t.Fatal(err)
	}

	claude, ok := Find("claude_code", nil)
	if !ok || !claude.Callable || !has(claude.Models, "opus") {
		t.Fatalf("claude = %+v", claude)
	}
	assertCLI(t, "claude_code", "opus", argv, []string{"--tools", "--strict-mcp-config", `{"disableAllHooks":true,"env":{"CLAUDE_CODE_ENABLE_TELEMETRY":"0"}}`, "--system-prompt\nsys"})
	if got, _ := os.ReadFile(argv); strings.Contains(string(got), "--bare") {
		t.Fatalf("--bare ignores the Claude OAuth login:\n%s", got)
	}

	codex, ok := Find("codex", nil)
	if !ok || !codex.Callable {
		t.Fatalf("codex = %+v", codex)
	}
	assertCLI(t, "codex", "gpt-5.5", argv, []string{"exec", "--sandbox", "read-only", "--ephemeral"})
}

func TestACPRuntimePrompt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	binDir := t.TempDir()
	logPath := filepath.Join(binDir, "log")
	t.Setenv("SELFSHIP_TEST_ARGV", logPath)
	script := `#!/usr/bin/env python3
import json, os, sys
open(os.environ["SELFSHIP_TEST_ARGV"], "a").write(" ".join(sys.argv) + " eval=" + os.environ.get("SELFSHIP_EVALUATION", "") + " skip=" + os.environ.get("HERMES_ACP_SKIP_CONFIGURED_MCP", "") + " cursor_key=" + os.environ.get("CURSOR_API_KEY", "") + "\n")
authed = False
while True:
    line = sys.stdin.readline()
    if not line:
        break
    msg = json.loads(line)
    if "id" not in msg:
        continue
    method, i = msg.get("method"), msg["id"]
    if method == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"protocolVersion":1,"authMethods":[{"id":"cursor_login"}]}}), flush=True)
    elif method == "authenticate":
        authed = True
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{}}), flush=True)
    elif method == "session/new":
        if not authed:
            print(json.dumps({"jsonrpc":"2.0","id":i,"error":{"message":"Authentication required"}}), flush=True)
        else:
            print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"sessionId":"s1","configOptions":[{"id":"model","category":"model","options":[{"value":"grok-4.7-high"},{"value":"moonshotai/kimi-k3"}]}]}}), flush=True)
    elif method == "session/set_config_option":
        open(os.environ["SELFSHIP_TEST_ARGV"], "a").write("config=" + json.dumps(msg.get("params")) + "\n")
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{}}), flush=True)
    elif method == "session/set_model":
        open(os.environ["SELFSHIP_TEST_ARGV"], "a").write("model=" + json.dumps(msg.get("params")) + "\n")
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{}}), flush=True)
    elif method == "session/prompt":
        print(json.dumps({"jsonrpc":"2.0","id":"perm-1","method":"session/request_permission","params":{}}), flush=True)
        reply = json.loads(sys.stdin.readline())
        if reply.get("id") != "perm-1" or "cancelled" not in json.dumps(reply):
            sys.exit("permission was not cancelled")
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":[{"type":"text","text":'{"ok":'},{"type":"text","text":"true}"}]}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"stopReason":"end_turn"}}), flush=True)
`
	path := filepath.Join(binDir, "cursor-agent")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	hermes := filepath.Join(binDir, "hermes-acp")
	if err := os.WriteFile(hermes, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	restoreLookPath(t, func(name string) (string, error) {
		switch name {
		case "cursor-agent", "hermes-acp":
			return filepath.Join(binDir, name), nil
		default:
			return "", exec.ErrNotFound
		}
	})
	cursor, ok := Find("cursor", nil)
	if !ok || !cursor.Callable || !strings.Contains(cursor.Reason, "ACP") {
		t.Fatalf("cursor = %+v", cursor)
	}
	if _, err := WriteAgentKey("cursor", "cursor-test-key"); err != nil {
		t.Fatal(err)
	}
	assertRuntime(t, "cursor", "grok-4.7-high", logPath, "cursor-agent acp")
	logged, err := os.ReadFile(logPath)
	if err != nil || !strings.Contains(string(logged), "cursor_key=cursor-test-key") {
		t.Fatalf("cursor key was not passed to the agent:\n%s", logged)
	}
	os.WriteFile(logPath, nil, 0o644)
	assertRuntime(t, "hermes", "moonshotai/kimi-k3", logPath, "hermes-acp")
	logged, _ = os.ReadFile(logPath)
	if !strings.Contains(string(logged), "skip=1") {
		t.Fatalf("hermes ACP did not skip configured MCP servers:\n%s", logged)
	}
}

func TestACPContinuesWhenModelSwitchIsUnsupported(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, err := WriteAgentKey("cursor", "cursor-test-key"); err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	script := `#!/usr/bin/env python3
import json, sys
while True:
    line = sys.stdin.readline()
    if not line:
        break
    msg = json.loads(line)
    if "id" not in msg:
        continue
    method, i = msg.get("method"), msg["id"]
    if method == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"protocolVersion":1}}), flush=True)
    elif method == "session/new":
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"sessionId":"s1","models":{"availableModels":[{"modelId":"listed"}]}}}), flush=True)
    elif method == "session/set_model":
        print(json.dumps({"jsonrpc":"2.0","id":i,"error":{"code":-32601,"message":"Method not found"}}), flush=True)
    elif method == "session/prompt":
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"{\"ok\":true}"}}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"stopReason":"end_turn"}}), flush=True)
`
	path := filepath.Join(binDir, "cursor-agent")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	restoreLookPath(t, func(name string) (string, error) {
		if name == "cursor-agent" {
			return path, nil
		}
		return "", exec.ErrNotFound
	})
	cfg, err := Resolve(Settings{Mode: ModeTool, Tool: "cursor", Model: "typed-model"})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := inference.New(cfg).ChatJSON(context.Background(), inference.ChatRequest{System: "sys", User: "user"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != `{"ok":true}` {
		t.Fatalf("content = %s", resp.Content)
	}
	listed, err := Resolve(Settings{Mode: ModeTool, Tool: "cursor", Model: "listed"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inference.New(listed).ChatJSON(context.Background(), inference.ChatRequest{System: "sys", User: "user"}); err == nil {
		t.Fatal("a listed model that the runtime rejected should fail the call")
	}
}

func assertRuntime(t *testing.T, tool, model, logPath, want string) {
	t.Helper()
	cfg, err := Resolve(Settings{Mode: ModeTool, Tool: tool, Model: model})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := inference.New(cfg).ChatJSON(context.Background(), inference.ChatRequest{System: "sys", User: "user"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != `{"ok":true}` {
		t.Fatalf("%s content = %s", tool, resp.Content)
	}
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logged), want) || !strings.Contains(string(logged), "eval=1") {
		t.Fatalf("%s log = %s", tool, logged)
	}
	if !strings.Contains(string(logged), `"configId": "model"`) || !strings.Contains(string(logged), `"value": "`+model+`"`) {
		t.Fatalf("%s model was not applied:\n%s", tool, logged)
	}
}

func assertCLI(t *testing.T, tool, model, argv string, want []string) {
	t.Helper()
	os.Remove(argv)
	cfg, err := Resolve(Settings{Mode: ModeTool, Tool: tool, Model: model})
	if err != nil {
		t.Fatal(err)
	}
	client := inference.New(cfg)
	resp, err := client.ChatJSON(context.Background(), inference.ChatRequest{System: "sys", User: "user"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != `{"ok":true}` {
		t.Fatalf("%s content = %s", tool, resp.Content)
	}
	got, err := os.ReadFile(argv)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if !strings.Contains(text, "\n1\n") && !strings.HasSuffix(strings.TrimSpace(text), "1") {
		t.Fatalf("%s did not set SELFSHIP_EVALUATION:\n%s", tool, text)
	}
	for _, part := range want {
		if !strings.Contains(text, part) {
			t.Fatalf("%s args missing %q:\n%s", tool, part, text)
		}
	}
}

func TestClaudeCLIFailureShowsResultError(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, err := WriteAgentKey("claude_code", "test-setup-token"); err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	script := `#!/bin/sh
cat >/dev/null
printf '%s\n' '{"type":"result","is_error":true,"result":"Not logged in · Please run /login"}'
exit 1
`
	path := filepath.Join(binDir, "claude")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	restoreLookPath(t, func(name string) (string, error) {
		if name == "claude" {
			return path, nil
		}
		return "", exec.ErrNotFound
	})
	cfg, err := resolveCLI("claude_code", "opus")
	if err != nil {
		t.Fatal(err)
	}
	_, err = inference.New(cfg).ChatJSON(context.Background(), inference.ChatRequest{System: "sys", User: "user"})
	if err == nil || !strings.Contains(err.Error(), "Not logged in") || !strings.Contains(err.Error(), "claude setup-token") {
		t.Fatalf("err = %v", err)
	}
}

func TestCodexCLIExpiredLoginNamesTheFix(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	binDir := t.TempDir()
	script := `#!/bin/sh
cat >/dev/null
echo 'ERROR codex_login::auth::manager: Failed to refresh token: 401 Unauthorized: {"error":{"message":"Could not validate your refresh token. Please try signing in again.","code":"invalid_refresh_token"}}' >&2
exit 1
`
	path := filepath.Join(binDir, "codex")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	restoreLookPath(t, func(name string) (string, error) {
		if name == "codex" {
			return path, nil
		}
		return "", exec.ErrNotFound
	})
	cfg, err := resolveCLI("codex", "gpt-5.5")
	if err != nil {
		t.Fatal(err)
	}
	_, err = inference.New(cfg).ChatJSON(context.Background(), inference.ChatRequest{System: "sys", User: "user"})
	if err == nil || !strings.Contains(err.Error(), "Run codex login") || !strings.Contains(err.Error(), "invalid_refresh_token") {
		t.Fatalf("err = %v", err)
	}
}

func TestCLILoginHintIgnoresOtherFailures(t *testing.T) {
	if hint := cliLoginHint("codex", "exit status 1: model gpt-9 not found"); hint != "" {
		t.Fatalf("codex hint = %q", hint)
	}
	if hint := cliLoginHint("claude_code", "exit status 1: overloaded"); hint != "" {
		t.Fatalf("claude hint = %q", hint)
	}
	if hint := cliLoginHint("cursor", "not logged in"); hint != "" {
		t.Fatalf("cursor hint = %q", hint)
	}
}

func restoreLookPath(t *testing.T, fn func(string) (string, error)) {
	t.Helper()
	prev := lookPath
	lookPath = fn
	t.Cleanup(func() { lookPath = prev })
}

func TestOpenHandsTomlEndpoint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".openhands")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	toml := "[llm]\nmodel = \"openai/gpt-4.1\"\nbase_url = \"https://openrouter.ai/api/v1\"\napi_key = \"sk-openhands\"\n"
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	agent, ok := Find("openhands", nil)
	if !ok || !agent.Callable || !has(agent.Models, "openai/gpt-4.1") {
		t.Fatalf("openhands = %+v ok=%v", agent, ok)
	}
	cfg, err := Resolve(Settings{Mode: ModeTool, Tool: "openhands", Model: "openai/gpt-4.1"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BaseURL != "https://openrouter.ai/api/v1" || cfg.APIKey != "sk-openhands" || cfg.ChatModel != "openai/gpt-4.1" {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestSavePreservesInitConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	tools := []initpkg.Tool{{
		Name: "cursor", HomeDir: "/tmp/cursor", HookType: "bridge", Enabled: true,
	}}
	if err := initpkg.WriteConfig(tools, "127.0.0.1:45117", "127.0.0.1:45118", apphome.In(home, "ingest_data")); err != nil {
		t.Fatal(err)
	}
	if err := Save(Settings{
		Mode:   ModeOpenAI,
		OpenAI: OpenAIConfig{BaseURL: "https://example.test/v1/", Model: "demo", APIKeyFile: DefaultKeyFile()},
	}); err != nil {
		t.Fatal(err)
	}
	addr, got, err := initpkg.ConfiguredTools()
	if err != nil {
		t.Fatal(err)
	}
	if addr != "127.0.0.1:45118" {
		t.Fatalf("mcp addr = %q", addr)
	}
	var cursor initpkg.Tool
	for _, tool := range got {
		if tool.Name == "cursor" {
			cursor = tool
		}
	}
	if !cursor.Enabled || cursor.HomeDir != "/tmp/cursor" || cursor.HookType != "bridge" {
		t.Fatalf("tools after save = %+v", got)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Mode != ModeOpenAI || loaded.OpenAI.BaseURL != "https://example.test/v1/" {
		t.Fatalf("settings = %+v", loaded)
	}
}

func TestSwapAPIKeyRestoresPrevious(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if _, err := WriteAPIKey("sk-old"); err != nil {
		t.Fatal(err)
	}
	_, restore, err := SwapAPIKey("sk-new")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadAPIKey(DefaultKeyFile())
	if err != nil || got != "sk-new" {
		t.Fatalf("key = %q err=%v", got, err)
	}
	restore()
	got, err = ReadAPIKey(DefaultKeyFile())
	if err != nil || got != "sk-old" {
		t.Fatalf("restored key = %q err=%v", got, err)
	}
}

func TestUnconfiguredResolve(t *testing.T) {
	if _, err := Resolve(Settings{}); err == nil {
		t.Fatal("expected missing evaluation settings to fail")
	}
}

func has(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func TestResolveListedModel(t *testing.T) {
	catalog := json.RawMessage(`{"models":{"availableModels":[
		{"modelId":"composer-2.5[fast=true]","name":"composer-2.5"},
		{"modelId":"grok-4.7[context=256k,reasoning_effort=high,fast=true]","name":"grok-4.7"},
		{"modelId":"grok-4.7[context=256k,reasoning_effort=low,fast=false]","name":"grok-4.7"},
		{"modelId":"gpt-5.6-sol[context=272k,reasoning=medium,fast=false]","name":"gpt-5.6-sol"}
	]}}`)
	grok := "grok-4.7[context=256k,reasoning_effort=high,fast=true]"
	cases := []struct {
		want string
		id   string
		ok   bool
	}{
		{want: "grok-4.7-high", id: grok, ok: true},
		{want: grok, id: grok, ok: true},
		{want: "composer-2.5", id: "composer-2.5[fast=true]", ok: true},
		{want: "gpt-5.6-sol-medium", id: "gpt-5.6-sol[context=272k,reasoning=medium,fast=false]", ok: true},
		{want: "grok-4.7-medium", ok: false},
		{want: "missing-model", ok: false},
	}
	for _, tc := range cases {
		id, ok := resolveListedModel(catalog, tc.want)
		if ok != tc.ok || id != tc.id {
			t.Fatalf("resolve(%q) = %q %v, want %q %v", tc.want, id, ok, tc.id, tc.ok)
		}
	}
}

func TestACPAppliesParameterizedModelID(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, err := WriteAgentKey("cursor", "cursor-test-key"); err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	logPath := filepath.Join(binDir, "log")
	t.Setenv("SELFSHIP_TEST_ARGV", logPath)
	script := `#!/usr/bin/env python3
import json, os, sys
while True:
    line = sys.stdin.readline()
    if not line:
        break
    msg = json.loads(line)
    if "id" not in msg:
        continue
    method, i = msg.get("method"), msg["id"]
    if method == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"protocolVersion":1}}), flush=True)
    elif method == "session/new":
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"sessionId":"s1","models":{"availableModels":[{"modelId":"grok-4.7[context=256k,reasoning_effort=high,fast=true]","name":"grok-4.7"}]}}}), flush=True)
    elif method == "session/set_model":
        open(os.environ["SELFSHIP_TEST_ARGV"], "a").write(json.dumps(msg.get("params")) + "\n")
        wanted = "grok-4.7[context=256k,reasoning_effort=high,fast=true]"
        if (msg.get("params") or {}).get("modelId") != wanted:
            print(json.dumps({"jsonrpc":"2.0","id":i,"error":{"code":-32602,"message":"Invalid params","data":{"message":"Invalid model value"}}}), flush=True)
        else:
            print(json.dumps({"jsonrpc":"2.0","id":i,"result":{}}), flush=True)
    elif method == "session/prompt":
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"{\"ok\":true}"}}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"stopReason":"end_turn"}}), flush=True)
`
	path := filepath.Join(binDir, "cursor-agent")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	restoreLookPath(t, func(name string) (string, error) {
		if name == "cursor-agent" {
			return path, nil
		}
		return "", exec.ErrNotFound
	})
	cfg, err := Resolve(Settings{Mode: ModeTool, Tool: "cursor", Model: "grok-4.7-high"})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := inference.New(cfg).ChatJSON(context.Background(), inference.ChatRequest{System: "sys", User: "user"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != `{"ok":true}` {
		t.Fatalf("content = %s", resp.Content)
	}
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logged), `grok-4.7[context=256k,reasoning_effort=high,fast=true]`) {
		t.Fatalf("model was not resolved:\n%s", logged)
	}
}
