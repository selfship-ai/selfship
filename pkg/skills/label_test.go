package skills

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

type fakeLabeller struct {
	mu    sync.Mutex
	seen  [][]Utterance
	label func(last string) (string, error)
}

func (f *fakeLabeller) Label(_ context.Context, h []Utterance) (string, error) {
	f.mu.Lock()
	f.seen = append(f.seen, h)
	f.mu.Unlock()
	return f.label(h[len(h)-1].Text)
}

func labelDialogue() Dialogue {
	return Dialogue{Tool: "claude_code", SessionID: "s", Turns: []Turn{
		{Role: "user", Text: "deploy staging"},
		{Role: "assistant", Text: "", Actions: []Action{{Name: "Bash", Type: "shell", Command: "make deploy"}}},
		{Role: "assistant", Text: "Deployed."},
		{Role: "user", Text: "it is still broken"},
		{Role: "assistant", Text: "Fixed the port."},
		{Role: "user", Text: "great"},
		{Role: "assistant", Text: "Done."},
	}}
}

func TestLabelOutcomesUsesConversationSoFar(t *testing.T) {
	f := &fakeLabeller{label: func(last string) (string, error) {
		if last == "it is still broken" {
			return OutcomeCorrected, nil
		}
		return OutcomeSuccess, nil
	}}
	ds := []Dialogue{labelDialogue()}
	st, err := LabelOutcomes(context.Background(), f, ds)
	if err != nil || st.Labelled != 2 || st.Fallback != 0 {
		t.Fatalf("st = %+v err = %v", st, err)
	}
	steps := Steps(ds[0])
	if len(steps) != 3 || steps[0].Outcome != OutcomeCorrected || steps[1].Outcome != OutcomeSuccess || steps[2].Outcome != OutcomeEnd {
		t.Fatalf("steps = %+v", steps)
	}
	var second []Utterance
	for _, h := range f.seen {
		if h[len(h)-1].Text == "great" {
			second = h
		}
	}
	var texts []string
	for _, u := range second {
		texts = append(texts, u.Role+":"+u.Text)
	}
	want := "user:deploy staging|assistant:Deployed.|user:it is still broken|assistant:Fixed the port.|user:great"
	if strings.Join(texts, "|") != want {
		t.Fatalf("history = %q", strings.Join(texts, "|"))
	}
}

func TestLabelOutcomesFallsBackToWordLists(t *testing.T) {
	f := &fakeLabeller{label: func(string) (string, error) { return "", errors.New("status 401") }}
	ds := []Dialogue{labelDialogue()}
	st, err := LabelOutcomes(context.Background(), f, ds)
	if err != nil || st.Labelled != 0 || st.Fallback != 2 || st.LastErr == nil {
		t.Fatalf("st = %+v err = %v", st, err)
	}
	steps := Steps(ds[0])
	if steps[0].Outcome != OutcomeCorrected || steps[1].Outcome != OutcomeSuccess {
		t.Fatalf("word-list labels = %s %s", steps[0].Outcome, steps[1].Outcome)
	}
}

func TestLabelOutcomesRejectsUnknownLabels(t *testing.T) {
	f := &fakeLabeller{label: func(string) (string, error) { return "end", nil }}
	ds := []Dialogue{labelDialogue()}
	st, _ := LabelOutcomes(context.Background(), f, ds)
	if st.Labelled != 0 || st.Fallback != 2 {
		t.Fatalf("st = %+v", st)
	}
}

func TestLabellerFromEnv(t *testing.T) {
	t.Setenv(TypesafeKeyEnv, "k")
	t.Setenv(DirectionClassifierEnv, "")
	if LabellerFromEnv() != nil {
		t.Fatal("no classifier setting: want word lists")
	}
	t.Setenv(DirectionClassifierEnv, "LLM")
	if _, ok := LabellerFromEnv().(JevLabeller); !ok {
		t.Fatal("llm + key: want Jev")
	}
	t.Setenv(TypesafeKeyEnv, " ")
	if LabellerFromEnv() != nil {
		t.Fatal("no key: want word lists")
	}
}

func TestTranscriptKeepsLastMessageAndDropsOldest(t *testing.T) {
	var h []Utterance
	for i := 0; i < 40; i++ {
		h = append(h, Utterance{Role: "assistant", Text: strings.Repeat("x", 1500)})
	}
	h = append(h, Utterance{Role: "user", Text: "no, use sk-ant-api03-" + strings.Repeat("a", 40)})
	out := transcript(h)
	if len([]rune(out)) > maxLabelRunes+100 || !strings.HasPrefix(out, "(") {
		t.Fatalf("len = %d head = %q", len([]rune(out)), out[:40])
	}
	if !strings.HasSuffix(out, "[Person (last message, the one to label)]\nno, use [REDACTED]") {
		t.Fatalf("tail = %q", out[len(out)-80:])
	}
}
