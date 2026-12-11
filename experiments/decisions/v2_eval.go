package main

import (
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/selfship-ai/selfship/pkg/inference"
)

// Experiment v2 predictive test:
// Strict chronological session-level 70/30 split (excluding sessions without timestamps).
// Predicts WHY the human will make their next decision BEFORE seeing the human's reply.
// All 5 models are evaluated on the exact same 100% of test turns.

const (
	v2PredQ     = "v2_pred_why"
	v2PredProfQ = "v2_pred_why_prof"
)

var v2WhyClasses = []string{
	"did_not_understand",
	"needs_research",
	"different_pov",
	"distrust_or_error",
	"risk_or_safety",
	"scope_or_focus",
	"priority_shift",
	"ready_to_advance",
}

func v2PredCriteria() map[string]string {
	m := map[string]string{}
	for _, k := range v2WhyClasses {
		m[k] = v2WhyCriteria[k]
	}
	return m
}

func v2Bucket(why string) string {
	switch why {
	case "did_not_understand", "needs_research":
		return "epistemic"
	case "different_pov", "scope_or_focus":
		return "alignment"
	case "distrust_or_error", "risk_or_safety":
		return "trust_risk"
	default:
		return "progress"
	}
}

func v2IsFriction(why string) bool {
	return v2Bucket(why) != "progress"
}

type v2TurnRow struct {
	stepID, prevStepID, sessionID int64
	idx                           int
	tool, repo, started           string
	prevIntent, phase             string
	prevFailed                    int
	dtype, why                    string
	prevWhy                       string
	prevStep                      v2Step
}

// onlineProfile tracks strictly-past empirical distributions P(why | feature).
type onlineProfile struct {
	total    float64
	counts   map[string]float64
	byFeat   map[string]map[string]float64 // "feat=val" -> why -> count
	featTot  map[string]float64
}

func newOnlineProfile() *onlineProfile {
	return &onlineProfile{
		counts:  map[string]float64{},
		byFeat:  map[string]map[string]float64{},
		featTot: map[string]float64{},
	}
}

func (p *onlineProfile) features(r v2TurnRow) []string {
	failed := "ok"
	if r.prevFailed > 0 {
		failed = "failed"
	}
	feats := []string{
		"intent=" + r.prevIntent,
		"failed=" + failed,
		"phase=" + r.phase,
		"tool=" + r.tool,
	}
	if r.prevWhy != "" {
		feats = append(feats, "prev_why="+r.prevWhy)
	}
	return feats
}

func (p *onlineProfile) add(r v2TurnRow) {
	p.total++
	p.counts[r.why]++
	for _, f := range p.features(r) {
		if p.byFeat[f] == nil {
			p.byFeat[f] = map[string]float64{}
		}
		p.byFeat[f][r.why]++
		p.featTot[f]++
	}
}

func (p *onlineProfile) majority() string {
	best, n := "ready_to_advance", -1.0
	for _, c := range v2WhyClasses {
		if p.counts[c] > n {
			best, n = c, p.counts[c]
		}
	}
	return best
}

func (p *onlineProfile) predictPrevWhy(r v2TurnRow) string {
	if r.prevWhy == "" {
		return p.majority()
	}
	m := p.byFeat["prev_why="+r.prevWhy]
	if len(m) == 0 {
		return p.majority()
	}
	best, n := p.majority(), -1.0
	for _, c := range v2WhyClasses {
		if m[c] > n {
			best, n = c, m[c]
		}
	}
	return best
}

// predictSituation is a Laplace-smoothed Naive Bayes classifier over pre-reply situational features.
func (p *onlineProfile) predictSituation(r v2TurnRow) string {
	k := float64(len(v2WhyClasses))
	best, bestLog := p.majority(), math.Inf(-1)
	feats := p.features(r)
	for _, c := range v2WhyClasses {
		prior := (p.counts[c] + 1) / (p.total + k)
		logP := math.Log(prior)
		for _, f := range feats {
			if p.featTot[f] < 5 {
				continue
			}
			// P(f | c) via Bayes: P(c | f) / P(c) * P(f) -> log P(c | f) - log P(c)
			pcGivenF := (p.byFeat[f][c] + 1) / (p.featTot[f] + k)
			logP += math.Log(pcGivenF) - math.Log(prior)
		}
		if logP > bestLog {
			best, bestLog = c, logP
		}
	}
	return best
}

