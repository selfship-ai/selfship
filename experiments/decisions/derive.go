package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
)

// A decision step joined with its labels.
type dstep struct {
	id, session         int64
	idx                 int
	repo, at            string
	user, next, agent   string
	outcome             string
	files               map[string]bool
	words               map[string]bool
	intent, offer       string
	response, whyNot    string
	edge                string
	depth, node, parent int
}

func loadSteps(db *sql.DB) ([]*dstep, error) {
	rows, err := db.Query(`SELECT s.id, s.session_rowid, s.idx, se.repo, se.started_at, s.user_text, s.next_user,
		s.agent_last, s.outcome, s.files FROM steps s JOIN sessions se ON se.id = s.session_rowid
		ORDER BY se.started_at, s.session_rowid, s.idx`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*dstep
	for rows.Next() {
		var d dstep
		var last, files string
		if err := rows.Scan(&d.id, &d.session, &d.idx, &d.repo, &d.at, &d.user, &d.next, &last, &d.outcome, &files); err != nil {
			return nil, err
		}
		d.files = map[string]bool{}
		for _, f := range strings.Split(files, "\n") {
			if f != "" {
				d.files[f] = true
			}
		}
		d.agent = last
		d.words = contentWords(d.user)
		if strings.TrimSpace(d.user) != "" {
			d.intent = cached(db, intentQ, "[Person]\n"+tail(d.user, 3000))
		}
		closing := tail(last, 1500)
		d.offer = cached(db, offerQ, "[Agent, end of reply]\n"+closing)
		if d.offer == "" {
			d.offer = "none"
		}
		if d.offer != "none" && strings.TrimSpace(d.next) != "" {
			state := "[Agent, end of reply]\n" + closing + "\n\n[Person, next message]\n" + tail(d.next, 2000)
			d.response = cached(db, respQ, state)
			d.whyNot = cached(db, whyQ, state)
		}
		if d.offer != "none" && strings.TrimSpace(d.next) == "" {
			d.response = "end"
		}
		out = append(out, &d)
	}
	return out, rows.Err()
}

func derive(db *sql.DB) error {
	steps, err := loadSteps(db)
	if err != nil {
		return err
	}
	bySession := map[int64][]*dstep{}
	var order []int64
	for _, s := range steps {
		if _, ok := bySession[s.session]; !ok {
			order = append(order, s.session)
		}
		bySession[s.session] = append(bySession[s.session], s)
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{"DELETE FROM decisions", "DELETE FROM hypotheses", "DELETE FROM evidence", "DELETE FROM links"} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	for _, sid := range order {
		tree(bySession[sid])
		for _, s := range bySession[sid] {
			if _, err := tx.Exec(`INSERT INTO decisions(step_id, intent, response, edge, depth, node, parent) VALUES (?,?,?,?,?,?,?)`,
				s.id, s.intent, s.response, s.edge, s.depth, s.node, s.parent); err != nil {
				return err
			}
		}
	}
	hyps := revealed(steps)
	hyps = append(hyps, stated(db, steps)...)
	for _, h := range hyps {
		hist, _ := json.Marshal(h.history)
		if _, err := tx.Exec(`INSERT INTO hypotheses(id, layer, scope, claim, predicts, source, alpha, beta, status,
			first_seen, last_seen, history) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
			h.id, h.layer, h.scope, h.claim, h.predicts, h.source, h.alpha, h.beta, h.status(), h.first, h.last, string(hist)); err != nil {
			return err
		}
		for _, e := range h.evidence {
			if _, err := tx.Exec(`INSERT INTO evidence(hypothesis_id, ref, kind, direction, weight, quote, at, conf) VALUES (?,?,?,?,?,?,?,?)`,
				h.id, e.ref, e.kind, e.dir, e.weight, e.quote, e.at, e.conf); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	fmt.Printf("derive: %d steps, %d sessions, %d hypotheses\n", len(steps), len(order), len(hyps))
	return nil
}

// tree places each step in a goal tree. Taking the agent's offer goes one
// level deeper; a correction or a bare "continue" stays on the same goal; a
// new request that shares files or words with an open goal is a sibling of
// it (or a return to it); anything else starts a new root.
func tree(ss []*dstep) {
	type node struct {
		id, parent, depth int
		files, words      map[string]bool
	}
	var nodes []*node
	cur := -1
	for i, s := range ss {
		if i == 0 || cur < 0 {
			nodes = append(nodes, &node{id: len(nodes), parent: -1, files: copySet(s.files), words: copySet(s.words)})
			cur = len(nodes) - 1
			s.edge = "start"
		} else {
			prev := ss[i-1]
			switch {
			case prev.response == "accept" || prev.response == "modify":
				nodes = append(nodes, &node{id: len(nodes), parent: cur, depth: nodes[cur].depth + 1, files: copySet(s.files), words: copySet(s.words)})
				cur = len(nodes) - 1
				s.edge = "deeper"
			case prev.response == "correct" || prev.outcome == "corrected" || s.intent == "continue":
				s.edge = "retry"
				if s.intent == "continue" {
					s.edge = "continue"
				}
			default:
				best, score := -1, 0.0
				for j := len(nodes) - 1; j >= 0; j-- {
					sc := overlap(nodes[j].files, s.files) + jaccard(nodes[j].words, s.words)*2
					if sc > score {
						best, score = j, sc
					}
				}
				if best >= 0 && score >= 0.3 {
					p := nodes[best].parent
					d := nodes[best].depth
					if best == cur {
						s.edge = "sibling"
					} else {
						s.edge = "back"
					}
					nodes = append(nodes, &node{id: len(nodes), parent: p, depth: d, files: copySet(s.files), words: copySet(s.words)})
				} else {
					nodes = append(nodes, &node{id: len(nodes), parent: -1, files: copySet(s.files), words: copySet(s.words)})
					s.edge = "new"
				}
				cur = len(nodes) - 1
			}
		}
		n := nodes[cur]
		for f := range s.files {
			n.files[f] = true
		}
		s.node, s.parent, s.depth = n.id, n.parent, n.depth
	}
}

func overlap(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	n := 0
	for k := range b {
		if a[k] {
			n++
		}
	}
	return float64(n) / math.Min(float64(len(a)), float64(len(b)))
}

func copySet(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k := range m {
		out[k] = true
	}
	return out
}

var stop = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an the and or but if then so to of in on at for from by with without as is are was were be been
		being it its this that these those there here we i you he she they me my our your us them do does did done not no yes can could
		would should will just also only than too very more most some any all each every what which who whom when where why how
		have has had get got make made let want need like into out up down about over again once now still yet please pl ok okay
		thing things one two use using used see look am im i'm dont don't it's that's we're you're lets let's`) {
		stop[w] = true
	}
}

func contentWords(s string) map[string]bool {
	out := map[string]bool{}
	s = strings.ToLower(s)
	f := strings.FieldsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '\'')
	})
	for _, w := range f {
		w = strings.Trim(w, "-'_")
		if len(w) < 3 || stop[w] {
			continue
		}
		w = strings.TrimSuffix(w, "ing")
		if len(w) > 4 {
			w = strings.TrimSuffix(w, "s")
		}
		out[w] = true
		if len(out) > 60 {
			break
		}
	}
	return out
}

