package webserver

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/selfship-ai/selfship/pkg/behaviour"
)

const (
	triggerMinSample  = 30
	stackLumpBelowPct = 3.0
	stackLabelMinPct  = 7.0
)

type stackSegment struct {
	Key       string
	Label     string
	Pct       float64
	Count     int
	WidthPct  float64
	Title     string
	ShowLabel bool
}

type legendItem struct {
	Key   string
	Label string
}

type triggerBlockData struct {
	RowLabel    string
	Count       int
	SmallSample bool
	Segments    []stackSegment
	AriaLabel   string
}

type triggerCardData struct {
	Takeaway string
	Legend   []legendItem
	Blocks   []triggerBlockData
}

type chainCardData struct {
	Takeaway string
	Legend   []legendItem
	Blocks   []triggerBlockData
}

var driverLegendOrder = []string{
	"ready_to_advance",
	"distrust_or_error",
	"needs_research",
	"different_pov",
	"risk_or_safety",
	"scope_or_focus",
	"did_not_understand",
	"priority_shift",
	"unclear",
	"other",
}

func behTriggerCardData(kind string, rows []behaviour.TriggerRow) triggerCardData {
	blocks := behTriggerBlocks(rows)
	return triggerCardData{
		Takeaway: behTriggerTakeaway(kind, rows),
		Legend:   behStackLegend(blocks),
		Blocks:   blocks,
	}
}

func behChainCardData(chains []behaviour.ChainRow) chainCardData {
	blocks := behChainBlocks(chains)
	return chainCardData{
		Takeaway: behChainsTakeaway(chains),
		Legend:   behStackLegend(blocks),
		Blocks:   blocks,
	}
}

func behTriggerTakeaway(kind string, rows []behaviour.TriggerRow) string {
	switch kind {
	case "failure":
		return behFailureTakeaway(rows)
	case "intent":
		return behIntentTakeaway(rows)
	case "tool":
		return behToolTakeaway(rows)
	default:
		return ""
	}
}

func behTriggerBlocks(rows []behaviour.TriggerRow) []triggerBlockData {
	var blocks []triggerBlockData
	for _, row := range rows {
		stats := triggerRowShares(row)
		segments := sharesToStack(stats)
		block := triggerBlockData{
			RowLabel:    row.Label,
			Count:       row.Count,
			SmallSample: row.Count < triggerMinSample,
			Segments:    segments,
			AriaLabel:   stackAriaLabel(row.Label, segments),
		}
		blocks = append(blocks, block)
	}
	return blocks
}

func behChainBlocks(chains []behaviour.ChainRow) []triggerBlockData {
	var blocks []triggerBlockData
	for _, ch := range chains {
		stats := chainRowShares(ch)
		segments := sharesToStack(stats)
		label := "After " + ch.FromLabel
		blocks = append(blocks, triggerBlockData{
			RowLabel:    label,
			Count:       ch.Count,
			SmallSample: ch.Count < triggerMinSample,
			Segments:    segments,
			AriaLabel:   stackAriaLabel(label, segments),
		})
	}
	return blocks
}

func triggerRowShares(row behaviour.TriggerRow) []behaviour.MiniStat {
	if len(row.Shares) > 0 {
		return row.Shares
	}
	return row.Top
}

func chainRowShares(ch behaviour.ChainRow) []behaviour.MiniStat {
	if len(ch.Shares) > 0 {
		return ch.Shares
	}
	return ch.Next
}

func sharesToStack(stats []behaviour.MiniStat) []stackSegment {
	if len(stats) == 0 {
		return nil
	}
	var kept []behaviour.MiniStat
	otherN := 0
	otherPct := 0.0
	for _, s := range stats {
		if s.Pct < stackLumpBelowPct {
			otherN += s.Count
			otherPct += s.Pct
		} else {
			kept = append(kept, s)
		}
	}
	if otherN > 0 {
		kept = append(kept, behaviour.MiniStat{
			Key:   "other",
			Label: "Other",
			Count: otherN,
			Pct:   otherPct,
		})
	}
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].Pct != kept[j].Pct {
			return kept[i].Pct > kept[j].Pct
		}
		return kept[i].Key < kept[j].Key
	})
	sumPct := 0.0
	for _, s := range kept {
		sumPct += s.Pct
	}
	var segs []stackSegment
	for _, s := range kept {
		width := s.Pct
		if sumPct > 0 {
			width = s.Pct / sumPct * 100
		}
		segs = append(segs, stackSegment{
			Key:       s.Key,
			Label:     s.Label,
			Pct:       s.Pct,
			Count:     s.Count,
			WidthPct:  width,
			Title:     fmt.Sprintf("%s — %s (%d)", s.Label, behPct(s.Pct), s.Count),
			ShowLabel: width >= stackLabelMinPct,
		})
	}
	return segs
}

