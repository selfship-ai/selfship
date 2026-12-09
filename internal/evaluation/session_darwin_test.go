//go:build darwin

package evaluation

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/pkg/inference"
)

func TestUserSessionCommandStaysDirectOutsideTheService(t *testing.T) {
	t.Setenv("SELFSHIP_SERVICE", "")
	if _, ok := userSessionCommand(context.Background(), "/bin/echo", []string{"acp"}); ok {
		t.Fatal("a process outside the service should run the agent directly")
	}
}

func TestCommandInUserSessionStaysDirect(t *testing.T) {
	t.Setenv("SELFSHIP_SERVICE", "1")
	cmd := exec.Command("/bin/echo", "-p", "--bare")
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"HOME=/tmp/claude-home"}
	got := commandInUserSession(context.Background(), cmd)
	if got != cmd {
		t.Fatalf("args = %q", strings.Join(got.Args, " "))
	}
}

func TestServiceClaudeCLIUsesStoredLogin(t *testing.T) {
	t.Setenv("SELFSHIP_SERVICE", "1")
	t.Setenv("HOME", t.TempDir())
	binDir := t.TempDir()
	script := `#!/usr/bin/env python3
import sys
sys.stdin.read()
print('{"result":"{\\"ok\\":true}"}')
`
	path := filepath.Join(binDir, "claude")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	restore := SetCommandLookupForTest(func(name string) (string, error) {
		if name == "claude" {
			return path, nil
		}
		return "", exec.ErrNotFound
	})
	defer restore()
	if _, err := WriteAgentKey("claude_code", "test-setup-token"); err != nil {
		t.Fatal(err)
	}
	cfg, err := Resolve(Settings{Mode: ModeTool, Tool: "claude_code", Model: "opus"})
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
}

func TestUserSessionCommandStaysDirectInTheService(t *testing.T) {
	t.Setenv("SELFSHIP_SERVICE", "1")
	if _, ok := userSessionCommand(context.Background(), "/bin/echo", []string{"acp"}); ok {
		t.Fatal("the service runs the agent directly")
	}
}

func TestServiceACPPromptReusesStoredLogin(t *testing.T) {
	t.Setenv("SELFSHIP_SERVICE", "1")
	binDir := t.TempDir()
	script := `#!/usr/bin/env python3
import json, sys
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
        sys.exit("authenticate was called even though the session was already open")
    elif method == "session/new":
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"sessionId":"s1"}}), flush=True)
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
	restore := SetCommandLookupForTest(func(name string) (string, error) {
		if name == "cursor-agent" {
			return path, nil
		}
		return "", exec.ErrNotFound
	})
	defer restore()
	t.Setenv("HOME", t.TempDir())
	if _, err := WriteAgentKey("cursor", "cursor-test-key"); err != nil {
		t.Fatal(err)
	}
	cfg, err := Resolve(Settings{Mode: ModeTool, Tool: "cursor", Model: "composer-2.5"})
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
}

func TestServiceCursorUsesFileCredentialStore(t *testing.T) {
	t.Setenv("SELFSHIP_SERVICE", "1")
	t.Setenv("AGENT_CLI_CREDENTIAL_STORE", "")
	binDir := t.TempDir()
	seen := filepath.Join(binDir, "env.txt")
	script := `#!/usr/bin/env python3
import json, os, sys
open(os.environ["SELFSHIP_TEST_SEEN"], "w").write(os.environ.get("AGENT_CLI_CREDENTIAL_STORE", "") + " " + os.environ.get("CURSOR_API_KEY", ""))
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
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"sessionId":"s1"}}), flush=True)
    elif method == "session/set_model":
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{}}), flush=True)
    elif method == "session/prompt":
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"{\"ok\":true}"}}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"stopReason":"end_turn"}}), flush=True)
`
	path := filepath.Join(binDir, "cursor-agent")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SELFSHIP_TEST_SEEN", seen)
	restore := SetCommandLookupForTest(func(name string) (string, error) {
		if name == "cursor-agent" {
			return path, nil
		}
		return "", exec.ErrNotFound
	})
	defer restore()
	t.Setenv("HOME", t.TempDir())
	if _, err := WriteAgentKey("cursor", "cursor-test-key"); err != nil {
		t.Fatal(err)
	}
	cfg, err := Resolve(Settings{Mode: ModeTool, Tool: "cursor", Model: "composer-2.5"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inference.New(cfg).ChatJSON(context.Background(), inference.ChatRequest{System: "sys", User: "user"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "file cursor-test-key" {
		t.Fatalf("cursor-agent saw %q", got)
	}
}