// ---- hypotheses ----

type ev struct {
	ref, kind, quote, at string
	dir                  int
	weight, conf         float64
}

type hyp struct {
	id, scope, claim, predicts, source string
	layer                              int
	alpha, beta                        float64
	first, last                        string
	evidence                           []ev
	history                            []point
}

type point struct {
	Month string  `json:"m"`
	Conf  float64 `json:"c"`
	N     float64 `json:"n"`
}

func (h *hyp) add(e ev) {
	if h.alpha == 0 && h.beta == 0 {
		h.alpha, h.beta = 1, 1
	}
	if e.dir > 0 {
		h.alpha += e.weight
	} else {
		h.beta += e.weight
	}
	if h.first == "" || e.at < h.first {
		h.first = e.at
	}
	if e.at > h.last {
		h.last = e.at
	}
	h.evidence = append(h.evidence, e)
	m := month(e.at)
	conf := h.alpha / (h.alpha + h.beta)
	if n := len(h.history); n > 0 && h.history[n-1].Month == m {
		h.history[n-1].Conf, h.history[n-1].N = conf, h.alpha+h.beta-2
	} else {
		h.history = append(h.history, point{m, conf, h.alpha + h.beta - 2})
	}
}

func (h *hyp) conf() float64 { return h.alpha / (h.alpha + h.beta) }

