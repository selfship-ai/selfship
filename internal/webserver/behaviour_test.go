package webserver

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/pkg/behaviour"
	"github.com/selfship-ai/selfship/pkg/skills"
	"github.com/selfship-ai/selfship/pkg/storage"
)

func TestBehaviourPageRendersInsightsWorkflowsAndToggle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(skills.DirectionClassifierEnv, "")
	t.Setenv(skills.DirectionProviderEnv, "")
	t.Setenv(skills.TypesafeKeyEnv, "")
	t.Setenv(skills.OpenRouterKeyEnv, "")

	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Seed a summary with 8 workflows (6 initial + 2 hidden under "Show all").
	wfs := make([]behaviour.Workflow, 8)
	for i := range wfs {
		wfs[i] = behaviour.Workflow{Steps: []string{"Build", "Verify", "Ship"}, Sessions: 20 - i, SharePct: 10}
	}
	raw, _ := json.Marshal(behaviour.Summary{
		Sessions:       100,
		TotalTurns:     500,
		DecisionTurns:  450,
		SubstantivePct: 90,
		FrictionPct:    62,
		Insights: []behaviour.Insight{
			{Title: "Top friction driver: Distrust or error", Metric: "22% of decisions", Body: "Example insight.", Tone: "warn"},
		},
		Workflows: wfs,
		Whys: []behaviour.BarRow{
			{Key: "ready_to_advance", Label: "Ready to advance", Count: 150, Pct: 33.3},
			{Key: "distrust_or_error", Label: "Distrust or error", Count: 100, Pct: 22.2, IsFriction: true},
			{Key: "needs_research", Label: "Needs more research", Count: 80, Pct: 18},
		},
		DecisionTypes: []behaviour.BarRow{
			{Key: "pivot", Label: "Pivot / next task", Count: 100, Pct: 20},
			{Key: "verify_first", Label: "Verify first", Count: 80, Pct: 16},
			{Key: "approve_ship", Label: "Approve & ship", Count: 60, Pct: 12},
		},
	})
	if err := store.FinishBehaviourRun(time.Now().UTC(), 0, "ok", "", 100, 450, string(raw)); err != nil {
		t.Fatal(err)
	}
	if err := evaluation.WriteOpenRouterKey("sk-or-test"); err != nil {
		t.Fatal(err)
	}
	if err := evaluation.SaveLabels(evaluation.ConfigPath(), evaluation.LabelSettings{
		Classifier: evaluation.ClassifierLLM,
		Provider:   "openrouter",
		Model:      "typesafe/jev-1.14",
	}); err != nil {
		t.Fatal(err)
	}

	h := New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()
	req := httptest.NewRequest(http.MethodGet, "/behaviour", nil)
	req.RemoteAddr = "127.0.0.1:9"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	js := httptest.NewRecorder()
	jsReq := httptest.NewRequest(http.MethodGet, "/static/behaviour.js", nil)
	jsReq.RemoteAddr = "127.0.0.1:9"
	h.ServeHTTP(js, jsReq)
	if js.Code != http.StatusOK || !strings.Contains(js.Body.String(), "toggle-workflows") {
		t.Fatalf("behaviour.js status = %d", js.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Behaviour",
		"Key insights",
		"Top friction driver: Distrust or error",
		"Common workflows",
		"Show all 8 workflows",
		"Why you make decisions",
		"How you steer",
		`class="beh-radar"`,
		`data-radar-tip="Ready to advance"`,
		`data-radar-meta="33% · 150"`,
		"Ready to advance 33%",
		"Pivot / next task 20%",
		`href="/behaviour/verify"`,
		`settings-nav-link is-active" href="/behaviour"`,
		`src="/static/behaviour.js"`,
		`id="more-workflows" hidden`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("behaviour page missing %q", want)
		}
	}
	for _, absent := range []string{
		`hx-post="/behaviour/predict"`,
		"Verify learned behaviour",
	} {
		if strings.Contains(body, absent) {
			t.Errorf("overview page should not include %q", absent)
		}
	}

	verifyReq := httptest.NewRequest(http.MethodGet, "/behaviour/verify", nil)
	verifyReq.RemoteAddr = "127.0.0.1:9"
	verifyRec := httptest.NewRecorder()
	h.ServeHTTP(verifyRec, verifyReq)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("GET /behaviour/verify status = %d", verifyRec.Code)
	}
	vbody := verifyRec.Body.String()
	for _, want := range []string{
		"Verify learned behaviour",
		`hx-post="/behaviour/predict"`,
		`settings-nav-link is-active" href="/behaviour/verify"`,
	} {
		if !strings.Contains(vbody, want) {
			t.Errorf("verify page missing %q", want)
		}
	}

	// Seed turns so POST /behaviour/predict returns empirical probabilities.
	if err := store.ReplaceBehaviourTurns([]storage.BehaviourTurn{
		{Tool: "cursor", SessionID: "s1", Idx: 1, StartedAt: "2026-10-01T00:00:00Z", PrevIntent: "build", Intent: "debug", PrevFailed: 1, Phase: "early", DType: "correct_reject", Why: "distrust_or_error"},
		{Tool: "cursor", SessionID: "s2", Idx: 1, StartedAt: "2026-10-02T00:00:00Z", PrevIntent: "build", Intent: "debug", PrevFailed: 1, Phase: "early", DType: "correct_reject", Why: "distrust_or_error"},
		{Tool: "cursor", SessionID: "s3", Idx: 1, StartedAt: "2026-10-03T00:00:00Z", PrevIntent: "verify", Intent: "ship", PrevFailed: 0, Phase: "mid", DType: "approve_ship", Why: "ready_to_advance"},
	}); err != nil {
		t.Fatal(err)
	}
	predReq := httptest.NewRequest(http.MethodPost, "/behaviour/predict", strings.NewReader("scenario=test+failed&work_type=build&failed=failed&mode=empirical&options=Fix+the+test%0ASkip+and+commit"))
	predReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	predReq.RemoteAddr = "127.0.0.1:9"
	predRec := httptest.NewRecorder()
	h.ServeHTTP(predRec, predReq)
	if predRec.Code != http.StatusOK {
		t.Fatalf("POST /behaviour/predict status = %d, body = %s", predRec.Code, predRec.Body.String())
	}
	pbody := predRec.Body.String()
	for _, want := range []string{"Top steering moves", "Top underlying drivers", "Candidate choices", "Fix the test", "Correct / reject"} {
		if !strings.Contains(pbody, want) {
			t.Errorf("predict response missing %q", want)
		}
	}

	// POST /behaviour/analyse queues a pass and redirects.
	post := httptest.NewRequest(http.MethodPost, "/behaviour/analyse", nil)
	post.RemoteAddr = "127.0.0.1:9"
	prec := httptest.NewRecorder()
	h.ServeHTTP(prec, post)
	if prec.Code != http.StatusSeeOther {
		t.Fatalf("POST /behaviour/analyse status = %d, want 303", prec.Code)
	}
	st, err := store.BehaviourRunState()
	if err != nil || !st.Requested {
		t.Fatalf("behaviour run state = %+v err = %v, want requested=true", st, err)
	}
}
