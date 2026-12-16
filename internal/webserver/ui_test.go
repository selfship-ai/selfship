package webserver_test

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/internal/apphome"

	"github.com/selfship-ai/selfship/internal/config"
	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/internal/webserver"
	"github.com/selfship-ai/selfship/pkg/storage"
)

func TestSessionUI(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	_ = seedSession(t, store, storage.Session{
		Tool: "cursor", SessionID: "old", Workspace: "/work/old",
		LastUpdatedAt: "2026-01-01T00:00:00Z", Model: "composer",
	}, []storage.Message{{
		SourceMessageID: "u", Seq: 1, Role: "user", Kind: storage.KindUserText,
		Text: "<script>alert(1)</script> old chat", Source: "t",
	}})

	newerRow, newerMsgs := seedSessionMsgs(t, store, storage.Session{
		Tool: "claude_code", SessionID: "new", Workspace: "/work/learn",
		LastUpdatedAt: "2026-02-01T15:04:00Z", Model: "opus", Branch: "main", PRNumber: "12",
	}, []storage.Message{
		{SourceMessageID: "1", Seq: 1, Role: "user", Kind: storage.KindUserText, Text: "build a cron", Source: "t", CreatedAt: "2026-02-01T15:00:00Z"},
		{SourceMessageID: "2", Seq: 2, Role: "assistant", Kind: storage.KindThinking, Text: "secret plan", Source: "t"},
		{SourceMessageID: "3", Seq: 3, Role: "assistant", Kind: storage.KindToolCall, ToolName: "Bash", Text: "go test", Source: "t"},
		{SourceMessageID: "4", Seq: 4, Role: "assistant", Kind: storage.KindAssistantText, Text: "shipped it", Source: "t"},
	})

	h := webserver.New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()

	remote := httptest.NewRequest(http.MethodGet, "/", nil)
	remoteRec := httptest.NewRecorder()
	h.ServeHTTP(remoteRec, remote)
	if remoteRec.Code != http.StatusForbidden {
		t.Fatalf("remote status = %d, want 403", remoteRec.Code)
	}

	index := localGet(t, h, "/")
	if index.Code != http.StatusOK {
		t.Fatalf("index status = %d", index.Code)
	}
	body := index.Body.String()
	if strings.Contains(body, "<script>alert") {
		t.Fatal("user text was not escaped")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatal("escaped title missing")
	}
	newAt := strings.Index(body, "build a cron")
	oldAt := strings.Index(body, "old chat")
	if newAt < 0 || oldAt < 0 || newAt > oldAt {
		t.Fatalf("sessions not newest-first: new=%d old=%d", newAt, oldAt)
	}
	if !strings.Contains(body, "Claude Code") || !strings.Contains(body, "#12") {
		t.Fatalf("index missing session fields:\n%s", body)
	}
	for _, want := range []string{
		"<th>When", "data-tz-abbr", "<th>Agent</th>", "<th>Session</th>",
		// Times reach the browser in UTC; app.js shows them in its own zone and names it.
		`<time class="local-time" datetime="2026-02-01T15:04:00Z">`,
		`data-tz-note`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("index missing %q", want)
		}
	}
	for _, gone := range []string{"<th>Outcome</th>", "<th>Reflection</th>", "<th>Learning</th>", "Evaluation model is not set"} {
		if strings.Contains(body, gone) {
			t.Errorf("index still shows %q", gone)
		}
	}

	detail := localGet(t, h, "/sessions/"+strconv.FormatInt(newerRow, 10))
	if detail.Code != http.StatusOK {
		t.Fatalf("detail status = %d", detail.Code)
	}
	page := detail.Body.String()
	for _, want := range []string{
		"build a cron",
		"shipped it",
		"Thinking",
		"secret plan",
		"Tool call · Bash",
		"go test",
		`id="session"`,
		"chat-bubble",
		"2 agent steps",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("detail missing %q", want)
		}
	}
	if strings.Index(page, "chat-bubble--agent") < strings.Index(page, "Thinking") {
		t.Fatal("tool blocks rendered before the agent bubble on the user turn")
	}
	msgAnchor := "m-" + strconv.FormatInt(newerMsgs[0].ID, 10)
	if !strings.Contains(page, `id="`+msgAnchor+`"`) {
		t.Fatal("message anchor missing")
	}
	for _, gone := range []string{"<h2>Learnings</h2>", "<h2>Reflection</h2>", "Outcome evidence", "Episode "} {
		if strings.Contains(page, gone) {
			t.Errorf("detail still shows %q", gone)
		}
	}
	if strings.Index(page, "<details>") > strings.Index(page, "secret plan") {
		t.Fatal("thinking text rendered outside the collapsed block")
	}
	missing := localGet(t, h, "/sessions/99999")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d", missing.Code)
	}

	health := httptest.NewRecorder()
	h.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/health", nil))
	if health.Code != http.StatusOK || !strings.Contains(health.Body.String(), `"status":"ok"`) {
		t.Fatalf("health = %d %s", health.Code, health.Body.String())
	}
}

