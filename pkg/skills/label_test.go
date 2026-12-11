package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/selfship-ai/selfship/pkg/inference"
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
	t.Setenv(OpenRouterKeyEnv, "")
	t.Setenv(DirectionProviderEnv, "")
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
	t.Setenv(OpenRouterKeyEnv, "sk-or-test")
	l, ok := LabellerFromEnv().(JevLabeller)
	if !ok {
		t.Fatal("llm + openrouter key: want JevLabeller")
	}
	if _, isOR := l.Provider.(inference.OpenRouterDecision); !isOR {
		t.Fatalf("provider = %T, want OpenRouterDecision", l.Provider)
	}
	t.Setenv(TypesafeKeyEnv, "ts-k")
	t.Setenv(DirectionProviderEnv, inference.ProviderOpenRouter)
	l, ok = LabellerFromEnv().(JevLabeller)
	if !ok {
		t.Fatal("explicit openrouter provider: want JevLabeller")
	}
	if _, isOR := l.Provider.(inference.OpenRouterDecision); !isOR {
		t.Fatalf("explicit openrouter provider = %T, want OpenRouterDecision", l.Provider)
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

// A pass clips sessions to fit its batches. Jev must label them first: a
// clipped session carries word-list labels and may have lost the next message.
func TestLabelTakenLabelsBeforeClipping(t *testing.T) {
	long := strings.Repeat("x", 450)
	var ds []Dialogue
	for i := 0; i < 60; i++ {
		var turns []Turn
		for k := 0; k < 12; k++ {
			turns = append(turns,
				Turn{Role: "user", Text: fmt.Sprintf("step %d %s", k, long)},
				Turn{Role: "assistant", Text: long})
		}
		ds = append(ds, Dialogue{Tool: "claude_code", SessionID: fmt.Sprint("s", i), Turns: turns})
	}
	taken, rest := TakeBatches(ds, 1)
	if len(rest) == 0 {
		t.Fatal("test sessions must not all fit in one batch")
	}
	f := &fakeLabeller{label: func(string) (string, error) { return OutcomeSuccess, nil }}
	got, st, err := labelTaken(context.Background(), f, ds, taken, rest)
	if err != nil || st.Labelled != len(taken)*11 || st.Fallback != 0 {
		t.Fatalf("st = %+v err = %v, want %d labelled", st, err, len(taken)*11)
	}
	if len(got) != len(taken) {
		t.Fatalf("got %d sessions, want %d", len(got), len(taken))
	}
	for _, d := range got {
		if n := len([]rune(renderDialogue(d))); n > len([]rune(renderDialogue(clipDialogue(ds[0]))))+100 {
			t.Fatalf("session %s not clipped: %d runes", d.SessionID, n)
		}
		steps := Steps(d)
		for _, s := range steps[:len(steps)-1] {
			if s.Outcome != OutcomeSuccess {
				t.Fatalf("session %s step outcome = %q, want Jev's label", d.SessionID, s.Outcome)
			}
		}
	}
}

func TestJevLabellerMapsIssueToNeutral(t *testing.T) {
	var criteria map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		criteria = body["questions"].(map[string]any)["label"].(map[string]any)["criteria"].(map[string]any)
		w.Write([]byte(`{"answers":{"label":{"type":"choice","choice":"issue"}}}`))
	}))
	defer srv.Close()
	l := JevLabeller{Client: inference.Jev{APIKey: "k", URL: srv.URL}}
	got, err := l.Label(context.Background(), []Utterance{{Role: "user", Text: "staging pods keep restarting, why?"}})
	if err != nil || got != OutcomeNeutral {
		t.Fatalf("label = %q err = %v, want neutral", got, err)
	}
	for _, k := range []string{OutcomeCorrected, OutcomeSuccess, OutcomeNeutral, "issue"} {
		if _, ok := criteria[k]; !ok || len(criteria) != 4 {
			t.Fatalf("criteria = %v, want corrected, success, neutral and issue", criteria)
		}
	}
}

func TestLabelOutcomesLeavesInterruptsToWordLists(t *testing.T) {
	f := &fakeLabeller{label: func(string) (string, error) { return OutcomeNeutral, nil }}
	ds := []Dialogue{{Tool: "claude_code", SessionID: "s", Turns: []Turn{
		{Role: "user", Text: "rewrite the parser"},
		{Role: "assistant", Text: "Rewriting."},
		{Role: "user", Text: "[Request interrupted by user]"},
		{Role: "assistant", Text: "Stopped."},
	}}}
	st, err := LabelOutcomes(context.Background(), f, ds)
	if err != nil || st.Labelled != 0 || len(f.seen) != 0 {
		t.Fatalf("st = %+v err = %v calls = %d, want no Jev call", st, err, len(f.seen))
	}
	if steps := Steps(ds[0]); steps[0].Outcome != OutcomeCorrected {
		t.Fatalf("outcome = %q, want corrected from the word lists", steps[0].Outcome)
	}
}
