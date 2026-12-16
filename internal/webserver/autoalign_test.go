package webserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/pkg/behaviour"
	"github.com/selfship-ai/selfship/pkg/cloudingest"
	"github.com/selfship-ai/selfship/pkg/storage"
)

func seedWebAutoAlignModel(t *testing.T, store *storage.Store, cycleStart time.Time) *storage.AutoAlignCycle {
	t.Helper()
	var turns []storage.BehaviourTurn
	for i := 0; i < 6; i++ {
		sid := fmt.Sprintf("web-hist-%02d", i)
		ts := cycleStart.Add(-time.Duration(6-i) * time.Hour).UTC().Format(time.RFC3339)
		rowID, err := store.UpsertSession(storage.Session{
			Tool: "cursor", SessionID: sid, Workspace: "/Users/dev/selfship-oss", LastUpdatedAt: ts,
		})
		if err != nil {
			t.Fatal(err)
		}
		msgs := []storage.Message{
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "1", Seq: 1, Role: "user", Kind: storage.KindUserText, Text: "Implement AutoAlign handler", CreatedAt: ts},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "2", Seq: 2, Role: "assistant", Kind: storage.KindToolCall, ToolName: "Shell", ToolCallID: "c1", Payload: `{"kind":"tool_call","tool_name":"Shell","tool_call_id":"c1","input":{"command":"go test ./..."}}`, CreatedAt: ts},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "3", Seq: 3, Role: "tool", Kind: storage.KindToolResult, ToolName: "Shell", ToolCallID: "c1", IsError: true, Text: "FAIL", CreatedAt: ts},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "4", Seq: 4, Role: "assistant", Kind: storage.KindAssistantText, Text: "Tests failed after refactor.", CreatedAt: ts},
			{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "5", Seq: 5, Role: "user", Kind: storage.KindUserText, Text: "No, fix the failing test first", CreatedAt: ts},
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
	if err := store.FinishBehaviourRun(cycleStart, 1, "ok", "", 6, len(turns), "{}"); err != nil {
		t.Fatal(err)
	}
	cycle, err := store.ActiveAutoAlignCycle()
	if err != nil || cycle == nil {
		t.Fatalf("expected active cycle: %+v err=%v", cycle, err)
	}
	return cycle
}

