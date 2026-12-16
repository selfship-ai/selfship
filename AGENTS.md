# AGENTS.md — selfship

> Guide for AI agents working in this repository. Read this first.

## What is Selfship?

Selfship (`selfship`) is a **single-binary Go daemon** that runs local services in one OS process:

1. **WebServer** (`127.0.0.1:45117`) — receives local HTTP events (tool hook ingestion)
2. **MCP** (`127.0.0.1:45118/mcp`) — MCP server over streamable HTTP (session and message inspect tools)

Selfship captures agent chats and keeps an evaluation runtime (see Build & Run) that can call an installed agent or an OpenAI-compatible endpoint. The playbook pipeline (episodes, signals, reflections, bullets, credit, retrieval, promotion, and its job queue) was removed in migration 7.

This repository is the open-source local app. The hosted Selfship service lives in a private repository and imports the packages under `pkg/` as a Go module.

## Module & Toolchain

- **Module path:** `github.com/selfship-ai/selfship`
- **Go version:** 1.25.0 (see `go.mod`)
- **No CGO** — uses `modernc.org/sqlite` (pure-Go SQLite driver)
- **Key dependencies:**
  - `github.com/mark3labs/mcp-go` — MCP streamable HTTP server
  - `github.com/openai/openai-go/v3` — OpenAI-compatible chat for the evaluation runtime
  - `golang.org/x/sync/errgroup` — goroutine lifecycle / coordinated shutdown
  - `modernc.org/sqlite` — ingestion DB + read-only access to Cursor `state.vscdb`

## Repository Layout

```
cmd/
  selfship/main.go           # CLI: init|start|stop|uninstall|status|sync|dev|update|version
  selfship-bridge/main.go    # Hook bridge with spool-on-failure

internal/                   # The daemon. Not importable by other modules.
  app/app.go                # Orchestrator — webserver+MCP
  config/config.go          # Flags + env + config.yml
  webserver/server.go       # Hook ingestion, raw events, spool replay, local UI
  mcp/server.go             # MCP tools (session and message inspect)
  evaluation/               # Evaluation runtime settings: ACP agents, agent CLIs, OpenAI-compatible endpoint
  init/                     # selfship init: hook and MCP setup per agent
  update/                   # Release check, download, verify, swap, rollback

pkg/                        # Public API, also used by the hosted service. Keep changes compatible.
  storage/                  # Migrations, sessions/messages, raw events, watermarks
  extract/                  # Per-tool transcript extractors
  cloudingest/              # Hook body to ingest Body (bridge --cloud, hosted parser)
  telemetry/                # OTLP decode, provider registry, shared telemetry model
    providers/<agent>/      # One package per agent (claudecode); all/ imports every one
  inference/                # OpenAI-compatible, CLI and ACP clients + redaction + lexical similarity
  skills/                   # Skill discovery over stored chats
  behaviour/                # Decision behaviour, workflow mining, and triggers over stored chats
  people/                   # Groups emails and account ids into named people (people: in config.yml)
  hermes/                   # Hermes state.db reader
  sync/cursor/              # Cursor chat extraction library
```

## What is `internal/` and `pkg/`?

In Go, `internal/` is a **language-enforced visibility boundary**: only this module can import it. `pkg/` is importable by other modules, and the hosted Selfship service does import it. Treat exported names in `pkg/` as an API: tag a release when they change, and do not move a package between `internal/` and `pkg/` without checking who imports it.

### `pkg/sync/cursor/` — Cursor Chat Extraction

Reads Cursor IDE chat data from SQLite (`state.vscdb`) and JSONL transcripts. Ingest uses `FetchBubbleBlocks` (prose, thinking, tool call, tool result). `DumpSession` and `FetchMessages` use the same block parser.

### `pkg/extract/` — Canonical blocks

Hooks are triggers. Extractors read each tool's local store and write one `messages` row per block. Every row has a `kind`:

| Kind | Meaning |
|------|---------|
| `user_text` | Human prompt. The only rows treated as a person speaking. |
| `assistant_text` | Spoken assistant prose. |
| `thinking` | Model reasoning. Stored, not a dialogue turn. |
| `tool_call` | Tool invocation. `tool_call_id` pairs it with the result. |
| `tool_result` | Tool output, including results some agents attach to a user line. |
| `system` | System or summary text. |

