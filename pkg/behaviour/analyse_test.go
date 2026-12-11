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
}
