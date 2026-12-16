package webserver

import (
	"context"
	"html"
	"io"
	"strings"
	"time"

	"github.com/a-h/templ"
)

// Times in the UI are rendered as <time datetime="…"> elements. The server
// writes its own rendering as a fallback, and app.js rewrites each one in the
// browser's time zone and names that zone. The daemon runs as a boot service,
// whose zone need not be the person's (systemd services often run in UTC).

// Time styles understood by app.js.
const (
	timeStyleShort = ""      // Jan 2, 15:04 (with the year when it is not this year)
	timeStyleClock = "clock" // 15:04 today, otherwise as short
	timeStyleFull  = "full"  // 2 Jan 2006, 15:04:05
)

// stamp is one moment shown in the viewer's time zone.
type stamp struct {
	// At is the moment in RFC 3339, or "" when only Text is known.
	At string
	// Text is the server's rendering, shown until app.js rewrites it.
	Text  string
	Style string
}

func (s stamp) IsZero() bool { return s.Text == "" }

func (s stamp) String() string { return s.Text }

func stampOf(t time.Time, style string) stamp {
	if t.IsZero() {
		return stamp{}
	}
	return stamp{At: t.UTC().Format(time.RFC3339), Text: serverTimeText(t, style), Style: style}
}

// stampRaw parses a stored RFC 3339 timestamp. A value that does not parse
// is shown as it is.
func stampRaw(raw, style string) stamp {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return stamp{}
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return stamp{Text: raw}
	}
	return stampOf(t, style)
}

func serverTimeText(t time.Time, style string) string {
	local := t.Local()
	switch style {
	case timeStyleFull:
		return local.Format("2 Jan 2006, 15:04:05")
	case timeStyleClock:
		if y, m, d := time.Now().Date(); local.Year() == y && local.Month() == m && local.Day() == d {
			return local.Format("15:04")
		}
	}
	if local.Year() != time.Now().Year() {
		return local.Format("Jan 2 2006, 15:04")
	}
	return local.Format("Jan 2, 15:04")
}

// stampedText is a sentence with one time in it, such as "The last run
// finished at 14:05.".
type stampedText struct {
	Before string
	At     stamp
	After  string
}

func (m stampedText) IsZero() bool { return m.Before == "" && m.At.IsZero() && m.After == "" }

func (m stampedText) String() string { return m.Before + m.At.Text + m.After }

func plainText(s string) stampedText { return stampedText{Before: s} }

// timeToken marks a time inside plain text, such as an <option> label, as
// {RFC 3339} for app.js to rewrite. Without a moment it is the text alone.
func timeToken(s stamp) string {
	if s.At == "" {
		return s.Text
	}
	return "{" + s.At + "}"
}

// localTime renders s as a <time> element app.js rewrites in the viewer's
// time zone. It is written in Go, not templ, so no whitespace lands between
// the time and the text around it.
func localTime(s stamp) templ.Component {
	return stampedLine(stampedText{At: s})
}

// stampedLine renders m with its time as a <time> element.
func stampedLine(m stampedText) templ.Component {
	return templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		var b strings.Builder
		b.WriteString(html.EscapeString(m.Before))
		if m.At.At != "" {
			b.WriteString(`<time class="local-time" datetime="`)
			b.WriteString(html.EscapeString(m.At.At))
			b.WriteString(`"`)
			if m.At.Style != "" {
				b.WriteString(` data-time-style="`)
				b.WriteString(html.EscapeString(m.At.Style))
				b.WriteString(`"`)
			}
			b.WriteString(`>`)
			b.WriteString(html.EscapeString(m.At.Text))
			b.WriteString(`</time>`)
		} else {
			b.WriteString(html.EscapeString(m.At.Text))
		}
		b.WriteString(html.EscapeString(m.After))
		_, err := io.WriteString(w, b.String())
		return err
	})
}
