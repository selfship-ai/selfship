package behaviour

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/selfship-ai/selfship/pkg/inference"
	"github.com/selfship-ai/selfship/pkg/skills"
	"github.com/selfship-ai/selfship/pkg/storage"
)

const (
	intentQ = "beh_intent"
	dtypeQ  = "beh_dtype"
	whyQ    = "beh_why"

	labelWorkers = 12
	callTimeout  = 45 * time.Second
)

const intentInstr = "This is a message a person sent to an AI coding agent. Decide what kind of work the person is asking for."

var intentCriteria = map[string]string{
	"plan":     "Asks for a plan, design, spec, proposal or approach before building; or discusses architecture or product ideas.",
	"build":    "Asks to implement, add, change or wire up a feature or code.",
	"debug":    "Reports a bug, error, failure or odd behaviour, or asks to fix one.",
	"review":   "Asks to review code or a PR, or to address review comments.",
	"verify":   "Asks to test, run, check, or confirm that something works.",
	"ship":     "Asks to commit, push, open or merge a PR, release, or deploy.",
	"ops":      "Infrastructure, servers, CI/CD, cloud consoles, databases, credentials, or monitoring production.",
	"research": "Asks a question, or to explain, investigate, analyse data, compare options, or look something up.",
	"write":    "Asks to write or edit prose: docs, an email, a message, a post, a document.",
	"continue": `Short go-ahead or continuation with no new task: "continue", "yes", "go on", "ok do it".`,
}

const dtypeInstr = "Below is one turn in a coding session: what the human asked earlier, what the AI agent did and replied, " +
	"and the human's next message. Classify what kind of decision or steering move the human's next message represents."

var dtypeCriteria = map[string]string{
	"none":            `Not a substantive steering decision: a bare go-ahead ("yes", "ok", "continue", "looks good"), thanks, or an auto-inserted plan template ("Implement the plan as specified").`,
	"choose_approach": "Picks between options, overrides the agent's design/approach, or specifies an architectural, UX, or technical constraint/tradeoff.",
	"correct_reject":  "Pushes back on, rejects, reverts, or corrects something the agent did, missed, broke, or claimed.",
	"narrow_scope":    "Cuts scope, defers extras, removes unnecessary work, or constrains the agent to only one specific part.",
	"seek_clarity":    "Pauses or steps back to ask a question, request an explanation, or gather more information/research before deciding.",
	"verify_first":    "Holds off on advancing to test, run, inspect logs/data, double-check evidence, or review before trusting or shipping.",
	"pivot":           "Moves on to a different task, a new bug/requirement, a higher priority, or the next phase of work.",
	"approve_ship":    "Explicitly decides the work is ready to ship: asks to commit, push, open/merge a PR, tag, release, or deploy.",
}

const whyInstr = "Below is a turn in a coding session where the human made a steering decision after an AI agent's work. " +
	"From the human's message in context, decide the primary underlying REASON why the human made this decision."

var whyCriteria = map[string]string{
	"did_not_understand": "The human did not understand what the agent did, proposed, or explained, and needed clarity or a simpler explanation first.",
	"needs_research":     "Not enough information yet: the human wants more investigation, code reading, data, or exploration before committing to a path.",
	"different_pov":      "The human has a different architectural, product, UX, or design point of view, taste, or requirement than the agent's default.",
	"distrust_or_error":  "The agent made a mistake, broke something, missed a requirement, or made an unverified claim; the human does not trust the result yet.",
	"risk_or_safety":     "Concern about blast radius, reversibility, security, exposure, production stability, or wanting to stage/test safely before committing.",
	"scope_or_focus":     "Avoiding bloat, over-engineering, or distraction; keeping the change tight, minimal, or focused on the immediate goal.",
	"priority_shift":     "A different or more urgent task, bug, or external priority took precedence over the current thread.",
	"ready_to_advance":   "Satisfied with the current state or evidence and ready to move forward to the next step, build, or ship.",
	"unclear":            "Too short or ambiguous to tell why the human made this decision.",
}

type labelJob struct {
	q, key   string
	state    string
	instr    string
	criteria map[string]string
}

func makeJob(q, state, instr string, criteria map[string]string) labelJob {
	state = inference.RedactSecrets(state)
	return labelJob{
		q:        q,
		key:      labelHash(instr + "\x00" + state),
		state:    state,
		instr:    instr,
		criteria: criteria,
	}
}

func labelHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:12])
}

func lookupCached(store *storage.Store, q, state, instr string) string {
	k := labelHash(instr + "\x00" + inference.RedactSecrets(state))
	c, _, ok := store.GetBehaviourLabel(q, k)
	if !ok {
		return ""
	}
	return c
}

// PersonSummary is one person's behaviour from a pass.
type PersonSummary struct {
	Person  Person
	Summary Summary
}

// Result is a pass's behaviour for everyone together and for each person,
// people with more decision turns first.
type Result struct {
	All    Summary
	People []PersonSummary
}

// Analyse runs an incremental behaviour pass over all multi-turn sessions in store,
// caching every decision-model call in behaviour_labels, storing behaviour_turns,
// and returning the computed Summary.
func Analyse(ctx context.Context, store *storage.Store, client inference.ChoiceClient, provider, model string) (Summary, int, error) {
	res, n, err := AnalysePeople(ctx, store, client, provider, model)
	return res.All, n, err
}

// AnalysePeople is Analyse that also builds one Summary per person. Each turn
// is stored with its session's person, resolved with the list SetPeople gives.
// Labels are shared: a turn is labelled once whoever it belongs to.
func AnalysePeople(ctx context.Context, store *storage.Store, client inference.ChoiceClient, provider, model string) (Result, int, error) {
	startTimes, err := store.SessionStartTimes()
	if err != nil {
		return Result{}, 0, err
	}
	identities, err := store.SessionIdentities()
	if err != nil {
		return Result{}, 0, err
	}
	dir, _ := currentPeople()
	rows, err := store.AllActivityForBehaviour()
	if err != nil {
		return Result{}, 0, err
	}
	turnRows := make([]skills.TurnRow, len(rows))
	for i, r := range rows {
		turnRows[i] = skills.TurnRow{
			ID:         r.ID,
			Tool:       r.Tool,
			SessionID:  r.SessionID,
			Kind:       r.Kind,
			Text:       r.Text,
			Seq:        r.Seq,
			ToolName:   r.ToolName,
			ToolCallID: r.ToolCallID,
			IsError:    r.IsError,
			Input:      r.Input,
			ExitCode:   r.ExitCode,
		}
	}
	dialogues := skills.Group(turnRows)

	type sessionSteps struct {
		tool, sid, started string
		steps              []skills.Step
		person             Person
	}
	var sessions []sessionSteps
	for _, d := range dialogues {
		steps := skills.Steps(d)
		people := 0
		for _, s := range steps {
			if strings.TrimSpace(s.User) != "" {
				people++
			}
		}
		if people < 2 {
			continue
		}
		sessions = append(sessions, sessionSteps{
			tool:    d.Tool,
			sid:     d.SessionID,
			started: startTimes[d.Tool+"\x00"+d.SessionID],
			steps:   steps,
			person:  personOf(dir, identities[d.Tool+"\x00"+d.SessionID]),
		})
	}

	// Stage 1: intent on every human turn + dtype on every post-agent turn (idx > 0).
	var stage1 []labelJob
	for _, se := range sessions {
		for i, s := range se.steps {
			if strings.TrimSpace(s.User) != "" {
				stage1 = append(stage1, makeJob(intentQ, "[Person]\n"+tailRunes(s.User, 3000), intentInstr, intentCriteria))
			}
			if i > 0 && strings.TrimSpace(s.User) != "" {
				st := fullTurnState(se.steps[i-1], s)
				stage1 = append(stage1, makeJob(dtypeQ, st, dtypeInstr, dtypeCriteria))
			}
		}
	}
	newCalls1, err := runLabelJobs(ctx, store, client, stage1)
	if err != nil {
		return Result{}, newCalls1, err
	}

	// Stage 2: why on every substantive decision turn (dtype != none).
	var stage2 []labelJob
	for _, se := range sessions {
		for i := 1; i < len(se.steps); i++ {
			if strings.TrimSpace(se.steps[i].User) == "" {
				continue
			}
			st := fullTurnState(se.steps[i-1], se.steps[i])
			dt := lookupCached(store, dtypeQ, st, dtypeInstr)
			if dt == "" || dt == "none" {
				continue
			}
			stage2 = append(stage2, makeJob(whyQ, st, whyInstr, whyCriteria))
		}
	}
	newCalls2, err := runLabelJobs(ctx, store, client, stage2)
	if err != nil {
		return Result{}, newCalls1 + newCalls2, err
	}

	// Collect materialized turns and intent sequences.
	var storedTurns []storage.BehaviourTurn
	intentSeqs := map[string][]string{}
	for _, se := range sessions {
		sessKey := se.tool + "\x00" + se.sid
		var seq []string
		stepIntents := make([]string, len(se.steps))
		for i, s := range se.steps {
			if strings.TrimSpace(s.User) == "" {
				continue
			}
			in := lookupCached(store, intentQ, "[Person]\n"+tailRunes(s.User, 3000), intentInstr)
			stepIntents[i] = in
			if in != "" && in != "continue" && (len(seq) == 0 || seq[len(seq)-1] != in) {
				seq = append(seq, in)
			}
		}
		if len(seq) >= 2 {
			intentSeqs[sessKey] = seq
		}
		for i := 1; i < len(se.steps); i++ {
			cur := se.steps[i]
			prev := se.steps[i-1]
			if strings.TrimSpace(cur.User) == "" {
				continue
			}
			st := fullTurnState(prev, cur)
			dt := lookupCached(store, dtypeQ, st, dtypeInstr)
			why := ""
			if dt != "" && dt != "none" {
				why = lookupCached(store, whyQ, st, whyInstr)
			}
			storedTurns = append(storedTurns, storage.BehaviourTurn{
				Tool:       se.tool,
				SessionID:  se.sid,
				Idx:        i,
				StartedAt:  se.started,
				PrevIntent: stepIntents[i-1],
				Intent:     stepIntents[i],
				PrevFailed: prev.Failed,
				Phase:      phaseOf(i),
				DType:      dt,
				Why:        why,
				Person:     se.person.Key,
			})
		}
	}

	if err := store.ReplaceBehaviourTurns(storedTurns); err != nil {
		return Result{}, newCalls1 + newCalls2, err
	}

	res := Result{All: buildSummary(len(sessions), storedTurns, intentSeqs, provider, model)}

	type group struct {
		person   Person
		sessions int
		turns    []storage.BehaviourTurn
		seqs     map[string][]string
	}
	groups := map[string]*group{}
	var order []string
	for _, se := range sessions {
		g := groups[se.person.Key]
		if g == nil {
			g = &group{person: se.person, seqs: map[string][]string{}}
			groups[se.person.Key] = g
			order = append(order, se.person.Key)
		}
		g.sessions++
		sessKey := se.tool + "\x00" + se.sid
		if seq, ok := intentSeqs[sessKey]; ok {
			g.seqs[sessKey] = seq
		}
	}
	for _, t := range storedTurns {
		if g := groups[t.Person]; g != nil {
			g.turns = append(g.turns, t)
		}
	}
	for _, k := range order {
		g := groups[k]
		res.People = append(res.People, PersonSummary{
			Person:  g.person,
			Summary: buildSummary(g.sessions, g.turns, g.seqs, provider, model),
		})
	}
	sort.SliceStable(res.People, func(i, j int) bool {
		return res.People[i].Summary.TotalTurns > res.People[j].Summary.TotalTurns
	})
	return res, newCalls1 + newCalls2, nil
}

