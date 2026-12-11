package behaviour

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"

	"github.com/selfship-ai/selfship/pkg/inference"
	"github.com/selfship-ai/selfship/pkg/storage"
)

type failingChoiceClient struct {
	calls atomic.Int64
	err   error
}

func (c *failingChoiceClient) Choice(_ context.Context, _ any, _ string, _ map[string]string) (inference.ChoiceAnswer, error) {
	c.calls.Add(1)
	return inference.ChoiceAnswer{}, c.err
}

func TestRunnerErrorBackoffAndExplicitRequest(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Seed one 2-turn session so Analyse actually calls the client.
	rowID, err := store.UpsertSession(storage.Session{Tool: "cursor", SessionID: "s1", LastUpdatedAt: "2026-10-01T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.CommitExtraction(rowID, []storage.Message{
		{SessionRowID: rowID, Tool: "cursor", SessionID: "s1", Source: "t", SourceMessageID: "1", Seq: 1, Kind: "user_text", Role: "user", Text: "build it"},
		{SessionRowID: rowID, Tool: "cursor", SessionID: "s1", Source: "t", SourceMessageID: "2", Seq: 2, Kind: "assistant_text", Role: "assistant", Text: "Done."},
		{SessionRowID: rowID, Tool: "cursor", SessionID: "s1", Source: "t", SourceMessageID: "3", Seq: 3, Kind: "user_text", Role: "user", Text: "test it"},
	}, storage.Watermark{Tool: "cursor", SessionID: "s1"})
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	fc := &failingChoiceClient{err: errors.New("inference: openrouter: status 402: no credits")}
	SetClient(func() (inference.ChoiceClient, string, string, error) {
		return fc, "openrouter", "typesafe/jev-1.14", nil
	})
	t.Cleanup(func() { SetClient(nil) })

	// First run executes and records error.
	runOnce(context.Background(), store, logger)
	st, err := store.BehaviourRunState()
	if err != nil || st.Status != "error" || st.FinishedAt.IsZero() {
		t.Fatalf("after first failure: state = %+v err = %v", st, err)
	}
	callsAfterFirst := fc.calls.Load()

	// Immediate second tick must NOT hammer the provider again.
	runOnce(context.Background(), store, logger)
	if fc.calls.Load() != callsAfterFirst {
		t.Fatalf("runner retried immediately on error: calls %d -> %d", callsAfterFirst, fc.calls.Load())
	}

	// An explicit RequestBehaviourAnalysis overrides the interval and runs again.
	if err := store.RequestBehaviourAnalysis(); err != nil {
		t.Fatal(err)
	}
	runOnce(context.Background(), store, logger)
	if fc.calls.Load() <= callsAfterFirst {
		t.Fatal("explicit request did not trigger a retry")
	}
}

func TestRunnerCancelDoesNotLeaveRunningStuck(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	rowID, _ := store.UpsertSession(storage.Session{Tool: "cursor", SessionID: "s1"})
	_, _ = store.CommitExtraction(rowID, []storage.Message{
		{SessionRowID: rowID, Tool: "cursor", SessionID: "s1", Source: "t", SourceMessageID: "1", Seq: 1, Kind: "user_text", Role: "user", Text: "a"},
		{SessionRowID: rowID, Tool: "cursor", SessionID: "s1", Source: "t", SourceMessageID: "2", Seq: 2, Kind: "assistant_text", Role: "assistant", Text: "b"},
		{SessionRowID: rowID, Tool: "cursor", SessionID: "s1", Source: "t", SourceMessageID: "3", Seq: 3, Kind: "user_text", Role: "user", Text: "c"},
	}, storage.Watermark{Tool: "cursor", SessionID: "s1"})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	SetClient(func() (inference.ChoiceClient, string, string, error) {
		return &stubChoiceClient{}, "openrouter", "typesafe/jev-1.14", nil
	})
	t.Cleanup(func() { SetClient(nil) })

	runOnce(ctx, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	st, _ := store.BehaviourRunState()
	if st.StartedAt.After(st.FinishedAt) {
		t.Fatalf("canceled run left StartedAt (%v) > FinishedAt (%v)", st.StartedAt, st.FinishedAt)
	}
}