func (h *hyp) status() string {
	n := h.alpha + h.beta - 2
	c := h.conf()
	switch {
	case n >= 20 && c >= 0.7:
		return "established"
	case n >= 6 && c >= 0.6:
		return "supported"
	case n >= 10 && c < 0.4:
		return "contradicted"
	default:
		return "candidate"
	}
}

func month(at string) string {
	if len(at) >= 7 {
		return at[:7]
	}
	return "?"
}

func ref(s *dstep) string { return fmt.Sprintf("step:%d", s.id) }

func taken(r string) bool { return r == "accept" || r == "modify" }

var whyText = map[string]string{
	"off_goal":       "the offer is off the goal they are driving toward",
	"new_priority":   "something more urgent came up",
	"wrong_approach": "they disagree with the agent's approach",
	"keeps_control":  "they want to do or decide that step themselves",
	"not_ready":      "the work isn't trusted yet; they want checks or a fix first",
	"enough":         "they have what they need and stop",
	"needs_info":     "they need to understand something before deciding",
}

var kindText = map[string]string{
	"ship": "ship (commit, push, PR, deploy)", "verify": "verify (test, run, check)", "extend": "build more",
	"fix": "fix a remaining issue", "cleanup": "clean up / refactor", "explore": "investigate, plan or write up",
	"choose": "pick between options",
}

