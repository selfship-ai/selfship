package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/internal/apphome"
	"github.com/selfship-ai/selfship/internal/ingestkey"
	"github.com/selfship-ai/selfship/pkg/storage"
)

const (
	cloudAgentTool        = "claude_code"
	cloudHostingAnthropic = "anthropic"
	cloudHostingSelf      = "self_hosted"
	cloudWaitFor          = 3 * time.Minute
	cloudStateFile        = "cloud_setup.json"

	cloudStepHarness = "harness"
	cloudStepHosting = "hosting"
	cloudStepAddress = "address"
	cloudStepScript  = "script"
	cloudStepEnv     = "env"
	cloudStepHook    = "hook"
	cloudStepPrompt  = "prompt"
	cloudStepCheck   = "check"
)

// cloudHookJSON runs the bridge on Stop, after each turn, and on SessionEnd,
// so a session that ends before its last turn finishes still posts. The
// daemon upserts by session id, so the second post updates the same row.
const cloudHookJSON = `{
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "/usr/local/bin/selfship-bridge --cloud claude_code"
          }
        ]
      }
    ],
    "SessionEnd": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "/usr/local/bin/selfship-bridge --cloud claude_code"
          }
        ]
      }
    ]
  }
}`

// cloudMergeJSON goes in the claude.ai organization's managed settings. By
// default Claude Code reads one managed source, and the organization's wins
// over the runner's file; merge applies the file's hooks as well.
const cloudMergeJSON = `{
  "managedSourcesBehavior": "merge"
}`

const cloudOneshot = `TRANSCRIPT=$(find "${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects" "$HOME/.claude/projects" /root/.claude/projects -name '*.jsonl' -type f 2>/dev/null | xargs -r ls -t | head -1)
test -n "$TRANSCRIPT"
python3 - "$TRANSCRIPT" <<'PY' | /usr/local/bin/selfship-bridge --cloud claude_code
import json, os, sys
print(json.dumps({
  "session_id": os.path.splitext(os.path.basename(sys.argv[1]))[0],
  "cwd": os.getcwd(),
  "transcript_path": sys.argv[1],
  "hook_event_name": "Stop",
}))
PY`

const cloudTailscale = `curl -fsSLO https://raw.githubusercontent.com/selfship-ai/selfship/main/scripts/tailscale-ingest.sh
bash tailscale-ingest.sh`

const cloudDevInstall = "This build is not a release, so the install line cannot name a module version. Install a release of Selfship, then open this page again."

var (
	errCloudOrigin = errors.New("address must be an https origin with no path")
	// A local build appends -g<commit> and maybe -dirty. The module tag is the semver.
	releaseTag = regexp.MustCompile(`^v?(\d+\.\d+\.\d+)(?:-g[0-9a-f]+(?:-dirty)?)?$`)
)

// cloudState is the wizard, saved under the app home so it can be resumed.
type cloudState struct {
	Agent         string           `json:"agent,omitempty"`
	Step          string           `json:"step,omitempty"`
	Hosting       string           `json:"hosting,omitempty"`
	Origin        string           `json:"origin,omitempty"`
	WaitingSince  time.Time        `json:"waiting_since,omitempty"`
	TimeoutLogged bool             `json:"timeout_logged,omitempty"`
	Matched       *cloudIngestMark `json:"matched,omitempty"`
	LastIngest    *cloudIngestMark `json:"last_ingest,omitempty"`
	// LastTelemetry is the last OpenTelemetry export stored.
	LastTelemetry *cloudTelemetryMark `json:"last_telemetry,omitempty"`
}

type cloudTelemetryMark struct {
	At        time.Time `json:"at"`
	Tool      string    `json:"tool"`
	SessionID string    `json:"session_id"`
}

type cloudIngestMark struct {
	At        time.Time `json:"at"`
	Tool      string    `json:"tool"`
	SessionID string    `json:"session_id"`
	RowID     int64     `json:"row_id"`
}

// SetCloudSetupPath stores the wizard file somewhere other than the app home.
func (s *Server) SetCloudSetupPath(path string) { s.cloudSetupPath = path }

