package webserver

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/pkg/cloudingest"
	"github.com/selfship-ai/selfship/pkg/storage"
)

func TestCloudReleaseTag(t *testing.T) {
	tag, ok := cloudReleaseTag("0.13.0")
	if !ok || tag != "v0.13.0" {
		t.Fatalf("tag = %q %v", tag, ok)
	}
	tag, ok = cloudReleaseTag("0.13.0-gabcdef-dirty")
	if !ok || tag != "v0.13.0" {
		t.Fatalf("local build tag = %q %v", tag, ok)
	}
	if _, ok := cloudReleaseTag("dev"); ok {
		t.Fatal("dev was treated as a release")
	}
	script := cloudSetupScript("dev")
	if script != cloudDevInstall {
		t.Fatalf("dev script = %q", script)
	}
	script = cloudSetupScript("0.13.0")
	if !strings.Contains(script, "selfship-bridge@v0.13.0") {
		t.Fatalf("script = %s", script)
	}
}

func TestCloudSnippets(t *testing.T) {
	env := cloudEnvBlock("https://machine.example.ts.net", "sship_ingest_test")
	for _, want := range []string{
		"APTSY_INGEST_URL=https://machine.example.ts.net",
		"APTSY_INGEST_KEY=sship_ingest_test",
		"CLAUDE_CODE_ENABLE_TELEMETRY=1",
		"OTEL_LOGS_EXPORTER=otlp",
		"OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf",
		"OTEL_EXPORTER_OTLP_ENDPOINT=https://machine.example.ts.net/api/v1/otlp",
		"OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer sship_ingest_test",
	} {
		if !strings.Contains(env, want) {
			t.Fatalf("env missing %q\n%s", want, env)
		}
	}
	// Prompt and response text stay off: the bridge sends the transcript.
	if strings.Contains(env, "OTEL_LOG_USER_PROMPTS") || strings.Contains(env, "OTEL_METRICS_EXPORTER") {
		t.Fatalf("env turns on more than logs:\n%s", env)
	}
	if !strings.Contains(cloudHookJSON, "/usr/local/bin/selfship-bridge --cloud claude_code") {
		t.Fatal("hook command missing")
	}
	var hooks struct {
		Hooks map[string][]struct {
			Hooks []struct{ Command string }
		}
	}
	if err := json.Unmarshal([]byte(cloudHookJSON), &hooks); err != nil {
		t.Fatalf("hook JSON: %v", err)
	}
	for _, event := range []string{"Stop", "SessionEnd"} {
		groups := hooks.Hooks[event]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 || groups[0].Hooks[0].Command != "/usr/local/bin/selfship-bridge --cloud claude_code" {
			t.Fatalf("%s hook does not run the bridge: %+v", event, groups)
		}
	}
	var merge map[string]string
	if err := json.Unmarshal([]byte(cloudMergeJSON), &merge); err != nil || merge["managedSourcesBehavior"] != "merge" {
		t.Fatalf("merge JSON: %v %v", merge, err)
	}
	prompt := cloudSelfHostedPrompt("0.13.0", "https://machine.example.ts.net", "sship_ingest_test")
	for _, want := range []string{
		"runner image",
		"selfship-bridge@v0.13.0",
		"APTSY_INGEST_URL=https://machine.example.ts.net",
		"APTSY_INGEST_KEY=sship_ingest_test",
		"managed settings",
		"/etc/claude-code/managed-settings.json",
		"selfship-bridge --cloud claude_code",
		"CLAUDE_CONFIG_DIR",
		"stdin",
		"CLAUDE_CODE_ENABLE_TELEMETRY alone does not send them",
		"CLAUDE_CODE_ENABLE_TELEMETRY=1",
		"OTEL_EXPORTER_OTLP_ENDPOINT=https://machine.example.ts.net/api/v1/otlp",
		"SessionEnd",
		"Organization settings > Claude Code > Managed settings",
		`"managedSourcesBehavior": "merge"`,
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q\n%s", want, prompt)
		}
	}
}

func TestParseCloudOrigin(t *testing.T) {
	got, err := parseCloudOrigin(" https://machine.example.ts.net/ ")
	if err != nil || got != "https://machine.example.ts.net" {
		t.Fatalf("origin = %q %v", got, err)
	}
	if _, err := parseCloudOrigin("https://machine.example.ts.net/api/v1/ingest"); err == nil {
		t.Fatal("path was accepted")
	}
	if _, err := parseCloudOrigin("http://machine.example.ts.net"); err == nil {
		t.Fatal("http was accepted")
	}
	origin, err := parseCloudOrigin("  ")
	if err != nil || origin != "" {
		t.Fatalf("blank = %q %v", origin, err)
	}
}

