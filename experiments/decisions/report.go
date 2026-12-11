package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"os"
	"sort"
	"strings"
)

var responses = []string{"accept", "modify", "redirect", "decline", "correct"}

var respLabel = map[string]string{
	"accept": "Took it", "modify": "Took it, changed", "redirect": "Went elsewhere",
	"decline": "Said no / wait", "correct": "Pushed back",
}

var intentLabel = map[string]string{
	"plan": "Plan", "build": "Build", "debug": "Debug", "review": "Review", "verify": "Verify",
	"ship": "Ship", "ops": "Ops", "research": "Research", "write": "Write",
}

var whyLabel = map[string]string{
	"needs_info": "Needs to understand first", "new_priority": "Something more urgent came up",
	"off_goal": "Off the goal they're driving", "not_ready": "Not trusted yet: check or fix first",
	"keeps_control": "Wants to do or decide it themselves", "wrong_approach": "Disagrees with the approach",
	"enough": "Has enough; stops",
}

var offerLabel = map[string]string{
	"choose": "Pick between options", "extend": "Build more", "ship": "Ship (commit/PR/deploy)",
	"fix": "Fix a remaining issue", "verify": "Verify (test/run)", "explore": "Investigate / plan / write",
	"cleanup": "Clean up / refactor",
}

type seg struct {
	Key, Label string
	N          int
	Pct        float64
}

type bar struct {
	Label string
	N     int
	Segs  []seg
	Pct   float64
	Note  string
}

type path struct {
	Steps    []string
	Sessions int
	Example  string
}

type quote struct{ Text, At string }

type whyCard struct {
	Title, Scope, Status, Source string
	Layer                        int
	Sessions                     float64
	Conf                         float64
	ConfPct                      int
	First, Last                  string
	Quotes                       []quote
	Spark                        template.HTML
	Promote                      bool
}

type treeLine struct {
	Indent int
	Edge   string
	Text   string
	Intent string
}

type data struct {
	Sessions, Steps, Offers, Decided int
	TakePct                          int
	ByOffer                          []bar
	Instead                          []bar
	Why                              []bar
	ByIntent                         []bar
	Edges                            []bar
	Shapes                           []bar
	Paths                            []path
	Matrix                           [][]cell
	MatrixCols                       []string
	L1, L2, L3, Revealed             []whyCard
	Trees                            []struct {
		Title string
		Lines []treeLine
	}
	BaseAcc, ModelAcc float64
	TestN             int
	RespKeys          []seg
	Engine            engineData
}

type cell struct {
	Label string
	Pct   float64
	Shade string
	Ink   string
	Tip   string
}