// SetCloudKey replaces how the page reads the ingest key.
func (s *Server) SetCloudKey(load func() (string, error)) { s.cloudKey = load }

// SetFunnelOrigin replaces the Tailscale Funnel lookup.
func (s *Server) SetFunnelOrigin(lookup func() string) { s.funnelOrigin = lookup }

// SetCloudNow replaces the clock used for the wait step.
func (s *Server) SetCloudNow(now func() time.Time) { s.cloudNow = now }

func (s *Server) cloudPath() string {
	if s.cloudSetupPath != "" {
		return s.cloudSetupPath
	}
	return apphome.Dir(cloudStateFile)
}

func (s *Server) cloudClock() time.Time {
	if s.cloudNow != nil {
		return s.cloudNow().UTC()
	}
	return time.Now().UTC()
}

func (s *Server) loadIngestKeyForSetup() (string, error) {
	if s.cloudKey != nil {
		return s.cloudKey()
	}
	return ingestkey.Ensure()
}

func (s *Server) detectedOrigin() string {
	if s.funnelOrigin != nil {
		return s.funnelOrigin()
	}
	return detectFunnelOrigin()
}

func (s *Server) updateCloudState(fn func(*cloudState)) error {
	s.cloudMu.Lock()
	defer s.cloudMu.Unlock()
	st, err := readCloudState(s.cloudPath())
	if err != nil {
		var syntax *json.SyntaxError
		var typ *json.UnmarshalTypeError
		if !errors.As(err, &syntax) && !errors.As(err, &typ) {
			return err
		}
		if s.logger != nil {
			s.logger.Warn("cloud setup state reset", "component", "cloud", "error", err)
		}
		st = cloudState{}
	}
	fn(&st)
	return writeCloudState(s.cloudPath(), st)
}

func (s *Server) prepareCloudState() (cloudState, string, error) {
	s.cloudMu.Lock()
	defer s.cloudMu.Unlock()
	st, err := readCloudState(s.cloudPath())
	if err != nil {
		return cloudState{}, "", err
	}
	now := s.cloudClock()
	promoted := st.promote()
	phase := cloudPhase(st, now)
	changed := promoted
	if phase == "timeout" && !st.TimeoutLogged {
		st.TimeoutLogged = true
		changed = true
		if s.logger != nil {
			s.logger.Info("cloud setup timed out", "component", "cloud", "since", st.WaitingSince)
		}
	}
	if promoted && st.Matched != nil && s.logger != nil {
		s.logger.Info("cloud setup captured a session", "component", "cloud", "tool", st.Matched.Tool, "session_id", st.Matched.SessionID, "row_id", st.Matched.RowID)
	}
	if changed {
		if err := writeCloudState(s.cloudPath(), st); err != nil {
			return st, phase, err
		}
	}
	return st, phase, nil
}

// recordCloudIngest remembers the last accepted cloud post for the wait step.
func (s *Server) recordCloudIngest(sess storage.Session) {
	if sess.SessionID == "" {
		return
	}
	err := s.updateCloudState(func(st *cloudState) {
		mark := &cloudIngestMark{
			At:        s.cloudClock(),
			Tool:      sess.Tool,
			SessionID: sess.SessionID,
			RowID:     sess.ID,
		}
		st.LastIngest = mark
		if st.WaitingSince.IsZero() || sess.Tool != cloudAgentTool || mark.At.Before(st.WaitingSince) {
			return
		}
		if st.Matched != nil && !st.Matched.At.Before(st.WaitingSince) {
			return
		}
		st.Matched = mark
		if s.logger != nil {
			s.logger.Info("cloud setup captured a session", "component", "cloud", "tool", sess.Tool, "session_id", sess.SessionID, "row_id", sess.ID)
		}
	})
	if err != nil && s.logger != nil {
		s.logger.Warn("cloud setup state", "component", "cloud", "error", err)
	}
}

func (st *cloudState) promote() bool {
	if st.WaitingSince.IsZero() || st.LastIngest == nil {
		return false
	}
	if st.LastIngest.Tool != cloudAgentTool || st.LastIngest.At.Before(st.WaitingSince) {
		return false
	}
	if st.Matched != nil && !st.Matched.At.Before(st.WaitingSince) {
		return false
	}
	st.Matched = st.LastIngest
	return true
}