func TestParseFunnelOrigin(t *testing.T) {
	status := "# Funnel on:\n#     - https://pranavs-macbook-pro.taild1412b.ts.net\n"
	if got := parseFunnelOrigin(status); got != "https://pranavs-macbook-pro.taild1412b.ts.net" {
		t.Fatalf("funnel = %q", got)
	}
	if got := parseFunnelOrigin("Funnel is off"); got != "" {
		t.Fatalf("funnel = %q", got)
	}
}

func TestCloudSetupResumeAndWait(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	now := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
	srv := New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.SetCloudSetupPath(t.TempDir() + "/cloud_setup.json")
	srv.SetCloudKey(func() (string, error) { return "sship_ingest_test", nil })
	srv.SetIngestKeySource(func() string { return "sship_ingest_test" })
	srv.SetFunnelOrigin(func() string { return "https://machine.example.ts.net" })
	srv.SetCloudNow(func() time.Time { return now })
	h := srv.Handler()

	first := cloudGet(t, h, "/cloud")
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), "Claude Code") {
		t.Fatalf("first page = %d %s", first.Code, first.Body.String())
	}
	if strings.Contains(first.Body.String(), "Anthropic Hosted") || strings.Contains(first.Body.String(), "selfship-bridge@") || strings.Contains(first.Body.String(), "I've started a session") {
		t.Fatal("later steps shown on the harness screen")
	}

	agent := cloudPost(t, h, "/cloud/agent", url.Values{"agent": {"claude_code"}})
	if agent.Code != http.StatusSeeOther {
		t.Fatalf("agent = %d", agent.Code)
	}
	hostingPage := cloudGet(t, h, "/cloud").Body.String()
	if !strings.Contains(hostingPage, "Anthropic Hosted") || !strings.Contains(hostingPage, "Self Hosted") {
		t.Fatalf("hosting screen missing the choices:\n%s", hostingPage)
	}
	if strings.Contains(hostingPage, "HTTPS address") || strings.Contains(hostingPage, "Setup script") {
		t.Fatal("hosting screen shows a later step")
	}

	choice := cloudPost(t, h, "/cloud", url.Values{"hosting": {"anthropic"}})
	if choice.Code != http.StatusSeeOther {
		t.Fatalf("choice = %d", choice.Code)
	}
	addressPage := cloudGet(t, h, "/cloud").Body.String()
	if !strings.Contains(addressPage, "HTTPS address") || strings.Contains(addressPage, "Setup script") {
		t.Fatalf("address screen = %s", addressPage)
	}
	saved := cloudPost(t, h, "/cloud/origin", url.Values{"origin": {"https://machine.example.ts.net"}})
	if saved.Code != http.StatusSeeOther {
		t.Fatalf("save address = %d", saved.Code)
	}
	scriptPage := cloudGet(t, h, "/cloud").Body.String()
	if !strings.Contains(scriptPage, cloudDevInstall) || strings.Contains(scriptPage, "Environment variables") || strings.Contains(scriptPage, "I've started a session") {
		t.Fatalf("script screen shows another step:\n%s", scriptPage)
	}
	cloudContinue(t, h)
	envPage := cloudGet(t, h, "/cloud").Body.String()
	if !strings.Contains(envPage, "APTSY_INGEST_URL=https://machine.example.ts.net") || !strings.Contains(envPage, "APTSY_INGEST_KEY=sship_ingest_test") || strings.Contains(envPage, "Stop hook") {
		t.Fatalf("env screen = %s", envPage)
	}
	cloudContinue(t, h)
	hookPage := cloudGet(t, h, "/cloud").Body.String()
	if !strings.Contains(hookPage, "selfship-bridge --cloud claude_code") || strings.Contains(hookPage, "I've started a session") {
		t.Fatalf("hook screen = %s", hookPage)
	}
	cloudContinue(t, h)
	checkPage := cloudGet(t, h, "/cloud").Body.String()
	if !strings.Contains(checkPage, "I've started a session") || strings.Contains(checkPage, cloudDevInstall) || !strings.Contains(checkPage, `href="/cloud"`) {
		t.Fatalf("check screen = %s", checkPage)
	}

	// A cloud post before the wait button must not count.
	early := postCloudChat(t, h, "early-session")
	if early.Code != http.StatusOK {
		t.Fatalf("early ingest = %d %s", early.Code, early.Body.String())
	}
	srv.SetCloudNow(func() time.Time { return now.Add(time.Second) })
	start := cloudPost(t, h, "/cloud/wait", nil)
	if start.Code != http.StatusSeeOther {
		t.Fatalf("wait = %d", start.Code)
	}
	waiting := cloudGet(t, h, "/cloud")
	if !strings.Contains(waiting.Body.String(), "Waiting for a chat") {
		t.Fatalf("not waiting:\n%s", waiting.Body.String())
	}
	if strings.Contains(waiting.Body.String(), "early-session") {
		t.Fatal("a chat from before the button counted")
	}

	again := New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	again.SetCloudSetupPath(srv.cloudSetupPath)
	again.SetCloudKey(func() (string, error) { return "sship_ingest_test", nil })
	again.SetIngestKeySource(func() string { return "sship_ingest_test" })
	again.SetFunnelOrigin(func() string { return "" })
	again.SetCloudNow(func() time.Time { return now.Add(time.Minute) })
	resumed := cloudGet(t, again.Handler(), "/cloud")
	if !strings.Contains(resumed.Body.String(), "Waiting for a chat") || strings.Contains(resumed.Body.String(), "Setup script") {
		t.Fatalf("resume did not stay on the check:\n%s", resumed.Body.String())
	}
	savedState, err := os.ReadFile(srv.cloudSetupPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(savedState), "https://machine.example.ts.net") {
		t.Fatalf("saved address missing:\n%s", savedState)
	}

	later := postCloudChat(t, again.Handler(), "live-session")
	if later.Code != http.StatusOK {
		t.Fatalf("live ingest = %d %s", later.Code, later.Body.String())
	}
	got := cloudGet(t, again.Handler(), "/cloud/wait")
	if got.Code != http.StatusSeeOther {
		t.Fatalf("wait without htmx = %d", got.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "/cloud/wait", nil)
	req.RemoteAddr = "127.0.0.1:9"
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	again.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "live-session") || !strings.Contains(rec.Body.String(), "Open the session") {
		t.Fatalf("match fragment = %d\n%s", rec.Code, rec.Body.String())
	}

}

