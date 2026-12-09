package evaluation

import (
	"os"
	"strings"
	"testing"
)

func TestCommandEnvironPrefersStoredCredential(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "inherited")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "old-token")
	t.Setenv("CURSOR_API_KEY", "old-cursor")

	env := commandEnviron([]string{"CLAUDE_CODE_OAUTH_TOKEN=setup-token"})
	if got := environValue(env, "CLAUDE_CODE_OAUTH_TOKEN"); got != "setup-token" {
		t.Fatalf("token = %q", got)
	}
	if got := environValue(env, "ANTHROPIC_API_KEY"); got != "" {
		t.Fatalf("inherited Console key stayed set: %q", got)
	}
	if environValue(env, "SELFSHIP_EVALUATION") != "1" || environValue(env, "PATH") == "" {
		t.Fatal("command environment lost PATH or SELFSHIP_EVALUATION")
	}

	env = commandEnviron([]string{"ANTHROPIC_API_KEY=sk-ant-api03-stored"})
	if got := environValue(env, "ANTHROPIC_API_KEY"); got != "sk-ant-api03-stored" {
		t.Fatalf("api key = %q", got)
	}
	if got := environValue(env, "CLAUDE_CODE_OAUTH_TOKEN"); got != "" {
		t.Fatalf("inherited setup token stayed set: %q", got)
	}

	env = commandEnviron([]string{"CURSOR_API_KEY=stored"})
	if got := environValue(env, "CURSOR_API_KEY"); got != "stored" {
		t.Fatalf("cursor key = %q", got)
	}
}

func environValue(env []string, key string) string {
	prefix := key + "="
	found := ""
	for _, item := range env {
		if strings.HasPrefix(item, prefix) {
			found = strings.TrimPrefix(item, prefix)
		}
	}
	return found
}

func TestAgentAuthEnv(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, err := agentAuthEnv("cursor"); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Fatalf("cursor without a key: %v", err)
	}
	if _, err := WriteAgentKey("cursor", "crsr-test"); err != nil {
		t.Fatal(err)
	}
	prevOS := goos
	t.Cleanup(func() { goos = prevOS })
	goos = "linux"
	env, err := agentAuthEnv("cursor")
	if err != nil || len(env) != 1 || env[0] != "CURSOR_API_KEY=crsr-test" {
		t.Fatalf("linux cursor env = %v %v", env, err)
	}
	goos = "darwin"
	env, err = agentAuthEnv("cursor")
	if err != nil || len(env) != 2 || env[0] != "CURSOR_API_KEY=crsr-test" || env[1] != "AGENT_CLI_CREDENTIAL_STORE=file" {
		t.Fatalf("darwin cursor env = %v %v", env, err)
	}
	t.Setenv("AGENT_CLI_CREDENTIAL_STORE", "default")
	if got := environValue(commandEnviron(env), "AGENT_CLI_CREDENTIAL_STORE"); got != "file" {
		t.Fatalf("inherited credential store won: %q", got)
	}
	env, err = agentAuthEnv("claude_code")
	if err == nil {
		t.Fatalf("claude without a key: %v", env)
	}
	goos = prevOS
	info, err := os.Stat(AgentKeyFile("cursor"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}

	if _, err := WriteAgentKey("claude_code", "sk-ant-oat01-test"); err != nil {
		t.Fatal(err)
	}
	env, err = agentAuthEnv("claude_code")
	if err != nil || env[0] != "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-test" {
		t.Fatalf("claude token env = %v %v", env, err)
	}
	if _, err := WriteAgentKey("claude_code", "sk-ant-api03-test"); err != nil {
		t.Fatal(err)
	}
	env, err = agentAuthEnv("claude_code")
	if err != nil || env[0] != "ANTHROPIC_API_KEY=sk-ant-api03-test" {
		t.Fatalf("claude api env = %v %v", env, err)
	}
	if got := BlockedReason(Settings{Mode: ModeTool, Tool: "claude_code", Model: "opus"}); got != "" {
		t.Fatalf("saved claude key still blocked: %s", got)
	}
	if err := os.Remove(AgentKeyFile("claude_code")); err != nil {
		t.Fatal(err)
	}
	if got := BlockedReason(Settings{Mode: ModeTool, Tool: "claude_code", Model: "opus"}); !strings.Contains(got, "setup token") {
		t.Fatalf("blocked = %q", got)
	}
}
