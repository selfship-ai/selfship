package webserver

import (
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/pkg/behaviour"
)

func TestBehFailureTakeaway(t *testing.T) {
	rows := []behaviour.TriggerRow{
		{
			Key:   "failed",
			Label: "After a failed tool call",
			Count: 100,
			Shares: []behaviour.MiniStat{
				{Key: "ready_to_advance", Label: "Ready to advance", Pct: 33},
				{Key: "distrust_or_error", Label: "Distrust or error", Pct: 29},
			},
		},
		{
			Key:   "clean",
			Label: "After a clean step",
			Count: 200,
			Shares: []behaviour.MiniStat{
				{Key: "ready_to_advance", Label: "Ready to advance", Pct: 35},
				{Key: "distrust_or_error", Label: "Distrust or error", Pct: 19},
			},
		},
	}
	got := behFailureTakeaway(rows)
	if !strings.Contains(got, "Distrust or error rises +10pp") {
		t.Fatalf("takeaway = %q", got)
	}
	if !strings.Contains(got, "sceptical") {
		t.Fatalf("expected ready-to-advance nuance, got %q", got)
	}
}

func TestBehIntentTakeaway(t *testing.T) {
	rows := []behaviour.TriggerRow{
		{Key: "build", Label: "Build", Count: 50, Shares: []behaviour.MiniStat{{Key: "distrust_or_error", Label: "Distrust or error", Pct: 35}}},
		{Key: "verify", Label: "Verify", Count: 50, Shares: []behaviour.MiniStat{{Key: "ready_to_advance", Label: "Ready to advance", Pct: 46}}},
	}
	got := behIntentTakeaway(rows)
	if !strings.Contains(got, "Build is when Distrust or error peaks") {
		t.Fatalf("got %q", got)
	}
	if !strings.Contains(got, "Verify is mostly Ready to advance") {
		t.Fatalf("got %q", got)
	}
}

func TestSharesToStackLumpsOther(t *testing.T) {
	stats := []behaviour.MiniStat{
		{Key: "ready_to_advance", Label: "Ready to advance", Pct: 50, Count: 50},
		{Key: "unclear", Label: "Unclear", Pct: 2, Count: 2},
		{Key: "priority_shift", Label: "Priority shift", Pct: 1, Count: 1},
	}
	segs := sharesToStack(stats)
	if len(segs) != 2 {
		t.Fatalf("segments = %d", len(segs))
	}
	if segs[1].Key != "other" || segs[1].Pct != 3 {
		t.Fatalf("other segment = %+v", segs[1])
	}
	sum := 0.0
	for _, s := range segs {
		sum += s.WidthPct
	}
	if sum < 99.9 || sum > 100.1 {
		t.Fatalf("width sum = %v", sum)
	}
}

func TestBehToolTakeawaySpread(t *testing.T) {
	rows := []behaviour.TriggerRow{
		{
			Key: "cursor", Label: "Cursor", Count: 100,
			Shares: []behaviour.MiniStat{
				{Key: "ready_to_advance", Pct: 35},
				{Key: "risk_or_safety", Pct: 6},
			},
		},
		{
			Key: "claude", Label: "Claude Code", Count: 100,
			Shares: []behaviour.MiniStat{
				{Key: "ready_to_advance", Pct: 36},
				{Key: "risk_or_safety", Pct: 14},
			},
		},
	}
	got := behToolTakeaway(rows)
	if !strings.Contains(got, "Risk or safety") || !strings.Contains(got, "14%") {
		t.Fatalf("got %q", got)
	}
}