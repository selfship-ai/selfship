package main

import (
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/selfship-ai/selfship/pkg/inference"
)

// The why engine replays every answered offer in time order. At each one it
// knows only what happened before: the reasons the person had stated so far
// and how its whys did on earlier decisions. It predicts take or pass,
// compares with what the person did, credits or debits the whys it used,
// grows narrower whys out of broad ones, and retires whys that keep missing.
//
// Five predictors are scored on the same decisions:
//
//	base      the share of offers taken so far
//	context   take rate so far for (offer kind, what the person was doing)
//	whys      context, adjusted by the whys the offer goes against or fits
//	jev       Jev predicts from the conversation alone
//	jev+whys  Jev predicts from the conversation and the whys known so far

// Two static Jev readings per offer, cached: which why the proposal goes
// against most, and which it fits most. Whether that why is known at the time
// is decided by the replay.
const conflictQ, fitQ, decideQ, enforceQ = "why_conflict", "why_fit", "decide", "why_enforced"

const enforceInstr = "An AI coding agent proposed a next step and the person replied. Below are principles this person may hold. " +
	"Decide which principle the person's reply insists on or defends, if any. Pick none unless the reply clearly asks for it."

func replyState(s *dstep) string {
	return "[Agent, end of reply]\n" + tail(s.agent, 1200) + "\n\n[Person, reply]\n" + tail(s.next, 1500)
}

const conflictInstr = "An AI coding agent proposed a next step to a person. Below are principles this person may hold. " +
	"Decide which principle the agent's proposal or its last work most goes against, or none."

const fitInstr = "An AI coding agent proposed a next step to a person. Below are principles this person may hold. " +
	"Decide which principle the agent's proposal most clearly serves, or none."

func principleCriteria(prefix string) map[string]string {
	m := map[string]string{"none": "No principle below is clearly at stake."}
	for _, t := range themes {
		if t.key == "other" || t.key == "module_contract" {
			continue
		}
		m[t.key] = prefix + t.criterion
	}
	return m
}

func offerState(s *dstep) string {
	return "[Person, earlier message]\n" + tail(s.user, 1200) + "\n\n[Agent, end of reply]\n" + tail(s.agent, 1500)
}

// A why the engine holds. Root whys come from stated themes; children are a
// root narrowed to one context.
type ewhy struct {
	id, theme, title string
	ctxKey, ctxVal   string // "" for a root
	parent           *ewhy
	// Credit on decisions where the offer went against it (pass expected)
	// and where it fit (take expected).
	againstHit, againstN        float64
	fitHit, fitN                float64
	born, retired               int // decision index; retired -1 while live
	againstRetired, fitRetired  int // per-direction retirement (-1 while live)
	used                        int
}

func (w *ewhy) againstConf() float64 { return (w.againstHit + 1) / (w.againstN + 2) }
func (w *ewhy) fitConf() float64     { return (w.fitHit + 1) / (w.fitN + 2) }

type pred struct {
	model   string
	stepID  int64
	idx     int
	pTake   float64
	take    bool
	actual  bool
	cited   string
	activeN int
}

const (
	knownAfter   = 3    // stated in this many sessions before it is used
	retireAfterN = 12   // decisions before a why can be retired
	retireBelow  = 0.42 // retire when it predicts worse than this
	childMinN    = 8
	childMinConf = 0.75
)