func report(db *sql.DB, path string) error {
	steps, err := loadSteps(db)
	if err != nil {
		return err
	}
	dec := map[int64]struct {
		edge          string
		depth, parent int
		node          int
	}{}
	rows, err := db.Query(`SELECT step_id, edge, depth, node, parent FROM decisions`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var e string
		var d, n, p int
		rows.Scan(&id, &e, &d, &n, &p)
		dec[id] = struct {
			edge          string
			depth, parent int
			node          int
		}{e, d, p, n}
	}
	rows.Close()
	for _, s := range steps {
		x := dec[s.id]
		s.edge, s.depth, s.node, s.parent = x.edge, x.depth, x.node, x.parent
	}
	var D data
	for _, r := range responses {
		D.RespKeys = append(D.RespKeys, seg{Key: r, Label: respLabel[r]})
	}
	sessions := map[int64][]*dstep{}
	var order []int64
	for _, s := range steps {
		if sessions[s.session] == nil {
			order = append(order, s.session)
		}
		sessions[s.session] = append(sessions[s.session], s)
	}
	D.Sessions, D.Steps = len(order), len(steps)
	var decided []*dstep
	for _, s := range steps {
		if s.offer != "none" {
			D.Offers++
		}
		if s.response != "" && s.response != "end" {
			decided = append(decided, s)
		}
	}
	D.Decided = len(decided)
	tk := 0
	for _, s := range decided {
		if taken(s.response) {
			tk++
		}
	}
	D.TakePct = int(math.Round(100 * float64(tk) / float64(len(decided))))

	// Responses by offer kind.
	for _, k := range []string{"choose", "extend", "ship", "fix", "verify", "explore", "cleanup"} {
		D.ByOffer = append(D.ByOffer, stack(offerLabel[k], decided, func(s *dstep) bool { return s.offer == k }))
	}
	sort.SliceStable(D.ByOffer, func(i, j int) bool { return D.ByOffer[i].Pct > D.ByOffer[j].Pct })
	for _, k := range []string{"review", "verify", "plan", "build", "ship", "write", "ops", "research", "debug"} {
		b := stack(intentLabel[k], decided, func(s *dstep) bool { return s.intent == k })
		if b.N >= 20 {
			D.ByIntent = append(D.ByIntent, b)
		}
	}
	sort.SliceStable(D.ByIntent, func(i, j int) bool { return D.ByIntent[i].Pct > D.ByIntent[j].Pct })

	// What the person asks for instead of the offer.
	next := map[int64]*dstep{}
	for i := 0; i+1 < len(steps); i++ {
		if steps[i+1].session == steps[i].session {
			next[steps[i].id] = steps[i+1]
		}
	}
	insteadCount := map[string]int{}
	insteadN := 0
	whyCount := map[string]int{}
	whyN := 0
	for _, s := range decided {
		if taken(s.response) {
			continue
		}
		if n := next[s.id]; n != nil && n.intent != "" && n.intent != "continue" {
			insteadCount[n.intent]++
			insteadN++
		}
		if s.whyNot != "" {
			whyCount[s.whyNot]++
			whyN++
		}
	}
	D.Instead = single(insteadCount, insteadN, intentLabel)
	D.Why = single(whyCount, whyN, whyLabel)

	// Depth and breadth.
	edgeLabel := map[string]string{"deeper": "Went deeper (took the agent's next step)", "sibling": "Sideways (related task, same area)",
		"back": "Came back to an earlier thread", "new": "Started a new thread", "retry": "Retried after a correction",
		"continue": "Said continue"}
	ec := map[string]int{}
	en := 0
	for _, s := range steps {
		if s.edge != "" && s.edge != "start" {
			ec[s.edge]++
			en++
		}
	}
	D.Edges = single(ec, en, edgeLabel)
	shape := map[string]int{}
	shapeN := 0
	type shaped struct {
		id    int64
		score int
	}
	var deepS, broadS []shaped
	for _, sid := range order {
		ss := sessions[sid]
		if len(ss) < 4 {
			shape["short"]++
			shapeN++
			continue
		}
		maxD, roots, deeper := 0, 0, 0
		for _, s := range ss {
			if s.depth > maxD {
				maxD = s.depth
			}
			if s.edge == "new" || s.edge == "start" {
				roots++
			}
			if s.edge == "deeper" {
				deeper++
			}
		}
		k := "mixed"
		switch {
		case deeper == 0:
			k = "none"
		case maxD >= 2 && roots <= 2:
			k = "deep"
			deepS = append(deepS, shaped{sid, maxD*10 - abs(len(ss)-10)})
		case roots >= 3 && maxD <= 1:
			k = "broad"
			broadS = append(broadS, shaped{sid, roots*10 - abs(len(ss)-10)})
		}
		shape[k]++
		shapeN++
	}
	D.Shapes = single(shape, shapeN, map[string]string{
		"short": "Short (under 4 steps)", "none": "Never took an offer: drove every step", "deep": "Deep: followed one chain down",
		"broad": "Broad: many threads, shallow", "mixed": "Mixed"})
	sort.Slice(deepS, func(i, j int) bool { return deepS[i].score > deepS[j].score })
	sort.Slice(broadS, func(i, j int) bool { return broadS[i].score > broadS[j].score })
	addTree := func(title string, sid int64) {
		var t struct {
			Title string
			Lines []treeLine
		}
		t.Title = title
		for i, s := range sessions[sid] {
			if i >= 14 || strings.TrimSpace(s.user) == "" {
				continue
			}
			t.Lines = append(t.Lines, treeLine{Indent: s.depth, Edge: s.edge, Intent: intentLabel[s.intent],
				Text: clip(oneLine(s.user), 110)})
		}
		D.Trees = append(D.Trees, t)
	}
	if len(deepS) > 0 {
		addTree("A deep session", deepS[0].id)
	}
	if len(broadS) > 0 {
		addTree("A broad session", broadS[0].id)
	}

	// Pathways: each session as its sequence of intents.
	seqs := map[int64][]string{}
	texts := map[int64][]string{}
	for _, sid := range order {
		var seq []string
		for _, s := range sessions[sid] {
			if s.intent == "" || s.intent == "continue" {
				continue
			}
			if len(seq) > 0 && seq[len(seq)-1] == s.intent {
				continue
			}
			seq = append(seq, s.intent)
			texts[sid] = append(texts[sid], oneLine(s.user))
		}
		seqs[sid] = seq
	}
	D.Paths = mine(seqs, texts)
	D.Matrix, D.MatrixCols = matrix(seqs)

	// Whys.
	hrows, err := db.Query(`SELECT id, layer, scope, claim, source, alpha, beta, status, first_seen, last_seen, history FROM hypotheses`)
	if err != nil {
		return err
	}
	for hrows.Next() {
		var c whyCard
		var id, hist string
		var a, b float64
		hrows.Scan(&id, &c.Layer, &c.Scope, &c.Title, &c.Source, &a, &b, &c.Status, &c.First, &c.Last, &hist)
		c.Conf = a / (a + b)
		c.ConfPct = int(math.Round(100 * c.Conf))
		c.Sessions = a + b - 2
		if c.Source == "revealed" {
			var evCount int
			if db.QueryRow(`SELECT COUNT(*) FROM evidence WHERE hypothesis_id = ? AND direction != 0`, id).Scan(&evCount) == nil && evCount > 0 {
				c.Sessions = float64(evCount)
			}
		}
		c.First, c.Last = month(c.First), month(c.Last)
		c.Promote = strings.Contains(c.Scope, "promote")
		var pts []point
		json.Unmarshal([]byte(hist), &pts)
		c.Spark = spark(pts, c.Source == "stated")
		qr, _ := db.Query(`SELECT quote, at FROM evidence WHERE hypothesis_id = ? AND quote != '' ORDER BY conf DESC, at DESC`, id)
		seenQ := map[string]bool{}
		for qr.Next() {
			var q quote
			qr.Scan(&q.Text, &q.At)
			q.At = month(q.At)
			k := strings.ToLower(q.Text)
			if seenQ[k] || len(c.Quotes) >= 3 {
				continue
			}
			seenQ[k] = true
			c.Quotes = append(c.Quotes, q)
		}
		qr.Close()
		switch {
		case c.Source == "revealed":
			if !strings.Contains(id, "@") && c.Sessions >= 10 {
				D.Revealed = append(D.Revealed, c)
			}
		case c.Layer == 1:
			if c.Sessions >= 3 {
				D.L1 = append(D.L1, c)
			}
		case c.Layer == 2:
			D.L2 = append(D.L2, c)
		default:
			D.L3 = append(D.L3, c)
		}
	}
	hrows.Close()
	bySess := func(cs []whyCard) {
		sort.Slice(cs, func(i, j int) bool { return cs[i].Sessions > cs[j].Sessions })
	}
	bySess(D.L1)
	bySess(D.L2)
	bySess(D.L3)
	sort.Slice(D.Revealed, func(i, j int) bool {
		return math.Abs(D.Revealed[i].Conf-0.5)*math.Sqrt(D.Revealed[i].Sessions) >
			math.Abs(D.Revealed[j].Conf-0.5)*math.Sqrt(D.Revealed[j].Sessions)
	})
	if len(D.L1) > 6 {
		D.L1 = D.L1[:6]
	}

	// Does knowing the context predict the next choice? Train on the first
	// 70% of decisions in time, test on the rest.
	D.BaseAcc, D.ModelAcc, D.TestN = predict(decided)
	if D.Engine, err = engineSection(db); err != nil {
		return err
	}

	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	t := template.Must(template.New("r").Funcs(template.FuncMap{
		"pct":  func(f float64) string { return fmt.Sprintf("%.0f%%", f) },
		"mul":  func(a int, b int) int { return a * b },
		"last": func(i, n int) bool { return i == n-1 },
	}).Parse(page))
	if err := t.Execute(f, D); err != nil {
		return err
	}
	fmt.Println("report:", path)
	return nil
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func oneLine(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "<") {
		if i := strings.Index(s, ">"); i > 0 && i < 40 {
			s = s[i+1:]
		}
	}
	return strings.Join(strings.Fields(s), " ")
}

