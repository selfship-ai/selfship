package skills

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/selfship-ai/selfship/pkg/inference"
)

const goodBody = "When the job comes up.\n## Steps\n1. supabase db push\n## Verification\nsupabase db diff is empty.\n## Failure modes\nNone seen."

func verifyInput() Input {
	var ds []Dialogue
	for _, id := range []string{"a", "b", "c", "d"} {
		ds = append(ds, Dialogue{Tool: "cursor", SessionID: id, Turns: []Turn{
			{Role: "user", Text: "push the migration " + id},
			{Role: "assistant", Text: "Pushed.", Actions: []Action{{Name: "Shell", Type: ActionShell, Command: "supabase db push"}}},
			{Role: "user", Text: "perfect"},
		}})
	}
	return Input{Dialogues: ds}
}

func proposal(key string, refs ...string) Proposal {
	return Proposal{Key: key, Title: "Push a migration", Body: goodBody, Evidence: "e", Status: StatusProposed, Sessions: refs}
}

func replying(reply string, calls *int32) *inference.Stub {
	return &inference.Stub{ChatFn: func(_ context.Context, req inference.ChatRequest) (inference.ChatResponse, error) {
		atomic.AddInt32(calls, 1)
		if req.System != verifySystem || req.PromptVersion != verifyVersion {
			return inference.ChatResponse{}, errors.New("not a verification call")
		}
		return inference.ChatResponse{Content: reply}, nil
	}}
}

func TestVerifyDropsRefutedJob(t *testing.T) {
	var calls int32
	model := replying(`{"verdict":"drop","reason":"The sessions push different things.","sessions":[]}`, &calls)
	found, stats, err := Verify(context.Background(), model, verifyInput(), Found{Upserts: []Proposal{proposal("push", "cursor a", "cursor b", "cursor c")}, Consumed: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Upserts) != 0 || found.Consumed != 4 || calls != 1 {
		t.Fatalf("found = %+v, calls = %d", found, calls)
	}
	if stats != (VerifyStats{Checked: 1, Dropped: 1}) {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestVerifyTrimsRefsBelowThreshold(t *testing.T) {
	var calls int32
	// Two confirmed sessions plus one that was never sent are not enough.
	model := replying(`{"verdict":"keep","reason":"ok","sessions":["cursor a","cursor b","cursor nowhere"]}`, &calls)
	found, stats, err := Verify(context.Background(), model, verifyInput(), Found{Upserts: []Proposal{proposal("push", "cursor a", "cursor b", "cursor c")}})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Upserts) != 0 || stats.Dropped != 1 {
		t.Fatalf("found = %+v stats = %+v", found, stats)
	}

	// A session the proposal did not cite cannot be added by the verifier.
	model = replying(`{"verdict":"keep","reason":"ok","sessions":["cursor a","cursor b","cursor d"]}`, &calls)
	found, _, err = Verify(context.Background(), model, verifyInput(), Found{Upserts: []Proposal{proposal("push", "cursor a", "cursor b", "cursor c")}})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Upserts) != 0 {
		t.Fatalf("verifier widened the citations: %+v", found.Upserts)
	}

	// Kept with the confirmed refs only, and counts from those sessions.
	model = replying(`{"verdict":"keep","reason":"Three sessions push it.","sessions":["cursor a","## cursor b","cursor c"]}`, &calls)
	found, stats, err = Verify(context.Background(), model, verifyInput(), Found{Upserts: []Proposal{proposal("push", "cursor a", "cursor b", "cursor c", "cursor d")}})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Upserts) != 1 || stats.Kept != 1 {
		t.Fatalf("found = %+v stats = %+v", found, stats)
	}
	p := found.Upserts[0]
	if strings.Join(p.Sessions, ",") != "cursor a,cursor b,cursor c" || p.Succeeded != 3 || p.Verdict != VerdictKeep || p.VerdictReason != "Three sessions push it." {
		t.Fatalf("kept = %+v", p)
	}
}

func TestVerifyAppliesEditedBody(t *testing.T) {
	var calls int32
	edited := "When the job comes up.\n## Steps\n1. supabase db push --linked\n## Verification\nsupabase db diff is empty.\n## Failure modes\nNone seen."
	reply := fmt.Sprintf(`{"verdict":"edit","reason":"No session ran db reset.","sessions":["cursor a","cursor b","cursor c"],"body":%q}`, edited)
	found, stats, err := Verify(context.Background(), replying(reply, &calls), verifyInput(), Found{Upserts: []Proposal{proposal("push", "cursor a", "cursor b", "cursor c")}})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Upserts) != 1 || found.Upserts[0].Body != edited || found.Upserts[0].Verdict != VerdictEdit || stats.Edited != 1 {
		t.Fatalf("found = %+v stats = %+v", found, stats)
	}

	// An edit that loses the Verification section is not applied, and the
	// proposal does not pass.
	reply = `{"verdict":"edit","reason":"r","sessions":["cursor a","cursor b","cursor c"],"body":"## Steps\n1. push"}`
	found, _, err = Verify(context.Background(), replying(reply, &calls), verifyInput(), Found{Upserts: []Proposal{proposal("push", "cursor a", "cursor b", "cursor c")}})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Upserts) != 0 {
		t.Fatalf("found = %+v", found.Upserts)
	}
}

