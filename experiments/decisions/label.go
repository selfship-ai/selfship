package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/pkg/inference"
)

// Each question is one Jev choice call. Answers are cached in labels by a
// hash of the state, so reruns only pay for new text.

const offerQ = "offer"

const offerInstr = "This is the end of an AI coding agent's reply to a person. Decide what next step, if any, the agent " +
	"offers or proposes to do for the person. Pick the main one when there are several."

var offerCriteria = map[string]string{
	"none":    "The agent offers or proposes no further work, and does not ask the person to decide anything. A plain summary or answer.",
	"ship":    "Offers to commit, push, open or update a pull request, merge, tag, release, or deploy.",
	"verify":  "Offers to test, run, check, verify, reproduce, or monitor something.",
	"extend":  "Offers to build, implement, add or wire up more functionality, or start the next phase of the work.",
	"fix":     "Offers to fix, address or patch a remaining bug, failure or review comment.",
	"cleanup": "Offers to refactor, clean up, simplify, rename, or remove code.",
	"explore": "Offers to investigate, analyse, research, compare, plan, draft, or write something up.",
	"choose":  "Asks the person to choose between options or approaches, or to answer a question before it continues.",
}

const respQ = "response"

const respInstr = "An AI coding agent ended its reply with a proposed next step or a question. Decide how the person's " +
	"next message responds to that proposal."

var respCriteria = map[string]string{
	"accept":   `Takes the proposed step as offered: "yes", "go ahead", "do it", "do 1 and 2", "open the PR", or answers the agent's question so it can continue.`,
	"modify":   `Takes the proposed step but changes its scope or how to do it: "yes but only for staging", "do it, and also add tests", "commit but don't push".`,
	"redirect": "Ignores the proposal and asks for something else: a new task, a different question, or a different part of the work.",
	"correct":  "Pushes back on what the agent did or said: says it is wrong, broken, not what was asked, or asks to undo it.",
	"decline":  `Explicitly says no to the proposal or to wait: "no", "not now", "leave it", "I'll do it myself", "hold off".`,
}

const intentQ = "intent"

const intentInstr = "This is a message a person sent to an AI coding agent. Decide what kind of work the person is asking for."

var intentCriteria = map[string]string{
	"plan":     "Asks for a plan, design, spec, proposal or approach before building; or discusses architecture or product ideas.",
	"build":    "Asks to implement, add, change or wire up a feature or code.",
	"debug":    "Reports a bug, error, failure or odd behaviour, or asks to fix one.",
	"review":   "Asks to review code or a PR, or to address review comments (for example Greptile or a colleague).",
	"verify":   "Asks to test, run, check, or confirm that something works.",
	"ship":     "Asks to commit, push, open or merge a PR, release, or deploy.",
	"ops":      "Infrastructure, servers, CI/CD, cloud consoles, databases, credentials, or monitoring production.",
	"research": "Asks a question, or to explain, investigate, analyse data, compare options, or look something up.",
	"write":    "Asks to write or edit prose: docs, an email, a message, a post, a document.",
	"continue": `Short go-ahead or continuation with no new task: "continue", "yes", "go on", "ok do it".`,
}

const whyQ = "why_not"

const whyInstr = "An AI coding agent proposed a next step and the person did not take it as offered. From the person's " +
	"reply and the context, decide the most likely reason they did not take it."

var whyCriteria = map[string]string{
	"off_goal":       "The proposal is not what the person is working towards; they steer back to their own goal.",
	"new_priority":   "Something else came up or matters more right now: a new bug, a new request, another task.",
	"wrong_approach": "The person disagrees with how the agent wants to do it, or with what it did.",
	"keeps_control":  "The person wants to do this step themselves or decide it themselves: commit, push, deploy, review, or test it by hand.",
	"not_ready":      "The work is not done or not trusted yet: they want more checks, a fix, or to see results before the next step.",
	"enough":         "The person is satisfied and does not need more; they stop, wrap up, or say thanks.",
	"needs_info":     "The person first asks a question or wants an explanation before deciding.",
}

