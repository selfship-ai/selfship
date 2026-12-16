package webserver_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/internal/webserver"
	"github.com/selfship-ai/selfship/pkg/storage"
)

func TestSkillsPage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.UpsertProposedSkills([]storage.SkillProposal{
		{Key: "commit-push", Title: "Commit and push", Body: "When the work is done, commit it.", Evidence: "Seen in several sessions.", Succeeded: 4, Corrected: 1,
			Verdict: "edit", VerdictReason: "No session ran the migration twice."},
		{Key: "review-plan", Title: "Review the plan", Body: "Read the plan and send the gaps back.", Evidence: "Repeated before implementation."},
	}); err != nil {
		t.Fatal(err)
	}
	h := webserver.New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()

	remote := httptest.NewRequest(http.MethodGet, "/skills", nil)
	remote.RemoteAddr = "10.1.1.1:9"
	remoteRec := httptest.NewRecorder()
	h.ServeHTTP(remoteRec, remote)
	if remoteRec.Code != http.StatusForbidden {
		t.Fatalf("remote status = %d", remoteRec.Code)
	}
	remotePost := httptest.NewRequest(http.MethodPost, "/skills/analyse", nil)
	remotePost.RemoteAddr = "10.1.1.1:9"
	remotePostRec := httptest.NewRecorder()
	h.ServeHTTP(remotePostRec, remotePost)
	if remotePostRec.Code != http.StatusForbidden {
		t.Fatalf("remote analyse status = %d", remotePostRec.Code)
	}

	page := localGet(t, h, "/skills")
	if page.Code != http.StatusOK {
		t.Fatalf("status = %d", page.Code)
	}
	body := page.Body.String()
	for _, want := range []string{
		"Commit and push",
		"When the work is done, commit it.",
		"Seen in several sessions.",
		"In the sessions behind this skill, 4 steps succeeded and 1 step was corrected.",
		"Corrected after checking against its sessions: No session ran the migration twice.",
		"Choose a model in",
		`href="/skills"`,
		`class="app-nav-item is-active"`,
		`>Accept<`,
		`type="button">Save<`,
		`>Analyse Now<`,
		`action="/skills/analyse"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(body, "Nothing to review yet") {
		t.Fatal("empty state shown beside proposals")
	}

	asked := localPost(t, h, "/skills/analyse", url.Values{})
	if asked.Code != http.StatusSeeOther || asked.Header().Get("Location") != "/skills?started=1" {
		t.Fatalf("analyse status = %d location %q", asked.Code, asked.Header().Get("Location"))
	}
	run, err := store.SkillRun()
	if err != nil {
		t.Fatal(err)
	}
	if !run.Requested {
		t.Fatal("analyse did not request a pass")
	}
	started := localGet(t, h, "/skills")
	if !strings.Contains(started.Body.String(), "Analysis will start after you choose a model") {
		t.Fatal("running notice missing")
	}
}

func TestSkillsPageLabelsThePreviousRun(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	keyPath, err := evaluation.WriteAPIKey("sk-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := evaluation.Save(evaluation.Settings{
		Mode:   evaluation.ModeOpenAI,
		OpenAI: evaluation.OpenAIConfig{BaseURL: "https://example.test/v1", Model: "demo", APIKeyFile: keyPath},
	}); err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	run, err := store.SkillRun()
	if err != nil {
		t.Fatal(err)
	}
	failedAt := time.Now().Add(-20 * time.Minute).Truncate(time.Second)
	run.Status = "error"
	run.Error = "inference: cursor-agent: Internal error: Failed to initialize session services"
	run.FinishedAt = failedAt
	if err := store.SaveSkillRun(run, run.RequestSeq); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkSkillRunStarted(failedAt.Add(15 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	h := webserver.New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()

	body := localGet(t, h, "/skills").Body.String()
	when := pageTimeTag(failedAt)
	for _, want := range []string{
		"Analysing your chats since " + pageTimeTag(failedAt.Add(15*time.Minute)),
		"The last run failed at " + when + ": inference: cursor-agent",
		"data-poll",
		`src="/static/skills.js"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("running page missing %q", want)
		}
	}

	run, _ = store.SkillRun()
	run.Status = "ok"
	run.Error = ""
	run.FinishedAt = failedAt.Add(16 * time.Minute)
	if err := store.SaveSkillRun(run, run.RequestSeq); err != nil {
		t.Fatal(err)
	}
	body = localGet(t, h, "/skills").Body.String()
	if strings.Contains(body, "data-poll") || strings.Contains(body, "Analysing your chats") || strings.Contains(body, "Failed to initialize") {
		t.Fatalf("finished page still shows the old run:\n%s", body)
	}
	if !strings.Contains(body, "The last run finished at "+pageTimeTag(run.FinishedAt)) {
		t.Fatalf("finished time missing:\n%s", body)
	}
}

// pageTimeTag is t as the skills page renders it: a <time> element holding
// the moment in UTC, which app.js shows in the browser's time zone.
func pageTimeTag(t time.Time) string {
	return `<time class="local-time" datetime="` + t.UTC().Format(time.RFC3339) + `" data-time-style="clock">` + pageTime(t) + `</time>`
}

// pageTime formats t as the skills page does: the time alone today, and the
// date too otherwise, so the test passes in the minutes after midnight.
func pageTime(t time.Time) string {
	local := t.Local()
	if y, m, d := time.Now().Date(); local.Year() == y && local.Month() == m && local.Day() == d {
		return local.Format("15:04")
	}
	if local.Year() != time.Now().Year() {
		return local.Format("Jan 2 2006, 15:04")
	}
	return local.Format("Jan 2, 15:04")
}