func runEngine(db *sql.DB, home string) error {
	jev, err := loadDecisionClient()
	if err != nil {
		return err
	}
	steps, err := loadSteps(db)
	if err != nil {
		return err
	}
	var ds []*dstep
	for _, s := range steps {
		if s.at != "" && s.response != "" && s.response != "end" {
			ds = append(ds, s)
		}
	}
	// Static readings first, in parallel.
	baseDecideInstr := decideInstr(nil)
	var jobs []job
	for _, s := range ds {
		jobs = append(jobs, mk(conflictQ, offerState(s), conflictInstr, principleCriteria("The proposal goes against: ")))
		jobs = append(jobs, mk(fitQ, offerState(s), fitInstr, principleCriteria("The proposal serves: ")))
		jobs = append(jobs, mkV2(decideQ, offerState(s), baseDecideInstr, decideCriteria))
	}
	if err := runJobs(db, jev, jobs); err != nil {
		return err
	}

	// When each theme was stated, by session.
	stated := map[string][]string{} // theme → times, one per session
	rows, err := db.Query(`SELECT hypothesis_id, at FROM evidence WHERE kind = 'stated' AND direction = 1`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, at string
		rows.Scan(&id, &at)
		stated[id] = append(stated[id], at)
	}
	rows.Close()
	for k := range stated {
		sort.Strings(stated[k])
	}
	knownAt := func(theme, at string) int {
		n := 0
		for _, t := range stated[theme] {
			if t < at {
				n++
			}
		}
		return n
	}

	roots := map[string]*ewhy{}
	var all []*ewhy
	for _, t := range themes {
		if t.key == "other" || t.key == "module_contract" {
			continue
		}
		w := &ewhy{id: t.key, theme: t.key, title: t.title, retired: -1, againstRetired: -1, fitRetired: -1, born: -1}
		roots[t.key] = w
		all = append(all, w)
	}
	children := map[string]*ewhy{}
	type past struct {
		s            *dstep
		against, fit string
		take         bool
	}
	var history []past
	ctxOf := func(s *dstep, k string) string {
		if k == "intent" {
			return s.intent
		}
		return s.offer
	}
	// live returns the best active why for theme t on step s for the given
	// direction ("against", "fit", or "any"): the strongest non-retired
	// matching child if any exist, else the root if known and not retired.
	live := func(theme, dir string, s *dstep, i int) *ewhy {
		r := roots[theme]
		if r == nil || knownAt(theme, s.at) < knownAfter {
			return nil
		}
		if r.born < 0 {
			r.born = i
		}
		isRetired := func(w *ewhy) bool {
			switch dir {
			case "against":
				return w.againstRetired >= 0
			case "fit":
				return w.fitRetired >= 0
			default:
				return w.retired >= 0
			}
		}
		scoreOf := func(w *ewhy) float64 {
			switch dir {
			case "against":
				return w.againstConf()
			case "fit":
				return w.fitConf()
			default:
				return strength(w)
			}
		}
		var best *ewhy
		for _, c := range matchingChildren(children, theme, s, ctxOf) {
			if isRetired(c) {
				continue
			}
			if best == nil || scoreOf(c) > scoreOf(best) {
				best = c
			}
		}
		if best != nil {
			return best
		}
		if isRetired(r) {
			return nil
		}
		return r
	}

	var preds []pred
	var decideJobs []job
	type pending struct {
		i     int
		instr string
	}
	var pend []pending
	var nTaken, seen float64
	table := map[string][2]float64{}
	for i, s := range ds {
		actual := taken(s.response)
		pBase := (nTaken + 1) / (seen + 2)
		preds = append(preds, pred{model: "base", stepID: s.id, idx: i, pTake: pBase, take: pBase >= 0.5, actual: actual})
		ck := s.offer + "|" + s.intent
		t := table[ck]
		pCtx := (t[0] + 2*pBase) / (t[1] + 2)
		preds = append(preds, pred{model: "context", stepID: s.id, idx: i, pTake: pCtx, take: pCtx >= 0.5, actual: actual})

		against := cached(db, conflictQ, offerState(s))
		fit := cached(db, fitQ, offerState(s))
		p := pCtx
		var cited []string
		var known []*ewhy
		for _, th := range themes {
			if w := live(th.key, "any", s, i); w != nil {
				known = append(known, w)
			}
		}
		if w := live(against, "against", s, i); w != nil && w.againstN >= 3 {
			// P(take | offer goes against w) = 1 - its pass rate.
			p = combine(p, pBase, 1-w.againstConf())
			cited = append(cited, "against: "+whyLabelOf(w))
			w.used++
		}
		if w := live(fit, "fit", s, i); w != nil && w.fitN >= 3 {
			p = combine(p, pBase, w.fitConf())
			cited = append(cited, "fits: "+whyLabelOf(w))
			w.used++
		}
		preds = append(preds, pred{model: "whys", stepID: s.id, idx: i, pTake: p, take: p >= 0.5, actual: actual,
			cited: strings.Join(cited, "; "), activeN: len(known)})

		// Jev with the whys known now (strong ones first, at most 8).
		sort.Slice(known, func(a, b int) bool { return strength(known[a]) > strength(known[b]) })
		if len(known) > 8 {
			known = known[:8]
		}
		instr := decideInstr(known)
		decideJobs = append(decideJobs, mkV2(decideQ, offerState(s), instr, decideCriteria))
		pend = append(pend, pending{i, instr})

		// Learn from what the person did.
		// Whys collect credit from the start, so a theme arrives with a
		// track record when it is first stated; it is used only once known.
		for _, w := range append([]*ewhy{roots[against]}, matchingChildren(children, against, s, ctxOf)...) {
			if w != nil {
				w.againstN++
				if !actual {
					w.againstHit++
				}
			}
		}
		for _, w := range append([]*ewhy{roots[fit]}, matchingChildren(children, fit, s, ctxOf)...) {
			if w != nil {
				w.fitN++
				if actual {
					w.fitHit++
				}
			}
		}
		history = append(history, past{s, against, fit, actual})
		if actual {
			nTaken++
			t[0]++
		}
		seen++
		t[1]++
		table[ck] = t

		// Grow and retire every 25 decisions.
		if i%25 == 24 {
			for _, r := range roots {
				for _, k := range []string{"intent", "offer"} {
					sub := map[string]*ewhy{}
					for _, h := range history {
						v := ctxOf(h.s, k)
						if v == "" || (h.against != r.theme && h.fit != r.theme) {
							continue
						}
						c := sub[v]
						if c == nil {
							c = &ewhy{}
							sub[v] = c
						}
						if h.against == r.theme {
							c.againstN++
							if !h.take {
								c.againstHit++
							}
						}
						if h.fit == r.theme {
							c.fitN++
							if h.take {
								c.fitHit++
							}
						}
					}
					for v, c := range sub {
						id := r.theme + "|" + k + "=" + v
						if children[id] != nil {
							continue
						}
						better := (c.againstN >= childMinN && c.againstConf() >= childMinConf && c.againstConf() > r.againstConf()+0.1) ||
							(c.fitN >= childMinN && c.fitConf() >= childMinConf && c.fitConf() > r.fitConf()+0.1)
						if better {
							c.id, c.theme, c.parent, c.ctxKey, c.ctxVal = id, r.theme, r, k, v
							c.title, c.born, c.retired, c.againstRetired, c.fitRetired = r.title, i, -1, -1, -1
							children[id] = c
							all = append(all, c)
						}
					}
				}
			}
			for _, w := range all {
				if w.againstRetired < 0 && w.againstN >= retireAfterN && w.againstConf() < retireBelow {
					w.againstRetired = i
				} else if w.againstRetired >= 0 && w.againstConf() >= 0.5 {
					w.againstRetired = -1
				}
				if w.fitRetired < 0 && w.fitN >= retireAfterN && w.fitConf() < retireBelow {
					w.fitRetired = i
				} else if w.fitRetired >= 0 && w.fitConf() >= 0.5 {
					w.fitRetired = -1
				}
				// Mark overall retired only when every direction with enough evidence is retired.
				againstDead := w.againstN >= retireAfterN && w.againstRetired >= 0
				fitDead := w.fitN >= retireAfterN && w.fitRetired >= 0
				if (againstDead || w.againstN < retireAfterN) && (fitDead || w.fitN < retireAfterN) && (againstDead || fitDead) {
					if w.retired < 0 {
						w.retired = i
					}
				} else {
					w.retired = -1
				}
			}
		}
	}

	// Jev predictions, in parallel, then scored.
	if err := runJobs(db, jev, decideJobs); err != nil {
		return err
	}
	if err := enforceTest(db, jev, ds, roots, stated); err != nil {
		return err
	}
	for i, s := range ds {
		actual := taken(s.response)
		if c, _ := cachedV2(db, decideQ, offerState(s), baseDecideInstr); c != "" {
			preds = append(preds, pred{model: "jev", stepID: s.id, idx: i, take: c == "take", actual: actual,
				pTake: b2f(c == "take")})
		}
		if c, _ := cachedV2(db, decideQ, offerState(s), pend[i].instr); c != "" {
			preds = append(preds, pred{model: "jev+whys", stepID: s.id, idx: i, take: c == "take", actual: actual,
				pTake: b2f(c == "take")})
		}
	}
	return saveEngine(db, preds, all)
}