// cloudVisibleStep is the single screen the page shows. A check in progress
// wins over a saved earlier step so reopening the page returns to that check.
func cloudVisibleStep(st cloudState, phase string) string {
	if phase == "waiting" || phase == "timeout" || phase == "success" {
		return cloudStepCheck
	}
	step := st.Step
	if step == "" {
		switch {
		case st.Hosting != "" && st.Origin != "":
			step = cloudStepAfterAddress(st.Hosting)
		case st.Hosting != "":
			step = cloudStepAddress
		default:
			step = cloudStepHarness
		}
	}
	switch st.Hosting {
	case cloudHostingSelf:
		if step == cloudStepScript || step == cloudStepEnv || step == cloudStepHook {
			return cloudStepPrompt
		}
	case cloudHostingAnthropic:
		if step == cloudStepPrompt {
			return cloudStepScript
		}
	default:
		if step != cloudStepHarness && step != cloudStepHosting {
			return cloudStepHosting
		}
	}
	switch step {
	case cloudStepHarness, cloudStepHosting, cloudStepAddress, cloudStepScript, cloudStepEnv, cloudStepHook, cloudStepPrompt, cloudStepCheck:
		return step
	default:
		return cloudStepHarness
	}
}

func cloudStepAfterAddress(hosting string) string {
	if hosting == cloudHostingSelf {
		return cloudStepPrompt
	}
	return cloudStepScript
}

func cloudAdvanceStep(step string) string {
	switch step {
	case cloudStepScript:
		return cloudStepEnv
	case cloudStepEnv:
		return cloudStepHook
	case cloudStepHook, cloudStepPrompt:
		return cloudStepCheck
	default:
		return step
	}
}

func cloudRetreatStep(step, hosting string) string {
	switch step {
	case cloudStepHosting:
		return cloudStepHarness
	case cloudStepAddress:
		return cloudStepHosting
	case cloudStepScript, cloudStepPrompt:
		return cloudStepAddress
	case cloudStepEnv:
		return cloudStepScript
	case cloudStepHook:
		return cloudStepEnv
	case cloudStepCheck:
		if hosting == cloudHostingSelf {
			return cloudStepPrompt
		}
		return cloudStepHook
	default:
		return cloudStepHarness
	}
}

func cloudPhase(st cloudState, now time.Time) string {
	if st.Matched != nil && !st.WaitingSince.IsZero() && !st.Matched.At.Before(st.WaitingSince) && st.Matched.Tool == cloudAgentTool {
		return "success"
	}
	if st.WaitingSince.IsZero() {
		return ""
	}
	if !now.Before(st.WaitingSince.Add(cloudWaitFor)) {
		return "timeout"
	}
	return "waiting"
}

func readCloudState(path string) (cloudState, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cloudState{}, nil
	}
	if err != nil {
		return cloudState{}, err
	}
	var st cloudState
	if err := json.Unmarshal(raw, &st); err != nil {
		return cloudState{}, err
	}
	return st, nil
}

func writeCloudState(path string, st cloudState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func cloudReleaseTag(v string) (string, bool) {
	m := releaseTag.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return "", false
	}
	return "v" + m[1], true
}

func cloudBridgeInstall(version string) (string, bool) {
	tag, ok := cloudReleaseTag(version)
	if !ok {
		return "", false
	}
	return "GOBIN=/usr/local/bin go install github.com/selfship-ai/selfship/cmd/selfship-bridge@" + tag, true
}

func cloudSetupScript(version string) string {
	line, ok := cloudBridgeInstall(version)
	if !ok {
		return cloudDevInstall
	}
	return "#!/bin/bash\nset -euo pipefail\n" + line + "\n"
}

func cloudEnvBlock(origin, key string) string {
	return "APTSY_INGEST_URL=" + origin + "\nAPTSY_INGEST_KEY=" + key + "\n" + cloudTelemetryEnv(origin, key)
}