const reasonQ = "reason_layer"

const reasonInstr = "This sentence comes from a person instructing an AI coding agent. Decide whether it gives a reason or " +
	"rule behind a decision, and if so at which level the reason sits."

var reasonCriteria = map[string]string{
	"module":   "A reason about a specific piece of code, module, file, function, API or data shape: how this part must work and why.",
	"product":  "A reason about the product's architecture, system design, users, business, or operations: deployment, infra, CI/CD, cost, security, releases, team process.",
	"personal": "The person's own way of working or taste, true across projects: how they like work done, reviewed, written, tested, or communicated.",
	"none":     "Not a reason or rule: a plain request, a question, a status, or pasted output.",
}

var reasonMarker = regexp.MustCompile(`(?i)\b(because|since|so that|otherwise|the reason|that's why|which is why|we don't|we do not|we never|we always|i never|i always|i prefer|i'd rather|i don't want|i do not want|i want it|never |always |must |should not|shouldn't|don't ever|make sure|instead of)\b`)

type job struct {
	q, key   string
	state    string
	instr    string
	criteria map[string]string
}

func loadDecisionClient() (inference.ChoiceClient, error) {
	client, choice, err := evaluation.DecisionClient(evaluation.ConfigPath())
	if err != nil {
		return nil, err
	}
	fmt.Printf("provider: %s (model: %s)\n", choice.Provider, choice.Model)
	return client, nil
}

func label(db *sql.DB, home string) error {
	jev, err := loadDecisionClient()
	if err != nil {
		return err
	}
	only := ""
	if len(os.Args) > 2 {
		only = os.Args[2]
	}

	var jobs []job
	type stepRow struct {
		id                     int64
		user, last, next, kind string
		hasRuleOffer           bool
	}
	rows, err := db.Query(`SELECT s.id, s.user_text, s.agent_last, s.next_user,
		EXISTS(SELECT 1 FROM offers o WHERE o.step_id = s.id) FROM steps s ORDER BY s.id`)
	if err != nil {
		return err
	}
	var steps []stepRow
	for rows.Next() {
		var r stepRow
		if err := rows.Scan(&r.id, &r.user, &r.last, &r.next, &r.hasRuleOffer); err != nil {
			rows.Close()
			return err
		}
		steps = append(steps, r)
	}
	rows.Close()

	for _, s := range steps {
		if strings.TrimSpace(s.user) != "" && (only == "" || only == intentQ) {
			jobs = append(jobs, mk(intentQ, "[Person]\n"+tail(s.user, 3000), intentInstr, intentCriteria))
			for _, sent := range reasonSentences(s.user) {
				if only == "" || only == reasonQ {
					jobs = append(jobs, mk(reasonQ, sent, reasonInstr, reasonCriteria))
				}
			}
		}
		closing := tail(s.last, 1500)
		if (s.hasRuleOffer || strings.Contains(closing, "?")) && (only == "" || only == offerQ) {
			jobs = append(jobs, mk(offerQ, "[Agent, end of reply]\n"+closing, offerInstr, offerCriteria))
		}
	}
	if err := runJobs(db, jev, jobs); err != nil {
		return err
	}

	// Second round: responses need the offer label.
	if only != "" && only != respQ && only != whyQ {
		return nil
	}
	jobs = nil
	for _, s := range steps {
		closing := tail(s.last, 1500)
		if strings.TrimSpace(s.next) == "" {
			continue
		}
		offer := cached(db, offerQ, "[Agent, end of reply]\n"+closing)
		if offer == "" || offer == "none" {
			continue
		}
		state := "[Agent, end of reply]\n" + closing + "\n\n[Person, next message]\n" + tail(s.next, 2000)
		if only == "" || only == respQ {
			jobs = append(jobs, mk(respQ, state, respInstr, respCriteria))
		}
	}
	if err := runJobs(db, jev, jobs); err != nil {
		return err
	}
	jobs = nil
	for _, s := range steps {
		closing := tail(s.last, 1500)
		if strings.TrimSpace(s.next) == "" {
			continue
		}
		state := "[Agent, end of reply]\n" + closing + "\n\n[Person, next message]\n" + tail(s.next, 2000)
		r := cached(db, respQ, state)
		if r == "redirect" || r == "decline" || r == "correct" {
			jobs = append(jobs, mk(whyQ, state, whyInstr, whyCriteria))
		}
	}
	return runJobs(db, jev, jobs)
}