`kind`, `role`, `text`, `tool_name`, and `tool_call_id` are columns. The same fields, plus `input`, `output`, `is_error`, and `encrypted`, live in `payload` (SQLite `jsonb()`). Read it back with `json(payload)`. Identity is `(tool, session_id, source_message_id)`; a repeat insert does not rewrite an existing row.

What each extractor keeps:

- **Claude Code** — JSONL content blocks (`text`, `thinking`, `tool_use`, `tool_result`) plus subagent files. Bookkeeping lines (snapshots, queue ops, attachments) are skipped.
- **Cursor** — composer bubbles, chiefly `toolFormerData`. The agent JSONL is a fallback only when the composer has no bubble headers. That JSONL has no tool results.
- **Codex** — `response_item` only (`message`, function/custom tool calls, outputs, reasoning). `event_msg` is the same turn echoed for the UI and is skipped. Encrypted reasoning is stored as the text `[encrypted]` with `encrypted` set; the ciphertext is not stored.
- **Hermes** — `state.db` messages: content, `tool_calls`, `tool` role results, and reasoning columns that exist.
- **Goose** — `content_json` blocks (`text`, `thinking`, `toolRequest`, `toolResponse`). Image bytes are not stored.
- **OpenHands** — conversation event files (`ActionEvent`, `MessageEvent`, observations, system and summary events).

Anything that reads the dialogue should count `user_text` and `assistant_text`, not raw rows. A burst of tool blocks cannot hide the last spoken turn, and tool output is not a human correction.

Migration 4 labels older flattened rows with a `kind` and builds `payload`. It does not split them. `selfship sync --rebuild` deletes those messages and extracts again from the tool's local store. It does not invent tool or thinking text that was never stored. Provider-redacted thinking is stored only as the tool recorded it.

## Build & Run

```bash
make build       # builds dist/selfship + dist/selfship-bridge
make run         # build + run the daemon
make test        # go test ./...
make tidy        # go mod tidy
make clean       # rm -rf dist
```

| Flag | Env | Default | Description |
|------|-----|---------|-------------|
| `-webserver-addr` | `WEBSERVER_ADDR` | `127.0.0.1:45117` | WebServer listen address |
| `-mcp-addr` | `MCP_ADDR` | `127.0.0.1:45118` | MCP listen address |
| `-data-dir` | `SELFSHIP_DATA_DIR` | `~/.selfship/sship-oss/ingest_data` | SQLite data dir |
| `-log-json` | `LOG_JSON` | `false` | Structured JSON logs |

The evaluation runtime is chosen at `selfship init` or in the local UI at `http://127.0.0.1:45117/settings` and stored under `evaluation:` in `~/.selfship/sship-oss/config.yml`. A ready runtime is prompted over the Agent Client Protocol when its command speaks ACP (`cursor-agent acp`, `hermes-acp`, `opencode acp`, `goose acp`, and the Claude and Codex ACP adapters). After the session opens, the chosen model is applied with `session/set_config_option` when the runtime lists it, and otherwise with `session/set_model`. Claude Code and Codex fall back to their own CLIs with tools off or a read-only sandbox. Hermes, Goose, and OpenHands fall back to an OpenAI-compatible endpoint when that agent has one configured. Otherwise the user sets a base URL, model, and key, or any other ACP command. The endpoint key is written to `~/.selfship/sship-oss/evaluation_api_key`, not into the yaml and not read from `OPENAI_API_KEY`. Cursor and Claude Code cannot use the desktop login from the system daemon, so Selfship stores a Cursor API key at `~/.selfship/sship-oss/evaluation_cursor_key` (`CURSOR_API_KEY`; a user key, or an Enterprise service account; on macOS also `AGENT_CLI_CREDENTIAL_STORE=file`, because `cursor-agent` otherwise keeps its session in the login keychain, which the daemon cannot open) and a Claude setup token at `~/.selfship/sship-oss/evaluation_claude_key` (`CLAUDE_CODE_OAUTH_TOKEN`, or `ANTHROPIC_API_KEY` when the value starts with `sk-ant-api`). Skill discovery calls the saved runtime. The local daemon uses the saved runtime, and the hosted service configures its own. Codex uses its own `~/.codex/auth.json`; an expired login is reported as "run codex login". A saved model the agent's catalog does not list fails with a pointer to Refresh models, and after a refresh Settings offers only the catalog. Runtime calls set `SELFSHIP_EVALUATION=1` so the hook bridge does not capture them, and ACP calls are not given files, a terminal, or MCP servers.