func stackAriaLabel(rowLabel string, segs []stackSegment) string {
	if len(segs) == 0 {
		return rowLabel
	}
	parts := make([]string, 0, len(segs))
	for _, s := range segs {
		parts = append(parts, fmt.Sprintf("%s %s", s.Label, behPct(s.Pct)))
	}
	return rowLabel + ": " + strings.Join(parts, ", ")
}

func behStackLegend(blocks []triggerBlockData) []legendItem {
	present := map[string]string{}
	for _, b := range blocks {
		for _, s := range b.Segments {
			present[s.Key] = s.Label
		}
	}
	var out []legendItem
	for _, k := range driverLegendOrder {
		if lbl, ok := present[k]; ok {
			out = append(out, legendItem{Key: k, Label: lbl})
		}
	}
	var rest []string
	for k := range present {
		if !legendKeyOrdered(k) {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		out = append(out, legendItem{Key: k, Label: present[k]})
	}
	return out
}

func legendKeyOrdered(k string) bool {
	for _, o := range driverLegendOrder {
		if o == k {
			return true
		}
	}
	return false
}

func behStackSegWidth(pct float64) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return fmt.Sprintf("width:%.2f%%", pct)
}

func behDriverSegClass(key string) string {
	if key == "" {
		return "beh-stack-seg beh-driver-fill--default"
	}
	return "beh-stack-seg beh-driver-fill--" + key
}

func findTriggerRow(rows []behaviour.TriggerRow, key string) (behaviour.TriggerRow, bool) {
	for _, r := range rows {
		if r.Key == key {
			return r, true
		}
	}
	return behaviour.TriggerRow{}, false
}

func miniPct(row behaviour.TriggerRow, key string) float64 {
	for _, st := range triggerRowShares(row) {
		if st.Key == key {
			return st.Pct
		}
	}
	return 0
}

func miniLabel(rows []behaviour.TriggerRow, key string) string {
	for _, r := range rows {
		for _, st := range triggerRowShares(r) {
			if st.Key == key {
				if st.Label != "" {
					return st.Label
				}
				break
			}
		}
	}
	if key == "other" {
		return "Other"
	}
	return behaviour.WhyLabel(key)
}

func triggerRowsEligible(rows []behaviour.TriggerRow) []behaviour.TriggerRow {
	var out []behaviour.TriggerRow
	for _, r := range rows {
		if r.Count >= triggerMinSample {
			out = append(out, r)
		}
	}
	return out
}

func driverKeysFromRows(rows []behaviour.TriggerRow) map[string]struct{} {
	keys := map[string]struct{}{}
	for _, r := range rows {
		for _, st := range triggerRowShares(r) {
			keys[st.Key] = struct{}{}
		}
	}
	return keys
}

func behDeltaPP(v float64) string {
	if v > 0 {
		return fmt.Sprintf("+%.0fpp", v)
	}
	if v < 0 {
		return fmt.Sprintf("%.0fpp", v)
	}
	return "±0pp"
}

func behFailureTakeaway(rows []behaviour.TriggerRow) string {
	failed, fOk := findTriggerRow(rows, "failed")
	clean, cOk := findTriggerRow(rows, "clean")
	if !fOk || !cOk || len(triggerRowShares(failed)) == 0 {
		return ""
	}
	keys := driverKeysFromRows([]behaviour.TriggerRow{failed, clean})
	bestKey := ""
	bestDelta := -100.0
	for k := range keys {
		if k == "other" {
			continue
		}
		d := miniPct(failed, k) - miniPct(clean, k)
		if d > bestDelta {
			bestDelta = d
			bestKey = k
		}
	}
	if bestKey == "" || bestDelta < 2 {
		return ""
	}
	riseLabel := miniLabel([]behaviour.TriggerRow{failed, clean}, bestKey)
	rtaShift := miniPct(failed, "ready_to_advance") - miniPct(clean, "ready_to_advance")
	msg := fmt.Sprintf("After a failed tool call, %s rises %s vs. clean steps", riseLabel, behDeltaPP(bestDelta))
	if math.Abs(rtaShift) < 3 {
		if bestKey == "distrust_or_error" {
			msg += " — failures make you more sceptical, not slower to proceed."
		} else {
			msg += ", while Ready to advance barely moves."
		}
	} else if rtaShift >= 3 {
		msg += fmt.Sprintf(", and Ready to advance also rises %s.", behDeltaPP(rtaShift))
	} else {
		msg += fmt.Sprintf(", while Ready to advance falls %s.", behDeltaPP(rtaShift))
	}
	return msg
}

