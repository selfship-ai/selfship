package init

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"
)

// Claude Code reads the env block of ~/.claude/settings.json in every surface
// that runs it: the CLI, the desktop app's Code tab and the IDE extensions. A
// shell export would reach only the CLI, because an app opened from the Dock
// or Start menu does not read shell profiles.
const (
	envEnableTelemetry = "CLAUDE_CODE_ENABLE_TELEMETRY"
	envLogsExporter    = "OTEL_LOGS_EXPORTER"
	envProtocol        = "OTEL_EXPORTER_OTLP_PROTOCOL"
	envEndpoint        = "OTEL_EXPORTER_OTLP_ENDPOINT"
	envHeaders         = "OTEL_EXPORTER_OTLP_HEADERS"
	envLogsEndpoint    = "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"
	envLogsHeaders     = "OTEL_EXPORTER_OTLP_LOGS_HEADERS"
)

// otlpPath is where the daemon receives OTLP/HTTP exports. Claude Code appends
// /v1/logs to the endpoint.
const otlpPath = "/api/v1/otlp"

// TelemetryResult says what InstallClaudeTelemetry did.
type TelemetryResult struct {
	Installed bool
	// Skipped is why nothing was written, when another exporter is configured.
	Skipped string
}

// ClaudeTelemetryEndpoint is the OTLP endpoint Selfship writes for a daemon
// listening on webserverAddr.
func ClaudeTelemetryEndpoint(webserverAddr string) string {
	return "http://" + webserverAddr + otlpPath
}

// InstallClaudeTelemetry points Claude Code's OpenTelemetry log export at the
// local daemon by writing env entries into settings.json under claudeHome.
// Prompt and response text stay off: the hook already stores the transcript.
//
// Nothing is written when settings.json or a managed settings file already
// sends telemetry somewhere else. Claude Code exports to one endpoint, and
// managed settings win over the user's file.
func InstallClaudeTelemetry(claudeHome, webserverAddr, key string) (TelemetryResult, error) {
	if key == "" {
		return TelemetryResult{}, fmt.Errorf("claude telemetry: no ingest key")
	}
	endpoint := ClaudeTelemetryEndpoint(webserverAddr)
	for _, path := range managedSettingsPaths() {
		if reason := foreignTelemetry(readSettingsEnv(path), path); reason != "" {
			return TelemetryResult{Skipped: reason}, nil
		}
	}

	path := filepath.Join(claudeHome, "settings.json")
	doc := map[string]any{}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return TelemetryResult{}, err
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &doc); err != nil {
			return TelemetryResult{}, fmt.Errorf("claude telemetry: %s: %w", path, err)
		}
	}
	env, _ := doc["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	if reason := foreignTelemetry(env, path); reason != "" {
		return TelemetryResult{Skipped: reason}, nil
	}

	want := map[string]string{
		envEnableTelemetry: "1",
		envLogsExporter:    "otlp",
		envProtocol:        "http/protobuf",
		envEndpoint:        endpoint,
		envHeaders:         "Authorization=Bearer " + key,
	}
	changed := false
	for k, v := range want {
		if cur, _ := env[k].(string); cur != v {
			env[k] = v
			changed = true
		}
	}
	if !changed {
		clearClaudeTelemetryDeclined()
		return TelemetryResult{Installed: true}, nil
	}
	doc["env"] = env
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return TelemetryResult{}, err
	}
	// The file now holds the ingest key. Keep the owner's bits and drop the rest.
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm() &^ 0o077
	}
	if err := writeAtomic(path, append(out, '\n'), mode); err != nil {
		return TelemetryResult{}, err
	}
	clearClaudeTelemetryDeclined()
	return TelemetryResult{Installed: true}, nil
}

// RefreshClaudeTelemetryKey rewrites the bearer header after the ingest key is
// rotated. It changes nothing when Selfship's telemetry entries are not there.
func RefreshClaudeTelemetryKey(claudeHome, key string) error {
	path := filepath.Join(claudeHome, "settings.json")
	return editJSON(path, func(doc map[string]any) bool {
		env, _ := doc["env"].(map[string]any)
		if env == nil || !isSelfshipEndpoint(env[envEndpoint]) {
			return false
		}
		next := "Authorization=Bearer " + key
		if cur, _ := env[envHeaders].(string); cur == next {
			return false
		}
		env[envHeaders] = next
		return true
	})
}