func TestSessionUIPagesAndAgentFilter(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for i := 0; i < 101; i++ {
		text := ""
		if i == 0 || i == 100 {
			text = fmt.Sprintf("cursor-%d", i)
		}
		seedUISession(t, store, "cursor", fmt.Sprintf("c-%d", i), time.Date(2026, 6, 1, 0, 0, i, 0, time.UTC), text)
	}
	seedUISession(t, store, "claude_code", "claude-a", time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), "claude one")
	seedUISession(t, store, "claude_code", "claude-b", time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC), "claude two")

	h := webserver.New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()

	page1 := localGet(t, h, "/")
	body := page1.Body.String()
	if strings.Count(body, `<tr class="session">`) != 100 {
		t.Fatalf("page 1 rows = %d", strings.Count(body, `<tr class="session">`))
	}
	if !strings.Contains(body, "cursor-100") || strings.Contains(body, "cursor-0") || strings.Contains(body, "claude one") {
		t.Fatal("page 1 is not the latest 100 sessions")
	}
	if !strings.Contains(body, "Page 1 of 2") || !strings.Contains(body, `href="/?page=2"`) {
		t.Fatal("page 1 pager missing")
	}
	if !strings.Contains(body, `href="/" class="on"`) {
		t.Fatal("All is not selected")
	}
	if !strings.Contains(body, `href="/?agent=claude_code"`) || !strings.Contains(body, `href="/?agent=cursor"`) {
		t.Fatal("agent filter missing")
	}
	if !strings.Contains(body, "table-zebra") {
		t.Fatal("row striping missing")
	}
	css := localGet(t, h, "/static/app.css")
	if css.Code != http.StatusOK || !strings.Contains(css.Body.String(), "prefers-color-scheme") {
		t.Fatal("dark theme missing")
	}
	appJS := localGet(t, h, "/static/app.js")
	if appJS.Code != http.StatusOK || !strings.Contains(appJS.Body.String(), "settings-nav-link") {
		t.Fatal("app.js missing or wrong")
	}

	page2 := localGet(t, h, "/?page=2")
	older := page2.Body.String()
	if strings.Count(older, `<tr class="session">`) != 3 {
		t.Fatalf("page 2 rows = %d", strings.Count(older, `<tr class="session">`))
	}
	if !strings.Contains(older, "cursor-0") || !strings.Contains(older, "claude one") || strings.Contains(older, "cursor-100") {
		t.Fatal("page 2 contents wrong")
	}
	if !strings.Contains(older, `href="/"`) || !strings.Contains(older, "Page 2 of 2") {
		t.Fatal("page 2 pager missing")
	}

	claude := localGet(t, h, "/?agent=claude_code")
	filtered := claude.Body.String()
	if strings.Count(filtered, `<tr class="session">`) != 2 || !strings.Contains(filtered, "claude one") || strings.Contains(filtered, "cursor-100") {
		t.Fatal("claude filter wrong")
	}
	if !strings.Contains(filtered, `href="/?agent=claude_code" class="on"`) {
		t.Fatal("claude filter is not selected")
	}
	if strings.Contains(filtered, "Page 1 of") {
		t.Fatal("single page should not show a pager")
	}

	cursorPage := localGet(t, h, "/?agent=cursor&page=2")
	cur := cursorPage.Body.String()
	if strings.Count(cur, `<tr class="session">`) != 1 || !strings.Contains(cur, "cursor-0") || strings.Contains(cur, "claude one") {
		t.Fatal("cursor page 2 wrong")
	}
	if !strings.Contains(cur, "Page 2 of 2") || !strings.Contains(cur, `href="/?agent=cursor"`) {
		t.Fatal("cursor pager did not keep the agent")
	}

	none := localGet(t, h, "/?agent=nope")
	if !strings.Contains(none.Body.String(), "No sessions for this agent.") {
		t.Fatal("unknown agent should be empty")
	}
	bad := localGet(t, h, "/?page=0")
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("bad page status = %d", bad.Code)
	}
}

