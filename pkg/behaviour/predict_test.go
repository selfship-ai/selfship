package behaviour

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/pkg/inference"
	"github.com/selfship-ai/selfship/pkg/storage"
)

type stubPredictClient struct {
	calls int
}

func (s *stubPredictClient) Choice(_ context.Context, _ any, instructions string, criteria map[string]string) (inference.ChoiceAnswer, error) {
	s.calls++
	switch {
	case strings.Contains(instructions, "candidate choices"):
		probs := map[string]float64{}
		for k := range criteria {
			probs[k] = 0.1
		}
		probs["option_1"] = 0.65
		probs["option_2"] = 0.25
		return inference.ChoiceAnswer{Choice: "option_1", Confidence: 0.65, Probabilities: probs}, nil
	case strings.Contains(instructions, "steering move"):
		return inference.ChoiceAnswer{
			Choice:     "correct_reject",
			Confidence: 0.55,
			Probabilities: map[string]float64{
				"correct_reject":  0.55,
				"verify_first":    0.25,
				"seek_clarity":    0.10,
				"choose_approach": 0.05,
				"pivot":           0.02,
				"approve_ship":    0.01,
				"narrow_scope":    0.01,
				"none":            0.01,
			},
		}, nil
	case strings.Contains(instructions, "underlying reason"):
		return inference.ChoiceAnswer{
			Choice:     "distrust_or_error",
			Confidence: 0.60,
			Probabilities: map[string]float64{
				"distrust_or_error":  0.60,
				"risk_or_safety":     0.15,
				"needs_research":     0.10,
				"different_pov":      0.05,
				"scope_or_focus":     0.04,
				"did_not_understand": 0.03,
				"priority_shift":     0.02,
				"ready_to_advance":   0.01,
			},
		}, nil
	default:
		return inference.ChoiceAnswer{Choice: "build", Confidence: 0.8}, nil
	}
}

func seedSyntheticTurns() []storage.BehaviourTurn {
	var turns []storage.BehaviourTurn
	for i := 0; i < 20; i++ {
		ts := fmt.Sprintf("2026-10-%02dT10:00:00Z", i+1)
		// Build + failed -> distrust_or_error + correct_reject
		turns = append(turns, storage.BehaviourTurn{
			Tool: "cursor", SessionID: fmt.Sprintf("s-%02d", i), Idx: 1, StartedAt: ts,
			PrevIntent: "build", Intent: "debug", PrevFailed: 1, Phase: "early",
			DType: "correct_reject", Why: "distrust_or_error",
		})
		// Verify + clean -> ready_to_advance + approve_ship
		turns = append(turns, storage.BehaviourTurn{
			Tool: "claude_code", SessionID: fmt.Sprintf("s-%02d", i), Idx: 2, StartedAt: ts,
			PrevIntent: "verify", Intent: "ship", PrevFailed: 0, Phase: "mid",
			DType: "approve_ship", Why: "ready_to_advance",
		})
	}
	return turns
}