Also: `SELFSHIP_TOKEN`; `DIRECTION_CLASSIFIER=llm` with `TYPESAFE_API_KEY` (step labels from TypeSafe's Jev, see Skill discovery; they override the Settings choice and key file).

## Architecture Notes

- Services implement `service.Runner` and run under one `errgroup`.
- Capture: hooks → bridge (spool on failure) → durable `raw_events` → atomic messages+watermark. The webserver replays `~/.selfship/sship-oss/spool` into `raw_events` on start and retries events left at `accepted`. A failed ingest is retried at most 7 times, 30 seconds after the first failure and twice as long after each one after that. Then the event is quarantined (`retry limit`). An event whose transcript file does not exist is quarantined at once (`transcript missing`).
- Cloud setup: the local page at `/cloud` (`internal/webserver/cloud_page.go`, `internal-docs/cloud-setup.md`) walks through Claude Code on the web one step at a time: harness, hosting, address, then the setup for that hosting, then a check. It records the step and the last accepted ingest in `~/.selfship/sship-oss/cloud_setup.json`. The page confirms a chat only after `POST /api/v1/ingest` stores a `claude_code` session that arrived after the user started the check.
- Cloud ingest: `POST /api/v1/ingest` (`internal/webserver/cloud_ingest.go`) takes the `cloudingest.Body` that `selfship-bridge --cloud` posts from a machine with no daemon. It is not loopback-only; the bearer key in `~/.selfship/sship-oss/ingest_key` (`internal/ingestkey`, made by `selfship ingest-key`) is the only gate, and with no key the route answers 403. Each post carries the whole session, so a block's seq is its position plus one and stored blocks are left alone. It writes messages without touching the watermark. `sync --rebuild` keeps a session whose transcript is not on this machine. `scripts/tailscale-ingest.sh` publishes only that path and `/api/v1/otlp` with Tailscale Funnel (`--off` removes the rules); never publish the whole webserver, because forwarded requests arrive from loopback and would pass the UI's loopback check.
- Cloud telemetry: `POST /api/v1/otlp/v1/logs` (`internal/webserver/otlp.go`, `internal-docs/cloud-telemetry.md`) receives OpenTelemetry log exports (OTLP/HTTP, protobuf or JSON, gzip) behind the same ingest key; `/v1/metrics` and `/v1/traces` answer 200 and drop the body. `pkg/telemetry` decodes records, a registered `telemetry.Provider` (only `claudecode` today) maps them to the shared model (`Identity`, `APICall`, `ToolDecision`, `ToolResult`), and `storage.ApplyTelemetry` merges them onto `sessions` columns (migration 20): account into `human_id` only while it is empty, identity fields when not empty, counters added once per dedupe key (`telemetry_seen`). Telemetry for a session with no row waits in `session_telemetry_pending` until `UpsertSession` claims it; telemetry never creates a session row. Providers read only the attributes they name, so prompt and response text is never stored from telemetry. Slack sessions (`app.entrypoint=claude-in-slack`) store no person. For local Claude Code (CLI, desktop app, IDE), `selfship init` (and, once, `selfship start` for earlier installs; terminal only, a no is kept in `claude_telemetry_declined`) offers to write the exporter variables into the `env` block of `~/.claude/settings.json` (`internal/init/telemetry.go`): it creates the ingest key, skips when that file or the OS managed settings file already configures another exporter, makes the file owner-only, and `ingest-key --rotate` and uninstall keep it in step.
- Skill discovery (`pkg/skills`): every 6 hours, or when asked, the daemon sends sessions to the saved runtime in batches. A session is split into steps: one person's message and everything the agent did until the next one. Each step carries its spoken turns and a compact record of the agent's tool calls (`Ran:` commands, `Edited:` and `Read:` files, other tools, failed calls), read by `storage.ActivityForSkills` and normalized per agent in `pkg/skills/actions.go`. Shell commands are split on `&&`, `;` and pipes, with `VAR=value` prefixes, `bash -lc` wrappers, heredoc bodies, and navigation (`cd`, `ls`, `grep`, `cat`, …) removed. Harness text stored as `user_text` (`<system-reminder>`, `<system_notification>`, `Tool loaded.`, pasted image paths) does not start a step, nor does `[handback-send-enforce]`; Cursor's `<timestamp>…</timestamp>` prefix and Claude Code's "The user sent a new message while you were working:" note are removed first, keeping the person's words after them. Command sequences of 2–4 commands that recur in at least 2 sessions (routine git excluded) go to the prompt as their own section. Each step is labelled by the first line of the person's next message (`pkg/skills/outcome.go`): `corrected` ("no", "wait", "still broken", "revert", …), `success` ("perfect", "works", "ship it", "commit push", …), `neutral`, or `end` for the last step. Correction phrases are looked for only in the first 120 bytes of the line, "wait for …" and "no, it's fine" are not corrections, and a slash command is neutral. When Settings → Step labels is TypeSafe Jev (`labels.classifier: llm` in `config.yml`, key in `~/.selfship/sship-oss/typesafe_key`, mode 0600, checked against TypeSafe on save), or `DIRECTION_CLASSIFIER=llm` and `TYPESAFE_API_KEY` are set (they win), `skills.LabelOutcomes` labels each step of the sessions a pass sends, before they are clipped, with one Jev `choice` call (`pkg/inference/typesafe.go`, `POST https://api.typesafe.ai/v1/systemone`, model `jev-latest`). The call's state is the spoken turns up to and including the person's next message, with no tool calls, secrets redacted, and the oldest turns dropped past 24,000 characters. Calls run 8 at a time with a 30 second limit each. Jev chooses among `corrected`, `success`, `neutral`, and `issue` (a problem that is not about the agent's last work), each described with generic examples; `issue` is stored as `neutral`. A step answered by `[Request interrupted by user` is left to the word lists (corrected) without a call. A failed call or unknown label keeps the word-list label, and each pass logs how many steps each way. The daemon picks the labeller at the start of every pass through `skills.SetLabeller(evaluation.StepLabeller)`, so a Settings change applies to the next pass; without `SetLabeller` (the hosted service), passes read the two environment variables. Labels are derived when the dialogue is built and not stored. When a session is clipped to its size limit, corrected steps and the step after each one (the fix) are kept first. A skill body must have a `## Verification` section (Go drops one that does not) and a `## Failure modes` section drawn from corrected steps. Each proposal stores how many steps of its cited sessions succeeded and were corrected, and the skill card shows them. After `Discover`, `skills.Verify` (same `Input` and `Found`) makes one call per new or changed proposal, at most 5 per pass, all within one 10 minute limit. Each call gets the proposal and its cited sessions, with actions and outcome labels. It returns `keep`, `edit` (with a corrected body) or `drop`, a reason, and the sessions that really show the job. Go removes a proposal on `drop`, on a missing or unknown verdict, or when a call fails. It keeps only confirmed sessions that the proposal cited and that were in the input, removes a proposal left with fewer than 3, and applies an edited body only if it still has a Verification section. A changed proposal that fails keeps its stored row. Unchanged proposals pass without a call. Accepted, ignored and edited proposals are never verified. The verdict and reason (migration 15) and the cited sessions as `<tool> <session_id>` refs (migration 16, `skill_proposals.sessions`, JSON) are stored and the verdict is shown on the card; each pass logs how many it kept, edited and dropped. A batch may name a job it saw once. A reduce step merges batches, and Go keeps a skill only when it cites at least 3 distinct sessions that were sent (`skills.Cited`). The prompt rules out general working style, one-line preferences, routine git, bundles of tasks, and anything an installed skill covers; installed skills are read from the agents' skill folders (`~/.claude/skills`, `~/.cursor/skills`, `~/.codex/skills`, `~/.agents/skills`, `~/.hermes/skills`, and others). One pass adds at most 5 new skills. Each model call has a 10 minute limit. When the prompt version changes, the first pass reviews open proposals against the new bar and deletes the ones that fail (`skill_runs.judged_version`); accepted, ignored, and edited proposals are never touched.
- Updates (`internal/update`): the service checks `releases/latest` on GitHub every `update.interval` (`1h` or `24h`, default `24h`) in `config.yml`, reread every minute. With `update.mode: auto` (the default) it downloads the platform archive, checks it against `checksums.txt`, runs the new binary with `version`, and replaces the running `selfship` (symlinks resolved) and `~/.selfship/sship-oss/hooks/selfship-bridge`, keeping each old file as `.prev`. It then stops the services and `syscall.Exec`s itself, so launchd and systemd see the same process (Windows starts a new process). The install is pending in `~/.selfship/sship-oss/update.json` until the new daemon answers `/health`. A pending version that exits with an error, or starts more than twice without answering, restores the `.prev` files, relaunches the old binary, and is added to `skip`, which the daemon does not install again. `update.mode: off` only records the release for `selfship status` and Settings. `selfship update` installs the latest release whatever the mode says. When the binary's folder is not writable (an older `/usr/local/bin` install), it installs into `~/.selfship/sship-oss/bin` and uses sudo once to replace the old path with a link; then it restarts the boot service. `install.sh` puts the binary in `~/.selfship/sship-oss/bin` and links it from the chosen bin folder. Versions that are not plain `MAJOR.MINOR.PATCH` (`dev`, snapshots) never update. The launchd plist sets `KeepAlive` on unsuccessful exit, matching systemd's `Restart=on-failure`.
- People (`pkg/people`, `internal/config/people.go`): the `people:` list in `config.yml` names people, each with `emails` (matched without case), `account_ids` (matched against `human_id` or `account_uuid`), and `unknown: true` on at most one person to claim sessions that have no email and no account id. `config.LoadPeople` reads it and `people.New` refuses a missing or repeated name, an email or account id under two people, or two people claiming unknown sessions. `Directory.Resolve` tries the session's email first (a `human_id` holding an email counts as one), then the account ids; a session no one claims is its own person, keyed `email:` or `account:`. Settings saves leave the section alone, and `selfship init` copies it into the file it rewrites (an old file that does not parse is kept as `config.yml.bak`). `pkg/behaviour` reads the list through `behaviour.SetPeople` (the daemon passes `config.LoadPeople`, read again every pass and every AutoAlign session; without it each identity is its own person, and a list that does not parse is logged and treated the same way). A session with no identity that no one claims is person `unknown`. See `internal-docs/people.md`.
- Behaviour per person (migration 22): a pass labels every session once (labels stay shared in `behaviour_labels`), stores each turn with its session's person key (`behaviour_turns.person`), and stores the all-people summary in `behaviour_runs` plus one summary per person in `behaviour_people`. Predictions (`PredictFor`, AutoAlign) train on the person's turns once they have `behaviour.MinPersonTurns` (40), otherwise on everyone's; `SampleReplayFor` and the holdout use the person's turns only. AutoAlign rows carry `person`, and `GetAutoAlignStatsFor` / `ListAutoAlignSessionsFor` filter by it; after each pass, rows with no person (written before migration 22) get their session's person. The Behaviour pages take `?person=<key>` (`all` for everyone); with none they show the person with `unknown: true`, or everyone. Links leave the person out when it is that default. `Analyse`, `Predict`, and `SampleReplay` keep their signatures and mean everyone.
- MCP tools: `ping`, `echo`, `list_sessions`, `get_messages`.
- CLI: `selfship init|start|stop|uninstall|status`, `selfship dev`, `selfship sync [--rebuild]`, `selfship analyse`, `selfship ingest-key [--rotate]`, `selfship update [--check]`. `analyse` asks the running daemon to look at chats now. There is no account or sign-in: release builds and builds from source run the same way. `start` installs a boot service (systemd on Linux, launchd on macOS) and returns. `make dev` stops that service and runs a local build in the terminal against `~/.selfship/sship-oss`, restarting when Go files change. `uninstall` removes that service, Selfship's hook and MCP entries, `~/.selfship/sship-oss`, logs, and the binary. Logs are `~/Library/Logs/selfship.log` or `/var/log/selfship/selfship.log`.
- CI/CD: `.github/workflows/ci.yml` runs on pull requests and is the first stage of `.github/workflows/release.yml`, which runs on every push to `main`. Both test, `make build`, and build every GoReleaser target as a snapshot. When `VERSION` names a version this repository has not released, the release job tags `v<VERSION>` and GoReleaser publishes the binaries as this repository's release, using the workflow's `GITHUB_TOKEN`. `install.sh` and `install.ps1` at the repository root download from there.

## Testing

- `pkg/storage` — migrations (including the migration 7 drop), message identity, raw events
- `internal/evaluation` — runtime settings, agent discovery, ACP and endpoint resolution
- `pkg/inference` — redaction + lexical similarity
- `internal/webserver` — hook contracts, spool replay, session UI, settings page
- `pkg/extract` — canonical blocks for Claude Code, Cursor, Codex, Hermes, Goose, OpenHands
- `internal/update` — version order, checksum and version checks, swap and rollback, check interval and mode
- `pkg/skills` — per-agent tool call normalization, command splitting, steps, outcome labels, command sequences, clipping, verification verdicts, and discovery passes
- `pkg/people`, `internal/config` — identity matching, unknown sessions, conflicts, and the `people:` section surviving a Settings save and `selfship init`
- `pkg/behaviour` people, `internal/webserver` behaviour people — per-person summaries and turn keys, the fallback below `MinPersonTurns`, AutoAlign rows and stats per person, the default person and picker on `/behaviour`
- `pkg/behaviour` — offer-free decision type/why labelling, workflow mining, insights, label cache reuse, runner error backoff, and cancellation
- `pkg/telemetry` — OTLP protobuf/JSON/gzip decode, the Claude Code provider against a scrubbed real export (`providers/claudecode/testdata/logs.json`), content never reaching the model; `pkg/storage` telemetry merge order, retries, pending claim, pruning

Run all: `make test`.

## Extending

- **Add an MCP tool:** `internal/mcp/server.go` `registerTools()`.
- **Add a telemetry provider:** add `pkg/telemetry/providers/<agent>` with a type implementing `telemetry.Provider` and `func init() { telemetry.Register(...) }`, and import it from `providers/all`. `Name()` must be the agent's `pkg/extract` tool name so rows join the hook's session. Read only the attributes you need, set `DedupeKey` on anything that adds to a counter, and test against a real export with every identity value replaced.
- **Use the evaluation runtime:** `evaluation.NewClient()` reloads the saved choice when `config.yml` changes. Keep `SELFSHIP_EVALUATION=1` on anything it spawns.

## Conventions

- Logging via `log/slog`. Secrets only via env.
- UI times (`internal-docs/ui-time-zones.md`): render a moment with `stampOf`/`stampRaw` and `localTime` or `stampedLine` (`internal/webserver/localtime.go`), never a formatted string. The page gets a `<time datetime>` in UTC; `uiassets/app.js` shows it in the browser's time zone and names that zone in the sidebar, in table headers, and in each time's tooltip, because the boot service's zone need not be the person's.
- Tool SQLite access is read-only (`?mode=ro`). The Selfship database is read-write WAL with foreign keys.
- Model output is structured JSON; Go validates and applies it.
- Error wrapping with `%w` throughout.
- Files live in `~/.selfship/sship-oss`. `~/.selfship` is shared by Selfship products, each in its own folder. Build paths with `internal/apphome`, and remove `~/.selfship` only when no other product folder is left.
- Selfship was called Aptsy. `internal/init/migrate.go` moves `~/.aptsy` and Aptsy hook and MCP entries onto Selfship names before most commands run, `pkg/storage` adopts `aptsy.db`, `selfship start` removes the Aptsy boot service, and uninstall removes both names. `internal/envname` reads `SELFSHIP_*` with an `APTSY_*` fallback. Hosted-service contracts keep the old names: `aptsy.selfship.ai`, `X-Aptsy-*` headers, `APTSY_INGEST_KEY`, `APTSY_INGEST_URL`.
