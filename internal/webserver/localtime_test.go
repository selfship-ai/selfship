package webserver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/pkg/storage"
)

func renderString(t *testing.T, m stampedText) string {
	t.Helper()
	var b strings.Builder
	if err := stampedLine(m).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestStampRawNormalizesToUTC(t *testing.T) {
	for raw, want := range map[string]string{
		"2026-02-01T15:04:00Z":      "2026-02-01T15:04:00Z",
		"2026-12-15T18:50:24.179Z":  "2026-12-15T18:50:24Z",
		"2026-02-01T20:34:00+05:30": "2026-02-01T15:04:00Z",
		"  2026-02-01T15:04:00Z \n": "2026-02-01T15:04:00Z",
	} {
		if got := stampRaw(raw, timeStyleShort).At; got != want {
			t.Errorf("stampRaw(%q).At = %q, want %q", raw, got, want)
		}
	}
}

func TestStampRawKeepsWhatItCannotParse(t *testing.T) {
	if s := stampRaw("", timeStyleShort); !s.IsZero() || s.At != "" {
		t.Fatalf("empty raw = %+v, want zero", s)
	}
	// A zoneless time is shown as stored, never handed to the browser to
	// reinterpret as its own local time.
	s := stampRaw("2026-02-01 15:04:00", timeStyleShort)
	if s.At != "" || s.Text != "2026-02-01 15:04:00" {
		t.Fatalf("zoneless raw = %+v", s)
	}
	if got := renderString(t, stampedText{At: s}); got != "2026-02-01 15:04:00" {
		t.Fatalf("zoneless render = %q, want plain text", got)
	}
}

func TestStampedLineRendersTimeElement(t *testing.T) {
	at := time.Date(2026, 2, 1, 15, 4, 0, 0, time.UTC)
	got := renderString(t, stampedText{Before: "a <b> ", At: stampOf(at, timeStyleClock), After: " & c"})
	want := `a &lt;b&gt; <time class="local-time" datetime="2026-02-01T15:04:00Z" data-time-style="clock">` +
		serverTimeText(at, timeStyleClock) + `</time> &amp; c`
	if got != want {
		t.Fatalf("render =\n%s\nwant\n%s", got, want)
	}
	if got := renderString(t, stampedText{At: stampOf(at, timeStyleShort)}); strings.Contains(got, "data-time-style") {
		t.Fatalf("short style should omit data-time-style: %s", got)
	}
}

func TestTimeToken(t *testing.T) {
	at := stampOf(time.Date(2026, 2, 1, 15, 4, 0, 0, time.UTC), timeStyleShort)
	if got := timeToken(at); got != "{2026-02-01T15:04:00Z}" {
		t.Fatalf("timeToken = %q", got)
	}
	if got := timeToken(stamp{Text: "unknown"}); got != "unknown" {
		t.Fatalf("timeToken without a moment = %q", got)
	}
}

func TestLastSkillResultWithoutTime(t *testing.T) {
	got := lastSkillResult(storage.SkillRun{Status: "ok"}, "")
	if got.String() != "The last run finished." || !got.At.IsZero() {
		t.Fatalf("ok without time = %+v", got)
	}
	got = lastSkillResult(storage.SkillRun{Status: "error", Error: "boom"}, "")
	if got.String() != "The last run failed (time not recorded): boom" {
		t.Fatalf("error without time = %q", got.String())
	}
	if got := lastSkillResult(storage.SkillRun{Status: "error", Error: "blocked"}, "blocked"); !got.IsZero() {
		t.Fatalf("blocked error = %+v, want zero", got)
	}
}

func TestAutoAlignCycleOptionMarksTimes(t *testing.T) {
	archived := buildAutoAlignCycleOption(storage.AutoAlignCycle{
		ID: 3, StartedAt: "2026-02-01T15:04:00Z", EndedAt: "2026-02-02T15:04:00.5Z", EvaluatedTurns: 7,
	}, false)
	if want := "Cycle #3 · {2026-02-01T15:04:00Z} – {2026-02-02T15:04:00Z} (7 eval)"; archived.OptionLocalLabel != want {
		t.Fatalf("local label = %q, want %q", archived.OptionLocalLabel, want)
	}
	if strings.Contains(archived.OptionLabel, "{") || !strings.Contains(archived.OptionLabel, archived.StartedLabel.Text) {
		t.Fatalf("fallback label = %q", archived.OptionLabel)
	}
	if !archived.NextRunLabel.IsZero() {
		t.Fatalf("archived cycle has a next run: %+v", archived.NextRunLabel)
	}
	active := buildAutoAlignCycleOption(storage.AutoAlignCycle{ID: 4, StartedAt: "2026-02-01T15:04:00Z", IsActive: true}, true)
	if active.NextRunLabel.At == "" {
		t.Fatal("active cycle has no next run time")
	}
	bad := buildAutoAlignCycleOption(storage.AutoAlignCycle{ID: 5, StartedAt: "not a time", IsActive: true}, false)
	if bad.StartedLabel.Text != "not a time" || !bad.NextRunLabel.IsZero() || strings.Contains(bad.OptionLocalLabel, "{") {
		t.Fatalf("unparseable start = %+v", bad)
	}
}