// cloudTelemetryEnv points Claude Code's OpenTelemetry log exporter at this
// machine, for the account, cost and tokens of each session. Prompt and
// response text stay off: the bridge already sends the transcript. A short
// export interval sends the last events before an idle cloud VM suspends.
func cloudTelemetryEnv(origin, key string) string {
	return "CLAUDE_CODE_ENABLE_TELEMETRY=1\n" +
		"OTEL_LOGS_EXPORTER=otlp\n" +
		"OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf\n" +
		"OTEL_EXPORTER_OTLP_ENDPOINT=" + origin + otlpPath + "\n" +
		"OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer " + key + "\n" +
		"OTEL_LOGS_EXPORT_INTERVAL=1000\n"
}

func cloudSelfHostedPrompt(version, origin, key string) string {
	install, ok := cloudBridgeInstall(version)
	if !ok {
		install = cloudDevInstall
	}
	var b strings.Builder
	b.WriteString("Install the Selfship bridge on the Claude Code runner image so sessions post chats to this machine.\n\n")
	b.WriteString("1. Install the bridge on the image, at the path the hook runs. Go 1.25 or newer is required.\n")
	b.WriteString("   " + install + "\n\n")
	b.WriteString("2. Set these in the environment Claude Code inherits, before a session starts, so the hooks see them. APTSY_INGEST_URL is the origin only, with no path. If it is unset, the bridge posts to https://aptsy.selfship.ai.\n")
	b.WriteString("   APTSY_INGEST_URL=" + origin + "\n")
	b.WriteString("   APTSY_INGEST_KEY=" + key + "\n")
	b.WriteString("   These send Claude Code's OpenTelemetry events (who ran the session, cost, tokens; no prompt or response text). CLAUDE_CODE_ENABLE_TELEMETRY alone does not send them; set every line:\n")
	for _, line := range strings.Split(strings.TrimSuffix(cloudTelemetryEnv(origin, key), "\n"), "\n") {
		b.WriteString("   " + line + "\n")
	}
	b.WriteString("\n")
	b.WriteString("3. Add these Stop and SessionEnd hooks where that runner loads Claude Code settings. Stop posts the chat after each turn. SessionEnd posts it again when the session ends, so a last turn that was interrupted is not lost. The command is the bridge itself. Claude Code passes the hook payload on stdin, including transcript_path, and the bridge reads that file. On a self-hosted runner that file can be under $CLAUDE_CONFIG_DIR/projects instead of ~/.claude/projects. Leave stdin alone: a wrapper that reads it first, or a script that exits unless some other URL is set, sends nothing.\n")
	b.WriteString("   Put them in the image's managed settings (/etc/claude-code/managed-settings.json on Linux) so every session runs them. A hook in the repository's .claude/settings.json runs for a session that uses that one repository. A thread inside a project does not run a repository hook.\n\n")
	b.WriteString(cloudHookJSON)
	b.WriteString("\n\n")
	b.WriteString("4. If your claude.ai organization sets managed settings (claude.ai > Organization settings > Claude Code > Managed settings), Claude Code uses those and ignores /etc/claude-code/managed-settings.json, so these hooks never run and nothing reports an error. Add this key to the organization's managed settings so both sources apply. It needs Claude Code 2.1.242 or newer.\n\n")
	b.WriteString(cloudMergeJSON)
	b.WriteString("\n\n")
	b.WriteString("   To check, start a new session and look for selfship-bridge in the Stop hook lines of $CLAUDE_CONFIG_DIR/claude-code-debug.txt.\n")
	return b.String()
}

func parseCloudOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return "", errCloudOrigin
	}
	if u.Path != "" && u.Path != "/" {
		return "", errCloudOrigin
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errCloudOrigin
	}
	return "https://" + u.Host, nil
}

func parseFunnelOrigin(status string) string {
	for _, line := range strings.Split(status, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "#")
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "-")
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "https://") {
			continue
		}
		origin, err := parseCloudOrigin(line)
		if err == nil && origin != "" {
			return origin
		}
	}
	return ""
}

func detectFunnelOrigin() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tailscale", "funnel", "status").Output()
	if err != nil {
		return ""
	}
	return parseFunnelOrigin(string(out))
}