func runLabelJobs(ctx context.Context, store *storage.Store, client inference.ChoiceClient, all []labelJob) (int, error) {
	var pending []labelJob
	seen := map[string]bool{}
	for _, j := range all {
		k := j.q + "\x00" + j.key
		if seen[k] {
			continue
		}
		seen[k] = true
		if _, _, ok := store.GetBehaviourLabel(j.q, j.key); ok {
			continue
		}
		pending = append(pending, j)
	}
	if len(pending) == 0 {
		return 0, nil
	}
	ch := make(chan labelJob)
	var wg sync.WaitGroup
	var done, failed atomic.Int64
	var errMu sync.Mutex
	var lastErr error
	var fatalErr error

	for w := 0; w < labelWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				if ctx.Err() != nil {
					return
				}
				callCtx, cancel := context.WithTimeout(ctx, callTimeout)
				ans, err := client.Choice(callCtx, j.state, j.instr, j.criteria)
				cancel()
				if err != nil {
					failed.Add(1)
					errMu.Lock()
					lastErr = err
					if isFatalProviderErr(err) && fatalErr == nil {
						fatalErr = err
					}
					errMu.Unlock()
					continue
				}
				if err := store.PutBehaviourLabel(j.q, j.key, ans.Choice, ans.Confidence); err == nil {
					done.Add(1)
				}
			}
		}()
	}

	for _, j := range pending {
		errMu.Lock()
		stop := fatalErr != nil
		errMu.Unlock()
		if stop || ctx.Err() != nil {
			break
		}
		select {
		case ch <- j:
		case <-ctx.Done():
		}
	}
	close(ch)
	wg.Wait()

	if ctx.Err() != nil {
		return int(done.Load()), ctx.Err()
	}
	if fatalErr != nil {
		return int(done.Load()), fatalErr
	}
	if done.Load() == 0 && failed.Load() > 0 && lastErr != nil {
		return 0, lastErr
	}
	return int(done.Load()), nil
}