func TestVerifyWithoutVerdictsKeepsNothingNew(t *testing.T) {
	for _, reply := range []string{`{}`, `not json`, `{"verdict":"maybe","sessions":["cursor a","cursor b","cursor c"]}`} {
		var calls int32
		existing := proposal("open", "cursor a")
		existing.Title, existing.Verdict, existing.VerdictReason = "Open", VerdictKeep, "earlier"
		in := verifyInput()
		in.Existing = []Proposal{existing}
		unchanged := existing
		unchanged.Verdict, unchanged.VerdictReason = "", ""
		found, stats, err := Verify(context.Background(), replying(reply, &calls), in, Found{Upserts: []Proposal{
			proposal("new-one", "cursor a", "cursor b", "cursor c"),
			unchanged,
		}})
		if err != nil {
			t.Fatal(err)
		}
		// The unchanged open proposal passes without a call and keeps its verdict.
		if len(found.Upserts) != 1 || found.Upserts[0].Key != "open" || found.Upserts[0].VerdictReason != "earlier" || calls != 1 || stats.Dropped != 1 {
			t.Fatalf("reply %q: found = %+v calls = %d stats = %+v", reply, found.Upserts, calls, stats)
		}
	}

	// A failed call drops the proposal too.
	model := &inference.Stub{ChatFn: func(context.Context, inference.ChatRequest) (inference.ChatResponse, error) {
		return inference.ChatResponse{}, errors.New("agent closed the connection")
	}}
	found, _, err := Verify(context.Background(), model, verifyInput(), Found{Upserts: []Proposal{proposal("push", "cursor a", "cursor b", "cursor c")}})
	if err != nil || len(found.Upserts) != 0 {
		t.Fatalf("found = %+v err = %v", found, err)
	}
}

func TestVerifyNeverChecksDecidedOrEditedAndCapsCalls(t *testing.T) {
	var calls int32
	reply := `{"verdict":"keep","reason":"ok","sessions":["cursor a","cursor b","cursor c"]}`
	in := verifyInput()
	for _, p := range []Proposal{
		{Key: "accepted", Title: "A", Body: "x", Status: StatusAccepted},
		{Key: "ignored", Title: "I", Body: "x", Status: StatusIgnored},
		{Key: "mine", Title: "M", Body: "x", Status: StatusProposed, Edited: true},
		{Key: "changed", Title: "Old", Body: "old", Status: StatusProposed},
	} {
		in.Existing = append(in.Existing, p)
	}
	upserts := []Proposal{
		proposal("accepted", "cursor a", "cursor b", "cursor c"),
		proposal("ignored", "cursor a", "cursor b", "cursor c"),
		proposal("mine", "cursor a", "cursor b", "cursor c"),
		proposal("changed", "cursor a", "cursor b", "cursor c"),
	}
	for i := 0; i < maxNewPerPass; i++ {
		upserts = append(upserts, proposal(fmt.Sprintf("new-%d", i), "cursor a", "cursor b", "cursor c"))
	}
	found, stats, err := Verify(context.Background(), replying(reply, &calls), in, Found{Upserts: upserts})
	if err != nil {
		t.Fatal(err)
	}
	if calls != maxNewPerPass {
		t.Fatalf("calls = %d", calls)
	}
	var keys []string
	for _, p := range found.Upserts {
		keys = append(keys, p.Key)
	}
	// New proposals come first; the changed one is past the cap and its row
	// stays as it was.
	if strings.Join(keys, ",") != "new-0,new-1,new-2,new-3,new-4" || stats.Kept != maxNewPerPass || stats.Dropped != 1 {
		t.Fatalf("keys = %v stats = %+v", keys, stats)
	}
}

func TestVerifyPromptHasSessionsWithActionsAndOutcomes(t *testing.T) {
	var prompt string
	model := &inference.Stub{ChatFn: func(_ context.Context, req inference.ChatRequest) (inference.ChatResponse, error) {
		prompt = req.User
		return inference.ChatResponse{Content: `{"verdict":"drop","reason":"r"}`}, nil
	}}
	in := verifyInput()
	in.Digest = []DigestLine{{Tool: "codex", SessionID: "old", Text: "push the migration again"}}
	if _, _, err := Verify(context.Background(), model, in, Found{Upserts: []Proposal{proposal("push", "cursor a", "codex old", "cursor b")}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Proposed skill:\ntitle: Push a migration\n",
		"## Verification\nsupabase db diff is empty.",
		"## cursor a\nUser: push the migration a\nAssistant: Pushed.\n  Ran: supabase db push\n  → success\n",
		"## codex old\n(older session, first message only)\nUser: push the migration again\n",
		"## cursor b\n",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "## cursor c") {
		t.Fatalf("uncited session sent:\n%s", prompt)
	}
}

func TestVerifyStopsWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	model := &inference.Stub{ChatFn: func(context.Context, inference.ChatRequest) (inference.ChatResponse, error) {
		cancel()
		return inference.ChatResponse{}, context.Canceled
	}}
	_, _, err := Verify(ctx, model, verifyInput(), Found{Upserts: []Proposal{proposal("a", "cursor a", "cursor b", "cursor c"), proposal("b", "cursor a", "cursor b", "cursor c")}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}