func behIntentTakeaway(rows []behaviour.TriggerRow) string {
	priority := []string{"build", "verify", "research", "debug", "ship", "plan"}
	var parts []string
	for _, key := range priority {
		row, ok := findTriggerRow(rows, key)
		if !ok || row.Count < triggerMinSample {
			continue
		}
		shares := append([]behaviour.MiniStat(nil), triggerRowShares(row)...)
		if len(shares) == 0 {
			continue
		}
		sort.Slice(shares, func(i, j int) bool {
			if shares[i].Pct != shares[j].Pct {
				return shares[i].Pct > shares[j].Pct
			}
			return shares[i].Key < shares[j].Key
		})
		parts = append(parts, intentTakeawayPhrase(row.Label, shares[0]))
		if len(parts) >= 3 {
			break
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "; ") + "."
}

func intentTakeawayPhrase(workLabel string, top behaviour.MiniStat) string {
	switch top.Key {
	case "distrust_or_error":
		return fmt.Sprintf("%s is when Distrust or error peaks (%s)", workLabel, behPct(top.Pct))
	case "ready_to_advance":
		return fmt.Sprintf("%s is mostly Ready to advance (%s)", workLabel, behPct(top.Pct))
	case "needs_research":
		return fmt.Sprintf("%s leans Needs more research (%s)", workLabel, behPct(top.Pct))
	case "different_pov":
		return fmt.Sprintf("%s often reflects a different point of view (%s)", workLabel, behPct(top.Pct))
	default:
		return fmt.Sprintf("%s is led by %s (%s)", workLabel, top.Label, behPct(top.Pct))
	}
}

func behToolTakeaway(rows []behaviour.TriggerRow) string {
	eligible := triggerRowsEligible(rows)
	if len(eligible) < 2 {
		return ""
	}
	keys := driverKeysFromRows(eligible)
	bestSpread := 0.0
	var bestKey string
	var highAgent, lowAgent string
	var highPct, lowPct float64
	for k := range keys {
		if k == "other" {
			continue
		}
		minP, maxP := 100.0, -1.0
		var minL, maxL string
		for _, r := range eligible {
			p := miniPct(r, k)
			if p > maxP {
				maxP = p
				maxL = r.Label
			}
			if p < minP {
				minP = p
				minL = r.Label
			}
		}
		spread := maxP - minP
		if spread > bestSpread {
			bestSpread = spread
			bestKey = k
			highAgent, lowAgent = maxL, minL
			highPct, lowPct = maxP, minP
		}
	}
	if bestKey == "" {
		return ""
	}
	driver := miniLabel(eligible, bestKey)
	if bestSpread < 3 {
		return fmt.Sprintf("With enough data (%d agents), driver mixes look similar — nothing differs by more than 3 points.", len(eligible))
	}
	return fmt.Sprintf("%s leans %s more than %s (%s vs %s).", highAgent, driver, lowAgent, behPct(highPct), behPct(lowPct))
}

func behChainsTakeaway(chains []behaviour.ChainRow) string {
	bestPct := 0.0
	var best behaviour.ChainRow
	found := false
	for _, ch := range chains {
		if ch.Count < triggerMinSample {
			continue
		}
		for _, nxt := range chainRowShares(ch) {
			if nxt.Key == ch.From && nxt.Pct > bestPct {
				bestPct = nxt.Pct
				best = ch
				found = true
			}
		}
	}
	if !found || bestPct < 15 {
		for _, ch := range chains {
			if ch.Count < triggerMinSample {
				continue
			}
			shares := chainRowShares(ch)
			if len(shares) == 0 {
				continue
			}
			sort.Slice(shares, func(i, j int) bool { return shares[i].Pct > shares[j].Pct })
			top := shares[0]
			return fmt.Sprintf("After %s, your next driver is most often %s (%s, n=%d).", ch.FromLabel, top.Label, behPct(top.Pct), ch.Count)
		}
		return ""
	}
	return fmt.Sprintf("After %s, you stay on %s about %s of the time in the same session (n=%d).", best.FromLabel, best.FromLabel, behPct(bestPct), best.Count)
}