func isFatalProviderErr(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "status 401") || strings.Contains(s, "status 402") || strings.Contains(s, "status 403")
}

func formatStepActivity(s skills.Step) string {
	var parts []string
	if len(s.Files) > 0 {
		fs := s.Files
		if len(fs) > 6 {
			fs = append(append([]string(nil), fs[:6]...), fmt.Sprintf("(+%d more)", len(fs)-6))
		}
		parts = append(parts, "Files: "+strings.Join(fs, ", "))
	}
	if len(s.Commands) > 0 {
		cs := s.Commands
		if len(cs) > 5 {
			cs = append(append([]string(nil), cs[:5]...), fmt.Sprintf("(+%d more)", len(cs)-5))
		}
		parts = append(parts, "Commands: "+strings.Join(cs, "; "))
	}
	if s.Failed > 0 {
		parts = append(parts, fmt.Sprintf("Failed tool calls: %d", s.Failed))
	}
	if len(parts) == 0 {
		return "(no tool calls)"
	}
	return strings.Join(parts, "\n")
}

func fullTurnState(prev, cur skills.Step) string {
	last := ""
	if n := len(prev.Assistant); n > 0 {
		last = prev.Assistant[n-1]
	}
	var b strings.Builder
	b.WriteString("[Earlier human message]\n")
	b.WriteString(tailRunes(prev.User, 1000))
	b.WriteString("\n\n[Agent activity]\n")
	b.WriteString(formatStepActivity(prev))
	b.WriteString("\n\n[Agent reply]\n")
	b.WriteString(tailRunes(last, 1500))
	b.WriteString("\n\n[Human next message]\n")
	b.WriteString(tailRunes(cur.User, 1800))
	return b.String()
}

func phaseOf(idx int) string {
	switch {
	case idx <= 2:
		return "early"
	case idx <= 6:
		return "mid"
	default:
		return "late"
	}
}

func tailRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return "…" + string(r[len(r)-n:])
}

