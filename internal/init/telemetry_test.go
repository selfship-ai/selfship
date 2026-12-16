package init

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testKey = "sship_ingest_abc"

func noManagedSettings(t *testing.T, paths ...string) {
	t.Helper()
	prev := managedSettingsPaths
	managedSettingsPaths = func() []string { return paths }
	t.Cleanup(func() { managedSettingsPaths = prev })
}

func readEnv(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	env, _ := doc["env"].(map[string]any)
	return env
}

func TestInstallClaudeTelemetryMergesEnvAndTightensMode(t *testing.T) {
	noManagedSettings(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	body := `{"theme":"dark","env":{"FOO":"bar"},"hooks":{"Stop":[]}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := InstallClaudeTelemetry(dir, "127.0.0.1:45117", testKey)
	if err != nil || !res.Installed || res.Skipped != "" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	env := readEnv(t, path)
	want := map[string]string{
		"FOO":                          "bar",
		"CLAUDE_CODE_ENABLE_TELEMETRY": "1",
		"OTEL_LOGS_EXPORTER":           "otlp",
		"OTEL_EXPORTER_OTLP_PROTOCOL":  "http/protobuf",
		"OTEL_EXPORTER_OTLP_ENDPOINT":  "http://127.0.0.1:45117/api/v1/otlp",
		"OTEL_EXPORTER_OTLP_HEADERS":   "Authorization=Bearer " + testKey,
	}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("%s = %v, want %s", k, env[k], v)
		}
	}
	if _, ok := env["OTEL_LOG_USER_PROMPTS"]; ok {
		t.Error("prompt logging must stay off")
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"theme": "dark"`) || !strings.Contains(string(data), `"Stop"`) {
		t.Fatalf("other settings lost:\n%s", data)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}

	// A second run with the same key changes nothing.
	before, _ := os.ReadFile(path)
	if _, err := InstallClaudeTelemetry(dir, "127.0.0.1:45117", testKey); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("second install rewrote the file")
	}
}

func TestInstallClaudeTelemetryCreatesSettings(t *testing.T) {
	noManagedSettings(t)
	dir := t.TempDir()
	if _, err := InstallClaudeTelemetry(dir, "127.0.0.1:45117", testKey); err != nil {
		t.Fatal(err)
	}
	if readEnv(t, filepath.Join(dir, "settings.json"))["OTEL_EXPORTER_OTLP_ENDPOINT"] == nil {
		t.Fatal("endpoint not written")
	}
}

func TestInstallClaudeTelemetrySkipsForeignExporter(t *testing.T) {
	cases := map[string]string{
		"endpoint":      `{"OTEL_EXPORTER_OTLP_ENDPOINT":"https://otel.example.com"}`,
		"logs endpoint": `{"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT":"https://otel.example.com/v1/logs"}`,
		"exporter":      `{"OTEL_LOGS_EXPORTER":"console"}`,
		"headers":       `{"OTEL_EXPORTER_OTLP_HEADERS":"x-api-key=secret"}`,
		"opted out":     `{"CLAUDE_CODE_ENABLE_TELEMETRY":"0"}`,
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			noManagedSettings(t)
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			body := `{"env":` + env + `}`
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			res, err := InstallClaudeTelemetry(dir, "127.0.0.1:45117", testKey)
			if err != nil || res.Installed || res.Skipped == "" {
				t.Fatalf("res=%+v err=%v", res, err)
			}
			if got, _ := os.ReadFile(path); string(got) != body {
				t.Fatalf("file changed:\n%s", got)
			}
		})
	}
}

