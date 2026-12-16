package evaluation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/pkg/inference"
)

const cliTimeout = 3 * time.Minute

// lookPath is replaced in tests. The default searches user install
// locations, because the daemon PATH is only the launchd default.
var lookPath = userLookPath

func cliBinary(id string) (string, error) {
	var names []string
	switch id {
	case "claude_code":
		names = []string{"claude"}
	case "codex":
		names = []string{"codex"}
	default:
		return "", fmt.Errorf("%s has no CLI runner", display(id))
	}
	for _, name := range names {
		if path, err := lookPath(name); err == nil && path != "" {
			return path, nil
		}
	}
	return "", fmt.Errorf("the %s command is not on PATH", names[0])
}

// AcceptModel reports whether a typed model name is allowed when the agent
// has no discovered model list.
func AcceptModel(agent Agent, model string) bool {
	model = strings.TrimSpace(model)
	if model == "" {
		return false
	}
	for _, item := range agent.Models {
		if item == model {
			return true
		}
	}
	if len(agent.Models) > 0 || !agent.Callable {
		return false
	}
	if len(model) > 160 {
		return false
	}
	for _, r := range model {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-' || r == '[' || r == ']' || r == '=' || r == ',':
		default:
			return false
		}
	}
	return true
}

func resolveCLI(id, model string) (inference.Config, error) {
	if _, err := agentAuthEnv(id); err != nil {
		return inference.Config{}, err
	}
	bin, err := cliBinary(id)
	if err != nil {
		return inference.Config{}, err
	}
	return inference.Config{
		ChatModel: model,
		Command: inference.Command{
			Model: model,
			Run: func(ctx context.Context, system, user string) (string, error) {
				return runCLI(ctx, id, bin, model, system, user)
			},
		},
	}, nil
}

func runCLI(ctx context.Context, id, bin, model, system, user string) (string, error) {
	text, err := runCLIOnce(ctx, id, bin, model, system, user)
	if err != nil {
		if hint := cliLoginHint(id, err.Error()); hint != "" {
			return "", fmt.Errorf("%s %w", hint, err)
		}
	}
	return text, err
}

// cliLoginHint names the fix when the CLI rejected its login. Claude reports
// "Not logged in" in its JSON result. Codex logs invalid_refresh_token when
// the ChatGPT login in ~/.codex/auth.json has expired.
func cliLoginHint(id, detail string) string {
	lower := strings.ToLower(detail)
	has := func(parts ...string) bool {
		for _, part := range parts {
			if strings.Contains(lower, part) {
				return true
			}
		}
		return false
	}
	switch id {
	case "claude_code":
		if has("not logged in", "please run /login", "invalid api key", "oauth token has expired", "authentication_error") {
			return "Claude Code rejected the stored key. Run claude setup-token and add the new token in Settings → Evaluation."
		}
	case "codex":
		if has("invalid_refresh_token", "please try signing in again", "not logged in", "codex login") {
			return "The Codex login has expired. Run codex login in a terminal, then run the analysis again."
		}
	}
	return ""
}

func runCLIOnce(ctx context.Context, id, bin, model, system, user string) (string, error) {
	if _, err := agentAuthEnv(id); err != nil {
		return "", err
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cliTimeout)
		defer cancel()
	}
	dir, err := os.MkdirTemp("", "selfship-eval-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	cmd, resultFile, err := cliCmd(ctx, id, bin, model, dir, system, user)
	if err != nil {
		return "", err
	}
	cmd.Dir = dir
	cmd.Env = commandEnviron(cliEnv(id))
	cmd = commandInUserSession(ctx, cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := trimCLI(stderr.String())
		if detail == "" {
			if buf, ok := cmd.Stdout.(*bytes.Buffer); ok {
				if _, cliErr := cliText(buf.String()); cliErr != nil {
					detail = trimCLI(cliErr.Error())
				}
			}
		}
		return "", fmt.Errorf("%s: %w: %s", display(id), err, detail)
	}
	if resultFile != "" {
		b, err := os.ReadFile(resultFile)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(string(b)) == "" {
			return "", fmt.Errorf("%s returned an empty response", display(id))
		}
		return string(b), nil
	}
	stdout := ""
	if cmd.Stdout != nil {
		if buf, ok := cmd.Stdout.(*bytes.Buffer); ok {
			stdout = buf.String()
		}
	}
	text, err := cliText(stdout)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("%s returned an empty response", display(id))
	}
	return text, nil
}

// claudeSettings turns off hooks for the evaluation call. Selfship's own Stop
// hook is an HTTP hook, so SELFSHIP_EVALUATION cannot suppress it, and the
// session is not persisted, so a captured hook would point at no transcript.
// Telemetry is off for the same reason: selfship init may have turned it on in
// ~/.claude/settings.json, and command-line settings win over that file.
const claudeSettings = `{"disableAllHooks":true,"env":{"CLAUDE_CODE_ENABLE_TELEMETRY":"0"}}`

func cliEnv(id string) []string {
	var env []string
	if id == "claude_code" {
		env = append(env, "CLAUDE_CODE_DISABLE_CLAUDE_MDS=1")
	}
	auth, err := agentAuthEnv(id)
	if err != nil {
		return env
	}
	return append(env, auth...)
}

func cliCmd(ctx context.Context, id, bin, model, dir, system, user string) (*exec.Cmd, string, error) {
	switch id {
	case "claude_code":
		// Not --bare: that mode ignores CLAUDE_CODE_OAUTH_TOKEN and accepts
		// only ANTHROPIC_API_KEY. A setup token has to ride the normal CLI.
		cmd := exec.CommandContext(ctx, bin,
			"-p",
			"--no-session-persistence",
			"--output-format", "json",
			"--tools", "",
			"--strict-mcp-config",
			"--settings", claudeSettings,
			"--system-prompt", strings.TrimSpace(system),
			"--model", model,
		)
		cmd.Stdin = strings.NewReader(user + "\n")
		cmd.Stdout = &bytes.Buffer{}
		return cmd, "", nil
	case "codex":
		out := filepath.Join(dir, "last.txt")
		cmd := exec.CommandContext(ctx, bin, "exec",
			"--sandbox", "read-only",
			"--ephemeral",
			"--skip-git-repo-check",
			"--color", "never",
			"-C", dir,
			"-m", model,
			"-o", out,
			"-",
		)
		cmd.Stdin = strings.NewReader(strings.TrimSpace(system) + "\n\n" + user + "\n")
		cmd.Stdout = &bytes.Buffer{}
		return cmd, out, nil
	default:
		return nil, "", fmt.Errorf("%s has no CLI runner", display(id))
	}
}

func cliText(stdout string) (string, error) {
	var last string
	saw := false
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var doc struct {
			Result  string `json:"result"`
			IsError bool   `json:"is_error"`
			Error   string `json:"error"`
		}
		if json.Unmarshal([]byte(line), &doc) != nil {
			continue
		}
		saw = true
		if doc.IsError || doc.Error != "" {
			msg := doc.Error
			if msg == "" {
				msg = doc.Result
			}
			if msg == "" {
				msg = "the agent CLI returned an error"
			}
			return "", fmt.Errorf("%s", msg)
		}
		if doc.Result != "" {
			last = doc.Result
		}
	}
	if last != "" {
		return last, nil
	}
	if saw {
		return "", fmt.Errorf("the agent CLI returned no result text")
	}
	return stdout, nil
}

func trimCLI(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 400 {
		return s[:400]
	}
	return s
}