func stack(label string, ds []*dstep, when func(*dstep) bool) bar {
	c := map[string]int{}
	n := 0
	for _, s := range ds {
		if when(s) {
			c[s.response]++
			n++
		}
	}
	b := bar{Label: label, N: n}
	for _, r := range responses {
		p := 0.0
		if n > 0 {
			p = 100 * float64(c[r]) / float64(n)
		}
		b.Segs = append(b.Segs, seg{Key: r, Label: respLabel[r], N: c[r], Pct: p})
	}
	if n > 0 {
		b.Pct = 100 * float64(c["accept"]+c["modify"]) / float64(n)
	}
	return b
}

func single(c map[string]int, n int, labels map[string]string) []bar {
	var out []bar
	for k, v := range c {
		l := labels[k]
		if l == "" {
			l = k
		}
		out = append(out, bar{Label: l, N: v, Pct: 100 * float64(v) / float64(n)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].N > out[j].N })
	for i := range out {
		out[i].Note = fmt.Sprintf("%.1f%%", 100*float64(out[i].N)/float64(out[0].N))
	}
	return out
}

// mine finds intent sequences of 3–5 steps that recur across sessions, keeps
// the longest version of each, and ranks by sessions.
func mine(seqs map[int64][]string, texts map[int64][]string) []path {
	count := map[string]map[int64]bool{}
	at := map[string]map[int64]int{} // where the path starts in the session
	for sid, seq := range seqs {
		for n := 3; n <= 5; n++ {
			for i := 0; i+n <= len(seq); i++ {
				k := strings.Join(seq[i:i+n], ">")
				if count[k] == nil {
					count[k] = map[int64]bool{}
				}
				if !count[k][sid] {
					if at[k] == nil {
						at[k] = map[int64]int{}
					}
					at[k][sid] = i
				}
				count[k][sid] = true
			}
		}
	}
	type kv struct {
		k string
		n int
	}
	var all []kv
	for k, v := range count {
		if len(v) >= 6 {
			all = append(all, kv{k, len(v)})
		}
	}
	// Drop a path that sits inside a longer one with nearly as much support.
	var keep []kv
	for _, a := range all {
		covered := false
		for _, b := range all {
			if len(b.k) > len(a.k) && strings.Contains(b.k, a.k) && float64(b.n) >= 0.7*float64(a.n) {
				covered = true
				break
			}
		}
		if !covered {
			keep = append(keep, a)
		}
	}
	sort.Slice(keep, func(i, j int) bool {
		si := keep[i].n * len(strings.Split(keep[i].k, ">"))
		sj := keep[j].n * len(strings.Split(keep[j].k, ">"))
		if si != sj {
			return si > sj
		}
		return keep[i].k < keep[j].k
	})
	var out []path
	for _, x := range keep {
		if len(out) == 8 {
			break
		}
		var st []string
		for _, s := range strings.Split(x.k, ">") {
			st = append(st, intentLabel[s])
		}
		ex := ""
		var ids []int64
		for sid := range count[x.k] {
			ids = append(ids, sid)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] > ids[j] })
		for _, sid := range ids {
			if t := texts[sid][at[x.k][sid]]; len(t) > 30 && len(t) < 300 && !strings.Contains(t, "Implement the plan as specified") {
				ex = clip(t, 120)
				break
			}
		}
		out = append(out, path{Steps: st, Sessions: x.n, Example: ex})
	}
	return out
}