func buildSummary(sessionCount int, turns []storage.BehaviourTurn, intentSeqs map[string][]string, provider, model string) Summary {
	sum := Summary{
		Sessions:   sessionCount,
		TotalTurns: len(turns),
		Provider:   provider,
		Model:      model,
		UpdatedAt:  time.Now().UTC().Format(time.RFC3339),
	}
	dtypeCounts := map[string]int{}
	whyCounts := map[string]int{}
	byFailure := map[string]map[string]int{}
	byIntent := map[string]map[string]int{}
	byTool := map[string]map[string]int{}

	addGroup := func(m map[string]map[string]int, g, w string) {
		if m[g] == nil {
			m[g] = map[string]int{}
		}
		m[g][w]++
	}

	frictionCount := 0
	clearWhyCount := 0
	for _, t := range turns {
		if t.DType != "" {
			dtypeCounts[t.DType]++
		}
		if t.DType == "" || t.DType == "none" {
			continue
		}
		sum.DecisionTurns++
		if t.Why == "" {
			continue
		}
		whyCounts[t.Why]++
		if t.Why == "unclear" {
			continue
		}
		clearWhyCount++
		if WhyIsFriction(t.Why) {
			frictionCount++
		}
		fg := "clean"
		if t.PrevFailed > 0 {
			fg = "failed"
		}
		addGroup(byFailure, fg, t.Why)
		if t.PrevIntent != "" && t.PrevIntent != "continue" {
			addGroup(byIntent, t.PrevIntent, t.Why)
		}
		if t.Tool != "" {
			addGroup(byTool, t.Tool, t.Why)
		}
	}
	if sum.TotalTurns > 0 {
		sum.SubstantivePct = 100 * float64(sum.DecisionTurns) / float64(sum.TotalTurns)
	}
	if clearWhyCount > 0 {
		sum.FrictionPct = 100 * float64(frictionCount) / float64(clearWhyCount)
	}

	// Ranked Whys
	for k, n := range whyCounts {
		sum.Whys = append(sum.Whys, BarRow{
			Key:         k,
			Label:       WhyLabel(k),
			Description: WhyDesc(k),
			Count:       n,
			Pct:         pctOf(n, sum.DecisionTurns),
			IsFriction:  WhyIsFriction(k),
		})
	}
	sort.Slice(sum.Whys, func(i, j int) bool {
		if sum.Whys[i].Count != sum.Whys[j].Count {
			return sum.Whys[i].Count > sum.Whys[j].Count
		}
		return sum.Whys[i].Key < sum.Whys[j].Key
	})

	// Ranked Decision Types (excluding none, or keeping none at the end)
	for k, n := range dtypeCounts {
		sum.DecisionTypes = append(sum.DecisionTypes, BarRow{
			Key:         k,
			Label:       DTypeLabel(k),
			Description: DTypeDesc(k),
			Count:       n,
			Pct:         pctOf(n, sum.TotalTurns),
		})
	}
	sort.Slice(sum.DecisionTypes, func(i, j int) bool {
		if sum.DecisionTypes[i].Count != sum.DecisionTypes[j].Count {
			return sum.DecisionTypes[i].Count > sum.DecisionTypes[j].Count
		}
		return sum.DecisionTypes[i].Key < sum.DecisionTypes[j].Key
	})

	// Triggers
	sum.TriggersByFailure = buildTriggers(byFailure, []string{"failed", "clean"}, map[string]string{
		"failed": "After a failed tool call",
		"clean":  "After a clean step",
	})
	sum.TriggersByIntent = buildTriggers(byIntent, []string{"plan", "build", "debug", "verify", "review", "ship", "ops", "research", "write"}, intentDisplay)
	var toolOrder []string
	for k := range byTool {
		toolOrder = append(toolOrder, k)
	}
	sort.Slice(toolOrder, func(i, j int) bool {
		return sumMap(byTool[toolOrder[i]]) > sumMap(byTool[toolOrder[j]])
	})
	sum.TriggersByTool = buildTriggers(byTool, toolOrder, toolDisplay)

	// Decision-Why Chains (within same session)
	sum.Chains = buildChains(turns)

	// Closed phase paths, two-phase loops, and short whole-session workflows.
	sum.Workflows = mineWorkflows(intentSeqs, sessionCount)

	// Auto-generated Lead Insights
	sum.Insights = buildInsights(sum, byFailure, byIntent, byTool)

	return sum
}

func buildTriggers(m map[string]map[string]int, order []string, labels map[string]string) []TriggerRow {
	var out []TriggerRow
	for _, g := range order {
		counts := m[g]
		tot := sumMap(counts)
		if tot == 0 {
			continue
		}
		label := labels[g]
		if label == "" {
			label = g
		}
		out = append(out, TriggerRow{
			Key:    g,
			Label:  label,
			Count:  tot,
			Top:    topMiniStats(counts, tot, 4),
			Shares: allMiniStats(counts, tot),
		})
	}
	return out
}

