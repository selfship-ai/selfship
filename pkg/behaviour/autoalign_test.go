package behaviour

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/pkg/storage"
)

// seedAutoAlignModel seeds historical pre-T sessions, behaviour_turns, and finishes
// the behaviour run at cycleStart so Cycle 1 is active starting at cycleStart.
func seedAutoAlignModel(t *testing.T, store *storage.Store, cycleStart time.Time) *storage.AutoAlignCycle {
	t.Helper()
	var turns []storage.BehaviourTurn
	for i := 0; i < 12; i++ {
		sid := fmt.Sprintf("hist-%02d", i)
		msgT := cycleStart.Add(-time.Duration(12-i) * time.Hour)
		ts := msgT.UTC().Format(time.RFC3339)
		rowID, err := store.UpsertSession(storage.Session{
			Tool: "cursor", SessionID: sid, Workspace: "/repo", LastUpdatedAt: ts,
		})
		if err != nil {
			t.Fatal(err)
		}
		msgs := []storage.Message{
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "1", Seq: 1, Role: "user", Kind: storage.KindUserText, Text: "Implement endpoint and run tests", CreatedAt: ts},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "2", Seq: 2, Role: "assistant", Kind: storage.KindToolCall, ToolName: "Shell", ToolCallID: "tc1", Payload: `{"kind":"tool_call","tool_name":"Shell","tool_call_id":"tc1","input":{"command":"go test ./..."}}`, CreatedAt: ts},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "3", Seq: 3, Role: "tool", Kind: storage.KindToolResult, ToolName: "Shell", ToolCallID: "tc1", IsError: true, Text: "FAIL", CreatedAt: ts},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "4", Seq: 4, Role: "assistant", Kind: storage.KindAssistantText, Text: "I edited handler.go and go test failed with timeout.", CreatedAt: ts},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "5", Seq: 5, Role: "user", Kind: storage.KindUserText, Text: "No, fix the failing test first", CreatedAt: msgT.Add(time.Minute).UTC().Format(time.RFC3339)},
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
	if err := store.FinishBehaviourRun(cycleStart, 1, "ok", "", 12, len(turns), "{}"); err != nil {
		t.Fatal(err)
	}
	cycle, err := store.ActiveAutoAlignCycle()
	if err != nil || cycle == nil {
		t.Fatalf("expected active cycle after FinishBehaviourRun: %+v err=%v", cycle, err)
	}
	return cycle
}

func TestAutoAlignNoOpBeforeFirstBehaviourRun(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	rowID, _ := store.UpsertSession(storage.Session{Tool: "cursor", SessionID: "live-0", LastUpdatedAt: "2026-12-14T12:00:00Z"})
	_, _ = store.CommitExtraction(rowID, []storage.Message{
		{SessionRowID: rowID, Tool: "cursor", SessionID: "live-0", Source: "t", SourceMessageID: "1", Seq: 1, Role: "user", Kind: storage.KindUserText, Text: "Build feature", CreatedAt: "2026-12-14T12:00:00Z"},
		{SessionRowID: rowID, Tool: "cursor", SessionID: "live-0", Source: "t", SourceMessageID: "2", Seq: 2, Role: "assistant", Kind: storage.KindAssistantText, Text: "Done.", CreatedAt: "2026-12-14T12:01:00Z"},
	}, storage.Watermark{Tool: "cursor", SessionID: "live-0"})

	res, err := AutoAlignSession(context.Background(), store, "cursor", "live-0")
	if err != nil {
		t.Fatalf("unexpected error with no behaviour run: %v", err)
	}
	if res.TurnsPending != 0 || res.TurnsEvaluated != 0 {
		t.Fatalf("expected no-op before first behaviour run, got %+v", res)
	}
}