var matrixOrder = []string{"plan", "build", "debug", "verify", "review", "ship", "ops", "research", "write"}

// matrix is P(next intent | current intent), as a heatmap.
func matrix(seqs map[int64][]string) ([][]cell, []string) {
	c := map[string]map[string]int{}
	tot := map[string]int{}
	for _, seq := range seqs {
		for i := 0; i+1 < len(seq); i++ {
			if c[seq[i]] == nil {
				c[seq[i]] = map[string]int{}
			}
			c[seq[i]][seq[i+1]]++
			tot[seq[i]]++
		}
	}
	ramp := []string{"#ffffff", "#cce3fd", "#9dc8f7", "#6aabf1", "#338ced", "#2370cd", "#1757ac", "#0e3d7e"}
	var cols []string
	for _, k := range matrixOrder {
		cols = append(cols, intentLabel[k])
	}
	var out [][]cell
	for _, from := range matrixOrder {
		row := []cell{{Label: intentLabel[from]}}
		for _, to := range matrixOrder {
			p := 0.0
			if tot[from] > 0 {
				p = 100 * float64(c[from][to]) / float64(tot[from])
			}
			i := int(math.Min(float64(len(ramp)-1), math.Round(p/6)))
			ink := "#191919"
			if i >= 4 {
				ink = "#ffffff"
			}
			row = append(row, cell{Pct: p, Shade: ramp[i], Ink: ink,
				Tip: fmt.Sprintf("After %s → %s: %.0f%% (%d of %d)", intentLabel[from], intentLabel[to], p, c[from][to], tot[from])})
		}
		out = append(out, row)
	}
	return out, cols
}