func TestInstallClaudeTelemetrySkipsManagedExporter(t *testing.T) {
	managed := filepath.Join(t.TempDir(), "managed-settings.json")
	if err := os.WriteFile(managed, []byte(`{"env":{"OTEL_EXPORTER_OTLP_ENDPOINT":"https://corp.example.com"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	noManagedSettings(t, managed)
	dir := t.TempDir()
	res, err := InstallClaudeTelemetry(dir, "127.0.0.1:45117", testKey)
	if err != nil || res.Installed || !strings.Contains(res.Skipped, managed) {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "settings.json")); !os.IsNotExist(err) {
		t.Fatal("settings.json written despite managed exporter")
	}
}

func TestInstallClaudeTelemetryReplacesOldKey(t *testing.T) {
	noManagedSettings(t)
	dir := t.TempDir()
	if _, err := InstallClaudeTelemetry(dir, "127.0.0.1:45117", "sship_ingest_old"); err != nil {
		t.Fatal(err)
	}
	res, err := InstallClaudeTelemetry(dir, "127.0.0.1:45117", testKey)
	if err != nil || !res.Installed {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if got := readEnv(t, filepath.Join(dir, "settings.json"))["OTEL_EXPORTER_OTLP_HEADERS"]; got != "Authorization=Bearer "+testKey {
		t.Fatalf("headers = %v", got)
	}
}

func TestRefreshClaudeTelemetryKey(t *testing.T) {
	noManagedSettings(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")

	// No Selfship telemetry: nothing is written.
	if err := os.WriteFile(path, []byte(`{"env":{"FOO":"bar"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RefreshClaudeTelemetryKey(dir, "sship_ingest_new"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != `{"env":{"FOO":"bar"}}` {
		t.Fatalf("file changed:\n%s", got)
	}

	if _, err := InstallClaudeTelemetry(dir, "127.0.0.1:45117", testKey); err != nil {
		t.Fatal(err)
	}
	if err := RefreshClaudeTelemetryKey(dir, "sship_ingest_new"); err != nil {
		t.Fatal(err)
	}
	if got := readEnv(t, path)["OTEL_EXPORTER_OTLP_HEADERS"]; got != "Authorization=Bearer sship_ingest_new" {
		t.Fatalf("headers = %v", got)
	}
}

func TestUninstallRemovesTelemetryAndKeepsOtherEnv(t *testing.T) {
	noManagedSettings(t)
	home := t.TempDir()
	claude := filepath.Join(home, ".claude")
	path := filepath.Join(claude, "settings.json")
	if err := os.MkdirAll(claude, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"env":{"FOO":"bar"},"hooks":{"Stop":[{"hooks":[{"type":"http","url":"http://127.0.0.1:45117/webhook/claude_code"}]}]}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallClaudeTelemetry(claude, "127.0.0.1:45117", testKey); err != nil {
		t.Fatal(err)
	}
	if warnings := RemoveInstalledConfig(home); len(warnings) != 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, gone := range []string{"OTEL_", "CLAUDE_CODE_ENABLE_TELEMETRY", "webhook/claude_code", testKey} {
		if strings.Contains(text, gone) {
			t.Errorf("%q remained:\n%s", gone, text)
		}
	}
	if !strings.Contains(text, `"FOO": "bar"`) {
		t.Fatalf("other env removed:\n%s", text)
	}
}

func TestUninstallLeavesForeignTelemetry(t *testing.T) {
	doc := map[string]any{"env": map[string]any{
		"CLAUDE_CODE_ENABLE_TELEMETRY": "1",
		"OTEL_EXPORTER_OTLP_ENDPOINT":  "https://otel.example.com",
	}}
	if stripTelemetryDocument(doc) {
		t.Fatal("stripped another exporter's settings")
	}
	if len(doc["env"].(map[string]any)) != 2 {
		t.Fatal("env changed")
	}
}

func TestOfferClaudeTelemetry(t *testing.T) {
	noManagedSettings(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	claude := filepath.Join(home, ".claude")
	path := filepath.Join(claude, "settings.json")
	if err := os.MkdirAll(claude, 0o755); err != nil {
		t.Fatal(err)
	}

	if !OfferClaudeTelemetry(claude) {
		t.Fatal("no settings: want offer")
	}
	if err := os.WriteFile(path, []byte(`{"env":{"OTEL_EXPORTER_OTLP_ENDPOINT":"https://otel.example.com"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if OfferClaudeTelemetry(claude) {
		t.Fatal("foreign exporter: want no offer")
	}
	if err := os.WriteFile(path, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// A no is remembered; a later yes from init clears it.
	if err := RecordClaudeTelemetryDeclined(); err != nil {
		t.Fatal(err)
	}
	if OfferClaudeTelemetry(claude) {
		t.Fatal("declined: want no offer")
	}
	if _, err := InstallClaudeTelemetry(claude, "127.0.0.1:45117", testKey); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(SelfshipHome(), declinedFile)); !os.IsNotExist(err) {
		t.Fatal("install left the declined marker")
	}
	if OfferClaudeTelemetry(claude) {
		t.Fatal("installed: want no offer")
	}
}

func TestOfferClaudeTelemetrySkipsManagedExporter(t *testing.T) {
	managed := filepath.Join(t.TempDir(), "managed-settings.json")
	if err := os.WriteFile(managed, []byte(`{"env":{"OTEL_LOGS_EXPORTER":"console"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	noManagedSettings(t, managed)
	t.Setenv("HOME", t.TempDir())
	if OfferClaudeTelemetry(t.TempDir()) {
		t.Fatal("managed exporter: want no offer")
	}
}

func TestConfiguredWebserverAddr(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if got := ConfiguredWebserverAddr(); got != "127.0.0.1:45117" {
		t.Fatalf("default = %s", got)
	}
	if err := WriteConfig(nil, "127.0.0.1:45999", "127.0.0.1:45118", "/tmp/data"); err != nil {
		t.Fatal(err)
	}
	if got := ConfiguredWebserverAddr(); got != "127.0.0.1:45999" {
		t.Fatalf("configured = %s", got)
	}
}
