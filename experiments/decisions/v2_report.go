package main

import (
	"database/sql"
	"fmt"
	"html/template"
	"os"
	"sort"
	"strings"
)

type v2KV struct {
	K string
	N int
}

// v2Report prints rich analytics to stdout and writes a clean standalone HTML report.
func v2Report(db *sql.DB, outPath string) error {
	var totalTurns, decTurns int
	db.QueryRow(`SELECT COUNT(*), SUM(dtype != 'none') FROM v2_turns`).Scan(&totalTurns, &decTurns)
	fmt.Printf("=== V2 HUMAN DECISION & RATIONALE REPORT ===\n")
	fmt.Printf("Total human turns (idx > 0): %d | Substantive decisions: %d (%.1f%%)\n\n",
		totalTurns, decTurns, 100*float64(decTurns)/float64(max1(totalTurns)))

	// 1. Decision Type distribution
	queryKV := func(q string, args ...any) []v2KV {
		rows, _ := db.Query(q, args...)
		defer rows.Close()
		var out []v2KV
		for rows.Next() {
			var x v2KV
			rows.Scan(&x.K, &x.N)
			out = append(out, x)
		}
		return out
	}

	dtypes := queryKV(`SELECT dtype, COUNT(*) FROM v2_turns GROUP BY dtype ORDER BY COUNT(*) DESC`)
	fmt.Println("1. DECISION TYPES (all turns):")
	for _, x := range dtypes {
		fmt.Printf("   %-18s %5d (%5.1f%%)\n", x.K, x.N, 100*float64(x.N)/float64(max1(totalTurns)))
	}

	whys := queryKV(`SELECT why, COUNT(*) FROM v2_turns WHERE dtype != 'none' AND why != '' GROUP BY why ORDER BY COUNT(*) DESC`)
	fmt.Println("\n2. WHY THE HUMAN MADE THE DECISION (substantive decisions):")
	for _, x := range whys {
		fmt.Printf("   %-20s %5d (%5.1f%%)\n", x.K, x.N, 100*float64(x.N)/float64(max1(decTurns)))
	}

	// 3. Failed tool call trigger analysis
	fmt.Println("\n3. TRIGGER: AFTER FAILED TOOL CALLS vs CLEAN STEPS:")
	printBreakdown(db, `SELECT CASE WHEN prev_failed > 0 THEN 'failed' ELSE 'clean' END AS g, why, COUNT(*)
		FROM v2_turns WHERE dtype != 'none' AND why != '' AND why != 'unclear'
		GROUP BY g, why`, []string{"clean", "failed"})

	// 4. By work type (prev_intent)
	fmt.Println("\n4. TRIGGER: BY PRIOR WORK TYPE (prev_intent):")
	printBreakdown(db, `SELECT prev_intent AS g, why, COUNT(*)
		FROM v2_turns WHERE dtype != 'none' AND why != '' AND why != 'unclear' AND prev_intent != ''
		GROUP BY g, why`, []string{"plan", "build", "debug", "verify", "review", "ship", "ops", "research", "write"})

	// 5. By session phase
	fmt.Println("\n5. TRIGGER: BY SESSION PHASE:")
	printBreakdown(db, `SELECT phase AS g, why, COUNT(*)
		FROM v2_turns WHERE dtype != 'none' AND why != '' AND why != 'unclear'
		GROUP BY g, why`, []string{"early", "mid", "late"})

	// 6. By agent tool
	fmt.Println("\n6. TRIGGER: BY AGENT TOOL:")
	printBreakdown(db, `SELECT tool AS g, why, COUNT(*)
		FROM v2_turns WHERE dtype != 'none' AND why != '' AND why != 'unclear'
		GROUP BY g, why`, []string{"cursor", "claude_code", "hermes"})

	// 7. Decision-Why transitions (why[t] -> why[t+1] in same session)
	fmt.Println("\n7. DECISION-WHY CHAINS (what follows each why in the same session):")
	rows, _ := db.Query(`
		SELECT a.why, b.why, COUNT(*)
		FROM v2_turns a
		JOIN v2_turns b ON a.session_rowid = b.session_rowid AND b.idx = (
			SELECT MIN(c.idx) FROM v2_turns c
			WHERE c.session_rowid = a.session_rowid AND c.idx > a.idx
			  AND c.dtype != 'none' AND c.why != '' AND c.why != 'unclear'
		)
		WHERE a.dtype != 'none' AND a.why != '' AND a.why != 'unclear'
		GROUP BY a.why, b.why`)
	trans := map[string]map[string]int{}
	transTot := map[string]int{}
	for rows.Next() {
		var from, to string
		var n int
		rows.Scan(&from, &to, &n)
		if trans[from] == nil {
			trans[from] = map[string]int{}
		}
		trans[from][to] = n
		transTot[from] += n
	}
	rows.Close()
	for _, from := range v2WhyClasses {
		tot := transTot[from]
		if tot < 10 {
			continue
		}
		type p struct {
			k string
			n int
		}
		var ps []p
		for k, n := range trans[from] {
			ps = append(ps, p{k, n})
		}
		sort.Slice(ps, func(i, j int) bool { return ps[i].n > ps[j].n })
		if len(ps) > 3 {
			ps = ps[:3]
		}
		var parts []string
		for _, x := range ps {
			parts = append(parts, fmt.Sprintf("%s %.0f%%", x.k, 100*float64(x.n)/float64(tot)))
		}
		fmt.Printf("   %-20s (n=%4d) -> %s\n", from, tot, strings.Join(parts, ", "))
	}

	// 8. Per-class precision/recall/F1 for jev_before and jev+profile if v2_test_preds exists
	var hasTest int
	if db.QueryRow(`SELECT 1 FROM sqlite_master WHERE name = 'v2_test_preds'`).Scan(&hasTest) == nil {
		fmt.Println("\n8. PREDICTIVE TEST — PER-CLASS F1 (situation vs jev_before vs jev+profile):")
		fmt.Printf("   %-20s %5s %8s %10s %11s\n", "why", "sup", "sit_F1", "jev_F1", "jev+prof_F1")
		for _, c := range v2WhyClasses {
			var sup int
			db.QueryRow(`SELECT COUNT(*) FROM v2_test_preds WHERE model = 'base' AND actual = ?`, c).Scan(&sup)
			fSit := classF1(db, "situation", c)
			fJev := classF1(db, "jev_before", c)
			fProf := classF1(db, "jev+profile", c)
			fmt.Printf("   %-20s %5d %8.3f %10.3f %11.3f\n", c, sup, fSit, fJev, fProf)
		}
	}

	// Write minimal clean HTML report
	return writeV2HTML(outPath, totalTurns, decTurns, dtypes, whys, db)
}