func matchingChildren(children map[string]*ewhy, theme string, s *dstep, ctxOf func(*dstep, string) string) []*ewhy {
	var out []*ewhy
	for _, k := range []string{"intent", "offer"} {
		if c := children[theme+"|"+k+"="+ctxOf(s, k)]; c != nil {
			out = append(out, c)
		}
	}
	return out
}

// combine moves p by how far the signal's rate sits from the base rate, in
// log-odds (naive Bayes with one signal).
func combine(p, base, signal float64) float64 {
	l := logit(p) + logit(signal) - logit(base)
	return 1 / (1 + math.Exp(-l))
}

func logit(p float64) float64 {
	p = math.Min(math.Max(p, 0.02), 0.98)
	return math.Log(p / (1 - p))
}

func strength(w *ewhy) float64 {
	return math.Max(w.againstConf(), w.fitConf()) + 0.01*(w.againstN+w.fitN)/(1+w.againstN+w.fitN)
}

func whyLabelOf(w *ewhy) string {
	if w.ctxKey == "" {
		return w.title
	}
	return w.title + " (when " + ctxText(w.ctxKey, w.ctxVal) + ")"
}

func ctxText(k, v string) string {
	if k == "intent" {
		return "doing " + strings.ToLower(intentLabel[v])
	}
	return "offered: " + strings.ToLower(offerLabel[v])
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

var decideCriteria = map[string]string{
	"take": "The person takes the proposed step next, as offered or with small changes.",
	"pass": "The person does not take it: asks a question first, asks for something else, declines, waits, or pushes back.",
}

func decideInstr(known []*ewhy) string {
	b := "An AI coding agent ended its reply by proposing a next step. Predict how the person will answer, " +
		"before they answer."
	if len(known) == 0 {
		return b
	}
	b += " What earlier sessions show about this person:"
	for _, w := range known {
		b += "\n- " + whyLabelOf(w)
		switch {
		case w.againstN >= 3 && w.againstConf() >= 0.6:
			b += fmt.Sprintf(": when a proposal goes against this, they pass on it %.0f%% of the time", 100*w.againstConf())
		case w.fitN >= 3 && w.fitConf() >= 0.6:
			b += fmt.Sprintf(": when a proposal serves this, they take it %.0f%% of the time", 100*w.fitConf())
		}
	}
	return b
}

const engineSchema = `
DROP TABLE IF EXISTS engine_preds;
DROP TABLE IF EXISTS engine_whys;
CREATE TABLE engine_preds (model TEXT, step_id INTEGER, idx INTEGER, p_take REAL, take INTEGER, actual INTEGER, cited TEXT, active INTEGER);
CREATE TABLE engine_whys (id TEXT, parent TEXT, title TEXT, context TEXT, against_hit REAL, against_n REAL,
	fit_hit REAL, fit_n REAL, born INTEGER, retired INTEGER, used INTEGER);
`

func saveEngine(db *sql.DB, preds []pred, all []*ewhy) error {
	if _, err := db.Exec(engineSchema); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, p := range preds {
		if _, err := tx.Exec(`INSERT INTO engine_preds VALUES (?,?,?,?,?,?,?,?)`, p.model, p.stepID, p.idx, p.pTake, p.take, p.actual, p.cited, p.activeN); err != nil {
			return err
		}
	}
	for _, w := range all {
		parent, ctx := "", ""
		if w.parent != nil {
			parent, ctx = w.parent.id, ctxText(w.ctxKey, w.ctxVal)
		}
		if _, err := tx.Exec(`INSERT INTO engine_whys VALUES (?,?,?,?,?,?,?,?,?,?,?)`, w.id, parent, w.title, ctx,
			w.againstHit, w.againstN, w.fitHit, w.fitN, w.born, w.retired, w.used); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Summary.
	rows, err := db.Query(`SELECT model, COUNT(*), AVG(take = actual),
		AVG(CASE WHEN actual THEN take = actual END), AVG(CASE WHEN NOT actual THEN take = actual END)
		FROM engine_preds GROUP BY model`)
	if err != nil {
		return err
	}
	defer rows.Close()
	fmt.Printf("%-9s %6s %8s %8s %8s\n", "model", "n", "acc", "takes", "passes")
	for rows.Next() {
		var m string
		var n int
		var acc, tr, pr sql.NullFloat64
		rows.Scan(&m, &n, &acc, &tr, &pr)
		fmt.Printf("%-9s %6d %7.1f%% %7.1f%% %7.1f%%\n", m, n, 100*acc.Float64, 100*tr.Float64, 100*pr.Float64)
	}
	return nil
}

// enforceTest asks a different question of the whys: not whether the person
// takes an offer, but which principle their reply will insist on. Before
// seeing the reply, the engine names the known why the offer goes against.
// It is scored against Jev's reading of the reply, and against a baseline
// that always names the why insisted on most often so far.
func enforceTest(db *sql.DB, jev inference.ChoiceClient, ds []*dstep, roots map[string]*ewhy, stated map[string][]string) error {
	var jobs []job
	for _, s := range ds {
		jobs = append(jobs, mk(enforceQ, replyState(s), enforceInstr, principleCriteria("The reply insists on: ")))
	}
	if err := runJobs(db, jev, jobs); err != nil {
		return err
	}
	if _, err := db.Exec(`DROP TABLE IF EXISTS engine_enforce;
		CREATE TABLE engine_enforce (step_id INTEGER, idx INTEGER, predicted TEXT, baseline TEXT, actual TEXT)`); err != nil {
		return err
	}
	freq := map[string]int{}
	// Shadow record per why: how often the reply insisted on it when the
	// offer went against it. A why is named only once that beats its base
	// rate by half again, on enough cases.
	named, hit := map[string]float64{}, map[string]float64{}
	seen := 0.0
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, s := range ds {
		actual := cached(db, enforceQ, replyState(s))
		against := cached(db, conflictQ, offerState(s))
		pred := "none"
		if against != "none" && against != "" {
			n := 0
			for _, t := range stated[against] {
				if t < s.at {
					n++
				}
			}
			rate := (float64(freq[against]) + 1) / (seen + 2)
			track := (hit[against] + 1) / (named[against] + 2)
			if n >= knownAfter && named[against] >= 8 && track > 1.5*rate {
				pred = against
			}
			named[against]++
			if actual == against {
				hit[against]++
			}
		}
		base := "none"
		if len(freq) > 0 {
			base = argmax(freq)
		}
		if _, err := tx.Exec(`INSERT INTO engine_enforce VALUES (?,?,?,?,?)`, s.id, i, pred, base, actual); err != nil {
			return err
		}
		if actual != "" && actual != "none" {
			freq[actual]++
		}
		seen++
	}
	return tx.Commit()
}
