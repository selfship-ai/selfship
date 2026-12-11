package skills

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/selfship-ai/selfship/pkg/inference"
)

// Step outcomes can come from a model instead of the word lists in
// outcome.go. Set DIRECTION_CLASSIFIER=llm and an API key for the chosen
// provider (DIRECTION_PROVIDER=typesafe with TYPESAFE_API_KEY, or
// DIRECTION_PROVIDER=openrouter with OPENROUTER_API_KEY) to label each step
// with Jev. Anything else uses the word lists.
const (
	DirectionClassifierEnv = "DIRECTION_CLASSIFIER"
	DirectionProviderEnv   = "DIRECTION_PROVIDER"
	TypesafeKeyEnv         = "TYPESAFE_API_KEY"
	OpenRouterKeyEnv       = "OPENROUTER_API_KEY"
)

// Utterance is one spoken turn sent to a Labeller.
type Utterance struct {
	Role string // user or assistant
	Text string
}

// Labeller labels the last person message of a conversation as
// OutcomeCorrected, OutcomeSuccess, or OutcomeNeutral.
type Labeller interface {
	Label(ctx context.Context, history []Utterance) (string, error)
}

// LabellerFromEnv returns a Jev labeller when DIRECTION_CLASSIFIER is "llm"
// and a supported provider's API key is set, and nil otherwise.
func LabellerFromEnv() Labeller {
	if !strings.EqualFold(strings.TrimSpace(os.Getenv(DirectionClassifierEnv)), "llm") {
		return nil
	}
	providerID := strings.ToLower(strings.TrimSpace(os.Getenv(DirectionProviderEnv)))
	if providerID == "" {
		if strings.TrimSpace(os.Getenv(TypesafeKeyEnv)) != "" {
			providerID = inference.ProviderTypesafe
		} else if strings.TrimSpace(os.Getenv(OpenRouterKeyEnv)) != "" {
			providerID = inference.ProviderOpenRouter
		} else {
			return nil
		}
	}
	p, ok := inference.LookupDecisionProvider(providerID)
	if !ok {
		return nil
	}
	key := strings.TrimSpace(os.Getenv(p.EnvKey()))
	if key == "" {
		return nil
	}
	l := JevLabeller{Provider: p.NewClient(key, "")}
	if p.ID() == inference.ProviderTypesafe {
		l.Client = inference.Jev{APIKey: key, Model: p.DefaultModel()}
	}
	return l
}

// JevLabeller labels with one structured decision choice question per step.
// Provider takes precedence when set; otherwise Client (TypeSafe direct) is used.
type JevLabeller struct {
	Client   inference.Jev
	Provider inference.ChoiceClient
}

const labelInstructions = "The state is a conversation between a person and their coding agent, oldest first. " +
	"Tool calls are left out. How does the person's last message react to what the agent did just before it?"

// labelIssue is a fourth choice Jev may give: a problem that is not about the
// agent's last work. It keeps those messages out of corrected and counts as
// neutral everywhere else.
const labelIssue = "issue"

// labelCriteria describe each choice, with generic examples. On a
// hand-labelled sample of real chats, the issue choice and the examples
// raised corrected precision from 83% to 88% and success recall from 60% to
// 74%.
var labelCriteria = map[string]string{
	OutcomeCorrected: "The person pushes back on what the agent just said or did in this conversation: says it is wrong, " +
		"broken, incomplete, still failing, or not what they asked; reports an error from running what the agent just changed; " +
		"asks to undo or revert it; or stops or interrupts the agent. " +
		`Examples: "That's not what I asked for, I wanted it in the sidebar"; "no, the other config file"; ` +
		`"Are you sure? That looks like more code than we need"; "How come only 3 of the 10 tests ran? Did you miss something?"`,
	OutcomeSuccess: "The person approves the agent's work: says it works or looks good, thanks or praises the agent, " +
		"or tells it to commit, push, merge, ship, or deploy the result. " +
		`Examples: "great, commit this"; "Yes, open the PR"; "ok that worked"; "yes" to the agent's offer to do the next step.`,
	labelIssue: "The person reports a problem, error, or odd behaviour, or asks why something happens, that is not about " +
		"the work the agent just did: a bug in their product or system, a production incident, a job the agent did not run, " +
		"or a pasted review comment or log to look into. " +
		`Examples: "Staging shows 3 pods restarting, why?"; "Why does the app not pick the cheapest supplier?"; ` +
		"a pasted code review comment.",
	OutcomeNeutral: "Anything else: a new or follow-up request, a question, more information, " +
		"or an instruction that does not judge the agent's last work. " +
		`Examples: "address the remaining review comments"; "now compare it with the other run"; "the server is restarted, try again".`,
}

// Label implements Labeller. An issue answer is returned as neutral.
func (l JevLabeller) Label(ctx context.Context, history []Utterance) (string, error) {
	client := l.Provider
	if client == nil {
		client = l.Client
	}
	ans, err := client.Choice(ctx, transcript(history), labelInstructions, labelCriteria)
	if err != nil {
		return "", err
	}
	if ans.Choice == labelIssue {
		return OutcomeNeutral, nil
	}
	return ans.Choice, nil
}