func TestCloudSetupTimeout(t *testing.T) {
	now := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
	srv := New("127.0.0.1:0", nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.SetCloudSetupPath(t.TempDir() + "/cloud_setup.json")
	srv.SetCloudKey(func() (string, error) { return "sship_ingest_test", nil })
	srv.SetFunnelOrigin(func() string { return "" })
	srv.SetCloudNow(func() time.Time { return now })
	h := srv.Handler()

	cloudPost(t, h, "/cloud", url.Values{"hosting": {"self_hosted"}})
	cloudPost(t, h, "/cloud/origin", url.Values{"origin": {"https://machine.example.ts.net"}})
	promptPage := cloudGet(t, h, "/cloud")
	if !strings.Contains(promptPage.Body.String(), "runner image") || !strings.Contains(promptPage.Body.String(), "sship_ingest_test") {
		t.Fatalf("self-hosted prompt missing:\n%s", promptPage.Body.String())
	}

	cloudPost(t, h, "/cloud/wait", nil)
	srv.SetCloudNow(func() time.Time { return now.Add(cloudWaitFor + time.Second) })
	timed := cloudGet(t, h, "/cloud")
	body := timed.Body.String()
	for _, want := range []string{"No chat has arrived yet", "selfship-bridge --cloud claude_code", helpIssuesURL} {
		if !strings.Contains(body, want) {
			t.Fatalf("timeout missing %q\n%s", want, body)
		}
	}

	cloudPost(t, h, "/cloud/reset", nil)
	reset := cloudGet(t, h, "/cloud")
	if strings.Contains(reset.Body.String(), "No chat has arrived yet") || !strings.Contains(reset.Body.String(), "I've started a session") {
		t.Fatalf("reset did not clear the wait:\n%s", reset.Body.String())
	}
}

func TestCloudWaitSadPaths(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	now := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
	path := t.TempDir() + "/cloud_setup.json"
	srv := New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.SetCloudSetupPath(path)
	srv.SetCloudKey(func() (string, error) { return "sship_ingest_test", nil })
	srv.SetIngestKeySource(func() string { return "sship_ingest_test" })
	srv.SetCloudNow(func() time.Time { return now })
	lookups := 0
	srv.SetFunnelOrigin(func() string {
		lookups++
		return ""
	})
	h := srv.Handler()

	remote := httptest.NewRequest(http.MethodGet, "/cloud", nil)
	remote.RemoteAddr = "203.0.113.8:9"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, remote)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("remote cloud page = %d", rec.Code)
	}

	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := cloudGet(t, h, "/cloud")
	if broken.Code != http.StatusOK || !strings.Contains(broken.Body.String(), "could not be read") {
		t.Fatalf("corrupt page = %d\n%s", broken.Code, broken.Body.String())
	}
	choice := cloudPost(t, h, "/cloud", url.Values{"hosting": {"anthropic"}})
	if choice.Code != http.StatusSeeOther {
		t.Fatalf("choice after corrupt file = %d", choice.Code)
	}
	recovered := cloudGet(t, h, "/cloud").Body.String()
	if !strings.Contains(recovered, "HTTPS address") || strings.Contains(recovered, "Setup script") {
		t.Fatal("choice did not recover onto the address step")
	}

	cloudPost(t, h, "/cloud/wait", nil)
	lookups = 0
	req := httptest.NewRequest(http.MethodGet, "/cloud/wait", nil)
	req.RemoteAddr = "127.0.0.1:9"
	req.Header.Set("HX-Request", "true")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if lookups != 0 {
		t.Fatalf("wait poll looked up funnel %d times", lookups)
	}
	other := cloudingest.Body{
		Tool:    "cursor",
		Session: cloudingest.Session{SessionID: "cursor-cloud"},
		Messages: []cloudingest.Message{{
			SourceMessageID: "u1", Seq: 0, Kind: storage.KindUserText, Role: "user", Text: "no",
		}},
	}
	if got := postIngestLocal(t, h, other); got.Code != http.StatusOK {
		t.Fatalf("cursor ingest = %d", got.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "cursor-cloud") || strings.Contains(rec.Body.String(), "received a chat") {
		t.Fatalf("another tool counted as the check:\n%s", rec.Body.String())
	}
}