// predict compares a base-rate guess with a table of P(take | offer kind,
// current intent) learned from earlier decisions.
func predict(ds []*dstep) (float64, float64, int) {
	var sorted []*dstep
	for _, s := range ds {
		if s.at != "" {
			sorted = append(sorted, s)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].at < sorted[j].at })
	cut := len(sorted) * 7 / 10
	train, test := sorted[:cut], sorted[cut:]
	type tally struct{ t, n float64 }
	tab := map[string]*tally{}
	all := tally{}
	for _, s := range train {
		k := s.offer + "|" + s.intent
		if tab[k] == nil {
			tab[k] = &tally{}
		}
		tab[k].n++
		all.n++
		if taken(s.response) {
			tab[k].t++
			all.t++
		}
	}
	baseTake := all.t/all.n >= 0.5
	var base, model float64
	for _, s := range test {
		y := taken(s.response)
		if baseTake == y {
			base++
		}
		p := all.t / all.n
		if x := tab[s.offer+"|"+s.intent]; x != nil {
			p = (x.t + 2*p) / (x.n + 2)
		}
		if (p >= 0.5) == y {
			model++
		}
	}
	n := float64(len(test))
	return 100 * base / n, 100 * model / n, len(test)
}

// spark draws a small line: cumulative sessions per month for a stated why,
// confidence per month for a revealed one.
func spark(pts []point, cumulative bool) template.HTML {
	if len(pts) < 2 {
		return ""
	}
	w, h := 120.0, 28.0
	var ys []float64
	for _, p := range pts {
		if cumulative {
			ys = append(ys, p.N)
		} else {
			ys = append(ys, p.Conf)
		}
	}
	lo, hi := 0.0, 1.0
	if cumulative {
		hi = ys[len(ys)-1]
	}
	if hi == lo {
		hi = lo + 1
	}
	var b strings.Builder
	for i, y := range ys {
		x := 2 + (w-4)*float64(i)/float64(len(ys)-1)
		yy := h - 3 - (h-6)*(y-lo)/(hi-lo)
		if i == 0 {
			fmt.Fprintf(&b, "M%.1f %.1f", x, yy)
		} else {
			fmt.Fprintf(&b, " L%.1f %.1f", x, yy)
		}
	}
	mid := ""
	if !cumulative {
		mid = fmt.Sprintf(`<line x1="0" x2="%.0f" y1="%.1f" y2="%.1f" class="mid"/>`, w, h/2, h/2)
	}
	title := "confidence by month: "
	if cumulative {
		title = "sessions so far, by month: "
	}
	for i, p := range pts {
		if i > 0 {
			title += ", "
		}
		if cumulative {
			title += fmt.Sprintf("%s %.0f", p.Month, p.N)
		} else {
			title += fmt.Sprintf("%s %.0f%%", p.Month, 100*p.Conf)
		}
	}
	return template.HTML(fmt.Sprintf(`<svg class="spark" viewBox="0 0 %.0f %.0f" width="%.0f" height="%.0f" role="img"><title>%s</title>%s<path d="%s"/></svg>`,
		w, h, w, h, template.HTMLEscapeString(title), mid, b.String()))
}
