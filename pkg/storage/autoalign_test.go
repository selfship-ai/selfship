package storage

import (
	"testing"
	"time"
)

func TestAutoAlignCyclesLifecycleAndRebuildSurvival(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if !tableExists(t, store, "autoalign_turns") {
		t.Fatal("autoalign_turns table missing after migrations")
	}
	if !tableExists(t, store, "autoalign_cycles") {
		t.Fatal("autoalign_cycles table missing after migration 19")
	}

	// Before any behaviour run finishes, there is no active AutoAlign cycle.
	if c, err := store.ActiveAutoAlignCycle(); err != nil || c != nil {
		t.Fatalf("expected nil active cycle before first run, got %+v err=%v", c, err)
	}

	// First behaviour run finishes at T -> opens Cycle 1.
	t1 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	if err := store.FinishBehaviourRun(t1, 1, "ok", "", 50, 400, "{}"); err != nil {
		t.Fatal(err)
	}
	cycle1, err := store.ActiveAutoAlignCycle()
	if err != nil || cycle1 == nil {
		t.Fatalf("expected active cycle 1, got %+v err=%v", cycle1, err)
	}
	if !cycle1.IsActive || cycle1.StartedAt != t1.Format(time.RFC3339) || cycle1.EndedAt != "" {
		t.Fatalf("cycle 1 mismatch: %+v", cycle1)
	}

	// Pre-T historical session vs post-T active session.
	preRowID, err := store.UpsertSession(Session{
		Tool:          "cursor",
		SessionID:     "sess-pre-t",
		Workspace:     "/Users/dev/project",
		LastUpdatedAt: "2026-12-14T09:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitExtraction(preRowID, []Message{
		{SessionRowID: preRowID, Tool: "cursor", SessionID: "sess-pre-t", Source: "t", SourceMessageID: "p1", Seq: 1, Role: "user", Kind: KindUserText, Text: "Old chat", CreatedAt: "2026-12-14T09:00:00Z"},
	}, Watermark{Tool: "cursor", SessionID: "sess-pre-t"}); err != nil {
		t.Fatal(err)
	}

	rowID, err := store.UpsertSession(Session{
		Tool:          "cursor",
		SessionID:     "sess-aa-1",
		Workspace:     "/Users/dev/project",
		LastUpdatedAt: "2026-12-14T10:05:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitExtraction(rowID, []Message{
		{SessionRowID: rowID, Tool: "cursor", SessionID: "sess-aa-1", Source: "t", SourceMessageID: "m1", Seq: 1, Role: "user", Kind: KindUserText, Text: "Refactor auth middleware", CreatedAt: "2026-12-14T10:01:00Z"},
		{SessionRowID: rowID, Tool: "cursor", SessionID: "sess-aa-1", Source: "t", SourceMessageID: "m2", Seq: 2, Role: "assistant", Kind: KindAssistantText, Text: "Updated auth middleware and tests failed.", CreatedAt: "2026-12-14T10:02:00Z"},
	}, Watermark{Tool: "cursor", SessionID: "sess-aa-1"}); err != nil {
		t.Fatal(err)
	}

	// ListSessionsActiveSince must include only post-T sessions.
	activeSessions, err := store.ListSessionsActiveSince(cycle1.StartedAt, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(activeSessions) != 1 || activeSessions[0].SessionID != "sess-aa-1" {
		t.Fatalf("ListSessionsActiveSince = %+v, want only sess-aa-1", activeSessions)
	}

	// 1. Log a pending shadow prediction in Cycle 1.
	err = store.UpsertAutoAlignPending(AutoAlignTurn{
		CycleID:          cycle1.ID,
		CycleStartedAt:   cycle1.StartedAt,
		SessionRowID:     rowID,
		Tool:             "cursor",
		SessionID:        "sess-aa-1",
		TurnIdx:          1,
		AgentMessageID:   2,
		Mode:             "empirical",
		Model:            "associations",
		WorkType:         "build",
		PrevFailed:       1,
		Phase:            "early",
		PrevUserExcerpt:  "Refactor auth middleware",
		AgentExcerpt:     "Updated auth middleware and tests failed.",
		SteeringJSON:     `[{"key":"correct_reject","label":"Correct / reject","prob":52}]`,
		WhyJSON:          `[{"key":"distrust_or_error","label":"Distrust or error","prob":61}]`,
		AttributionsJSON: `[{"feature":"Agent tool/test failed","sample_n":50,"top_choice":"Distrust or error","delta_pct":18}]`,
		EvidenceJSON:     `[{"session_row_id":99,"tool":"cursor","session_id":"old-1","idx":1}]`,
		MatchedTurns:     42,
		TotalTurns:       500,
		PredictedAt:      "2026-12-14T10:02:05Z",
		UpdatedAt:        "2026-12-14T10:02:05Z",
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := store.GetAutoAlignTurn(cycle1.ID, "cursor", "sess-aa-1", 1)
	if err != nil || got == nil {
		t.Fatalf("get pending turn: %+v err=%v", got, err)
	}
	if got.Status != AutoAlignStatusPending || got.MatchedTurns != 42 || got.CycleID != cycle1.ID {
		t.Fatalf("pending turn mismatch: %+v", got)
	}

	// 2. Evaluate the pending turn; original shadow prediction JSON & predicted_at MUST be preserved.
	err = store.UpsertAutoAlignEvaluated(AutoAlignTurn{
		CycleID:            cycle1.ID,
		CycleStartedAt:     cycle1.StartedAt,
		SessionRowID:       rowID,
		Tool:               "cursor",
		SessionID:          "sess-aa-1",
		TurnIdx:            1,
		HumanMessageID:     3,
		SteeringJSON:       `[{"key":"pivot","prob":99}]`, // must NOT overwrite original shadow prediction
		WhyJSON:            `[{"key":"priority_shift","prob":99}]`,
		ActualReplyExcerpt: "No, fix the failing test first before touching anything else.",
		ActualDType:        "correct_reject",
		ActualWhy:          "distrust_or_error",
		ActualSource:       "behaviour_turn",
		HitDTypeTop1:       true,
		HitDTypeTop3:       true,
		HitWhyTop1:         true,
		HitWhyTop3:         true,
		PredictedAt:        "2026-12-14T10:05:00Z",
		EvaluatedAt:        "2026-12-14T10:05:00Z",
		UpdatedAt:          "2026-12-14T10:05:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err = store.GetAutoAlignTurn(cycle1.ID, "cursor", "sess-aa-1", 1)
	if err != nil || got == nil {
		t.Fatalf("get evaluated turn: %+v err=%v", got, err)
	}
	if got.Status != AutoAlignStatusEvaluated {
		t.Fatalf("status = %q, want evaluated", got.Status)
	}
	if got.PredictedAt != "2026-12-14T10:02:05Z" {
		t.Fatalf("original predicted_at was clobbered: got %q", got.PredictedAt)
	}
	if got.SteeringJSON != `[{"key":"correct_reject","label":"Correct / reject","prob":52}]` {
		t.Fatalf("original steering_json was clobbered: got %q", got.SteeringJSON)
	}

	// 3. Subsequent UpsertAutoAlignPending must NOT overwrite an already-evaluated turn.
	if err := store.UpsertAutoAlignPending(AutoAlignTurn{
		CycleID:      cycle1.ID,
		SessionRowID: rowID,
		Tool:         "cursor",
		SessionID:    "sess-aa-1",
		TurnIdx:      1,
		SteeringJSON: `[{"key":"none"}]`,
	}); err != nil {
		t.Fatal(err)
	}
	gotAgain, _ := store.GetAutoAlignTurn(cycle1.ID, "cursor", "sess-aa-1", 1)
	if gotAgain.Status != AutoAlignStatusEvaluated {
		t.Fatalf("pending upsert clobbered evaluated turn: %+v", gotAgain)
	}

	// 4. Add a heuristic evaluated turn + a pending turn in Cycle 1.
	if err := store.UpsertAutoAlignEvaluated(AutoAlignTurn{
		CycleID:            cycle1.ID,
		CycleStartedAt:     cycle1.StartedAt,
		SessionRowID:       rowID,
		Tool:               "cursor",
		SessionID:          "sess-aa-1",
		TurnIdx:            2,
		ActualReplyExcerpt: "ok continue",
		ActualDType:        "none",
		ActualWhy:          "",
		ActualSource:       "heuristic",
		HitDTypeTop1:       false,
		HitDTypeTop3:       true,
		EvaluatedAt:        "2026-12-14T10:06:00Z",
		UpdatedAt:          "2026-12-14T10:06:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertAutoAlignPending(AutoAlignTurn{
		CycleID:        cycle1.ID,
		CycleStartedAt: cycle1.StartedAt,
		SessionRowID:   rowID,
		Tool:           "cursor",
		SessionID:      "sess-aa-1",
		TurnIdx:        3,
		AgentExcerpt:   "Tests now pass. Ready to commit?",
		UpdatedAt:      "2026-12-14T10:07:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	// 5. Check Cycle 1 aggregate stats & session summaries.
	stats1, err := store.GetAutoAlignStats(cycle1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stats1.TotalSessions != 1 || stats1.EvaluatedTurns != 2 || stats1.PendingTurns != 1 {
		t.Fatalf("stats1 counts = %+v", stats1)
	}
	if stats1.DTypeTop1Pct != 50 || stats1.DTypeTop3Pct != 100 || stats1.WhyTop1Pct != 100 {
		t.Fatalf("stats1 percentages = %+v", stats1)
	}

	sessList, err := store.ListAutoAlignSessions(cycle1.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessList) != 1 || sessList[0].Title != "Refactor auth middleware" || sessList[0].EvaluatedTurns != 2 || sessList[0].PendingTurns != 1 {
		t.Fatalf("sessions list = %+v", sessList)
	}

	// 6. Next behaviour run finishes at T+c -> Cycle 1 is closed, Cycle 2 opens clean at 0.
	t2 := t1.Add(6 * time.Hour)
	if err := store.FinishBehaviourRun(t2, 2, "ok", "", 55, 420, "{}"); err != nil {
		t.Fatal(err)
	}

	cycle2, err := store.ActiveAutoAlignCycle()
	if err != nil || cycle2 == nil {
		t.Fatalf("expected active cycle 2, got %+v err=%v", cycle2, err)
	}
	if cycle2.ID == cycle1.ID || !cycle2.IsActive || cycle2.StartedAt != t2.Format(time.RFC3339) {
		t.Fatalf("cycle 2 mismatch: %+v", cycle2)
	}
	stats2, err := store.GetAutoAlignStats(cycle2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stats2.TotalSessions != 0 || stats2.EvaluatedTurns != 0 || stats2.PendingTurns != 0 {
		t.Fatalf("new cycle 2 must start clean at 0, got %+v", stats2)
	}

	archived1, err := store.GetAutoAlignCycle(cycle1.ID)
	if err != nil || archived1 == nil {
		t.Fatalf("archived cycle 1 missing: %v", err)
	}
	if archived1.IsActive || archived1.EndedAt != t2.Format(time.RFC3339) || archived1.EvaluatedTurns != 2 || archived1.PendingTurns != 1 {
		t.Fatalf("archived cycle 1 mismatch: %+v", archived1)
	}

	cycles, err := store.ListAutoAlignCycles(10)
	if err != nil || len(cycles) != 2 || cycles[0].ID != cycle2.ID || cycles[1].ID != cycle1.ID {
		t.Fatalf("ListAutoAlignCycles = %+v err=%v", cycles, err)
	}

	// 7. Verify behaviour DB rebuild & session capture rebuild do NOT wipe archived autoalign_turns.
	if err := store.ReplaceBehaviourTurns([]BehaviourTurn{
		{Tool: "cursor", SessionID: "other", Idx: 1, DType: "pivot", Why: "priority_shift"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReplaceSessionCapture(rowID, "cursor", "sess-aa-1", []Message{
		{SessionRowID: rowID, Tool: "cursor", SessionID: "sess-aa-1", Source: "t", SourceMessageID: "m1-new", Seq: 1, Role: "user", Kind: KindUserText, Text: "Refactor auth middleware"},
	}, Watermark{Tool: "cursor", SessionID: "sess-aa-1"}, nil); err != nil {
		t.Fatal(err)
	}

	turns1, err := store.ListAutoAlignTurnsBySession(cycle1.ID, "cursor", "sess-aa-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(turns1) != 3 {
		t.Fatalf("archived cycle 1 turns lost after rebuild: got %d want 3", len(turns1))
	}
	pendingOrHeur, err := store.ListAutoAlignPendingOrHeuristic(cycle1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pendingOrHeur) != 2 {
		t.Fatalf("cycle 1 pending or heuristic = %d, want 2", len(pendingOrHeur))
	}
}
