package evaluation

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/selfship-ai/selfship/internal/apphome"
)

// goos is replaced in tests.
var goos = runtime.GOOS

// NeedsAgentKey reports whether this runtime authenticates with a key Selfship
// stores, instead of the desktop login keychain. The daemon is outside the
// GUI login session, so Cursor and Claude cannot read that keychain.
func NeedsAgentKey(id string) bool {
	return AgentKeyFile(id) != ""
}

// AgentKeyFile is the credential file for a runtime that needs one.
// The file is mode 0600 under ~/.selfship/sship-oss and is never written into config.yml.
func AgentKeyFile(id string) string {
	var name string
	switch id {
	case "cursor":
		name = "evaluation_cursor_key"
	case "claude_code":
		name = "evaluation_claude_key"
	default:
		return ""
	}
	home, _ := os.UserHomeDir()
	return apphome.In(home, name)
}

// BlockedReason is the skills-page sentence when the chosen runtime has no
// stored credential. An empty string means evaluation can run.
func BlockedReason(s Settings) string {
	if s.Mode != ModeTool || !NeedsAgentKey(s.Tool) || KeySaved(AgentKeyFile(s.Tool)) {
		return ""
	}
	return missingAgentKey(s.Tool).Error()
}

func missingAgentKey(id string) error {
	switch id {
	case "cursor":
		return fmt.Errorf("Cursor is chosen but no API key is set. Add one in Settings → Evaluation.")
	case "claude_code":
		return fmt.Errorf("Claude Code is chosen but no setup token is set. Add one in Settings → Evaluation.")
	default:
		return nil
	}
}

// WriteAgentKey stores a Cursor API key or a Claude setup token.
func WriteAgentKey(id, key string) (string, error) {
	path := AgentKeyFile(id)
	if path == "" {
		return "", fmt.Errorf("%s does not take a stored key", display(id))
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", missingAgentKey(id)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := writeFile(path, []byte(key+"\n"), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// SwapAgentKey writes the key and returns a function that restores the previous file.
func SwapAgentKey(id, key string) (path string, restore func(), err error) {
	path = AgentKeyFile(id)
	prev, readErr := os.ReadFile(path)
	had := readErr == nil
	path, err = WriteAgentKey(id, key)
	if err != nil {
		return "", nil, err
	}
	restore = func() {
		if !had {
			_ = os.Remove(path)
			return
		}
		_ = writeFile(path, prev, 0o600)
	}
	return path, restore, nil
}

// agentAuthEnv is the environment that signs the agent in.
// A Claude Console key (sk-ant-api…) is sent as ANTHROPIC_API_KEY.
// Anything else for Claude is the setup-token value, sent as CLAUDE_CODE_OAUTH_TOKEN.
func agentAuthEnv(id string) ([]string, error) {
	if !NeedsAgentKey(id) {
		return nil, nil
	}
	key, err := ReadAPIKey(AgentKeyFile(id))
	if err != nil {
		return nil, err
	}
	if key == "" {
		return nil, missingAgentKey(id)
	}
	switch id {
	case "cursor":
		env := []string{"CURSOR_API_KEY=" + key}
		if goos == "darwin" {
			// On macOS cursor-agent keeps its session in the login keychain
			// even with an API key, and fails from the daemon, which cannot
			// open that keychain. The file store keeps it in
			// ~/.cursor/auth.json (0600). Linux and Windows already use it.
			env = append(env, "AGENT_CLI_CREDENTIAL_STORE=file")
		}
		return env, nil
	case "claude_code":
		if strings.HasPrefix(key, "sk-ant-api") {
			return []string{"ANTHROPIC_API_KEY=" + key}, nil
		}
		return []string{"CLAUDE_CODE_OAUTH_TOKEN=" + key}, nil
	default:
		return nil, nil
	}
}

func withAgentAuth(id string, env []string) ([]string, error) {
	auth, err := agentAuthEnv(id)
	if err != nil {
		return nil, err
	}
	if len(auth) == 0 {
		return env, nil
	}
	out := append([]string{}, env...)
	return append(out, auth...), nil
}