func TestAutoAlignCycleUIEmptyStateHistoryAndReset(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	t1 := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	cycle1 := seedWebAutoAlignModel(t, store, t1)

	srv := New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h := srv.Handler()

	// 1. Fresh active cycle with only pre-T historical chats shows clean active-cycle empty state.
	req := httptest.NewRequest(http.MethodGet, "/behaviour/autoalign", nil)
	req.RemoteAddr = "127.0.0.1:9"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /behaviour/autoalign = %d", rec.Code)
	}
	emptyBody := rec.Body.String()
	for _, want := range []string{
		`href="/behaviour"`,
		`href="/behaviour/verify"`,
		`settings-nav-link is-active" href="/behaviour/autoalign"`,
		"AutoAlign",
		"Shadow mode",
		"Active cycle · since",
		"Next scheduled rebuild",
		"No new sessions yet in this cycle",
		"Check new sessions",
	} {
		if !strings.Contains(emptyBody, want) {
			t.Errorf("empty active cycle page missing %q", want)
		}
	}

	// 2. POST /behaviour/autoalign/evaluate does NOT backfill pre-T sessions.
	evalReq := httptest.NewRequest(http.MethodPost, "/behaviour/autoalign/evaluate", nil)
	evalReq.RemoteAddr = "127.0.0.1:9"
	evalRec := httptest.NewRecorder()
	h.ServeHTTP(evalRec, evalReq)
	if evalRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /behaviour/autoalign/evaluate = %d, want 303", evalRec.Code)
	}
	statsBefore, _ := store.GetAutoAlignStats(cycle1.ID)
	if statsBefore.TotalSessions != 0 || statsBefore.EvaluatedTurns != 0 {
		t.Fatalf("evaluate backfilled pre-T sessions: %+v", statsBefore)
	}

	// 3. Add a genuine post-T session and evaluate current cycle -> populates Cycle 1 UI!
	postTS := t1.Add(10 * time.Minute).UTC().Format(time.RFC3339)
	postRowID, err := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: "web-post-t-1", Workspace: "/Users/dev/selfship-oss", LastUpdatedAt: postTS,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitExtraction(postRowID, []storage.Message{
		{SessionRowID: postRowID, Tool: "cursor", SessionID: "web-post-t-1", Source: "t", SourceMessageID: "p1", Seq: 1, Role: "user", Kind: storage.KindUserText, Text: "Implement AutoAlign cycle header", CreatedAt: t1.Add(8 * time.Minute).UTC().Format(time.RFC3339)},
		{SessionRowID: postRowID, Tool: "cursor", SessionID: "web-post-t-1", Source: "t", SourceMessageID: "p2", Seq: 2, Role: "assistant", Kind: storage.KindToolCall, ToolName: "Shell", ToolCallID: "c2", Payload: `{"kind":"tool_call","tool_name":"Shell","tool_call_id":"c2","input":{"command":"go test ./..."}}`, CreatedAt: t1.Add(8*time.Minute + 30*time.Second).UTC().Format(time.RFC3339)},
		{SessionRowID: postRowID, Tool: "cursor", SessionID: "web-post-t-1", Source: "t", SourceMessageID: "p3", Seq: 3, Role: "tool", Kind: storage.KindToolResult, ToolName: "Shell", ToolCallID: "c2", IsError: true, Text: "FAIL", CreatedAt: t1.Add(8*time.Minute + 45*time.Second).UTC().Format(time.RFC3339)},
		{SessionRowID: postRowID, Tool: "cursor", SessionID: "web-post-t-1", Source: "t", SourceMessageID: "p4", Seq: 4, Role: "assistant", Kind: storage.KindAssistantText, Text: "Tests failed after refactor.", CreatedAt: t1.Add(9 * time.Minute).UTC().Format(time.RFC3339)},
		{SessionRowID: postRowID, Tool: "cursor", SessionID: "web-post-t-1", Source: "t", SourceMessageID: "p5", Seq: 5, Role: "user", Kind: storage.KindUserText, Text: "No, fix the failing test first", CreatedAt: t1.Add(9*time.Minute + 30*time.Second).UTC().Format(time.RFC3339)},
		{SessionRowID: postRowID, Tool: "cursor", SessionID: "web-post-t-1", Source: "t", SourceMessageID: "p6", Seq: 6, Role: "assistant", Kind: storage.KindAssistantText, Text: "Fixed the test; ready to commit?", CreatedAt: postTS},
	}, storage.Watermark{Tool: "cursor", SessionID: "web-post-t-1"}); err != nil {
		t.Fatal(err)
	}

	evalReq2 := httptest.NewRequest(http.MethodPost, "/behaviour/autoalign/evaluate", nil)
	evalReq2.RemoteAddr = "127.0.0.1:9"
	evalRec2 := httptest.NewRecorder()
	h.ServeHTTP(evalRec2, evalReq2)
	if evalRec2.Code != http.StatusSeeOther {
		t.Fatalf("second POST /behaviour/autoalign/evaluate = %d, want 303", evalRec2.Code)
	}
	loc := evalRec2.Header().Get("Location")

	req2 := httptest.NewRequest(http.MethodGet, loc, nil)
	req2.RemoteAddr = "127.0.0.1:9"
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", loc, rec2.Code)
	}
	body := rec2.Body.String()
	for _, want := range []string{
		"Sessions in active cycle",
		"Turn-by-turn audit",
		"Selfship predicted",
		"You actually",
		"Correct / reject",
		"Distrust or error",
		"Top guess right",
		"Waiting for your reply",
		"Open session →",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("populated active cycle page missing %q", want)
		}
	}

	// 4. HTMX session partial returns turn detail cleanly.
	partReq := httptest.NewRequest(http.MethodGet, "/behaviour/autoalign/session?cycle="+strconv.FormatInt(cycle1.ID, 10)+"&tool=cursor&session_id=web-post-t-1", nil)
	partReq.RemoteAddr = "127.0.0.1:9"
	partRec := httptest.NewRecorder()
	h.ServeHTTP(partRec, partReq)
	if partRec.Code != http.StatusOK {
		t.Fatalf("GET /behaviour/autoalign/session = %d", partRec.Code)
	}
	if !strings.Contains(partRec.Body.String(), "Selfship predicted") || !strings.Contains(partRec.Body.String(), "No, fix the failing test first") {
		t.Fatalf("partial missing expected side-by-side turn content")
	}

	// 5. Next behaviour run completes at T+c -> active view resets to 0, cycle selector appears,
	//    and archived Cycle 1 remains auditable at ?cycle=<cycle1.ID>!
	t2 := t1.Add(6 * time.Hour)
	if err := store.FinishBehaviourRun(t2, 2, "ok", "", 7, 7, "{}"); err != nil {
		t.Fatal(err)
	}

	resetReq := httptest.NewRequest(http.MethodGet, "/behaviour/autoalign", nil)
	resetReq.RemoteAddr = "127.0.0.1:9"
	resetRec := httptest.NewRecorder()
	h.ServeHTTP(resetRec, resetReq)
	resetBody := resetRec.Body.String()
	for _, want := range []string{
		"Active cycle · since",
		"No new sessions yet in this cycle",
		"aa-cycle-select",
		"Inspect previous cycle →",
	} {
		if !strings.Contains(resetBody, want) {
			t.Errorf("reset cycle page missing %q", want)
		}
	}

	histReq := httptest.NewRequest(http.MethodGet, "/behaviour/autoalign?cycle="+strconv.FormatInt(cycle1.ID, 10), nil)
	histReq.RemoteAddr = "127.0.0.1:9"
	histRec := httptest.NewRecorder()
	h.ServeHTTP(histRec, histReq)
	histBody := histRec.Body.String()
	for _, want := range []string{
		fmt.Sprintf("Archived cycle #%d", cycle1.ID),
		"Back to active cycle →",
		"Implement AutoAlign cycle header",
		"Selfship predicted",
	} {
		if !strings.Contains(histBody, want) {
			t.Errorf("archived cycle page missing %q", want)
		}
	}
}