// revealed builds hypotheses from choices: how often each kind of offer is
// taken, why offers are passed over, and what changes that. Each claim
// predicts the next decision, so evidence is replayed in time order: a
// decision that matches the prediction supports it, one that does not
// contradicts it. A claim that holds in 3+ repos is person-level (L3);
// otherwise it is scoped to the repo it holds in (L2).
func revealed(steps []*dstep) []*hyp {
	var decided []*dstep
	for _, s := range steps {
		if s.response != "" && s.response != "end" {
			decided = append(decided, s)
		}
	}
	var out []*hyp

	// 1. Offer kind → take or pass. Pick claim direction from the first 30%
	// (warmup) and evaluate out-of-sample on the remaining 70% to avoid
	// in-sample snooping.
	kinds := []string{"ship", "verify", "extend", "fix", "cleanup", "explore", "choose"}
	for _, k := range kinds {
		var matching []*dstep
		for _, s := range decided {
			if s.offer == k && s.at != "" {
				matching = append(matching, s)
			}
		}
		if len(matching) < 15 {
			continue
		}
		cut := len(matching) * 3 / 10
		if cut < 5 {
			cut = 5
		}
		var t int
		for _, s := range matching[:cut] {
			if taken(s.response) {
				t++
			}
		}
		takes := float64(t)/float64(cut) >= 0.5
		claim := fmt.Sprintf("Usually takes the agent's offer to %s", kindText[k])
		if !takes {
			claim = fmt.Sprintf("Usually passes on the agent's offer to %s and steers elsewhere", kindText[k])
		}
		out = append(out, scoped("offer-"+k, claim, fmt.Sprintf("offer=%s → %s", k, map[bool]string{true: "taken", false: "passed"}[takes]),
			matching[cut:], func(s *dstep) bool { return true }, func(s *dstep) bool { return taken(s.response) == takes })...)
	}

	// 2. Why offers are passed over: pick top reason on the first 30% warmup,
	// evaluate on the remaining 70%.
	var passed []*dstep
	for _, s := range decided {
		if s.at != "" && s.whyNot != "" && (s.response == "redirect" || s.response == "decline" || s.response == "correct") {
			passed = append(passed, s)
		}
	}
	for _, k := range kinds {
		var matching []*dstep
		for _, s := range passed {
			if s.offer == k {
				matching = append(matching, s)
			}
		}
		if len(matching) < 12 {
			continue
		}
		cut := len(matching) * 3 / 10
		if cut < 4 {
			cut = 4
		}
		counts := map[string]int{}
		for _, s := range matching[:cut] {
			counts[s.whyNot]++
		}
		why := argmax(counts)
		out = append(out, scoped("why-"+k, fmt.Sprintf("Passes on offers to %s mainly because %s", kindText[k], whyText[why]),
			fmt.Sprintf("offer=%s passed → why=%s", k, why),
			matching[cut:], func(s *dstep) bool { return true }, func(s *dstep) bool { return s.whyNot == why })...)
	}

	// 3. State that changes the choice.
	after := func(name, claim, pred string, when func(*dstep) bool, takes bool) {
		out = append(out, scoped(name, claim, pred, decided, when, func(s *dstep) bool { return taken(s.response) == takes })...)
	}
	prevOf := map[int64]*dstep{}
	for i := 1; i < len(steps); i++ {
		if steps[i].session == steps[i-1].session {
			prevOf[steps[i].id] = steps[i-1]
		}
	}
	after("after-correction", "After having to correct the agent, passes on its next offer (trust drops)",
		"prev step corrected → offer passed",
		func(s *dstep) bool { p := prevOf[s.id]; return p != nil && p.outcome == "corrected" }, false)
	after("after-success", "After a step that worked, takes the agent's next offer (momentum)",
		"prev step success → offer taken",
		func(s *dstep) bool { p := prevOf[s.id]; return p != nil && p.outcome == "success" }, true)
	after("deep-chain", "Three or more offers deep, keeps following the agent's chain",
		"depth ≥ 3 → offer taken",
		func(s *dstep) bool { return s.depth >= 3 }, true)

	// 4. Ship steps are done by asking, not by accepting offers: compare.
	// Avoid double-counting when the user's reply accepting a ship offer
	// is itself labelled intent="ship" on the next step.
	h := &hyp{id: "ship-self", layer: 3, scope: "person", source: "revealed",
		claim:    "Ships (commit, push, PR, deploy) on their own word, rarely by accepting an agent's offer",
		predicts: "ship happens via the person's request, not an accepted offer"}
	for _, s := range steps {
		p := prevOf[s.id]
		wasAcceptedShipOffer := p != nil && p.offer == "ship" && taken(p.response)
		if s.intent == "ship" && !wasAcceptedShipOffer {
			h.add(ev{ref: ref(s), kind: "revealed_choice", dir: 1, weight: 0.5, quote: clip(s.user, 140), at: s.at})
		}
		if s.offer == "ship" && taken(s.response) {
			h.add(ev{ref: ref(s), kind: "revealed_choice", dir: -1, weight: 0.5, quote: clip(s.next, 140), at: s.at})
		}
	}
	out = append(out, h)
	return out
}

// scoped makes one L3 hypothesis over every repo, plus L2 copies for repos
// where the pattern clearly differs from the person-level rate. When the
// claim holds in fewer than 3 repos the L3 copy is kept as a candidate only.
func scoped(id, claim, predicts string, all []*dstep, when, holds func(*dstep) bool) []*hyp {
	l3 := &hyp{id: id, layer: 3, scope: "person", claim: claim, predicts: predicts, source: "revealed"}
	perRepo := map[string]*hyp{}
	for _, s := range all {
		if !when(s) {
			continue
		}
		dir := -1
		if holds(s) {
			dir = 1
		}
		e := ev{ref: ref(s), kind: "revealed_choice", dir: dir, weight: 0.5, quote: clip(firstNonEmpty(s.next, s.user), 160), at: s.at}
		l3.add(e)
		r := s.repo
		if r == "" {
			r = "(no repo)"
		}
		if perRepo[r] == nil {
			perRepo[r] = &hyp{id: id + "@" + short(r), layer: 2, scope: "repo:" + short(r), claim: claim, predicts: predicts, source: "revealed"}
		}
		perRepo[r].add(e)
	}
	if len(l3.evidence) == 0 {
		return nil
	}
	out := []*hyp{l3}
	holdsIn := 0
	for _, h := range perRepo {
		if h.alpha+h.beta-2 < 3 {
			continue
		}
		if h.conf() >= 0.55 {
			holdsIn++
		}
		// Keep a repo copy only where the repo departs from the person.
		if h.alpha+h.beta-2 >= 4 && math.Abs(h.conf()-l3.conf()) >= 0.2 {
			out = append(out, h)
		}
	}
	if holdsIn < 3 {
		l3.layer = 2
		l3.scope = ""
	} else {
		l3.scope = "person · "
	}
	l3.scope += fmt.Sprintf("holds in %d repos", holdsIn)
	return out
}