// stripTelemetryDocument removes the env entries InstallClaudeTelemetry wrote.
// It acts only when the endpoint is Selfship's, and removes the other entries
// only when they still hold the values Selfship set.
func stripTelemetryDocument(doc map[string]any) bool {
	env, _ := doc["env"].(map[string]any)
	if env == nil || !isSelfshipEndpoint(env[envEndpoint]) {
		return false
	}
	delete(env, envEndpoint)
	if v, _ := env[envHeaders].(string); strings.HasPrefix(v, "Authorization=Bearer sship_ingest_") {
		delete(env, envHeaders)
	}
	for k, v := range map[string]string{
		envEnableTelemetry: "1",
		envLogsExporter:    "otlp",
		envProtocol:        "http/protobuf",
	} {
		if cur, _ := env[k].(string); cur == v {
			delete(env, k)
		}
	}
	if len(env) == 0 {
		delete(doc, "env")
	}
	return true
}

func isSelfshipEndpoint(v any) bool {
	s, _ := v.(string)
	s = strings.TrimRight(s, "/")
	if !strings.HasSuffix(s, otlpPath) {
		return false
	}
	host := strings.TrimSuffix(strings.TrimPrefix(s, "http://"), otlpPath)
	return strings.HasPrefix(host, "127.0.0.1:") || strings.HasPrefix(host, "localhost:")
}

// foreignTelemetry says why env already sends Claude Code telemetry somewhere
// other than Selfship, or "" when it does not.
func foreignTelemetry(env map[string]any, path string) string {
	if env == nil {
		return ""
	}
	str := func(k string) string { s, _ := env[k].(string); return strings.TrimSpace(s) }
	if ep := str(envEndpoint); ep != "" && !isSelfshipEndpoint(ep) {
		return fmt.Sprintf("%s sends Claude Code telemetry to %s", path, ep)
	}
	if ep := str(envLogsEndpoint); ep != "" && !isSelfshipEndpoint(ep) {
		return fmt.Sprintf("%s sends Claude Code logs to %s", path, ep)
	}
	if str(envLogsHeaders) != "" {
		return fmt.Sprintf("%s sets %s", path, envLogsHeaders)
	}
	if exp := str(envLogsExporter); exp != "" && exp != "otlp" {
		return fmt.Sprintf("%s sets %s=%s", path, envLogsExporter, exp)
	}
	if h := str(envHeaders); h != "" && !strings.HasPrefix(h, "Authorization=Bearer sship_ingest_") {
		return fmt.Sprintf("%s sets its own %s", path, envHeaders)
	}
	if v := str(envEnableTelemetry); v == "0" || strings.EqualFold(v, "false") {
		return fmt.Sprintf("%s turns Claude Code telemetry off", path)
	}
	return ""
}

func readSettingsEnv(path string) map[string]any {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc map[string]any
	if json.Unmarshal(data, &doc) != nil {
		return nil
	}
	env, _ := doc["env"].(map[string]any)
	return env
}

// managedSettingsPaths are the system-wide files that override the user's
// Claude Code settings. Overridable in tests.
var managedSettingsPaths = func() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/Library/Application Support/ClaudeCode/managed-settings.json"}
	case "windows":
		return []string{`C:\Program Files\ClaudeCode\managed-settings.json`}
	default:
		return []string{"/etc/claude-code/managed-settings.json"}
	}
}

// declinedFile records that the user said no to Claude Code telemetry, so
// selfship start does not ask again. A yes from init removes it.
const declinedFile = "claude_telemetry_declined"

// RecordClaudeTelemetryDeclined remembers a no.
func RecordClaudeTelemetryDeclined() error {
	dir := SelfshipHome()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, declinedFile), []byte("declined\n"), 0o644)
}

func clearClaudeTelemetryDeclined() {
	_ = os.Remove(filepath.Join(SelfshipHome(), declinedFile))
}

// OfferClaudeTelemetry reports whether selfship start should ask about Claude
// Code telemetry: it is not set up, the user has not said no, and no other
// exporter is configured.
func OfferClaudeTelemetry(claudeHome string) bool {
	if _, err := os.Stat(filepath.Join(SelfshipHome(), declinedFile)); err == nil {
		return false
	}
	for _, path := range managedSettingsPaths() {
		if foreignTelemetry(readSettingsEnv(path), path) != "" {
			return false
		}
	}
	env := readSettingsEnv(filepath.Join(claudeHome, "settings.json"))
	if env != nil && isSelfshipEndpoint(env[envEndpoint]) {
		return false
	}
	return foreignTelemetry(env, "") == ""
}

// ConfiguredWebserverAddr is webserver.addr from config.yml, or the default.
func ConfiguredWebserverAddr() string {
	const def = "127.0.0.1:45117"
	data, err := os.ReadFile(filepath.Join(SelfshipHome(), "config.yml"))
	if err != nil {
		return def
	}
	var doc struct {
		Webserver struct {
			Addr string `yaml:"addr"`
		} `yaml:"webserver"`
	}
	if yaml.Unmarshal(data, &doc) != nil || doc.Webserver.Addr == "" {
		return def
	}
	return doc.Webserver.Addr
}
