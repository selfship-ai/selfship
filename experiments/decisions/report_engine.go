package main

import (
	"database/sql"
	"fmt"
)

type modelRow struct {
	Name, Desc         string
	N                  int
	Acc, Takes, Passes float64
	Q                  [4]float64
}

type liftRow struct {
	Title          string
	Named, Hits    int
	Expected, Lift float64
}

type ledgerRow struct {
	Title, Context, Status string
	Against, Fit           string
	Used                   int
}

type engineData struct {
	Ran                      bool
	Models                   []modelRow
	Lifts                    []liftRow
	Ledger                   []ledgerRow
	EngineHits, EngineNamed  int
	EngineExpected           float64
	Half2Engine, Half2Base   float64
	Half2EngineN, Half2BaseN int
	Insisted, Decisions      int
	Grown, Retired           int
}

var modelDesc = map[string]string{
	"base":     "Share of offers you'd taken so far",
	"context":  "Take rate so far for this offer kind × what you were doing",
	"whys":     "Context, moved by the known whys the offer goes against or serves",
	"jev":      "Jev reads the conversation, no whys",
	"jev+whys": "Jev reads the conversation plus the whys known at that moment",
}

func engineSection(db *sql.DB) (engineData, error) {
	var E engineData
	var x int
	if db.QueryRow(`SELECT 1 FROM sqlite_master WHERE name = 'engine_enforce'`).Scan(&x) != nil {
		return E, nil
	}
	E.Ran = true
	var maxIdx int
	db.QueryRow(`SELECT MAX(idx) FROM engine_preds`).Scan(&maxIdx)
	rows, err := db.Query(`SELECT model, COUNT(*), AVG(take = actual),
		AVG(CASE WHEN actual THEN take = actual END), AVG(CASE WHEN NOT actual THEN take = actual END),
		AVG(CASE WHEN idx*4/(?+1) = 0 THEN take = actual END), AVG(CASE WHEN idx*4/(?+1) = 1 THEN take = actual END),
		AVG(CASE WHEN idx*4/(?+1) = 2 THEN take = actual END), AVG(CASE WHEN idx*4/(?+1) = 3 THEN take = actual END)
		FROM engine_preds GROUP BY model`, maxIdx, maxIdx, maxIdx, maxIdx)
	if err != nil {
		return E, err
	}
	order := map[string]int{"base": 0, "context": 1, "whys": 2, "jev": 3, "jev+whys": 4}
	E.Models = make([]modelRow, 5)
	for rows.Next() {
		var m modelRow
		rows.Scan(&m.Name, &m.N, &m.Acc, &m.Takes, &m.Passes, &m.Q[0], &m.Q[1], &m.Q[2], &m.Q[3])
		m.Acc, m.Takes, m.Passes = 100*m.Acc, 100*m.Takes, 100*m.Passes
		for i := range m.Q {
			m.Q[i] *= 100
		}
		m.Desc = modelDesc[m.Name]
		E.Models[order[m.Name]] = m
	}
	rows.Close()

	db.QueryRow(`SELECT COUNT(*), SUM(actual != 'none') FROM engine_enforce`).Scan(&E.Decisions, &E.Insisted)
	base := map[string]float64{}
	r2, _ := db.Query(`SELECT actual, 1.0*COUNT(*)/(SELECT COUNT(*) FROM engine_enforce) FROM engine_enforce GROUP BY actual`)
	for r2.Next() {
		var k string
		var p float64
		r2.Scan(&k, &p)
		base[k] = p
	}
	r2.Close()
	r3, err := db.Query(`SELECT predicted, COUNT(*), SUM(predicted = actual) FROM engine_enforce
		WHERE predicted != 'none' GROUP BY predicted ORDER BY COUNT(*) DESC`)
	if err != nil {
		return E, err
	}
	for r3.Next() {
		var l liftRow
		var k string
		r3.Scan(&k, &l.Named, &l.Hits)
		l.Title = themeOf(k).title
		l.Expected = float64(l.Named) * base[k]
		if l.Expected > 0 && l.Named >= 8 {
			l.Lift = float64(l.Hits) / l.Expected
		}
		E.Lifts = append(E.Lifts, l)
		E.EngineHits += l.Hits
		E.EngineNamed += l.Named
		E.EngineExpected += l.Expected
	}
	r3.Close()
	half := (maxIdx + 1) / 2
	db.QueryRow(`SELECT 100.0*SUM(predicted = actual)/COUNT(*), COUNT(*) FROM engine_enforce WHERE idx >= ? AND predicted != 'none'`, half).Scan(&E.Half2Engine, &E.Half2EngineN)
	db.QueryRow(`SELECT 100.0*SUM(baseline = actual)/COUNT(*), COUNT(*) FROM engine_enforce WHERE idx >= ? AND baseline != 'none'`, half).Scan(&E.Half2Base, &E.Half2BaseN)

	r4, err := db.Query(`SELECT title, context, against_hit, against_n, fit_hit, fit_n, born, retired, used
		FROM engine_whys WHERE against_n + fit_n >= 8 ORDER BY context = '', used DESC`)
	if err != nil {
		return E, err
	}
	for r4.Next() {
		var l ledgerRow
		var ah, an, fh, fn float64
		var born, retired int
		r4.Scan(&l.Title, &l.Context, &ah, &an, &fh, &fn, &born, &retired, &l.Used)
		l.Against, l.Fit = rate(ah, an), rate(fh, fn)
		switch {
		case retired >= 0:
			l.Status = fmt.Sprintf("retired at decision %d", retired)
			E.Retired++
		case l.Context != "":
			l.Status = fmt.Sprintf("grown at decision %d", born)
			E.Grown++
		case born < 0:
			l.Status = "never stated 3×"
		default:
			l.Status = fmt.Sprintf("in use from decision %d", born)
		}
		E.Ledger = append(E.Ledger, l)
	}
	r4.Close()
	return E, nil
}

func rate(hit, n float64) string {
	if n == 0 {
		return "—"
	}
	return fmt.Sprintf("%.0f%% of %.0f", 100*(hit+1)/(n+2), n)
}
