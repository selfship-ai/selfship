# Behaviour Analysis & `/behaviour` Page

## What shipped

Selfship now analyses how and why a person steers their coding agents across all multi-turn sessions, and presents the results on a dedicated **Behaviour** page (`http://127.0.0.1:45117/behaviour`):

- **Key insights** at the top of the page summarizing the top friction driver, tool-failure impact on distrust, work-type alignment/pushback hotspots, most common workflow, dominant friction loop, and per-agent comparison.
- **Common workflows** showing closed phase paths (a shorter slice is dropped when a one-step extension still covers 70% of its sessions), two-phase loops (`Research ↔ Build`), and whole sessions of 2–6 phases. The top 6 are shown by default, with a **Show all N workflows** toggle. Counts distinguish sessions that pass through a path from sessions that are exactly that path.
- **Decision drivers (`Why you make decisions`)** and **steering moves (`How you steer`)** ranked across all post-agent human turns (`idx > 0`), without restricting to turns where an agent made a closing offer.
- **Triggers & loops** breaking down decision drivers after failed tool calls vs. clean steps, by work type, by coding agent, and by within-session decision chains.

## Why

The earlier `exp/decision-whys` v1 experiment framed decisions only around agent closing offers, which missed ~75% of human turns and produced no predictive lift over chance. Experiment v2 (`internal-docs/decision-paths-and-whys.md`) shifted to offer-free turn-level decision drivers, tripled coverage to 90% of turns, and beat all baselines on pre-reply friction prediction (`0.643` F1 vs. `0.483` Naive Bayes). This change graduates v2 into the daemon and local UI.

## Impact

- **Users:** See a new **Behaviour** item in the sidebar with insights, workflows, decision drivers, and an **Analyse Now** button. Requires a configured decision provider API key (**TypeSafe** or **OpenRouter**) under **Settings → Step labels**; without one, `/behaviour` shows a setup prompt and other features continue unaffected.
- **Systems:**
  - SQLite migration `17` (`pkg/storage/migrate.go`) adds `behaviour_labels` (content-hashed cache), `behaviour_turns`, and `behaviour_runs` (singleton scheduler + precomputed `summary_json`).
  - New public package `pkg/behaviour/` (`types.go`, `analyse.go`, `runner.go`) runs as a background loop in `internal/app/app.go`.
  - New routes `GET /behaviour` and `POST /behaviour/analyse` in `internal/webserver/server.go`.
- **Adjacent features:**
  - `selfship sync` and `selfship sync --rebuild` (`cmd/selfship/main.go`) now queue a behaviour pass alongside skill discovery.
  - `selfship analyse`, `POST /skills/analyse` (`internal/webserver/skills.go`), and every completed skill discovery pass (`pkg/skills/runner.go` via `SetOnPassComplete`) also trigger a behaviour pass.

## How it works

1. **Scheduling (`pkg/behaviour/runner.go`):** `behaviour.Loop` checks once a minute, on startup, and on `behaviour.Wake()`. A pass runs when `requested = 1`, on first-ever run (`last_success_at == "" && finished_at == ""`), or 6 hours after `finished_at`. Failed or unconfigured runs record `finished_at` so the loop backs off for 6 hours instead of retrying every minute; an explicit request overrides the wait. Context cancellation writes `status = 'canceled'` and `finished_at` so the UI never sticks on "Running".
2. **Extraction & Labelling (`pkg/behaviour/analyse.go`):** Reads all spoken + tool messages via `storage.Store.AllActivityForBehaviour()`, groups into canonical steps with `skills.Group` and `skills.Steps`, and runs two parallel cached stages (12 workers, secrets redacted, cache key `sha256(instr + "\x00" + state)` in `behaviour_labels`):
   - Stage 1: `beh_intent` (10 work types) on every user turn + `beh_dtype` (8 steering moves) on every post-agent turn (`idx > 0`).
   - Stage 2: `beh_why` (9 generic decision drivers) on every substantive turn (`dtype != "none"`).
   - Auth/billing errors (`401`, `402`, `403`) abort the pass immediately and record `status = 'error'`.
3. **Aggregation & Serving (`internal/webserver/behaviour.go`, `behaviour.templ`, `uiassets/behaviour.js`):** `buildSummary` computes insights, mines workflows from collapsed phase sequences (consecutive repeats merged, `continue` dropped, paths of length 2–6), keeps a path only when no one-step extension covers ≥70% of its sessions, folds two-phase oscillations into one loop, and keeps whole-session paths that the closed-path rule would otherwise hide. Trigger and chain breakdowns are stored in the same `behaviour_runs.summary_json` snapshot. `/behaviour` reads that single row, renders the top 6 workflows with a client-side expand toggle, and polls every 3s while running/queued (wrapped in an IIFE so HTMX `hx-boost` navigation cleanly tears down timers).

## How to operate

- **Configure:** Open `http://127.0.0.1:45117/settings#settings-labels`, choose **TypeSafe** (`jev-1.14.0`) or **OpenRouter** (`typesafe/jev-1.14`), and save an API key. Environment overrides (`DIRECTION_PROVIDER`, `TYPESAFE_API_KEY`, `OPENROUTER_API_KEY`) also apply.
- **Trigger manually:** Press **Analyse Now** on `/behaviour` (or `/skills`), or run `selfship analyse` / `selfship sync`.
- **Disable:** Leave both provider key files unset (and env vars unset); the loop records `unconfigured` and makes no external calls.
- **Verify:** `make test` covers `pkg/behaviour` (analysis, workflow mining, cache reuse, error backoff, cancellation) and `internal/webserver` (`GET /behaviour`, workflow toggle, `POST /behaviour/analyse`).
- **Watch for:** `401`/`402`/`403` errors from TypeSafe or OpenRouter surface as a red banner on `/behaviour` and a `behaviour analysis failed` warning in `selfship.log`.

## Limits and follow-ups

- Labels are produced by Jev (`jev-1.14.0` / `typesafe/jev-1.14`) and have not yet been benchmarked against a 100–200 turn hand-labelled validation set.
- `behaviour_labels` caches by content hash; changing prompt wording invalidates only the affected question automatically because instructions are included in the hash.
- Future work: extract concrete repo/person preferences from `different_pov`, `risk_or_safety`, and `scope_or_focus` turns and surface them alongside skills.