func seedUISession(t *testing.T, store *storage.Store, tool, sessionID string, at time.Time, text string) {
	t.Helper()
	var msgs []storage.Message
	if text != "" {
		msgs = []storage.Message{{
			SourceMessageID: "u", Seq: 1, Role: "user", Kind: storage.KindUserText, Text: text, Source: "t",
		}}
	}
	seedSession(t, store, storage.Session{
		Tool: tool, SessionID: sessionID, LastUpdatedAt: at.UTC().Format(time.RFC3339),
	}, msgs)
}

func TestSessionUIEmpty(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	h := webserver.New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()
	rec := localGet(t, h, "/")
	if !strings.Contains(rec.Body.String(), "No sessions yet") {
		t.Fatalf("empty index:\n%s", rec.Body.String())
	}
}

func TestSettingsPage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	h := webserver.New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()
	page := localGet(t, h, "/settings")
	if page.Code != http.StatusOK {
		t.Fatalf("settings status = %d body=%s", page.Code, page.Body.String())
	}
	body := page.Body.String()
	if !strings.Contains(body, "<h1>Settings</h1>") || !strings.Contains(body, `settings-section-title">Evaluation`) || !strings.Contains(body, "Agent runtime") || !strings.Contains(body, "Other ACP command") || !strings.Contains(body, "We recommend Fable 5.1, Opus 5.5, GPT Astra.") {
		t.Fatalf("settings page missing form:\n%s", body)
	}
	if !strings.Contains(body, "Web server address") || strings.Contains(body, "name=\"learn_enabled\"") || strings.Contains(body, "<h2>Learning</h2>") || !strings.Contains(body, `href="/settings"`) || !strings.Contains(body, ">Settings</span>") {
		t.Fatalf("settings page missing config fields:\n%s", body)
	}
	sidebarNav := body
	if i := strings.Index(body, `class="app-sidebar-nav"`); i >= 0 {
		if j := strings.Index(body[i:], "</nav>"); j >= 0 {
			sidebarNav = body[i : i+j]
		}
	}
	if strings.Contains(sidebarNav, "Evaluation") {
		t.Fatalf("primary nav still says Evaluation:\n%s", body)
	}
	if !strings.Contains(body, `#settings-evaluation`) {
		t.Fatalf("settings section nav missing Evaluation anchor:\n%s", body)
	}
	if !strings.Contains(body, `hx-boost="false"`) || !strings.Contains(body, "github.com/selfship-ai/selfship/issues") {
		t.Fatal("help link missing or not opted out of htmx boost")
	}
	if !strings.Contains(body, `id="command" readonly`) || strings.Contains(body, `name="command"`) {
		t.Fatalf("known command should be prefilled and read-only:\n%s", body)
	}
	if !strings.Contains(body, "[hidden] { display: none !important; }") {
		t.Fatal("hidden fields can still show when a stylesheet sets display")
	}
	models := localGet(t, h, "/settings/models?tool=not-installed")
	if models.Code != http.StatusNotFound {
		t.Fatalf("unknown agent status = %d", models.Code)
	}
	if !strings.Contains(body, `id="refresh-models"`) {
		t.Fatal("settings page missing refresh models")
	}
}

