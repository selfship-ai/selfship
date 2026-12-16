package webserver

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/internal/apphome"
	"github.com/selfship-ai/selfship/pkg/behaviour"
	"github.com/selfship-ai/selfship/pkg/skills"
	"github.com/selfship-ai/selfship/pkg/storage"
)

func getBehaviour(t *testing.T, h http.Handler, target string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.RemoteAddr = "127.0.0.1:9"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d", target, rec.Code)
	}
	return rec.Body.String()
}

func TestBehaviourPageShowsOnePersonAtATime(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(skills.DirectionClassifierEnv, "")
	t.Setenv(skills.DirectionProviderEnv, "")
	t.Setenv(skills.TypesafeKeyEnv, "")
	t.Setenv(skills.OpenRouterKeyEnv, "")
	cfg := apphome.In(home, "config.yml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("people:\n  - name: Ana\n    emails: [ana@work.example]\n    unknown: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	summary := func(insight string, sessions, turns int) string {
		b, _ := json.Marshal(behaviour.Summary{
			Sessions: sessions, TotalTurns: turns, DecisionTurns: turns,
			Insights: []behaviour.Insight{{Title: insight, Metric: "1", Body: "b", Tone: "info"}},
		})
		return string(b)
	}
	if err := store.FinishBehaviourRun(time.Now().UTC(), 0, "ok", "", 30, 300, summary("Everyone insight", 30, 300)); err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceBehaviourPeople([]storage.BehaviourPerson{
		{Person: "person:Ana", Name: "Ana", Listed: true, Sessions: 20, Turns: 200, SummaryJSON: summary("Ana insight", 20, 200)},
		{Person: "email:bo@work.example", Name: "bo@work.example", Sessions: 10, Turns: 100, SummaryJSON: summary("Bo insight", 10, 100)},
	}); err != nil {
		t.Fatal(err)
	}
	// Dee has a session but no decisions, so the pass stored no summary.
	if _, err := store.UpsertSession(storage.Session{Tool: "claude_code", SessionID: "dee-1", HumanID: "dee@work.example"}); err != nil {
		t.Fatal(err)
	}
	h := New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()

	// No person in the URL: the person who claims unknown sessions.
	body := getBehaviour(t, h, "/behaviour")
	for _, want := range []string{"Ana insight", `id="beh-person-select"`, `<option value="person:Ana" selected>Ana</option>`, `>bo</option>`, `>dee</option>`, "All people", `class="beh-person-detail">20 sessions · 200 decisions`, "How and why Ana steers", `href="/behaviour/verify"`} {
		if !strings.Contains(body, want) {
			t.Errorf("default page missing %q", want)
		}
	}
	if strings.Contains(body, "Bo insight") || strings.Contains(body, "Everyone insight") {
		t.Error("default page shows someone else's summary")
	}

	body = getBehaviour(t, h, "/behaviour?person=email%3Abo%40work.example")
	if !strings.Contains(body, "Bo insight") || strings.Contains(body, "Ana insight") {
		t.Error("Bo's page does not show Bo's summary")
	}
	if !strings.Contains(body, `href="/behaviour/verify?person=email%3Abo%40work.example"`) {
		t.Error("links on Bo's page drop the person")
	}

	body = getBehaviour(t, h, "/behaviour?person=all")
	if !strings.Contains(body, "Everyone insight") || !strings.Contains(body, "30 sessions · 300 decisions") || !strings.Contains(body, "How and why everyone here steers") {
		t.Error("all-people page does not show the combined summary")
	}

	// Every view follows the picked person, Verify and AutoAlign included.
	for _, path := range []string{"/behaviour/verify", "/behaviour/autoalign"} {
		body = getBehaviour(t, h, path+"?person=email%3Abo%40work.example")
		if !strings.Contains(body, `<option value="email:bo@work.example" selected>`) || !strings.Contains(body, "10 sessions · 100 decisions") {
			t.Errorf("%s does not follow the picked person", path)
		}
	}

	body = getBehaviour(t, h, "/behaviour?person=email%3Adee%40work.example")
	for _, want := range []string{"No behaviour for dee@work.example yet", "none of their 1 session has a reply", `class="beh-person-detail">1 session · no decisions yet`} {
		if !strings.Contains(body, want) {
			t.Errorf("a person with sessions but no decisions: missing %q", want)
		}
	}

	if body := getBehaviour(t, h, "/behaviour/verify?person=email%3Adee%40work.example"); strings.Contains(body, "Verify learned behaviour") {
		t.Error("Verify offers predictions for a person with no decisions")
	}

	body = getBehaviour(t, h, "/behaviour?person=person%3ACy")
	if !strings.Contains(body, "No sessions belong to Cy yet") || !strings.Contains(body, `<option value="person:Cy" selected>Cy</option>`) {
		t.Error("a person with no sessions is not explained")
	}
}

func TestBehaviourPageWithoutPeopleShowsEveryone(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	b, _ := json.Marshal(behaviour.Summary{Sessions: 3, TotalTurns: 9, DecisionTurns: 9, Insights: []behaviour.Insight{{Title: "Everyone insight", Tone: "info"}}})
	if err := store.FinishBehaviourRun(time.Now().UTC(), 0, "ok", "", 3, 9, string(b)); err != nil {
		t.Fatal(err)
	}
	h := New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()
	body := getBehaviour(t, h, "/behaviour")
	if !strings.Contains(body, "Everyone insight") {
		t.Error("page without a people list does not show everyone")
	}
	if strings.Contains(body, `id="beh-person-select"`) {
		t.Error("picker shown with nobody to pick")
	}
}

func TestReplayValsIsValidJSON(t *testing.T) {
	raw := replayVals(3, "empirical", "email:a\x07\"b@x.example")
	var got struct {
		Index  int    `json:"index"`
		Mode   string `json:"mode"`
		Person string `json:"person"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	if got.Index != 3 || got.Mode != "empirical" || got.Person != "email:a\x07\"b@x.example" {
		t.Fatalf("got %+v", got)
	}
}

func TestAutoAlignCyclePickerActiveValue(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.FinishBehaviourRun(time.Now().UTC(), 0, "ok", "", 1, 1, "{}"); err != nil {
		t.Fatal(err)
	}
	h := New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()
	// The cycle picker now submits "active" instead of navigating with script.
	body := getBehaviour(t, h, "/behaviour/autoalign?cycle=active")
	if !strings.Contains(body, "Active cycle") {
		t.Error("cycle=active does not show the active cycle")
	}
}

func TestPersonPickerKeepsWholeEmailWhenShortFormClashes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg := apphome.In(home, "config.yml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("people:\n  - name: Bo\n    emails: [bo@work.example]\n    unknown: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, s := range []storage.Session{
		{Tool: "claude_code", SessionID: "s1", HumanID: "bo@work.example"},
		{Tool: "claude_code", SessionID: "s2", HumanID: "bo@side.example"},
		{Tool: "claude_code", SessionID: "s3", HumanID: "cy@side.example"},
	} {
		if _, err := store.UpsertSession(s); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.FinishBehaviourRun(time.Now().UTC(), 0, "ok", "", 0, 0, "{}"); err != nil {
		t.Fatal(err)
	}
	h := New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()
	body := getBehaviour(t, h, "/behaviour")
	for _, want := range []string{`>Bo</option>`, `>bo@side.example</option>`, `>cy</option>`, `id="beh-side"`} {
		if !strings.Contains(body, want) {
			t.Errorf("picker missing %q", want)
		}
	}
}