// interrupted reports the harness line an agent writes when the person stops
// it. The word lists label it corrected; Jev is not asked.
func interrupted(text string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(text)), "[request interrupted by user")
}

// Limits on what one label call sends. Turns are clipped first; then the
// oldest turns are dropped until the transcript fits. The last message is
// always sent.
const (
	maxLabelTurnRunes = 2000
	maxLabelLastRunes = 4000
	maxLabelRunes     = 24000
	labelWorkers      = 8
	labelCallTimeout  = 30 * time.Second
)

// transcript renders history as plain text, newest last, with secrets
// redacted.
func transcript(history []Utterance) string {
	parts := make([]string, len(history))
	total := 0
	for i, u := range history {
		limit := maxLabelTurnRunes
		name := "Agent"
		if u.Role == "user" {
			name = "Person"
		}
		if i == len(history)-1 {
			limit = maxLabelLastRunes
			name = "Person (last message, the one to label)"
		}
		text := clipRunes(inference.RedactSecrets(strings.TrimSpace(u.Text)), limit)
		parts[i] = "[" + name + "]\n" + text
		total += len([]rune(parts[i])) + 2
	}
	start := 0
	for start < len(parts)-1 && total > maxLabelRunes {
		total -= len([]rune(parts[start])) + 2
		start++
	}
	out := strings.Join(parts[start:], "\n\n")
	if start > 0 {
		out = fmt.Sprintf("(%d earlier turns left out)\n\n", start) + out
	}
	return out
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// LabelStats says how one LabelOutcomes call went.
type LabelStats struct {
	Labelled int   // steps the labeller labelled
	Fallback int   // steps whose call failed and that keep the word-list label
	LastErr  error // the last failure, for the log
}

// labelTaken labels the sessions TakeBatches chose, before clipping. Clipping
// drops steps and writes the word-list label on each step it keeps, so a
// clipped session can no longer be labelled: the person's next message may be
// gone, and every kept step already has a label. taken is the first
// len(taken) dialogues, clipped when rest is not empty.
func labelTaken(ctx context.Context, l Labeller, dialogues, taken, rest []Dialogue) ([]Dialogue, LabelStats, error) {
	full := dialogues[:len(taken)]
	st, err := LabelOutcomes(ctx, l, full)
	if err != nil || len(rest) == 0 {
		return full, st, err
	}
	out := make([]Dialogue, len(full))
	for i, d := range full {
		out[i] = clipDialogue(d)
	}
	return out, st, nil
}

// LabelOutcomes labels every step that has a next person message with l.
// The labeller sees the spoken turns of all steps up to and including that
// next message. The label is written on the step's first turn, where Steps
// reads it. A step whose call fails, or whose next message is an interrupt,
// is left to the word lists. Only a canceled ctx returns an error.
func LabelOutcomes(ctx context.Context, l Labeller, ds []Dialogue) (LabelStats, error) {
	var st LabelStats
	if l == nil {
		return st, nil
	}
	type job struct {
		turn    *Turn
		history []Utterance
	}
	var jobs []job
	for di := range ds {
		d := &ds[di]
		starts := stepStarts(d.Turns)
		var history []Utterance
		for k, start := range starts {
			end := len(d.Turns)
			if k+1 < len(starts) {
				end = starts[k+1]
			}
			for _, t := range d.Turns[start:end] {
				if strings.TrimSpace(t.Text) != "" {
					history = append(history, Utterance{Role: t.Role, Text: t.Text})
				}
			}
			if k+1 >= len(starts) || d.Turns[start].Outcome != "" {
				continue
			}
			next := d.Turns[starts[k+1]]
			if strings.TrimSpace(next.Text) == "" || interrupted(next.Text) {
				continue
			}
			h := append(append([]Utterance(nil), history...), Utterance{Role: "user", Text: next.Text})
			jobs = append(jobs, job{turn: &d.Turns[start], history: h})
		}
	}
	var mu sync.Mutex
	work := make(chan job)
	var wg sync.WaitGroup
	for w := 0; w < labelWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range work {
				callCtx, cancel := context.WithTimeout(ctx, labelCallTimeout)
				label, err := l.Label(callCtx, j.history)
				cancel()
				mu.Lock()
				switch {
				case err != nil:
					st.Fallback++
					st.LastErr = err
				case label == OutcomeCorrected || label == OutcomeSuccess || label == OutcomeNeutral:
					j.turn.Outcome = label
					st.Labelled++
				default:
					st.Fallback++
					st.LastErr = fmt.Errorf("skills: unknown label %q", label)
				}
				mu.Unlock()
			}
		}()
	}
	for _, j := range jobs {
		if ctx.Err() != nil {
			break
		}
		work <- j
	}
	close(work)
	wg.Wait()
	return st, ctx.Err()
}

// stepStarts returns the index of each step's first turn, splitting turns as
// Steps does.
func stepStarts(turns []Turn) []int {
	var out []int
	for i, t := range turns {
		if t.Role == "user" || len(out) == 0 {
			out = append(out, i)
		}
	}
	return out
}