func buildChains(turns []storage.BehaviourTurn) []ChainRow {
	trans := map[string]map[string]int{}
	prevWhy := map[string]string{}
	for _, t := range turns {
		if t.DType == "" || t.DType == "none" || t.Why == "" || t.Why == "unclear" {
			continue
		}
		sk := t.Tool + "\x00" + t.SessionID
		if pw := prevWhy[sk]; pw != "" {
			if trans[pw] == nil {
				trans[pw] = map[string]int{}
			}
			trans[pw][t.Why]++
		}
		prevWhy[sk] = t.Why
	}
	var out []ChainRow
	for from, counts := range trans {
		tot := sumMap(counts)
		if tot < 5 {
			continue
		}
		out = append(out, ChainRow{
			From:      from,
			FromLabel: WhyLabel(from),
			Count:     tot,
			Next:      topMiniStats(counts, tot, 3),
			Shares:    allMiniStats(counts, tot),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	return out
}

const (
	workflowMinN = 2
	workflowMaxN = 6
	workflowCap  = 40
	// A path is not closed when a one-step extension still covers this much of it.
	workflowCloseFrac = 0.7
)

func mineWorkflows(seqs map[string][]string, totalSessions int) []Workflow {
	minSupport := 3
	if totalSessions >= 100 {
		minSupport = 5
	} else if totalSessions < 15 {
		minSupport = 2
	}

	windows := map[string]map[string]bool{}
	for sid, seq := range seqs {
		if len(seq) < workflowMinN {
			continue
		}
		seen := map[string]bool{}
		maxN := workflowMaxN
		if len(seq) < maxN {
			maxN = len(seq)
		}
		for n := workflowMinN; n <= maxN; n++ {
			for i := 0; i+n <= len(seq); i++ {
				seen[strings.Join(seq[i:i+n], ">")] = true
			}
		}
		for k := range seen {
			if windows[k] == nil {
				windows[k] = map[string]bool{}
			}
			windows[k][sid] = true
		}
	}

	loopSess := map[string]map[string]bool{}
	loopStart := map[string]map[string]map[string]bool{}
	loopWhole := map[string]int{}
	loopWindow := map[string]bool{}
	for k, sids := range windows {
		parts := strings.Split(k, ">")
		if len(parts) < 3 || !alternatingPair(parts) {
			continue
		}
		loopWindow[k] = true
		c := canonCycle(parts[0], parts[1])
		if loopSess[c] == nil {
			loopSess[c] = map[string]bool{}
			loopStart[c] = map[string]map[string]bool{}
		}
		if loopStart[c][parts[0]] == nil {
			loopStart[c][parts[0]] = map[string]bool{}
		}
		for sid := range sids {
			loopSess[c][sid] = true
			loopStart[c][parts[0]][sid] = true
		}
	}
	for _, seq := range seqs {
		if len(seq) < 3 || !alternatingPair(seq) {
			continue
		}
		loopWhole[canonCycle(seq[0], seq[1])]++
	}

	var rows []minedWorkflow
	pathShown := map[string]bool{}

	for c, sids := range loopSess {
		if len(sids) < minSupport {
			continue
		}
		a, b, _ := strings.Cut(c, ">")
		if len(loopStart[c][b]) > len(loopStart[c][a]) {
			a, b = b, a
		}
		rows = append(rows, minedWorkflow{
			key: c, steps: []string{a, b}, n: len(sids), loop: true, whole: loopWhole[c],
		})
	}

	for k, sids := range windows {
		parts := strings.Split(k, ">")
		// A two-phase window is a common edge inside many longer paths. It is
		// shown only when those two phases are the whole session.
		if loopWindow[k] || len(parts) < 3 || len(sids) < minSupport || coveredByExtension(k, len(sids), windows) {
			continue
		}
		whole := 0
		for sid := range sids {
			if strings.Join(seqs[sid], ">") == k {
				whole++
			}
		}
		pathShown[k] = true
		rows = append(rows, minedWorkflow{key: k, steps: parts, n: len(sids), whole: whole})
	}

	full := map[string]int{}
	for _, seq := range seqs {
		if len(seq) < workflowMinN || len(seq) > workflowMaxN {
			continue
		}
		if len(seq) >= 3 && alternatingPair(seq) {
			continue
		}
		full[strings.Join(seq, ">")]++
	}
	for k, n := range full {
		if n < minSupport || pathShown[k] {
			continue
		}
		rows = append(rows, minedWorkflow{key: k, steps: strings.Split(k, ">"), n: n, whole: n})
	}

	sortWorkflows(rows)
	// A path that is the whole session is the workflow, even when its count
	// is below the busier passages. The cap drops passages first.
	if len(rows) > workflowCap {
		needDrop := len(rows) - workflowCap
		dropped := 0
		for i := len(rows) - 1; i >= 0 && dropped < needDrop; i-- {
			row := rows[i]
			if !row.loop && row.whole > 0 && row.whole == row.n {
				continue
			}
			rows[i].n = -1
			dropped++
		}
		kept := make([]minedWorkflow, 0, len(rows)-dropped)
		for _, row := range rows {
			if row.n >= 0 {
				kept = append(kept, row)
			}
		}
		rows = kept
		sortWorkflows(rows)
	}

	out := make([]Workflow, 0, len(rows))
	for _, row := range rows {
		steps := make([]string, len(row.steps))
		for i, p := range row.steps {
			steps[i] = IntentLabel(p)
		}
		out = append(out, Workflow{
			Steps:         steps,
			Sessions:      row.n,
			SharePct:      pctOf(row.n, totalSessions),
			Loop:          row.loop,
			WholeSessions: row.whole,
		})
	}
	return out
}

type minedWorkflow struct {
	key   string
	steps []string
	n     int
	loop  bool
	whole int
}

func sortWorkflows(rows []minedWorkflow) {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].n != rows[j].n {
			return rows[i].n > rows[j].n
		}
		if len(rows[i].steps) != len(rows[j].steps) {
			return len(rows[i].steps) > len(rows[j].steps)
		}
		return rows[i].key < rows[j].key
	})
}