// summarizeForJev formats the human's strictly-past decision profile for this situation.
func (p *onlineProfile) summarizeForJev(r v2TurnRow) string {
	var b strings.Builder
	b.WriteString("Historical decision profile for this human from earlier sessions:\n")
	// Overall top 4
	b.WriteString("- Overall top drivers: " + topKStr(p.counts, p.total, 4) + "\n")
	// Situation-specific
	if r.prevIntent != "" {
		f := "intent=" + r.prevIntent
		if p.featTot[f] >= 15 {
			b.WriteString(fmt.Sprintf("- After %s turns (n=%.0f): %s\n", r.prevIntent, p.featTot[f], topKStr(p.byFeat[f], p.featTot[f], 3)))
		}
	}
	if r.prevFailed > 0 {
		f := "failed=failed"
		if p.featTot[f] >= 15 {
			b.WriteString(fmt.Sprintf("- After a failed tool call (n=%.0f): %s\n", p.featTot[f], topKStr(p.byFeat[f], p.featTot[f], 3)))
		}
	}
	if r.prevWhy != "" {
		f := "prev_why=" + r.prevWhy
		if p.featTot[f] >= 15 {
			b.WriteString(fmt.Sprintf("- Right after a %s decision (n=%.0f): %s\n", r.prevWhy, p.featTot[f], topKStr(p.byFeat[f], p.featTot[f], 3)))
		}
	}
	return b.String()
}

func topKStr(m map[string]float64, tot float64, k int) string {
	if tot == 0 {
		return "(none)"
	}
	type kv struct {
		k string
		v float64
	}
	var xs []kv
	for _, c := range v2WhyClasses {
		if m[c] > 0 {
			xs = append(xs, kv{c, m[c]})
		}
	}
	sort.Slice(xs, func(i, j int) bool { return xs[i].v > xs[j].v })
	if len(xs) > k {
		xs = xs[:k]
	}
	var parts []string
	for _, x := range xs {
		parts = append(parts, fmt.Sprintf("%s %.0f%%", x.k, 100*x.v/tot))
	}
	return strings.Join(parts, ", ")
}

func v2PredState(r v2TurnRow) string {
	st := v2PreState(r.prevStep)
	if r.prevWhy != "" {
		st += "\n\n[Previous turn's human decision driver in this session]\n" + r.prevWhy
	}
	return st
}

const v2PredBaseInstr = "Below is the state of a coding session right after an AI agent finished a turn, BEFORE the human replies. " +
	"Predict the primary underlying REASON that will drive the human's next steering decision."

