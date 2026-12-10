package skills

import (
	"strings"
	"testing"
	"time"
)

func TestGroupDropsUnspoken(t *testing.T) {
	got := Group([]TurnRow{
		{ID: 1, Tool: "cursor", SessionID: "a", Kind: "user_text", Text: "fix the build", Seq: 1},
		{ID: 2, Tool: "cursor", SessionID: "a", Kind: "thinking", Text: "secret plan", Seq: 2},
		{ID: 3, Tool: "cursor", SessionID: "a", Kind: "tool_call", Text: "go test", Seq: 3},
		{ID: 4, Tool: "cursor", SessionID: "a", Kind: "tool_result", Text: "ok", Seq: 4},
		{ID: 5, Tool: "cursor", SessionID: "a", Kind: "assistant_text", Text: "fixed", Seq: 5},
		{ID: 6, Tool: "cursor", SessionID: "a", Kind: "user_text", Text: "   ", Seq: 6},
	})
	if len(got) != 1 || len(got[0].Turns) != 3 {
		t.Fatalf("dialogues = %#v", got)
	}
	// The tool call opens an assistant turn with no text; its output is not kept.
	turns := got[0].Turns
	if turns[0].Text != "fix the build" || turns[1].Text != "" || len(turns[1].Actions) != 1 || turns[2].Text != "fixed" {
		t.Fatalf("turns = %#v", turns)
	}
	if got[0].MaxID != 5 {
		t.Fatalf("max id = %d", got[0].MaxID)
	}
	rendered := renderDialogue(clipDialogue(got[0]))
	if strings.Contains(rendered, "secret plan") || strings.Contains(rendered, "go test") || strings.Contains(rendered, "ok") {
		t.Fatalf("unspoken text leaked: %s", rendered)
	}
}

func TestBatchesRespectCap(t *testing.T) {
	var dialogues []Dialogue
	turns := make([]Turn, 12)
	for i := range turns {
		turns[i] = Turn{Role: "user", Text: strings.Repeat("w", maxTurnRunes)}
	}
	for i := 0; i < 25; i++ {
		dialogues = append(dialogues, Dialogue{
			Tool: "cursor", SessionID: "session-" + strings.Repeat("x", 3) + string(rune('a'+i)),
			Turns: append([]Turn(nil), turns...),
		})
	}
	batches := Batches(dialogues)
	if len(batches) < 2 {
		t.Fatalf("batches = %d, want more than one", len(batches))
	}
	for _, batch := range batches {
		n := 0
		for _, d := range batch {
			n += len(renderDialogue(d))
		}
		if n > maxBatchRunes+maxSessionRunes {
			t.Fatalf("batch size %d", n)
		}
	}
	taken, rest := TakeBatches(dialogues, 1)
	if len(taken) == 0 || len(rest) == 0 {
		t.Fatalf("take taken=%d rest=%d", len(taken), len(rest))
	}
	if len(taken)+len(rest) != len(dialogues) {
		t.Fatalf("take split %d + %d, want %d", len(taken), len(rest), len(dialogues))
	}
}

func TestMergeLeavesDecidedAndEdited(t *testing.T) {
	existing := []Proposal{
		{Key: "accepted-one", Title: "Keep", Body: "body", Status: StatusAccepted},
		{Key: "ignored-one", Title: "Skip", Body: "body", Status: StatusIgnored},
		{Key: "edited-one", Title: "Mine", Body: "my words", Status: StatusProposed, Edited: true},
		{Key: "open-one", Title: "Old", Body: "old body", Status: StatusProposed},
	}
	incoming := []Proposal{
		{Key: "accepted-one", Title: "Changed", Body: "nope", Evidence: "again"},
		{Key: "ignored-one", Title: "Changed", Body: "nope"},
		{Key: "edited-one", Title: "Overwrite", Body: "nope"},
		{Key: "open-one", Title: "Fresh", Body: "new body", Evidence: "seen twice"},
		{Key: "New Skill!", Title: "Commit", Body: "When the work is done, commit it.", Evidence: "several sessions"},
	}
	got := Merge(existing, incoming)
	if len(got) != 2 {
		t.Fatalf("upserts = %#v", got)
	}
	by := map[string]Proposal{}
	for _, p := range got {
		by[p.Key] = p
	}
	if _, ok := by["accepted-one"]; ok {
		t.Fatal("accepted was upserted")
	}
	if _, ok := by["ignored-one"]; ok {
		t.Fatal("ignored was upserted")
	}
	if _, ok := by["edited-one"]; ok {
		t.Fatal("edited proposal was upserted")
	}
	if by["open-one"].Body != "new body" || by["open-one"].Edited {
		t.Fatalf("open skill = %#v", by["open-one"])
	}
	if by["new-skill"].Title != "Commit" || by["new-skill"].Status != StatusProposed {
		t.Fatalf("new skill = %#v", by["new-skill"])
	}
}

func TestParseUsesMatchKey(t *testing.T) {
	raw := `{"skills":[
		{"key":"other","match_key":"open-one","title":"Fresh","body":"new body\n## Verification\nCheck it.","evidence":"twice"},
		{"key":"","title":"missing","body":"x","evidence":""},
		{"key":"once","title":"","body":"x","evidence":""}
	]}`
	got, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Key != "open-one" || got[0].Status != StatusProposed {
		t.Fatalf("parsed = %#v", got)
	}
}

func TestShouldRun(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-time.Hour)
	old := now.Add(-Interval)
	if !ShouldRun(now, State{Requested: true, LastSuccess: recent}) {
		t.Fatal("request flag should run")
	}
	if !ShouldRun(now, State{LastSuccess: old}) {
		t.Fatal("success at the interval should run")
	}
	if ShouldRun(now, State{LastSuccess: recent}) {
		t.Fatal("recent success should wait")
	}
	if ShouldRun(now, State{Requested: true, NextAttempt: now.Add(time.Minute)}) {
		t.Fatal("future retry should wait")
	}
	if ShouldRun(now, State{}) {
		t.Fatal("empty state should wait")
	}
	if !ShouldRun(now, State{Armed: old}) {
		t.Fatal("armed clock at the interval should run")
	}
	if ShouldRun(now, State{Armed: recent}) {
		t.Fatal("fresh armed clock should wait")
	}
}

func TestApplyAction(t *testing.T) {
	current := Proposal{Key: "k", Title: "Title", Body: "Body", Status: StatusProposed}
	accepted, err := ApplyAction(current, "Title", "Body", "accept")
	if err != nil || accepted.Status != StatusAccepted || accepted.Edited {
		t.Fatalf("accept = %#v %v", accepted, err)
	}
	edited, err := ApplyAction(current, "Title", "Changed", "save")
	if err != nil || !edited.Edited || edited.Status != StatusProposed || edited.Body != "Changed" {
		t.Fatalf("save = %#v %v", edited, err)
	}
	ignored, err := ApplyAction(current, "Title", "Body", "ignore")
	if err != nil || ignored.Status != StatusIgnored {
		t.Fatalf("ignore = %#v %v", ignored, err)
	}
	decided := accepted
	if _, err := ApplyAction(decided, "Title", "Body", "accept"); err == nil {
		t.Fatal("accept on a decided skill should fail")
	}
	saved, err := ApplyAction(decided, "Renamed", "Body", "save")
	if err != nil || saved.Status != StatusAccepted || saved.Title != "Renamed" || !saved.Edited {
		t.Fatalf("save decided = %#v %v", saved, err)
	}
}