func canonCycle(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + ">" + b
}

func alternatingPair(parts []string) bool {
	if len(parts) < 2 || parts[0] == parts[1] {
		return false
	}
	a, b := parts[0], parts[1]
	for i, p := range parts {
		want := a
		if i%2 == 1 {
			want = b
		}
		if p != want {
			return false
		}
	}
	return true
}

func coveredByExtension(k string, n int, windows map[string]map[string]bool) bool {
	parts := strings.Split(k, ">")
	want := len(parts) + 1
	need := workflowCloseFrac * float64(n)
	for other, sids := range windows {
		if float64(len(sids)) < need {
			continue
		}
		op := strings.Split(other, ">")
		if len(op) != want {
			continue
		}
		if strings.Join(op[1:], ">") == k || strings.Join(op[:len(op)-1], ">") == k {
			return true
		}
	}
	return false
}

func workflowInsight(w Workflow) string {
	if w.Loop {
		return fmt.Sprintf("%s oscillates across %d sessions (%.0f%% of multi-turn sessions).", strings.Join(w.Steps, " ↔ "), w.Sessions, w.SharePct)
	}
	path := strings.Join(w.Steps, " → ")
	if w.WholeSessions > 0 && w.WholeSessions == w.Sessions {
		return fmt.Sprintf("%s is the whole workflow in %d sessions (%.0f%% of multi-turn sessions).", path, w.Sessions, w.SharePct)
	}
	if w.WholeSessions > 0 {
		return fmt.Sprintf("%s is a passage through %d sessions, and the whole workflow in %d of them.", path, w.Sessions, w.WholeSessions)
	}
	return fmt.Sprintf("%s is a passage through %d sessions (%.0f%% of multi-turn sessions).", path, w.Sessions, w.SharePct)
}