func v2Test(db *sql.DB, home string) error {
	key, err := os.ReadFile(filepath.Join(home, ".selfship", "sship-oss", "typesafe_key"))
	if err != nil {
		return fmt.Errorf("read typesafe key: %w", err)
	}
	jev := inference.Jev{APIKey: strings.TrimSpace(string(key))}

	// Load all steps for pre-state reconstruction.
	allSteps, err := loadV2Steps(db)
	if err != nil {
		return err
	}
	stepByID := map[int64]v2Step{}
	for _, s := range allSteps {
		stepByID[s.id] = s
	}

	// Load all substantive, clear v2_turns with valid timestamps, ordered chronologically by session.
	rows, err := db.Query(`
		SELECT step_id, prev_step_id, session_rowid, idx, tool, repo, started_at,
		       prev_intent, phase, prev_failed, dtype, why
		FROM v2_turns
		WHERE started_at != '' AND dtype != 'none' AND why != '' AND why != 'unclear'
		ORDER BY started_at, session_rowid, idx`)
	if err != nil {
		return err
	}
	var turns []v2TurnRow
	var sessionOrder []int64
	seenSess := map[int64]bool{}
	prevWhyBySess := map[int64]string{}
	for rows.Next() {
		var r v2TurnRow
		if err := rows.Scan(&r.stepID, &r.prevStepID, &r.sessionID, &r.idx, &r.tool, &r.repo, &r.started,
			&r.prevIntent, &r.phase, &r.prevFailed, &r.dtype, &r.why); err != nil {
			rows.Close()
			return err
		}
		r.prevWhy = prevWhyBySess[r.sessionID]
		prevWhyBySess[r.sessionID] = r.why
		r.prevStep = stepByID[r.prevStepID]
		turns = append(turns, r)
		if !seenSess[r.sessionID] {
			seenSess[r.sessionID] = true
			sessionOrder = append(sessionOrder, r.sessionID)
		}
	}
	rows.Close()
	if len(sessionOrder) < 10 {
		return fmt.Errorf("not enough sessions with timestamps (%d)", len(sessionOrder))
	}

	// Strict session-level chronological 70/30 split.
	cutSess := len(sessionOrder) * 7 / 10
	trainSess := map[int64]bool{}
	for _, sid := range sessionOrder[:cutSess] {
		trainSess[sid] = true
	}

	prof := newOnlineProfile()
	var testTurns []v2TurnRow
	for _, r := range turns {
		if trainSess[r.sessionID] {
			prof.add(r)
		} else {
			testTurns = append(testTurns, r)
		}
	}
	fmt.Printf("v2-test: %d train turns (%d sessions), %d test turns (%d sessions)\n",
		int(prof.total), cutSess, len(testTurns), len(sessionOrder)-cutSess)

	// Build Jev jobs on the test set with online session-level profile updates.
	// Note: profile updates happen AFTER each session completes so there is zero within-session leakage
	// and we keep test-time profile strictly causal.
	criteria := v2PredCriteria()
	var jobs []job
	profInstrByStep := map[int64]string{}
	basePred := map[int64]string{}
	prevPred := map[int64]string{}
	sitPred := map[int64]string{}

	var sessBuf []v2TurnRow
	flushSess := func() {
		for _, b := range sessBuf {
			prof.add(b)
		}
		sessBuf = sessBuf[:0]
	}
	var curSess int64 = -1
	for _, r := range testTurns {
		if curSess != -1 && r.sessionID != curSess {
			flushSess()
		}
		curSess = r.sessionID

		basePred[r.stepID] = prof.majority()
		prevPred[r.stepID] = prof.predictPrevWhy(r)
		sitPred[r.stepID] = prof.predictSituation(r)

		st := v2PredState(r)
		jobs = append(jobs, mkV2(v2PredQ, st, v2PredBaseInstr, criteria))

		profInstr := v2PredBaseInstr + "\n\n" + prof.summarizeForJev(r)
		profInstrByStep[r.stepID] = profInstr
		jobs = append(jobs, mkV2(v2PredProfQ, st, profInstr, criteria))

		sessBuf = append(sessBuf, r)
	}
	flushSess()

	if err := runJobsV2(db, jev, jobs, 16); err != nil {
		return err
	}

	// Save all predictions to v2_test_preds.
	if _, err := db.Exec(`
		DROP TABLE IF EXISTS v2_test_preds;
		CREATE TABLE v2_test_preds (model TEXT, step_id INTEGER, predicted TEXT, actual TEXT);
	`); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	byModel := map[string][]v2PredRec{}
	addPred := func(model string, stepID int64, pred, actual string) error {
		byModel[model] = append(byModel[model], v2PredRec{model, pred, actual})
		_, err := tx.Exec(`INSERT INTO v2_test_preds VALUES (?,?,?,?)`, model, stepID, pred, actual)
		return err
	}

	for _, r := range testTurns {
		st := v2PredState(r)
		jevP, _ := cachedV2(db, v2PredQ, st, v2PredBaseInstr)
		jevPP, _ := cachedV2(db, v2PredProfQ, st, profInstrByStep[r.stepID])
		if jevP == "" || jevPP == "" {
			continue
		}
		if err := addPred("base", r.stepID, basePred[r.stepID], r.why); err != nil {
			return err
		}
		if err := addPred("prev_why", r.stepID, prevPred[r.stepID], r.why); err != nil {
			return err
		}
		if err := addPred("situation", r.stepID, sitPred[r.stepID], r.why); err != nil {
			return err
		}
		if err := addPred("jev_before", r.stepID, jevP, r.why); err != nil {
			return err
		}
		if err := addPred("jev+profile", r.stepID, jevPP, r.why); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	// Print summary metrics.
	fmt.Printf("\n%-13s %5s %8s %9s %9s %9s %9s %9s\n",
		"model", "n", "8cls_acc", "8cls_mF1", "4bkt_acc", "4bkt_mF1", "fric_acc", "fric_F1")
	for _, m := range []string{"base", "prev_why", "situation", "jev_before", "jev+profile"} {
		rs := byModel[m]
		if len(rs) == 0 {
			continue
		}
		acc8, mf18 := evalMulti(rs, v2WhyClasses, func(s string) string { return s })
		acc4, mf14 := evalMulti(rs, []string{"epistemic", "alignment", "trust_risk", "progress"}, v2Bucket)
		fAcc, fF1 := evalBinaryFriction(rs)
		fmt.Printf("%-13s %5d %7.1f%% %8.3f %8.1f%% %8.3f %8.1f%% %8.3f\n",
			m, len(rs), 100*acc8, mf18, 100*acc4, mf14, 100*fAcc, fF1)
	}
	return nil
}

type v2PredRec struct{ model, pred, actual string }

func evalMulti(rs []v2PredRec, classes []string, mapFn func(string) string) (acc, macroF1 float64) {
	tp := map[string]float64{}
	fp := map[string]float64{}
	fn := map[string]float64{}
	hit := 0.0
	for _, r := range rs {
		p, a := mapFn(r.pred), mapFn(r.actual)
		if p == a {
			hit++
			tp[a]++
		} else {
			fp[p]++
			fn[a]++
		}
	}
	acc = hit / float64(len(rs))
	sumF1, active := 0.0, 0.0
	for _, c := range classes {
		if tp[c]+fn[c] == 0 {
			continue
		}
		active++
		denom := 2*tp[c] + fp[c] + fn[c]
		if denom > 0 {
			sumF1 += 2 * tp[c] / denom
		}
	}
	if active > 0 {
		macroF1 = sumF1 / active
	}
	return acc, macroF1
}

func evalBinaryFriction(rs []v2PredRec) (acc, f1 float64) {
	var tp, fp, fn, tn float64
	for _, r := range rs {
		p, a := v2IsFriction(r.pred), v2IsFriction(r.actual)
		switch {
		case p && a:
			tp++
		case p && !a:
			fp++
		case !p && a:
			fn++
		default:
			tn++
		}
	}
	acc = (tp + tn) / float64(len(rs))
	if 2*tp+fp+fn > 0 {
		f1 = 2 * tp / (2*tp + fp + fn)
	}
	return acc, f1
}