func mk(q, state, instr string, criteria map[string]string) job {
	state = inference.RedactSecrets(state)
	return job{q: q, key: hash(state), state: state, instr: instr, criteria: criteria}
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:12])
}

func cached(db *sql.DB, q, state string) string {
	var c string
	_ = db.QueryRow(`SELECT choice FROM labels WHERE question = ? AND key = ?`, q, hash(inference.RedactSecrets(state))).Scan(&c)
	return c
}

func cachedConf(db *sql.DB, q, state string) float64 {
	var c float64
	_ = db.QueryRow(`SELECT confidence FROM labels WHERE question = ? AND key = ?`, q, hash(inference.RedactSecrets(state))).Scan(&c)
	return c
}

func runJobs(db *sql.DB, jev inference.ChoiceClient, all []job) error {
	var jobs []job
	seen := map[string]bool{}
	for _, j := range all {
		k := j.q + j.key
		if seen[k] {
			continue
		}
		seen[k] = true
		var x int
		if db.QueryRow(`SELECT 1 FROM labels WHERE question = ? AND key = ?`, j.q, j.key).Scan(&x) == nil {
			continue
		}
		jobs = append(jobs, j)
	}
	if len(jobs) == 0 {
		return nil
	}
	fmt.Printf("label: %d new calls\n", len(jobs))
	ch := make(chan job)
	var wg sync.WaitGroup
	var done, failed atomic.Int64
	var mu sync.Mutex
	start := time.Now()
	for w := 0; w < 12; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
				ans, err := jev.Choice(ctx, j.state, j.instr, j.criteria)
				cancel()
				if err != nil {
					if failed.Add(1) <= 5 {
						fmt.Println("label: call failed:", err)
					}
					continue
				}
				mu.Lock()
				_, err = db.Exec(`INSERT OR REPLACE INTO labels(question, key, choice, confidence) VALUES (?,?,?,?)`,
					j.q, j.key, ans.Choice, ans.Confidence)
				mu.Unlock()
				if err != nil {
					fmt.Println("label: store:", err)
				}
				if n := done.Add(1); n%250 == 0 {
					fmt.Printf("label: %d/%d (%.0fs)\n", n, len(jobs), time.Since(start).Seconds())
				}
			}
		}()
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()
	fmt.Printf("label: %d done, %d failed in %.0fs\n", done.Load(), failed.Load(), time.Since(start).Seconds())
	return nil
}

// reasonSentences picks sentences of a person's message that carry a reason
// marker, skipping pasted logs and fenced code blocks while keeping technical
// sentences that mention inline code spans.
func reasonSentences(msg string) []string {
	// Very long messages are usually pasted prompts, logs or agent output.
	if len(msg) > 4000 || strings.Count(msg, "\n") > 80 {
		return nil
	}
	var out []string
	inFence := false
	for _, line := range strings.Split(msg, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") {
			inFence = !inFence
			continue
		}
		if inFence || trim == "" || strings.HasPrefix(trim, "#") || strings.HasPrefix(trim, ">") {
			continue
		}
		for _, s := range splitSentences(trim) {
			s = strings.TrimSpace(s)
			n := len([]rune(s))
			if n < 25 || n > 400 || !reasonMarker.MatchString(s) || strings.Count(s, "`") > 8 ||
				strings.HasPrefix(s, "CRITICAL") || strings.Contains(s, "/private/") {
				continue
			}
			out = append(out, s)
			if len(out) == 3 {
				return out
			}
		}
	}
	return out
}

func tail(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return "…" + string(r[len(r)-n:])
}