func buildInsights(sum Summary, byFailure, byIntent, byTool map[string]map[string]int) []Insight {
	var out []Insight
	if sum.DecisionTurns == 0 {
		return out
	}

	// 1. Top friction driver
	for _, w := range sum.Whys {
		if w.IsFriction {
			out = append(out, Insight{
				Title:  "Top friction driver: " + w.Label,
				Metric: fmt.Sprintf("%.0f%% of decisions", w.Pct),
				Body:   fmt.Sprintf("%.0f%% of your substantive steering turns involve friction or course-correction, led by %s (%d turns).", sum.FrictionPct, strings.ToLower(w.Label), w.Count),
				Tone:   "warn",
			})
			break
		}
	}

	// 2. Failed tool call impact on distrust_or_error
	cleanTot := sumMap(byFailure["clean"])
	failTot := sumMap(byFailure["failed"])
	if cleanTot >= 15 && failTot >= 10 {
		cleanRate := pctOf(byFailure["clean"]["distrust_or_error"], cleanTot)
		failRate := pctOf(byFailure["failed"]["distrust_or_error"], failTot)
		if failRate-cleanRate >= 4 {
			out = append(out, Insight{
				Title:  "Tool failures trigger distrust",
				Metric: fmt.Sprintf("%.0f%% → %.0f%%", cleanRate, failRate),
				Body:   fmt.Sprintf("After a failed tool call, distrust or error-correction jumps by +%.0f points compared to clean steps.", failRate-cleanRate),
				Tone:   "warn",
			})
		}
	}

	// 3. Strongest work-type hotspot (planning POV or build distrust)
	if tot := sumMap(byIntent["plan"]); tot >= 15 {
		pov := pctOf(byIntent["plan"]["different_pov"], tot)
		scope := pctOf(byIntent["plan"]["scope_or_focus"], tot)
		if pov >= 15 {
			out = append(out, Insight{
				Title:  "Alignment happens during planning",
				Metric: fmt.Sprintf("%.0f%% different POV", pov),
				Body:   fmt.Sprintf("In Plan turns, %.0f%% of your steering is a different POV and %.0f%% is narrowing scope.", pov, scope),
				Tone:   "info",
			})
		}
	} else if tot := sumMap(byIntent["build"]); tot >= 15 {
		errRate := pctOf(byIntent["build"]["distrust_or_error"], tot)
		if errRate >= 25 {
			out = append(out, Insight{
				Title:  "Build steps draw the most pushback",
				Metric: fmt.Sprintf("%.0f%% distrust/error", errRate),
				Body:   fmt.Sprintf("During Build turns, %.0f%% of your decisions are correcting errors or verifying untrusted output.", errRate),
				Tone:   "warn",
			})
		}
	}

	// 4. Top workflow
	if len(sum.Workflows) > 0 {
		top := sum.Workflows[0]
		out = append(out, Insight{
			Title:  "Most common workflow",
			Metric: fmt.Sprintf("%d sessions", top.Sessions),
			Body:   workflowInsight(top),
			Tone:   "good",
		})
	}

	// 5. Strongest friction self-loop
	var bestLoop ChainRow
	var bestLoopPct float64
	for _, ch := range sum.Chains {
		if !WhyIsFriction(ch.From) || ch.Count < 15 {
			continue
		}
		for _, nxt := range ch.Next {
			if nxt.Key == ch.From && nxt.Pct > bestLoopPct {
				bestLoop = ch
				bestLoopPct = nxt.Pct
			}
		}
	}
	if bestLoopPct >= 18 {
		out = append(out, Insight{
			Title:  bestLoop.FromLabel + " tends to repeat",
			Metric: fmt.Sprintf("%.0f%% loop rate", bestLoopPct),
			Body:   fmt.Sprintf("Once a turn is driven by %s, the next decision stays on %s %.0f%% of the time.", strings.ToLower(bestLoop.FromLabel), strings.ToLower(bestLoop.FromLabel), bestLoopPct),
			Tone:   "info",
		})
	}

	// 6. Agent comparison if >=2 tools have >=20 turns
	type toolStat struct {
		name string
		rate float64
		n    int
	}
	var ts []toolStat
	for k, m := range byTool {
		n := sumMap(m)
		if n >= 20 {
			ts = append(ts, toolStat{ToolLabel(k), pctOf(m["distrust_or_error"], n), n})
		}
	}
	if len(ts) >= 2 {
		sort.Slice(ts, func(i, j int) bool { return ts[i].rate > ts[j].rate })
		hi, lo := ts[0], ts[len(ts)-1]
		if hi.rate-lo.rate >= 5 {
			out = append(out, Insight{
				Title:  "Friction varies by agent",
				Metric: fmt.Sprintf("%.0f%% vs %.0f%%", hi.rate, lo.rate),
				Body:   fmt.Sprintf("Distrust or error-correction occurs on %.0f%% of %s turns compared to %.0f%% on %s.", hi.rate, hi.name, lo.rate, lo.name),
				Tone:   "info",
			})
		}
	}

	return out
}

func topMiniStats(m map[string]int, tot, limit int) []MiniStat {
	var xs []MiniStat
	for k, n := range m {
		if n <= 0 {
			continue
		}
		xs = append(xs, MiniStat{
			Key:   k,
			Label: WhyLabel(k),
			Count: n,
			Pct:   pctOf(n, tot),
		})
	}
	sort.Slice(xs, func(i, j int) bool {
		if xs[i].Count != xs[j].Count {
			return xs[i].Count > xs[j].Count
		}
		return xs[i].Key < xs[j].Key
	})
	if limit > 0 && len(xs) > limit {
		xs = xs[:limit]
	}
	return xs
}

func allMiniStats(m map[string]int, tot int) []MiniStat {
	return topMiniStats(m, tot, 0)
}

func sumMap(m map[string]int) int {
	tot := 0
	for _, v := range m {
		tot += v
	}
	return tot
}

func pctOf(n, tot int) float64 {
	if tot <= 0 {
		return 0
	}
	return 100 * float64(n) / float64(tot)
}