func TestPredictEmpiricalAndBlendedAndCustomOptions(t *testing.T) {
	turns := seedSyntheticTurns()
	model := NewAssociationModel(turns)

	// Empirical: Build + failed should favour correct_reject and distrust_or_error.
	pFail, err := predictWithModel(context.Background(), nil, nil, model, turns, ScenarioRequest{
		WorkType: "build",
		Failed:   "failed",
		Tool:     "cursor",
		Mode:     ModeEmpirical,
		TopK:     4,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if pFail.UsedJev {
		t.Fatal("empirical mode should not use Jev")
	}
	if len(pFail.SteeringChoices) != 4 || pFail.SteeringChoices[0].Key != "correct_reject" {
		t.Fatalf("steering choices = %+v, want correct_reject first", pFail.SteeringChoices)
	}
	if len(pFail.WhyChoices) != 4 || pFail.WhyChoices[0].Key != "distrust_or_error" {
		t.Fatalf("why choices = %+v, want distrust_or_error first", pFail.WhyChoices)
	}
	if len(pFail.Attributions) == 0 {
		t.Fatal("expected non-empty feature attributions")
	}

	// Empirical: Verify + clean should favour approve_ship and ready_to_advance.
	pClean, err := predictWithModel(context.Background(), nil, nil, model, turns, ScenarioRequest{
		WorkType: "verify",
		Failed:   "clean",
		Tool:     "claude_code",
		Mode:     ModeEmpirical,
		TopK:     4,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if pClean.SteeringChoices[0].Key != "approve_ship" || pClean.WhyChoices[0].Key != "ready_to_advance" {
		t.Fatalf("clean choices = %+v / %+v", pClean.SteeringChoices[0], pClean.WhyChoices[0])
	}

	// Blended with Jev + custom options.
	stub := &stubPredictClient{}
	pBlend, err := predictWithModel(context.Background(), nil, stub, model, turns, ScenarioRequest{
		Scenario: "Agent refactored auth and a test failed with a timeout, asking to skip it and commit.",
		WorkType: "auto",
		Failed:   "auto",
		Mode:     ModeBlended,
		Options:  []string{"Ask it to fix the timeout", "Inspect the test logs", "Skip and commit"},
		TopK:     4,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !pBlend.UsedJev || stub.calls < 3 {
		t.Fatalf("expected blended Jev calls, used=%v calls=%d", pBlend.UsedJev, stub.calls)
	}
	if len(pBlend.CustomChoices) != 3 || pBlend.CustomChoices[0].Label != "Ask it to fix the timeout" {
		t.Fatalf("custom choices = %+v", pBlend.CustomChoices)
	}
	if pBlend.SteeringChoices[0].EmpiricalPct <= 0 {
		t.Fatalf("expected empirical comparison pct alongside blended prob: %+v", pBlend.SteeringChoices[0])
	}
}

func TestEvaluateHoldoutAndSampleReplay(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	var turns []storage.BehaviourTurn
	for i := 0; i < 8; i++ {
		sid := fmt.Sprintf("sess-%02d", i)
		ts := fmt.Sprintf("2026-10-%02dT10:00:00Z", i+1)
		rowID, err := store.UpsertSession(storage.Session{
			Tool: "cursor", SessionID: sid, Workspace: "/repo", LastUpdatedAt: ts,
		})
		if err != nil {
			t.Fatal(err)
		}
		msgs := []storage.Message{
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "1", Seq: 1, Kind: "user_text", Role: "user", Text: "implement endpoint"},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "2", Seq: 2, Kind: "assistant_text", Role: "assistant", Text: "I edited handler.go and tests failed."},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "3", Seq: 3, Kind: "user_text", Role: "user", Text: "no, fix the failing test first"},
		}
		if _, err := store.CommitExtraction(rowID, msgs, storage.Watermark{Tool: "cursor", SessionID: sid}); err != nil {
			t.Fatal(err)
		}
		turns = append(turns, storage.BehaviourTurn{
			Tool: "cursor", SessionID: sid, Idx: 1, StartedAt: ts,
			PrevIntent: "build", Intent: "debug", PrevFailed: 1, Phase: "early",
			DType: "correct_reject", Why: "distrust_or_error",
		})
	}
	if err := store.ReplaceBehaviourTurns(turns); err != nil {
		t.Fatal(err)
	}

	metrics := EvaluateHoldout(turns)
	if metrics.TrainSessions != 6 || metrics.TestSessions != 2 || metrics.TestTurns != 2 {
		t.Fatalf("holdout split = %+v", metrics)
	}
	if metrics.DTypeTop1 != 100 || metrics.WhyTop1 != 100 {
		t.Fatalf("expected 100%% holdout accuracy on deterministic synthetic data, got %+v", metrics)
	}

	rc, err := SampleReplay(context.Background(), store, nil, ModeEmpirical, 0)
	if err != nil {
		t.Fatal(err)
	}
	if rc.SessionRowID == 0 || !rc.HitDTypeTop1 || !rc.HitWhyTop1 {
		t.Fatalf("replay = %+v", rc)
	}
	if rc.ActualReply == "" || rc.AgentReply == "" {
		t.Fatalf("replay missing snippets: %+v", rc)
	}
}