func TestSettingsUsesACPCatalogIDs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	raw := `{"model":"grok-4.7-high-fast","model_id":"grok-4.7","model_params":[{"id":"context","value":"256k"},{"id":"reasoning_effort","value":"high"},{"id":"fast","value":"true"}]}`
	if _, err := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: "s", Model: "grok-4.7-high-fast", RawMetadata: raw,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: "u", Model: "unknown",
	}); err != nil {
		t.Fatal(err)
	}
	h := webserver.New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()
	page := localGet(t, h, "/settings")
	if page.Code != http.StatusOK {
		t.Fatal(page.Code)
	}
	body := page.Body.String()
	want := "grok-4.7[context=256k,reasoning_effort=high,fast=true]"
	if !strings.Contains(body, want) || strings.Contains(body, "grok-4.7-high-fast") || strings.Contains(body, `>unknown<`) {
		t.Fatalf("catalog id missing from settings:\n%s", body)
	}
}

func TestRefreshAgentModelsCanBeSaved(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	binDir := t.TempDir()
	script := `#!/usr/bin/env python3
import json, os, sys
open(os.environ["SELFSHIP_TEST_ARGV"], "a").write(os.environ.get("CURSOR_API_KEY", "") + "\n")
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
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"sessionId":"s1","models":{"availableModels":[{"modelId":"composer-2.5[fast=false]","name":"composer-2.5"}]}}}), flush=True)
`
	logPath := filepath.Join(binDir, "keylog")
	t.Setenv("SELFSHIP_TEST_ARGV", logPath)
	path := filepath.Join(binDir, "cursor-agent")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	restore := evaluation.SetCommandLookupForTest(func(name string) (string, error) {
		if name == "cursor-agent" {
			return path, nil
		}
		return "", exec.ErrNotFound
	})
	t.Cleanup(restore)
	if _, err := evaluation.WriteAgentKey("cursor", "cursor-test-key"); err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	captured := "grok-4.7[context=256k,reasoning_effort=high,fast=false]"
	raw := `{"model":"grok-4.7-high","model_id":"grok-4.7","model_params":[{"id":"context","value":"256k"},{"id":"reasoning_effort","value":"high"},{"id":"fast","value":"false"}]}`
	if _, err := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: "s", Model: "grok-4.7-high", RawMetadata: raw,
	}); err != nil {
		t.Fatal(err)
	}
	srv := webserver.New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h := srv.Handler()
	if body := localGet(t, h, "/settings").Body.String(); !strings.Contains(body, captured) {
		t.Fatalf("captured model missing before refresh:\n%s", body)
	}
	refreshed := localPost(t, h, "/settings/models/refresh", url.Values{"tool": {"cursor"}})
	if refreshed.Code != http.StatusOK || !strings.Contains(refreshed.Body.String(), "composer-2.5[fast=false]") {
		t.Fatalf("refresh status=%d body=%s", refreshed.Code, refreshed.Body.String())
	}
	if body := localGet(t, h, "/settings").Body.String(); strings.Contains(body, captured) {
		t.Fatalf("captured model the agent does not list is still offered:\n%s", body)
	}
	if rejected := localPost(t, h, "/settings", url.Values{
		"mode": {"tool"}, "tool": {"cursor"}, "agent_model": {captured},
	}); rejected.Code == http.StatusSeeOther {
		t.Fatal("saved a model the agent's catalog does not list")
	}
	saved := localPost(t, h, "/settings", url.Values{
		"mode": {"tool"}, "tool": {"cursor"}, "agent_model": {"composer-2.5[fast=false]"},
	})
	if saved.Code != http.StatusSeeOther {
		t.Fatalf("save status=%d body=%s", saved.Code, saved.Body.String())
	}
	loaded, err := evaluation.Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Model != "composer-2.5[fast=false]" {
		t.Fatalf("saved model = %q", loaded.Model)
	}
	if err := os.WriteFile(logPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	temp := localPost(t, h, "/settings/models/refresh", url.Values{"tool": {"cursor"}, "agent_key": {"temporary-key"}})
	if temp.Code != http.StatusOK {
		t.Fatalf("temp refresh status=%d body=%s", temp.Code, temp.Body.String())
	}
	logged, err := os.ReadFile(logPath)
	if err != nil || strings.TrimSpace(string(logged)) != "temporary-key" {
		t.Fatalf("refresh used %q", logged)
	}
	kept, err := evaluation.ReadAPIKey(evaluation.AgentKeyFile("cursor"))
	if err != nil || kept != "cursor-test-key" {
		t.Fatalf("refresh rewrote the saved key: %q %v", kept, err)
	}
	if err := os.Remove(evaluation.AgentKeyFile("cursor")); err != nil {
		t.Fatal(err)
	}
	missing := localPost(t, h, "/settings/models/refresh", url.Values{"tool": {"cursor"}})
	if missing.Code == http.StatusOK || !strings.Contains(missing.Body.String(), "API key") {
		t.Fatalf("missing key status=%d body=%s", missing.Code, missing.Body.String())
	}
	if err := os.WriteFile(logPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	posted := localPost(t, h, "/settings/models/refresh", url.Values{"tool": {"cursor"}, "agent_key": {"posted-key"}})
	if posted.Code != http.StatusOK {
		t.Fatalf("posted refresh status=%d body=%s", posted.Code, posted.Body.String())
	}
	logged, err = os.ReadFile(logPath)
	if err != nil || strings.TrimSpace(string(logged)) != "posted-key" {
		t.Fatalf("unsaved refresh used %q", logged)
	}
	if evaluation.KeySaved(evaluation.AgentKeyFile("cursor")) {
		t.Fatal("refresh stored a key that was not saved")
	}
}

func TestSettingsSave(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	restore := evaluation.SetCommandLookupForTest(func(name string) (string, error) {
		switch name {
		case "hermes-acp", "cursor-agent", "agent", "opencode", "goose", "claude-agent-acp", "claude-code-acp", "codex-acp":
			return "", exec.ErrNotFound
		default:
			return exec.LookPath(name)
		}
	})
	t.Cleanup(restore)
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	h := webserver.New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()

	bad := localPost(t, h, "/settings", url.Values{
		"mode": {"openai"}, "base_url": {"ftp://bad"}, "openai_model": {"demo"}, "api_key": {"sk-should-not-land"},
	})
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("bad url status = %d", bad.Code)
	}
	if ct := bad.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("error content type = %q", ct)
	}
	if _, err := os.Stat(apphome.In(home, "evaluation_api_key")); !os.IsNotExist(err) {
		t.Fatal("invalid endpoint wrote an API key")
	}

	hermes := filepath.Join(home, ".hermes")
	if err := os.MkdirAll(hermes, 0o755); err != nil {
		t.Fatal(err)
	}
	hermesCfg := "model:\n  default: moonshotai/kimi-k3\n  provider: openrouter\n  base_url: https://openrouter.ai/api/v1/\n"
	if err := os.WriteFile(filepath.Join(hermes, "config.yaml"), []byte(hermesCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hermes, ".env"), []byte("OPENROUTER_API_KEY=sk-hermes-test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	saved := localPost(t, h, "/settings", url.Values{
		"mode": {"tool"}, "tool": {"hermes"}, "agent_model": {"moonshotai/kimi-k3"},
	})
	if saved.Code != http.StatusSeeOther {
		t.Fatalf("save status = %d body=%s", saved.Code, saved.Body.String())
	}
	loaded, err := evaluation.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := evaluation.Resolve(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ChatModel != "moonshotai/kimi-k3" || cfg.BaseURL != "https://openrouter.ai/api/v1" || cfg.APIKey != "sk-hermes-test" {
		t.Fatalf("resolved %+v", cfg)
	}
	unknown := localPost(t, h, "/settings", url.Values{
		"mode": {"tool"}, "tool": {"hermes"}, "agent_model": {"not-a-model"},
	})
	if unknown.Code != http.StatusBadRequest {
		t.Fatalf("unknown model status = %d", unknown.Code)
	}
	loaded, _ = evaluation.Load()
	if loaded.Model != "moonshotai/kimi-k3" {
		t.Fatalf("rejected save changed model to %q", loaded.Model)
	}

	endpoint := localPost(t, h, "/settings", url.Values{
		"mode": {"openai"}, "base_url": {"https://example.test/v1/"}, "openai_model": {"demo"}, "api_key": {"sk-good"},
	})
	if endpoint.Code != http.StatusSeeOther {
		t.Fatalf("endpoint save status = %d body=%s", endpoint.Code, endpoint.Body.String())
	}
	text, err := os.ReadFile(apphome.In(home, "config.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(text), "sk-good") {
		t.Fatal("api key was written into config.yml")
	}
	loaded, _ = evaluation.Load()
	cfg, err = evaluation.Resolve(loaded)
	if err != nil || cfg.APIKey != "sk-good" || cfg.BaseURL != "https://example.test/v1" || cfg.ChatModel != "demo" {
		t.Fatalf("endpoint cfg=%+v err=%v", cfg, err)
	}
	if loaded.Tool != "hermes" {
		t.Fatal("endpoint save dropped the installed-agent choice")
	}

	again := localPost(t, h, "/settings", url.Values{
		"mode": {"openai"}, "base_url": {"not a url"}, "openai_model": {"other"}, "api_key": {"sk-evil"},
	})
	if again.Code != http.StatusBadRequest {
		t.Fatalf("second bad url status = %d", again.Code)
	}
	key, err := evaluation.ReadAPIKey(evaluation.DefaultKeyFile())
	if err != nil || key != "sk-good" {
		t.Fatalf("key after rejected save = %q err=%v", key, err)
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := apphome.In(home, "config.yml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	seed := "version: 1\nnote: keep-me\n\nwebserver:\n  addr: 127.0.0.1:45117\n  data_dir: /tmp/selfship-data\n\nmcp:\n  addr: 127.0.0.1:45118\n\ntools:\n  cursor:\n    enabled: true\n    home: /tmp/cursor\n    hook_type: bridge\n\nlearn_enabled: false\nobsidian_vault: /vault\nevidence_enabled: true\nexport_enabled: true\ngithub:\n  repos:\n    - acme/widgets\n"
	if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	h := webserver.New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()

	page := localGet(t, h, "/settings")
	body := page.Body.String()
	if page.Code != http.StatusOK || !strings.Contains(body, `value="127.0.0.1:45117"`) || !strings.Contains(body, `value="/tmp/cursor"`) {
		t.Fatalf("page did not show the file:\n%s", body)
	}
	if strings.Contains(body, "Obsidian") || strings.Contains(body, "obsidian_vault") {
		t.Fatal("obsidian vault field is still on settings")
	}
	if strings.Contains(body, "GitHub") || strings.Contains(body, "evidence_enabled") || strings.Contains(body, "github_repos") {
		t.Fatal("github evidence settings are still on the page")
	}
	if strings.Contains(body, "Procedural export") || strings.Contains(body, "export_enabled") {
		t.Fatal("procedural export settings are still on the page")
	}
	if !strings.Contains(body, ">Cursor<") || !strings.Contains(body, `value="cursor" checked`) {
		t.Fatalf("tool missing or not enabled:\n%s", body)
	}

	saved := localPost(t, h, "/settings", url.Values{
		"webserver_addr": {"127.0.0.1:46000"},
		"data_dir":       {"/tmp/selfship-data"},
		"mcp_addr":       {"127.0.0.1:46001"},
		"log_json":       {"0", "1"},
		"tool_name":      {"cursor"},
		"tool_home":      {"/tmp/cursor"},
		"tool_hook":      {"bridge"},
		"mode":           {"openai"},
		"base_url":       {"https://example.test/v1/"},
		"openai_model":   {"demo"},
		"api_key":        {"sk-round-trip"},
	})
	if saved.Code != http.StatusSeeOther {
		t.Fatalf("save status = %d body=%s", saved.Code, saved.Body.String())
	}
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(text)
	if strings.Contains(got, "sk-round-trip") {
		t.Fatal("api key was written into config.yml")
	}
	if !strings.Contains(got, "note: keep-me") || !strings.Contains(got, "127.0.0.1:46000") {
		t.Fatalf("file after save:\n%s", got)
	}
	if strings.Contains(got, "obsidian_vault") || strings.Contains(got, "evidence_enabled") || strings.Contains(got, "export_enabled") || strings.Contains(got, "learn_enabled") || strings.Contains(got, "github:") || strings.Contains(got, "acme/widgets") {
		t.Fatalf("removed settings survived save:\n%s", got)
	}
	if !strings.Contains(got, "enabled: false") {
		t.Fatalf("tool stayed enabled:\n%s", got)
	}
	cfg, err := config.LoadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WebServerAddr != "127.0.0.1:46000" || !cfg.LogJSON {
		t.Fatalf("daemon config = %+v", cfg)
	}
	loaded, err := evaluation.Load()
	if err != nil || loaded.Mode != evaluation.ModeOpenAI || loaded.OpenAI.Model != "demo" {
		t.Fatalf("evaluation = %+v err=%v", loaded, err)
	}

	edited := strings.Replace(got, "127.0.0.1:46000", "127.0.0.1:46002", 1)
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	again := localGet(t, h, "/settings")
	if !strings.Contains(again.Body.String(), `value="127.0.0.1:46002"`) {
		t.Fatalf("page did not follow the file:\n%s", again.Body.String())
	}
}

func TestSettingsSaveKeepsFileWhenEvaluationIsRejected(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := apphome.In(home, "config.yml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	seed := "version: 1\nnote: keep-me\nwebserver:\n  addr: 127.0.0.1:45117\n  data_dir: /tmp/selfship-data\nmcp:\n  addr: 127.0.0.1:45118\nlearn_enabled: true\n"
	if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	h := webserver.New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()

	rec := localPost(t, h, "/settings", url.Values{
		"webserver_addr":   {"127.0.0.1:46020"},
		"data_dir":         {"/tmp/selfship-data"},
		"mcp_addr":         {"127.0.0.1:45118"},
		"log_json":         {"0"},
		"mode":             {"tool"},
		"tool":             {"hermes"},
		"agent_model_text": {""},
	})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Other settings were saved.") {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(text)
	if !strings.Contains(got, "127.0.0.1:46020") || !strings.Contains(got, "note: keep-me") || strings.Contains(got, "learn_enabled") {
		t.Fatalf("rejected evaluation dropped the other settings:\n%s", got)
	}
	if strings.Contains(got, "evaluation:") {
		t.Fatalf("rejected evaluation was written:\n%s", got)
	}
	loaded, err := evaluation.Load()
	if err != nil || loaded.Configured() {
		t.Fatalf("evaluation = %+v err=%v", loaded, err)
	}
}

func TestListModelsDoesNotForwardKeyOnRedirect(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	h := webserver.New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()
	var sawAuth string
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer evil.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/models", http.StatusFound)
	}))
	defer origin.Close()
	rec := localPost(t, h, "/settings/models", url.Values{
		"base_url": {origin.URL}, "api_key": {"sk-secret"},
	})
	if rec.Code == http.StatusOK {
		t.Fatalf("redirect was treated as a model list: %s", rec.Body.String())
	}
	if sawAuth != "" {
		t.Fatal("API key was sent to the redirect target")
	}
}

func localPost(t *testing.T, h http.Handler, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "127.0.0.1:9"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func localGet(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = "127.0.0.1:9"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func seedSession(t *testing.T, store *storage.Store, sess storage.Session, msgs []storage.Message) int64 {
	t.Helper()
	row, _ := seedSessionMsgs(t, store, sess, msgs)
	return row
}

func seedSessionMsgs(t *testing.T, store *storage.Store, sess storage.Session, msgs []storage.Message) (int64, []storage.Message) {
	t.Helper()
	rowid, err := store.UpsertSession(sess)
	if err != nil {
		t.Fatal(err)
	}
	for i := range msgs {
		msgs[i].SessionRowID = rowid
		msgs[i].Tool = sess.Tool
		msgs[i].SessionID = sess.SessionID
	}
	if _, err := store.CommitExtraction(rowid, msgs, storage.Watermark{Tool: sess.Tool, SessionID: sess.SessionID}); err != nil {
		t.Fatal(err)
	}
	stored, err := store.ListMessagesBySession(rowid)
	if err != nil {
		t.Fatal(err)
	}
	return rowid, stored
}
