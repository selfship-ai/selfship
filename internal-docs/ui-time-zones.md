# Times in the viewer's time zone

## What shipped

Every time the local UI shows is in the time zone of the browser viewing it, and the page says which zone that is. The sidebar reads "Times in Asia/Calcutta (GMT+5:30)". The "When" column on Sessions and the "Updated" column on AutoAlign show the short zone, e.g. "(GMT+5:30)". Hovering a time shows the full date, time and zone. Times are written in the browser's locale, so a US browser sees "Dec 16, 9:24 AM" and a UK one "16 Dec, 09:24". A time from another year includes the year.

Pages covered: Sessions (list, detail, chat bubbles, telemetry time), Skills and Behaviour (running since, last run), AutoAlign (cycle start and end, next rebuild, cycle picker, session table, logged and evaluated times, banners), Settings (update check) and Cloud (telemetry last arrived).

## Why

The server formatted times in its own zone, which is not always the person's. `selfship start` runs the daemon as a boot service, and a systemd service often runs in UTC. That made times hours off with nothing on the page to say so. The browser always knows the viewer's zone.

## Impact

- Users: times may move by their UTC offset compared with before, if the daemon's zone differed from theirs. A zone note appears in the sidebar and in two table headers.
- Systems: rendering only. Storage, migrations, the JSON fields (`when`, plus new `at` fields on the session row and page structs) and the MCP tools are unchanged.
- Adjacent features: the Skills status that polls and htmx-boosted navigation are localized too, through a `MutationObserver`.

## How it works

- `internal/webserver/localtime.go` defines `stamp` (one moment: RFC 3339 in UTC, the server's fallback text, and a style) and `stampedText` (text before, one `stamp`, text after). `stampOf(time.Time, style)` and `stampRaw(string, style)` build a stamp. `stampRaw` keeps a value it cannot parse, or one with no zone, as plain text, so the browser never reads it as its own local time.
- `localTime(stamp)` and `stampedLine(stampedText)` are Go `templ.Component`s, not `.templ` templates, so no whitespace lands between a time and the punctuation after it. They render `<time class="local-time" datetime="…Z" data-time-style="…">fallback</time>`.
- Styles: short (`Jan 2, 15:04`), `clock` (time only when it is today, used for Skills and Behaviour runs), `full` (year and seconds, used on Cloud).
- An `<option>` cannot hold a `<time>`, so the AutoAlign cycle picker carries `data-local-label` with each time written as `{RFC 3339}` (`timeToken`).
- `uiassets/app.js` rewrites each `time[datetime]` with `Intl` and `toLocaleString`, sets the tooltip, fills `data-local-label`, `[data-tz-name]` and `[data-tz-abbr]`, and shows the `[data-tz-note]` sidebar line. It only accepts ISO times that have a zone.

## How to operate

- To add a time to a page, build a `stamp` and render it with `localTime` or `stampedLine`. Do not format a time into a string for the page.
- Check it: open the UI and compare the sidebar zone with the computer's. In Chrome DevTools, Sensors → Location overrides the zone: reload and every time shifts with it.
- Without JavaScript, the page shows the server's rendering and the zone note stays hidden.
- Tests: `internal/webserver/localtime_test.go` (parsing, fallbacks, escaping, the cycle picker), plus markup checks in `ui_test.go` and `skills_test.go`.

## Limits and follow-ups

- On narrow screens the sidebar sits behind the menu, so the zone line is only seen when the menu is open. Tooltips and table headers still name it.
- The zone is the browser's, not a setting. There is no way to pick another zone.
- JSON `when` strings stay in the server's zone. Use the `at` fields for an exact moment.