func short(repo string) string {
	parts := strings.Split(strings.Trim(repo, "/"), "/")
	if len(parts) >= 2 {
		return strings.Join(parts[len(parts)-2:], "/")
	}
	return repo
}

func argmax(m map[string]int) string {
	best, n := "", -1
	for k, v := range m {
		if v > n || (v == n && k < best) {
			best, n = k, v
		}
	}
	return best
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// stated turns the reasons people give in their own words into
// hypotheses. Jev labelled each reason sentence with a layer (module,
// product, personal) and a theme. One hypothesis per theme collects its
// sentences as evidence, one per session. The theme's scope is where the
// evidence comes from: a theme said in 3+ repos is a person-level why (L3)
// whatever layer it was drafted at; in one or two repos it is scoped to them.
// Module-level reasons stay as a per-repo decision log (L1).
func stated(db *sql.DB, steps []*dstep) []*hyp {
	byTheme := map[string]*hyp{}
	repos := map[string]map[string]bool{}
	seen := map[string]bool{}
	var out []*hyp
	for _, s := range steps {
		for _, t := range reasonSentences(s.user) {
			l := cached(db, reasonQ, t)
			if l == "" || l == "none" {
				continue
			}
			th := themeOf(cached(db, themeQ, t))
			conf := cachedConf(db, themeQ, t)
			key := th.key
			if th.key == "other" || th.key == "module_contract" || l == "module" && th.layer != "personal" {
				// L1: one decision log per repo.
				key = "module@" + short(firstNonEmpty(s.repo, "(no repo)"))
				th = theme{key: key, layer: "module", title: "Decisions in " + short(firstNonEmpty(s.repo, "(no repo)"))}
			}
			h := byTheme[key]
			if h == nil {
				h = &hyp{id: key, claim: th.title, predicts: "said again in later sessions", source: "stated"}
				byTheme[key] = h
				repos[key] = map[string]bool{}
				out = append(out, h)
			}
			repos[key][s.repo] = true
			if seen[key+fmt.Sprint(s.session)] {
				// One session is one piece of evidence; keep the quote.
				h.evidence = append(h.evidence, ev{ref: ref(s), kind: "stated", dir: 0, quote: clip(t, 220), at: s.at, conf: conf})
				continue
			}
			seen[key+fmt.Sprint(s.session)] = true
			h.add(ev{ref: ref(s), kind: "stated", dir: 1, weight: 1, quote: clip(t, 220), at: s.at, conf: conf})
			h.layer = map[string]int{"module": 1, "product": 2, "personal": 3}[th.layer]
		}
	}
	for key, h := range byTheme {
		n := len(repos[key])
		switch {
		case h.layer == 1:
			h.scope = "repo:" + strings.TrimPrefix(key, "module@")
		case h.layer == 2 && n >= 3:
			// A product reason given in many products is likely the
			// person's own operating habit: flag it for promotion.
			h.scope = fmt.Sprintf("spans %d repos · promote to L3?", n)
		default:
			h.scope = fmt.Sprintf("spans %d repos", n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].alpha > out[j].alpha })
	return out
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	n := 0
	for k := range a {
		if b[k] {
			n++
		}
	}
	return float64(n) / float64(len(a)+len(b)-n)
}
