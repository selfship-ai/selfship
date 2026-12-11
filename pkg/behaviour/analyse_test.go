package behaviour

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/selfship-ai/selfship/pkg/inference"
	"github.com/selfship-ai/selfship/pkg/storage"
)

type stubChoiceClient struct {
	calls atomic.Int64
}

func (c *stubChoiceClient) Choice(_ context.Context, state any, instructions string, criteria map[string]string) (inference.ChoiceAnswer, error) {
	c.calls.Add(1)
	s, _ := state.(string)
	switch {
	case strings.Contains(instructions, "kind of work"):
		switch {
		case strings.Contains(s, "implement"):
			return inference.ChoiceAnswer{Choice: "build", Confidence: 0.9}, nil
		case strings.Contains(s, "run tests"):
			return inference.ChoiceAnswer{Choice: "verify", Confidence: 0.9}, nil
		default:
			return inference.ChoiceAnswer{Choice: "ship", Confidence: 0.9}, nil
		}
	case strings.Contains(instructions, "steering move"):
		if strings.Contains(s, "run tests") {
			return inference.ChoiceAnswer{Choice: "verify_first", Confidence: 0.85}, nil
		}
		return inference.ChoiceAnswer{Choice: "approve_ship", Confidence: 0.9}, nil
	default:
		if strings.Contains(s, "run tests") {
			return inference.ChoiceAnswer{Choice: "distrust_or_error", Confidence: 0.8}, nil
		}
		return inference.ChoiceAnswer{Choice: "ready_to_advance", Confidence: 0.9}, nil
	}
}

func TestAnalyseBuildsSummaryWorkflowsAndCachesLabels(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Insert 3 multi-turn sessions following Build -> Verify -> Ship.
	for _, sid := range []string{"s1", "s2", "s3"} {
		rowID, err := store.UpsertSession(storage.Session{
			Tool:          "cursor",
			SessionID:     sid,
			Workspace:     "/repo",
			LastUpdatedAt: "2026-10-01T00:00:00Z",
		})
		if err != nil {
			t.Fatal(err)
		}
		msgs := []storage.Message{
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "1", Seq: 1, Kind: "user_text", Role: "user", Text: "implement feature " + sid},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "2", Seq: 2, Kind: "assistant_text", Role: "assistant", Text: "Implemented."},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "3", Seq: 3, Kind: "user_text", Role: "user", Text: "run tests before shipping " + sid},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "4", Seq: 4, Kind: "assistant_text", Role: "assistant", Text: "All tests pass."},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "5", Seq: 5, Kind: "user_text", Role: "user", Text: "commit and push " + sid},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "6", Seq: 6, Kind: "assistant_text", Role: "assistant", Text: "Pushed."},
		}
		if _, err := store.CommitExtraction(rowID, msgs, storage.Watermark{Tool: "cursor", SessionID: sid}); err != nil {
			t.Fatal(err)
		}
	}

	client := &stubChoiceClient{}
	sum, newCalls, err := Analyse(context.Background(), store, client, "openrouter", "typesafe/jev-1.14")
	if err != nil {
		t.Fatal(err)
	}
	if sum.Sessions != 3 || sum.TotalTurns != 6 || sum.DecisionTurns != 6 {
		t.Fatalf("counts = %+v", sum)
	}
	if newCalls == 0 {
		t.Fatal("expected new label calls on first pass")
	}
	if len(sum.Workflows) == 0 || strings.Join(sum.Workflows[0].Steps, "->") != "Build->Verify->Ship" || sum.Workflows[0].Sessions != 3 {
		t.Fatalf("workflows = %+v", sum.Workflows)
	}
	if len(sum.Insights) == 0 {
		t.Fatal("expected lead insights")
	}

	// Second pass should hit behaviour_labels cache with 0 new model calls.
	before := client.calls.Load()
	_, newCalls2, err := Analyse(context.Background(), store, client, "openrouter", "typesafe/jev-1.14")
	if err != nil {
		t.Fatal(err)
	}
	if newCalls2 != 0 || client.calls.Load() != before {
		t.Fatalf("second pass made %d new calls, want 0", newCalls2)
	}
	if sum.Workflows[0].WholeSessions != 3 {
		t.Fatalf("whole sessions = %d, want 3", sum.Workflows[0].WholeSessions)
	}
}