func classF1(db *sql.DB, model, cls string) float64 {
	var tp, fp, fn float64
	db.QueryRow(`SELECT
		COALESCE(SUM(predicted = ? AND actual = ?), 0),
		COALESCE(SUM(predicted = ? AND actual != ?), 0),
		COALESCE(SUM(predicted != ? AND actual = ?), 0)
		FROM v2_test_preds WHERE model = ?`, cls, cls, cls, cls, cls, cls, model).Scan(&tp, &fp, &fn)
	if 2*tp+fp+fn == 0 {
		return 0
	}
	return 2 * tp / (2*tp + fp + fn)
}

func printBreakdown(db *sql.DB, q string, order []string) {
	rows, _ := db.Query(q)
	defer rows.Close()
	m := map[string]map[string]int{}
	tot := map[string]int{}
	for rows.Next() {
		var g, w string
		var n int
		rows.Scan(&g, &w, &n)
		if m[g] == nil {
			m[g] = map[string]int{}
		}
		m[g][w] = n
		tot[g] += n
	}
	for _, g := range order {
		if tot[g] == 0 {
			continue
		}
		type kv struct {
			k string
			n int
		}
		var xs []kv
		for k, n := range m[g] {
			xs = append(xs, kv{k, n})
		}
		sort.Slice(xs, func(i, j int) bool { return xs[i].n > xs[j].n })
		if len(xs) > 4 {
			xs = xs[:4]
		}
		var parts []string
		for _, x := range xs {
			parts = append(parts, fmt.Sprintf("%s %.0f%%", x.k, 100*float64(x.n)/float64(tot[g])))
		}
		fmt.Printf("   %-12s (n=%4d): %s\n", g, tot[g], strings.Join(parts, ", "))
	}
}

func max1(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

func writeV2HTML(outPath string, totalTurns, decTurns int, dtypes, whys []v2KV, db *sql.DB) error {
	const tmpl = `<!doctype html>
<html><head><meta charset="utf-8"><title>Decision Whys v2 Report</title>
<style>
body{font-family:system-ui,-apple-system,sans-serif;max-width:920px;margin:32px auto;padding:0 20px;color:#1a1a1a;line-height:1.5}
h1,h2{font-weight:600;margin-top:28px}
table{border-collapse:collapse;width:100%;margin:12px 0 24px}
th,td{text-align:left;padding:6px 10px;border-bottom:1px solid #e5e5e5;font-size:14px}
th{background:#f7f7f7}
.bar{background:#2563eb;height:10px;border-radius:3px;display:inline-block}
</style></head><body>
<h1>Human Decision Whys — Experiment v2 (Offer-Free)</h1>
<p>Total human turns (<code>idx &gt; 0</code>): <b>{{.Total}}</b> &middot; Substantive decisions: <b>{{.Dec}}</b> ({{.DecPct}}%)</p>
<h2>Decision Types</h2>
<table><tr><th>Type</th><th>Count</th><th>Share</th><th></th></tr>
{{range .DTypes}}<tr><td>{{.K}}</td><td>{{.N}}</td><td>{{.Pct}}%</td><td><span class="bar" style="width:{{.Bar}}px"></span></td></tr>{{end}}
</table>
<h2>Why the Human Made the Decision</h2>
<table><tr><th>Reason</th><th>Count</th><th>Share</th><th></th></tr>
{{range .Whys}}<tr><td>{{.K}}</td><td>{{.N}}</td><td>{{.Pct}}%</td><td><span class="bar" style="width:{{.Bar}}px"></span></td></tr>{{end}}
</table>
</body></html>`
	type row struct {
		K   string
		N   int
		Pct string
		Bar int
	}
	mkRows := func(xs []v2KV, denom int) []row {
		var out []row
		for _, x := range xs {
			p := 100 * float64(x.N) / float64(max1(denom))
			out = append(out, row{x.K, x.N, fmt.Sprintf("%.1f", p), int(p * 3)})
		}
		return out
	}
	f, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer f.Close()
	t := template.Must(template.New("v2").Parse(tmpl))
	err = t.Execute(f, map[string]any{
		"Total":  totalTurns,
		"Dec":    decTurns,
		"DecPct": fmt.Sprintf("%.1f", 100*float64(decTurns)/float64(max1(totalTurns))),
		"DTypes": mkRows(dtypes, totalTurns),
		"Whys":   mkRows(whys, decTurns),
	})
	if err == nil {
		fmt.Println("\nreport:", outPath)
	}
	return err
}