func TestAutoAlignIgnoresPreTSessionsAndTurns(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	SetClient(nil)
	cycleT := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	cycle := seedAutoAlignModel(t, store, cycleT)

	// 1. Pre-T historical session must be strictly ignored even if AutoAlignSession is called directly.
	res, err := AutoAlignSession(context.Background(), store, "cursor", "hist-00")
	if err != nil {
		t.Fatal(err)
	}
	if res.TurnsEvaluated != 0 || res.TurnsPending != 0 || res.SessionsProcessed != 0 {
		t.Fatalf("pre-T session should be ignored, got %+v", res)
	}

	// 2. EvaluateCurrentCycleSessions must NOT backfill pre-T sessions.
	batchRes, err := EvaluateCurrentCycleSessions(context.Background(), store, 25)
	if err != nil {
		t.Fatal(err)
	}
	if batchRes.SessionsProcessed != 0 || batchRes.TurnsEvaluated != 0 || batchRes.TurnsPending != 0 {
		t.Fatalf("EvaluateCurrentCycleSessions backfilled pre-T sessions: %+v", batchRes)
	}
	stats, _ := store.GetAutoAlignStats(cycle.ID)
	if stats.TotalSessions != 0 || stats.EvaluatedTurns != 0 || stats.PendingTurns != 0 {
		t.Fatalf("expected empty active cycle stats, got %+v", stats)
	}

	// 3. A session that started BEFORE T and adds a new reply AFTER T must ignore
	//    pre-T turns and only shadow/evaluate post-T turns.
	contRowID, _ := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: "continuing-1", Workspace: "/repo",
		LastUpdatedAt: cycleT.Add(10 * time.Minute).Format(time.RFC3339),
	})
	_, err = store.CommitExtraction(contRowID, []storage.Message{
		{SessionRowID: contRowID, Tool: "cursor", SessionID: "continuing-1", Source: "t", SourceMessageID: "c1", Seq: 1, Role: "user", Kind: storage.KindUserText, Text: "Pre-T initial task", CreatedAt: cycleT.Add(-2 * time.Hour).Format(time.RFC3339)},
		{SessionRowID: contRowID, Tool: "cursor", SessionID: "continuing-1", Source: "t", SourceMessageID: "c2", Seq: 2, Role: "assistant", Kind: storage.KindAssistantText, Text: "Pre-T agent reply", CreatedAt: cycleT.Add(-119 * time.Minute).Format(time.RFC3339)},
		{SessionRowID: contRowID, Tool: "cursor", SessionID: "continuing-1", Source: "t", SourceMessageID: "c3", Seq: 3, Role: "user", Kind: storage.KindUserText, Text: "Pre-T human reply", CreatedAt: cycleT.Add(-90 * time.Minute).Format(time.RFC3339)},
		{SessionRowID: contRowID, Tool: "cursor", SessionID: "continuing-1", Source: "t", SourceMessageID: "c4", Seq: 4, Role: "assistant", Kind: storage.KindAssistantText, Text: "Post-T agent reply waiting on human", CreatedAt: cycleT.Add(10 * time.Minute).Format(time.RFC3339)},
	}, storage.Watermark{Tool: "cursor", SessionID: "continuing-1"})
	if err != nil {
		t.Fatal(err)
	}

	contRes, err := AutoAlignSession(context.Background(), store, "cursor", "continuing-1")
	if err != nil {
		t.Fatal(err)
	}
	if contRes.TurnsEvaluated != 0 || contRes.TurnsPending != 1 {
		t.Fatalf("continuing session should skip pre-T turn 1 and log only post-T pending turn 2: got %+v", contRes)
	}
	if preTurn, _ := store.GetAutoAlignTurn(cycle.ID, "cursor", "continuing-1", 1); preTurn != nil {
		t.Fatalf("pre-T turn 1 should not have been recorded: %+v", preTurn)
	}
	if postTurn, _ := store.GetAutoAlignTurn(cycle.ID, "cursor", "continuing-1", 2); postTurn == nil || postTurn.Status != storage.AutoAlignStatusPending {
		t.Fatalf("post-T pending turn 2 missing: %+v", postTurn)
	}
}