func TestRealtimeCloudIngestTriggersAutoAlignInActiveCycle(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Set cycle T slightly in the past so live cloud ingest (which stamps now) is post-T.
	t1 := time.Now().UTC().Add(-10 * time.Minute)
	cycle := seedWebAutoAlignModel(t, store, t1)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	bus := NewEventBus()
	worker := behaviour.NewAutoAlignWorker(store, logger)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		worker.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	bus.Subscribe("session.ingested", func(_ context.Context, evt Event) {
		if sess, ok := evt.Payload.(storage.Session); ok {
			worker.Enqueue(sess.Tool, sess.SessionID)
		}
	})

	srv := New("127.0.0.1:0", store, bus, logger)
	srv.SetIngestKeySource(func() string { return "test-key" })
	h := srv.Handler()

	now := time.Now().UTC()
	payload := cloudingest.Body{
		Tool: "cursor",
		Session: cloudingest.Session{
			SessionID: "rt-live-1",
			Workspace: "/repo",
		},
		Messages: []cloudingest.Message{
			{SourceMessageID: "u1", Seq: 0, Role: "user", Kind: storage.KindUserText, Text: "Build feature X", CreatedAt: now.Add(-2 * time.Second).Format(time.RFC3339)},
			{SourceMessageID: "a1", Seq: 1, Role: "assistant", Kind: storage.KindAssistantText, Text: "Implemented feature X and tests failed.", CreatedAt: now.Add(-1 * time.Second).Format(time.RFC3339)},
		},
	}
	raw, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ingest", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer test-key")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cloud ingest = %d %s", rec.Code, rec.Body.String())
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := store.GetAutoAlignTurn(cycle.ID, "cursor", "rt-live-1", 1)
		if got != nil && got.Status == storage.AutoAlignStatusPending {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	pending, _ := store.GetAutoAlignTurn(cycle.ID, "cursor", "rt-live-1", 1)
	if pending == nil || pending.Status != storage.AutoAlignStatusPending {
		t.Fatalf("expected pending AutoAlign row from realtime ingest, got %+v", pending)
	}

	// Now ingest the human's actual reply -> AutoAlign evaluates the pending turn in the active cycle!
	replyTime := time.Now().UTC().Format(time.RFC3339)
	payload.Messages = append(payload.Messages, cloudingest.Message{
		SourceMessageID: "u2", Seq: 2, Role: "user", Kind: storage.KindUserText, Text: "No, fix the failing test first", CreatedAt: replyTime,
	})
	raw2, _ := json.Marshal(payload)
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/ingest", bytes.NewReader(raw2))
	req2.Header.Set("Authorization", "Bearer test-key")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("second cloud ingest = %d", rec2.Code)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := store.GetAutoAlignTurn(cycle.ID, "cursor", "rt-live-1", 1)
		if got != nil && got.Status == storage.AutoAlignStatusEvaluated {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	finalRow, _ := store.GetAutoAlignTurn(cycle.ID, "cursor", "rt-live-1", 1)
	t.Fatalf("expected AutoAlign row to flip to evaluated after human reply, got %+v", finalRow)
}

func TestDisplayUserTextShowsSkillRunByName(t *testing.T) {
	cases := map[string]string{
		"Base directory for this skill: /Users/x/.claude/skills/double-check # Double Check Before declaring…": "/double-check (skill)",
		"Base directory for this skill:":     "Ran a skill",
		"commit on main, push":               "commit on main, push",
		"see Base directory for this skill:": "see Base directory for this skill:",
	}
	for in, want := range cases {
		if got := displayUserText(in); got != want {
			t.Errorf("displayUserText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAutoAlignVerdictAndRowResult(t *testing.T) {
	choices := []behaviour.ChoiceProb{{Key: "a"}, {Key: "b"}, {Key: "c"}}
	if got := choiceRank(choices, "b"); got != 2 {
		t.Fatalf("choiceRank b = %d, want 2", got)
	}
	if got := choiceRank(choices, "z"); got != 0 {
		t.Fatalf("choiceRank z = %d, want 0", got)
	}
	if got := autoAlignRowResult(false, true, 2).Text; got != "≈ Guess #2" {
		t.Errorf("rank 2 result = %q", got)
	}
	if got := autoAlignRowResult(false, true, 0).Text; got != "✗ Missed" {
		t.Errorf("miss result = %q", got)
	}
	if got := autoAlignRowResult(false, false, 1).Text; got != "Not scored" {
		t.Errorf("unscored result = %q", got)
	}

	both := autoAlignVerdict(autoAlignTurnView{HitDTypeTop1: true, HasActualWhy: true, HitWhyTop1: true})
	if both.Text != "Top guess right" || !strings.Contains(both.Class, "hit") {
		t.Errorf("both right = %+v", both)
	}
	near := autoAlignVerdict(autoAlignTurnView{HitDTypeTop3: true, HasActualWhy: true, HitWhyTop3: true})
	if near.Text != "Close: in top 3" || !strings.Contains(near.Class, "near") {
		t.Errorf("top-3 only = %+v", near)
	}
	moveOnly := autoAlignVerdict(autoAlignTurnView{HitDTypeTop1: true})
	if moveOnly.Text != "Top guess right" {
		t.Errorf("unscored reason = %+v", moveOnly)
	}
	if part := autoAlignVerdict(autoAlignTurnView{HitDTypeTop1: true, HasActualWhy: true}); part.Text != "Partly right" {
		t.Errorf("one of two = %+v", part)
	}
	if p := autoAlignVerdict(autoAlignTurnView{IsPending: true}); p.Text != "Waiting for your reply" {
		t.Errorf("pending = %+v", p)
	}
}