func TestCloudOriginRejectsPath(t *testing.T) {
	srv := New("127.0.0.1:0", nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.SetCloudSetupPath(t.TempDir() + "/cloud_setup.json")
	srv.SetCloudKey(func() (string, error) { return "sship_ingest_test", nil })
	srv.SetFunnelOrigin(func() string { return "" })
	h := srv.Handler()
	cloudPost(t, h, "/cloud", url.Values{"hosting": {"anthropic"}})
	rec := cloudPost(t, h, "/cloud/origin", url.Values{"origin": {"https://machine.example.ts.net/api/v1/ingest"}})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=address") {
		t.Fatalf("origin = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	page := cloudGet(t, h, "/cloud?error=address")
	if !strings.Contains(page.Body.String(), "https origin") || strings.Contains(page.Body.String(), "Setup script") {
		t.Fatalf("error not shown on the address step:\n%s", page.Body.String())
	}
	blank := cloudPost(t, h, "/cloud/origin", url.Values{"origin": {"  "}})
	if blank.Code != http.StatusSeeOther || !strings.Contains(blank.Header().Get("Location"), "error=address") {
		t.Fatalf("blank origin = %d %s", blank.Code, blank.Header().Get("Location"))
	}
}

func postCloudChat(t *testing.T, h http.Handler, sessionID string) *httptest.ResponseRecorder {
	t.Helper()
	body := cloudingest.Body{
		Tool: cloudAgentTool,
		Session: cloudingest.Session{
			SessionID: sessionID,
			Workspace: "/workspace/app",
		},
		Messages: []cloudingest.Message{{
			SourceMessageID: "u1",
			Seq:             0,
			Kind:            storage.KindUserText,
			Role:            "user",
			Text:            "hello from cloud",
		}},
	}
	return postIngestLocal(t, h, body)
}

func postIngestLocal(t *testing.T, h http.Handler, body cloudingest.Body) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ingest", strings.NewReader(mustJSON(t, body)))
	req.RemoteAddr = "203.0.113.7:5000"
	req.Header.Set("Authorization", "Bearer sship_ingest_test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func mustJSON(t *testing.T, body cloudingest.Body) string {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func cloudContinue(t *testing.T, h http.Handler) {
	t.Helper()
	rec := cloudPost(t, h, "/cloud/next", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("continue = %d", rec.Code)
	}
}

func cloudGet(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = "127.0.0.1:9"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func cloudPost(t *testing.T, h http.Handler, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "127.0.0.1:9"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