func TestAutoAlignPostTRealtimeCycleAndResetAtNextRebuild(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	SetClient(nil)
	t1 := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	cycle1 := seedAutoAlignModel(t, store, t1)

	// Step 1 (after T): New live session gets user message + agent reply with tool failure.
	rowID, err := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: "live-1", Workspace: "/repo",
		LastUpdatedAt: t1.Add(5 * time.Minute).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.CommitExtraction(rowID, []storage.Message{
		{SessionRowID: rowID, Tool: "cursor", SessionID: "live-1", Source: "t", SourceMessageID: "m1", Seq: 1, Role: "user", Kind: storage.KindUserText, Text: "Implement auth middleware", CreatedAt: t1.Add(4 * time.Minute).Format(time.RFC3339)},
		{SessionRowID: rowID, Tool: "cursor", SessionID: "live-1", Source: "t", SourceMessageID: "m2", Seq: 2, Role: "assistant", Kind: storage.KindToolCall, ToolName: "Shell", ToolCallID: "c1", Payload: `{"kind":"tool_call","tool_name":"Shell","tool_call_id":"c1","input":{"command":"go test ./..."}}`, CreatedAt: t1.Add(4*time.Minute + 30*time.Second).Format(time.RFC3339)},
		{SessionRowID: rowID, Tool: "cursor", SessionID: "live-1", Source: "t", SourceMessageID: "m3", Seq: 3, Role: "tool", Kind: storage.KindToolResult, ToolName: "Shell", ToolCallID: "c1", IsError: true, Text: "FAIL", CreatedAt: t1.Add(4*time.Minute + 45*time.Second).Format(time.RFC3339)},
		{SessionRowID: rowID, Tool: "cursor", SessionID: "live-1", Source: "t", SourceMessageID: "m4", Seq: 4, Role: "assistant", Kind: storage.KindAssistantText, Text: "Updated auth middleware; go test failed with timeout.", CreatedAt: t1.Add(5 * time.Minute).Format(time.RFC3339)},
	}, storage.Watermark{Tool: "cursor", SessionID: "live-1"})
	if err != nil {
		t.Fatal(err)
	}

	res, err := AutoAlignSession(context.Background(), store, "cursor", "live-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.CycleID != cycle1.ID || res.TurnsPending != 1 || res.TurnsEvaluated != 0 {
		t.Fatalf("after post-T agent message: got %+v, want cycle %d with 1 pending", res, cycle1.ID)
	}

	pending, err := store.GetAutoAlignTurn(cycle1.ID, "cursor", "live-1", 1)
	if err != nil || pending == nil || pending.Status != storage.AutoAlignStatusPending {
		t.Fatalf("pending row mismatch: %+v err=%v", pending, err)
	}
	steering := DecodeChoicesJSON(pending.SteeringJSON)
	whys := DecodeChoicesJSON(pending.WhyJSON)
	evidence := DecodeEvidenceJSON(pending.EvidenceJSON)
	if len(steering) != 3 || steering[0].Key != "correct_reject" {
		t.Fatalf("steering choices = %+v, want 3 with correct_reject first", steering)
	}
	if len(whys) != 3 || whys[0].Key != "distrust_or_error" {
		t.Fatalf("why choices = %+v, want 3 with distrust_or_error first", whys)
	}
	if len(evidence) == 0 {
		t.Fatal("expected similar past moment evidence")
	}
	origPredAt := pending.PredictedAt
	origSteeringJSON := pending.SteeringJSON

	// Step 2 (still in [T, T+c)): Human replies AND agent responds again -> turn 1 evaluated, turn 2 pending.
	_, err = store.CommitExtraction(rowID, []storage.Message{
		{SessionRowID: rowID, Tool: "cursor", SessionID: "live-1", Source: "t", SourceMessageID: "m5", Seq: 5, Role: "user", Kind: storage.KindUserText, Text: "No, fix the failing test first", CreatedAt: t1.Add(6 * time.Minute).Format(time.RFC3339)},
		{SessionRowID: rowID, Tool: "cursor", SessionID: "live-1", Source: "t", SourceMessageID: "m6", Seq: 6, Role: "assistant", Kind: storage.KindAssistantText, Text: "Fixed the timeout and tests pass now.", CreatedAt: t1.Add(7 * time.Minute).Format(time.RFC3339)},
	}, storage.Watermark{Tool: "cursor", SessionID: "live-1"})
	if err != nil {
		t.Fatal(err)
	}

	res2, err := AutoAlignSession(context.Background(), store, "cursor", "live-1")
	if err != nil {
		t.Fatal(err)
	}
	if res2.TurnsEvaluated != 1 || res2.TurnsPending != 1 {
		t.Fatalf("after human+agent turn: got %+v, want 1 evaluated and 1 pending", res2)
	}

	evalRow, err := store.GetAutoAlignTurn(cycle1.ID, "cursor", "live-1", 1)
	if err != nil || evalRow == nil {
		t.Fatalf("evaluated row missing: %v", err)
	}
	if evalRow.PredictedAt != origPredAt || evalRow.SteeringJSON != origSteeringJSON {
		t.Fatal("shadow prediction was overwritten instead of preserved")
	}
	if !evalRow.HitDTypeTop1 || !evalRow.HitWhyTop1 || evalRow.ActualSource != autoAlignSourceHeur {
		t.Fatalf("unexpected evaluated row: %+v", evalRow)
	}

	// Step 3 (T+c): Next behaviour analysis completes -> Cycle 1 closes & is finalized,
	// and Cycle 2 opens fresh at 0!
	t2 := t1.Add(6 * time.Hour)
	allTurns, _ := store.ListBehaviourTurns()
	allTurns = append(allTurns, storage.BehaviourTurn{
		Tool: "cursor", SessionID: "live-1", Idx: 1, StartedAt: t1.Add(4 * time.Minute).Format(time.RFC3339),
		PrevIntent: "build", Intent: "debug", PrevFailed: 1, Phase: "early",
		DType: "verify_first", Why: "distrust_or_error",
	})
	if err := store.ReplaceBehaviourTurns(allTurns); err != nil {
		t.Fatal(err)
	}
	closingCycle, _ := store.ActiveAutoAlignCycle()
	if err := store.FinishBehaviourRun(t2, 2, "ok", "", 13, len(allTurns), "{}"); err != nil {
		t.Fatal(err)
	}

	FinalizeAutoAlignCycle(context.Background(), store, closingCycle.ID, slog.New(slog.NewTextHandler(io.Discard, nil)))

	// Cycle 1 is archived AND its heuristic turn was upgraded to authoritative behaviour_turn!
	upgraded, err := store.GetAutoAlignTurn(cycle1.ID, "cursor", "live-1", 1)
	if err != nil || upgraded == nil {
		t.Fatalf("archived cycle 1 row missing: %v", err)
	}
	if upgraded.ActualSource != autoAlignSourceTurn || upgraded.ActualDType != "verify_first" {
		t.Fatalf("expected finalized authoritative label in cycle 1, got source=%q dtype=%q", upgraded.ActualSource, upgraded.ActualDType)
	}
	if upgraded.SteeringJSON != origSteeringJSON {
		t.Fatal("finalization clobbered original shadow prediction")
	}

	// Cycle 2 is now active and starts clean at 0!
	cycle2, err := store.ActiveAutoAlignCycle()
	if err != nil || cycle2 == nil || cycle2.ID == cycle1.ID {
		t.Fatalf("expected new active cycle 2, got %+v err=%v", cycle2, err)
	}
	stats2, _ := store.GetAutoAlignStats(cycle2.ID)
	if stats2.TotalSessions != 0 || stats2.EvaluatedTurns != 0 || stats2.PendingTurns != 0 {
		t.Fatalf("new cycle 2 must start clean at 0, got %+v", stats2)
	}

	// Re-checking live-1 (which happened before T+c) must be a no-op in Cycle 2!
	recheck, err := AutoAlignSession(context.Background(), store, "cursor", "live-1")
	if err != nil {
		t.Fatal(err)
	}
	if recheck.TurnsEvaluated != 0 || recheck.TurnsPending != 0 {
		t.Fatalf("session from cycle 1 leaked into cycle 2: %+v", recheck)
	}

	// A new session arriving after T+c IS tracked in Cycle 2 via async AutoAlignWorker!
	row2, _ := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: "live-cycle-2", Workspace: "/repo",
		LastUpdatedAt: t2.Add(5 * time.Minute).Format(time.RFC3339),
	})
	_, _ = store.CommitExtraction(row2, []storage.Message{
		{SessionRowID: row2, Tool: "cursor", SessionID: "live-cycle-2", Source: "t", SourceMessageID: "n1", Seq: 1, Role: "user", Kind: storage.KindUserText, Text: "Build cache", CreatedAt: t2.Add(4 * time.Minute).Format(time.RFC3339)},
		{SessionRowID: row2, Tool: "cursor", SessionID: "live-cycle-2", Source: "t", SourceMessageID: "n2", Seq: 2, Role: "assistant", Kind: storage.KindAssistantText, Text: "Implemented cache.", CreatedAt: t2.Add(5 * time.Minute).Format(time.RFC3339)},
	}, storage.Watermark{Tool: "cursor", SessionID: "live-cycle-2"})

	ctx, cancel := context.WithCancel(context.Background())
	worker := NewAutoAlignWorker(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	done := make(chan struct{})
	go func() {
		worker.Run(ctx)
		close(done)
	}()

	worker.Enqueue("cursor", "live-cycle-2")
	worker.Enqueue("cursor", "live-cycle-2") // coalesced

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := store.GetAutoAlignTurn(cycle2.ID, "cursor", "live-cycle-2", 1)
		if got != nil && got.Status == storage.AutoAlignStatusPending {
			cancel()
			<-done
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	t.Fatal("async worker did not produce pending AutoAlign turn in cycle 2 in time")
}
