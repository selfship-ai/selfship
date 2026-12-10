package skills

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/pkg/inference"
	"github.com/selfship-ai/selfship/pkg/storage"
)

func TestWakeDoesNotBlock(t *testing.T) {
	done := make(chan struct{})
	go func() {
		Wake()
		Wake()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Wake blocked")
	}
	select {
	case <-wake:
	default:
	}
}

func TestPassWritesSpokenProposal(t *testing.T) {
	store := openStore(t)
	for _, id := range []string{"one", "two", "three"} {
		seedChat(t, store, "cursor", id, []storage.Message{
			{SourceMessageID: "u", Seq: 1, Role: "user", Kind: "user_text", Text: "commit and push", Source: "t"},
			{SourceMessageID: "th", Seq: 2, Role: "assistant", Kind: "thinking", Text: "hidden", Source: "t"},
			{SourceMessageID: "tool", Seq: 3, Role: "assistant", Kind: "tool_call", Text: "git status", Source: "t"},
			{SourceMessageID: "a", Seq: 4, Role: "assistant", Kind: "assistant_text", Text: "committed", Source: "t"},
		})
	}
	if err := store.RequestSkillDiscovery(); err != nil {
		t.Fatal(err)
	}
	var user string
	model := &inference.Stub{ChatFn: keepAll(func(_ context.Context, req inference.ChatRequest) (inference.ChatResponse, error) {
		user = req.User
		return inference.ChatResponse{Content: `{
			"skills":[
				{"key":"commit-push","title":"Commit and push","body":"When the work is finished, commit it and push.\n## Verification\nCheck it.","evidence":"The person asks for this at the end of a change.","sessions":["cursor one","cursor two","cursor three"]},
				{"key":"thin","title":"Seen twice","body":"Only two sessions.\n## Verification\nCheck it.","evidence":"twice","sessions":["cursor one","cursor two","cursor nowhere"]}
			]
		}`}, nil
	})}
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	if err := Pass(context.Background(), store, model, now); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(user, "hidden") || strings.Contains(user, "git status") {
		t.Fatalf("unspoken text was sent: %s", user)
	}
	if !strings.Contains(user, "commit and push") || !strings.Contains(user, "committed") {
		t.Fatalf("spoken text missing: %s", user)
	}
	got, err := store.ListSkillProposals()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Key != "commit-push" || got[0].Status != StatusProposed {
		t.Fatalf("proposals = %#v", got)
	}
	run, err := store.SkillRun()
	if err != nil {
		t.Fatal(err)
	}
	if run.Requested || run.Cursor == 0 || run.LastSuccess.IsZero() {
		t.Fatalf("run = %#v", run)
	}

	again := &inference.Stub{ChatFn: func(context.Context, inference.ChatRequest) (inference.ChatResponse, error) {
		t.Fatal("model called before the interval")
		return inference.ChatResponse{}, nil
	}}
	if err := Pass(context.Background(), store, again, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
}

func TestRunOnceLogsCompletedPass(t *testing.T) {
	store := openStore(t)
	for _, id := range []string{"one", "two", "three"} {
		seedChat(t, store, "cursor", id, []storage.Message{
			{SourceMessageID: "u", Seq: 1, Role: "user", Kind: "user_text", Text: "commit and push", Source: "t"},
			{SourceMessageID: "a", Seq: 2, Role: "assistant", Kind: "assistant_text", Text: "committed", Source: "t"},
		})
	}
	if err := store.UpsertProposedSkills([]storage.SkillProposal{
		{Key: "commit-push", Title: "Commit", Body: "old", Status: StatusProposed},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.RequestSkillDiscovery(); err != nil {
		t.Fatal(err)
	}
	model := &inference.Stub{ChatFn: keepAll(func(context.Context, inference.ChatRequest) (inference.ChatResponse, error) {
		return inference.ChatResponse{Content: `{"skills":[
			{"key":"commit-push","title":"Commit and push","body":"Commit it and push.\n## Verification\nCheck it.","evidence":"Asked at the end.","sessions":["cursor one","cursor two","cursor three"]},
			{"key":"run-tests","title":"Run tests","body":"Run the tests first.\n## Verification\nCheck it.","evidence":"Asked before commits.","sessions":["cursor one","cursor two","cursor three"]}
		]}`}, nil
	})}
	var buf strings.Builder
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	runOnce(context.Background(), store, model, logger, time.Now())
	out := buf.String()
	for _, want := range []string{
		`msg="skill discovery complete"`, "status=ok", "mode=full", "sessions=3", "created=1", "updated=1", "duration=",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("log missing %q: %s", want, out)
		}
	}

	buf.Reset()
	runOnce(context.Background(), store, model, logger, time.Now())
	if buf.Len() != 0 {
		t.Fatalf("a pass that was not due logged: %s", buf.String())
	}
}

func TestPassKeepsRequestThatArrivesDuringTheCall(t *testing.T) {
	store := openStore(t)
	seedChat(t, store, "cursor", "one", []storage.Message{
		{SourceMessageID: "u", Seq: 1, Role: "user", Kind: "user_text", Text: "first job", Source: "t"},
		{SourceMessageID: "a", Seq: 2, Role: "assistant", Kind: "assistant_text", Text: "done", Source: "t"},
	})
	if err := store.RequestSkillDiscovery(); err != nil {
		t.Fatal(err)
	}
	model := &inference.Stub{ChatFn: func(context.Context, inference.ChatRequest) (inference.ChatResponse, error) {
		seedChat(t, store, "cursor", "during", []storage.Message{
			{SourceMessageID: "u2", Seq: 1, Role: "user", Kind: "user_text", Text: "arrived during the pass", Source: "t"},
			{SourceMessageID: "a2", Seq: 2, Role: "assistant", Kind: "assistant_text", Text: "seen next", Source: "t"},
		})
		if err := store.RequestSkillDiscovery(); err != nil {
			t.Fatal(err)
		}
		return inference.ChatResponse{Content: `{"skills":[]}`}, nil
	}}
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	if err := Pass(context.Background(), store, model, now); err != nil {
		t.Fatal(err)
	}
	run, err := store.SkillRun()
	if err != nil {
		t.Fatal(err)
	}
	if !run.Requested || run.Cursor == 0 {
		t.Fatalf("request during the pass was dropped: %#v", run)
	}
	var user string
	again := &inference.Stub{ChatFn: func(_ context.Context, req inference.ChatRequest) (inference.ChatResponse, error) {
		user = req.User
		return inference.ChatResponse{Content: `{"skills":[]}`}, nil
	}}
	if err := Pass(context.Background(), store, again, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(user, "arrived during the pass") {
		t.Fatalf("the request that arrived during the pass did not run: %s", user)
	}
}

func TestPassFailureDoesNotDelayARequestThatArrivedDuringTheCall(t *testing.T) {
	store := openStore(t)
	seedChat(t, store, "cursor", "one", []storage.Message{
		{SourceMessageID: "u", Seq: 1, Role: "user", Kind: "user_text", Text: "first job", Source: "t"},
		{SourceMessageID: "a", Seq: 2, Role: "assistant", Kind: "assistant_text", Text: "done", Source: "t"},
	})
	if err := store.RequestSkillDiscovery(); err != nil {
		t.Fatal(err)
	}
	model := &inference.Stub{ChatFn: func(context.Context, inference.ChatRequest) (inference.ChatResponse, error) {
		if err := store.RequestSkillDiscovery(); err != nil {
			t.Fatal(err)
		}
		return inference.ChatResponse{}, context.DeadlineExceeded
	}}
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	if err := Pass(context.Background(), store, model, now); err == nil {
		t.Fatal("expected the model failure")
	}
	run, err := store.SkillRun()
	if err != nil {
		t.Fatal(err)
	}
	if !run.Requested || !run.NextAttempt.IsZero() {
		t.Fatalf("a newer request was held back: %#v", run)
	}
}

func TestPassIncrementalReadsTheNewSession(t *testing.T) {
	store := openStore(t)
	seedChat(t, store, "cursor", "old", []storage.Message{
		{SourceMessageID: "u", Seq: 1, Role: "user", Kind: "user_text", Text: "alpha job", Source: "t"},
		{SourceMessageID: "a", Seq: 2, Role: "assistant", Kind: "assistant_text", Text: "alpha finished privately", Source: "t"},
	})
	if err := store.RequestSkillDiscovery(); err != nil {
		t.Fatal(err)
	}
	quiet := &inference.Stub{ChatFn: func(context.Context, inference.ChatRequest) (inference.ChatResponse, error) {
		return inference.ChatResponse{Content: `{"skills":[]}`}, nil
	}}
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	if err := Pass(context.Background(), store, quiet, now); err != nil {
		t.Fatal(err)
	}
	seedChat(t, store, "cursor", "new", []storage.Message{
		{SourceMessageID: "u2", Seq: 1, Role: "user", Kind: "user_text", Text: "beta job", Source: "t"},
		{SourceMessageID: "a2", Seq: 2, Role: "assistant", Kind: "assistant_text", Text: "beta answer", Source: "t"},
	})
	if err := store.RequestSkillDiscovery(); err != nil {
		t.Fatal(err)
	}
	var user string
	model := &inference.Stub{ChatFn: func(_ context.Context, req inference.ChatRequest) (inference.ChatResponse, error) {
		user = req.User
		return inference.ChatResponse{Content: `{"skills":[]}`}, nil
	}}
	if err := Pass(context.Background(), store, model, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(user, "beta job") || !strings.Contains(user, "beta answer") {
		t.Fatalf("new session missing: %s", user)
	}
	if !strings.Contains(user, "alpha job") || strings.Contains(user, "alpha finished privately") {
		t.Fatalf("older session should be a first-line digest: %s", user)
	}
}

func TestPassSkipsWithoutRequest(t *testing.T) {
	store := openStore(t)
	model := &inference.Stub{ChatFn: func(context.Context, inference.ChatRequest) (inference.ChatResponse, error) {
		t.Fatal("model should not be called")
		return inference.ChatResponse{}, nil
	}}
	now := time.Now()
	if err := Pass(context.Background(), store, model, now); err != nil {
		t.Fatal(err)
	}
	_ = slog.New(slog.NewTextHandler(io.Discard, nil))
}

type blockedModel struct {
	*inference.Stub
	reason string
}

func (b blockedModel) Available() bool       { return false }
func (b blockedModel) BlockedReason() string { return b.reason }

func TestPassRecordsMissingCredential(t *testing.T) {
	store := openStore(t)
	if err := store.RequestSkillDiscovery(); err != nil {
		t.Fatal(err)
	}
	reason := "Cursor is chosen but no API key is set. Add one in Settings → Evaluation."
	err := Pass(context.Background(), store, blockedModel{Stub: &inference.Stub{}, reason: reason}, time.Now())
	if err == nil || !strings.Contains(err.Error(), "API key") {
		t.Fatalf("err = %v", err)
	}
	run, err := store.SkillRun()
	if err != nil {
		t.Fatal(err)
	}
	if run.Error != reason || run.NextAttempt.IsZero() {
		t.Fatalf("run = %+v", run)
	}
}

func openStore(t *testing.T) *storage.Store {
	t.Helper()
	prev := installed
	installed = func() []InstalledSkill { return nil }
	t.Cleanup(func() { installed = prev })
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func seedChat(t *testing.T, store *storage.Store, tool, session string, msgs []storage.Message) {
	t.Helper()
	row, err := store.UpsertSession(storage.Session{Tool: tool, SessionID: session, LastUpdatedAt: "2026-10-01T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range msgs {
		msgs[i].SessionRowID = row
		msgs[i].Tool = tool
		msgs[i].SessionID = session
	}
	if _, err := store.CommitExtraction(row, msgs, storage.Watermark{Tool: tool, SessionID: session}); err != nil {
		t.Fatal(err)
	}
}

func TestPassRecordsWhenItStartsAndEnds(t *testing.T) {
	store := openStore(t)
	seedChat(t, store, "cursor", "one", []storage.Message{
		{SourceMessageID: "u", Seq: 1, Role: "user", Kind: "user_text", Text: "commit and push", Source: "t"},
		{SourceMessageID: "a", Seq: 2, Role: "assistant", Kind: "assistant_text", Text: "committed", Source: "t"},
	})
	if err := store.RequestSkillDiscovery(); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 10, 1, 17, 0, 0, 0, time.UTC)
	end := start.Add(90 * time.Second)
	prev := clock
	t.Cleanup(func() { clock = prev })
	clock = func() time.Time { return start }
	var during storage.SkillRun
	model := &inference.Stub{ChatFn: func(context.Context, inference.ChatRequest) (inference.ChatResponse, error) {
		during, _ = store.SkillRun()
		clock = func() time.Time { return end }
		return inference.ChatResponse{}, errors.New("agent closed the connection")
	}}
	if err := Pass(context.Background(), store, model, start); err == nil {
		t.Fatal("pass should fail")
	}
	if !during.StartedAt.Equal(start) || !during.StartedAt.After(during.FinishedAt) {
		t.Fatalf("during the call: started=%v finished=%v", during.StartedAt, during.FinishedAt)
	}
	run, err := store.SkillRun()
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "error" || !run.FinishedAt.Equal(end) || run.StartedAt.After(run.FinishedAt) {
		t.Fatalf("after the call: %+v", run)
	}
}

func TestPassSendsAgentActions(t *testing.T) {
	store := openStore(t)
	for _, id := range []string{"one", "two", "three"} {
		seedChat(t, store, "claude_code", id, []storage.Message{
			{SourceMessageID: "u", Seq: 1, Role: "user", Kind: "user_text", Text: "ship the migration", Source: "t"},
			{SourceMessageID: "c1", Seq: 2, Role: "assistant", Kind: "tool_call", ToolName: "Bash", ToolCallID: "c1", Source: "t",
				Payload: `{"kind":"tool_call","role":"assistant","tool_name":"Bash","tool_call_id":"c1","input":{"command":"cd db && supabase db diff -f x"}}`},
			{SourceMessageID: "c2", Seq: 3, Role: "assistant", Kind: "tool_call", ToolName: "Bash", ToolCallID: "c2", Source: "t",
				Payload: `{"kind":"tool_call","role":"assistant","tool_name":"Bash","tool_call_id":"c2","input":{"command":"supabase db push"}}`},
			{SourceMessageID: "r2", Seq: 4, Role: "tool", Kind: "tool_result", ToolCallID: "c2", IsError: true, Text: "Exit code 1", Source: "t"},
			{SourceMessageID: "a", Seq: 5, Role: "assistant", Kind: "assistant_text", Text: "push failed", Source: "t"},
		})
	}
	if err := store.RequestSkillDiscovery(); err != nil {
		t.Fatal(err)
	}
	var user string
	model := &inference.Stub{ChatFn: func(_ context.Context, req inference.ChatRequest) (inference.ChatResponse, error) {
		user = req.User
		return inference.ChatResponse{Content: `{"skills":[]}`}, nil
	}}
	if err := Pass(context.Background(), store, model, time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(user, "  Ran: supabase db diff -f x ▸ supabase db push (1 failed)\n") {
		t.Fatalf("actions missing from prompt:\n%s", user)
	}
}

type chatFn = func(context.Context, inference.ChatRequest) (inference.ChatResponse, error)

// keepAll answers verification calls with keep and every cited session, and
// sends every other call to fn.
func keepAll(fn chatFn) chatFn {
	return func(ctx context.Context, req inference.ChatRequest) (inference.ChatResponse, error) {
		if req.System != verifySystem {
			return fn(ctx, req)
		}
		var refs []string
		for _, line := range strings.Split(req.User, "\n") {
			if rest, ok := strings.CutPrefix(line, "sessions: "); ok {
				refs = strings.Split(rest, ", ")
				break
			}
		}
		b, _ := json.Marshal(map[string]any{"verdict": "keep", "reason": "Every cited session shows it.", "sessions": refs})
		return inference.ChatResponse{Content: string(b)}, nil
	}
}

func TestPassStoresOnlyVerifiedProposals(t *testing.T) {
	store := openStore(t)
	for _, id := range []string{"one", "two", "three"} {
		seedChat(t, store, "cursor", id, []storage.Message{
			{SourceMessageID: "u", Seq: 1, Role: "user", Kind: "user_text", Text: "rotate the key", Source: "t"},
			{SourceMessageID: "a", Seq: 2, Role: "assistant", Kind: "assistant_text", Text: "rotated", Source: "t"},
		})
	}
	if err := store.RequestSkillDiscovery(); err != nil {
		t.Fatal(err)
	}
	model := &inference.Stub{ChatFn: func(_ context.Context, req inference.ChatRequest) (inference.ChatResponse, error) {
		if req.System == verifySystem {
			if strings.Contains(req.User, "title: Refuted") {
				return inference.ChatResponse{Content: `{"verdict":"drop","reason":"Different jobs."}`}, nil
			}
			return inference.ChatResponse{Content: `{"verdict":"keep","reason":"All three rotate it.","sessions":["cursor one","cursor two","cursor three"]}`}, nil
		}
		return inference.ChatResponse{Content: `{"skills":[
			{"key":"rotate","title":"Rotate the key","body":"b\n## Verification\nc","evidence":"e","sessions":["cursor one","cursor two","cursor three"]},
			{"key":"refuted","title":"Refuted","body":"b\n## Verification\nc","evidence":"e","sessions":["cursor one","cursor two","cursor three"]}
		]}`}, nil
	}}
	var logs strings.Builder
	runOnce(context.Background(), store, model, slog.New(slog.NewTextHandler(&logs, nil)), time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC))
	got, err := store.ListSkillProposals()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Key != "rotate" || got[0].Verdict != VerdictKeep || got[0].VerdictReason != "All three rotate it." ||
		strings.Join(got[0].Sessions, ",") != "cursor one,cursor two,cursor three" {
		t.Fatalf("proposals = %+v", got)
	}
	if !strings.Contains(logs.String(), `msg="skill verification complete" checked=2 kept=1 edited=0 dropped=1`) {
		t.Fatalf("logs = %s", logs.String())
	}
}