func TestMineWorkflowsClosedLoopsAndShortSessions(t *testing.T) {
	seqs := map[string][]string{}
	// A one-step extension covers every session, so the shorter slices drop.
	for i := 0; i < 10; i++ {
		seqs[fmtID("long", i)] = []string{"build", "verify", "review", "ship"}
	}
	// Passage stays because the longer prefix covers only 6 of 10.
	for i := 0; i < 6; i++ {
		seqs[fmtID("pref", i)] = []string{"plan", "build", "verify", "ship"}
	}
	for i := 0; i < 4; i++ {
		seqs[fmtID("exact", i)] = []string{"build", "verify", "ship"}
	}
	// Same oscillation, entered from either end.
	for i := 0; i < 8; i++ {
		seqs[fmtID("loopa", i)] = []string{"research", "build", "research"}
	}
	for i := 0; i < 3; i++ {
		seqs[fmtID("loopb", i)] = []string{"build", "research", "build"}
	}
	// Whole sessions of two phases, with no longer path explaining them.
	for i := 0; i < 5; i++ {
		seqs[fmtID("short", i)] = []string{"build", "ship"}
	}

	got := mineWorkflows(seqs, 40)
	find := func(steps string, loop bool) (Workflow, bool) {
		for _, w := range got {
			if w.Loop == loop && strings.Join(w.Steps, ">") == steps {
				return w, true
			}
		}
		return Workflow{}, false
	}

	ship, ok := find("Build>Verify>Review>Ship", false)
	if !ok || ship.Sessions != 10 || ship.WholeSessions != 10 {
		t.Fatalf("closed 4-step = %+v", ship)
	}
	if _, ok := find("Build>Verify>Review", false); ok {
		t.Fatal("Build → Verify → Review is a slice of the 4-step path")
	}
	passage, ok := find("Build>Verify>Ship", false)
	if !ok || passage.Sessions != 10 || passage.WholeSessions != 4 {
		t.Fatalf("passage = %+v, want 10 sessions and 4 whole", passage)
	}
	loop, ok := find("Research>Build", true)
	if !ok || loop.Sessions != 11 {
		t.Fatalf("loop = %+v", loop)
	}
	short, ok := find("Build>Ship", false)
	if !ok || short.Sessions != 5 || short.WholeSessions != 5 {
		t.Fatalf("short whole session = %+v", short)
	}
	if _, ok := find("Build>Verify", false); ok {
		t.Fatal("Build → Verify is a common edge, not a workflow")
	}
}

func TestMineWorkflowsKeepsShortWholeSessionsPastTheCap(t *testing.T) {
	seqs := map[string][]string{}
	for i := 0; i < workflowCap; i++ {
		phase := "p" + strings.Repeat("x", i+1)
		for j := 0; j < 4; j++ {
			seqs[phase+"-a"+strings.Repeat("y", j+1)] = []string{phase, "verify", "ship"}
		}
		for j := 0; j < 2; j++ {
			seqs[phase+"-b"+strings.Repeat("y", j+1)] = []string{phase, "verify", "ship", "review"}
		}
	}
	for i := 0; i < 5; i++ {
		seqs["short-"+strings.Repeat("z", i+1)] = []string{"build", "ship"}
	}
	got := mineWorkflows(seqs, 250)
	if len(got) > workflowCap {
		t.Fatalf("workflows = %d, cap %d", len(got), workflowCap)
	}
	found := false
	for _, w := range got {
		if !w.Loop && strings.Join(w.Steps, ">") == "Build>Ship" && w.Sessions == 5 && w.WholeSessions == 5 {
			found = true
		}
	}
	if !found {
		t.Fatal("whole-session Build → Ship was dropped under the cap")
	}
}

func fmtID(prefix string, i int) string {
	return prefix + "-" + strings.Repeat("x", i+1)
}
