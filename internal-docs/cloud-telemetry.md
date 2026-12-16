# OpenTelemetry from coding agents

## What shipped

The daemon receives OpenTelemetry log exports at `POST /api/v1/otlp/v1/logs` (OTLP/HTTP, protobuf or JSON, gzip or not). Claude Code is the first agent it understands. For each session it stores who ran it (`sessions.human_id` from `user.account_id`, plus email, account UUID and organization), where it ran (`app.entrypoint`, `terminal.type`, `anthropic.provider`, plan and seat type, the cloud session id), and what it cost (cost in micro-dollars, input, output and cache tokens, API requests and errors, rejected tool calls). The session page shows who ran it, where it started, its cost and its tokens. The Cloud page's environment block and self-hosted prompt set the exporter variables, and its check step says when telemetry last arrived.

`/api/v1/otlp/v1/metrics` and `/v1/traces` answer 200 and drop the body.

## Why

Claude Code's hook input has no user identity, so a chat posted by `selfship-bridge --cloud` could not say who ran it (selfship-ai/selfship#11). Claude Code's OpenTelemetry events carry the signed-in account on every event. The bridge runs once per hook and exits, so it cannot receive pushed telemetry; the daemon is always listening and already has a key-guarded route reachable through the tunnel.

## Impact

- Users: three more facts on a session page when telemetry is on. Six more lines in the Cloud page's environment block and the self-hosted prompt. Nothing changes for agents that do not send telemetry.
- Systems: migration 20 adds telemetry columns to `sessions` and two tables, `session_telemetry_pending` and `telemetry_seen`. `UpsertSession` now runs in a transaction. `scripts/tailscale-ingest.sh` publishes `/api/v1/otlp` next to `/api/v1/ingest`. New dependency: `go.opentelemetry.io/proto/otlp` (message types only; the collector service packages and gRPC are not imported).
- Adjacent features: hook, bridge and extractor writes are unchanged. Hook-provided `human_id` is never overwritten.

## How it works

Three layers, so another agent can be added without touching transport or storage:

1. **Transport** (`pkg/telemetry/otlp.go`) decodes an `ExportLogsServiceRequest` into generic `Record`s: resource attributes, scope, time, body, attributes. It knows no agent.
2. **Providers** (`pkg/telemetry/providers/<name>`) implement `telemetry.Provider`: `Name()` is the `pkg/extract` tool name, `Match()` claims records by resource or scope, `Map()` turns a record into `Observation`s. Providers register from `init`, and `providers/all` imports them. A provider reads only the attributes it names, so prompt, response and tool input attributes never reach storage, even when an exporter sends them unredacted.
3. **Shared model** (`pkg/telemetry/model.go`): `Identity`, `APICall`, `ToolDecision`, `ToolResult`, keyed by `JoinKeys` (tool, session id, cloud session id, prompt id, tool call id). `telemetry.Events` turns observations into `storage.TelemetryEvent` rows.

Storage (`pkg/storage/telemetry.go`):

- `ApplyTelemetry` merges events in one transaction. Identity fields replace stored ones when not empty; `human_id` is filled only while empty. Counters add.
- Every event that adds to a counter carries a dedupe key; the Claude Code provider uses event name, `event.sequence` and `event.timestamp` (the sequence restarts when a session is resumed in a new process). A key already in `telemetry_seen` adds nothing, so an exporter retry is not counted twice.
- Telemetry for a session with no row yet goes to `session_telemetry_pending`. `UpsertSession` moves it onto the row in the same transaction. Telemetry never creates a session row, so sync, skill discovery and the Cloud check only see sessions a hook or bridge stored.
- Dedupe keys and unclaimed pending rows older than seven days are deleted on each apply.

A Slack session (`app.entrypoint=claude-in-slack`) runs under the organization's shared identity, so its account and email are not stored. A session with no account attributes (API key, Bedrock, Vertex) stores where it ran and what it cost, with no person.

## How to operate

- Claude Code needs `CLAUDE_CODE_ENABLE_TELEMETRY=1`, `OTEL_LOGS_EXPORTER=otlp`, `OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf` (or `http/json`), `OTEL_EXPORTER_OTLP_ENDPOINT=<origin>/api/v1/otlp`, and `OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer <ingest key>`. `OTEL_LOGS_EXPORT_INTERVAL=1000` sends the last events before an idle cloud VM suspends. Leave `OTEL_LOG_USER_PROMPTS` and `OTEL_LOG_ASSISTANT_RESPONSES` off: the bridge already sends the transcript. Metrics are not needed; events carry cost and tokens.
- Locally, `selfship init` asks (and `selfship start` asks once for users who ran init before; both only at a terminal, a no is saved as `~/.selfship/sship-oss/claude_telemetry_declined` until a later yes), then writes the variables (endpoint `http://127.0.0.1:45117/api/v1/otlp`, same key) into the `env` block of `~/.claude/settings.json` (`internal/init/telemetry.go`). Claude Code applies that block in the CLI, the desktop app's Code tab (`CLAUDE_CODE_ENTRYPOINT=claude-desktop`) and the IDE extensions; a shell export would reach only the CLI. Init skips when that file or the OS managed settings file already names another exporter, endpoint, headers or turns telemetry off. It tightens the file to owner-only because the key is in it. `selfship ingest-key --rotate` rewrites the header; uninstall removes the entries only while the endpoint is Selfship's. The daemon's own evaluation calls to `claude` set `CLAUDE_CODE_ENABLE_TELEMETRY=0` in their `--settings`, which wins over the user's file, so they send none.
- With no ingest key saved the route answers 403; a wrong key gets 401; an unsupported `Content-Type` gets 415; a storage failure gets 503 so the exporter retries.
- The daemon logs `otlp: telemetry stored` and `otlp: records dropped` at debug level. `cloud_setup.json` keeps `last_telemetry`, rewritten at most once a minute per session.

## Limits and follow-ups

- Only Claude Code has a provider. Codex and Gemini CLI export comparable events and would each be one package under `providers/`.
- `ccr.session.id` and `app.entrypoint` are mapped from Claude Code's documentation but have not yet been seen in a capture from a claude.ai/code session. A capture through the published tunnel should confirm them, and check that `ccr.session.id` stays the same across `/clear`.
- Identity is not sent to the hosted service.
