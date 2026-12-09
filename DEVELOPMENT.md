# Developing Aptsy

This is the developer guide. The user-facing install guide is [README.md](README.md).


Single-binary daemon that ingests AI coding agent chats (Claude Code, Cursor, Codex, Hermes, Goose, OpenHands) and keeps them in a local SQLite database you can browse and query. See [releases](https://github.com/selfship-ai/aptsy/releases) for the current version.

Hooks notify the daemon. Extractors then read each tool's local transcript and store one row per block (`user_text`, `assistant_text`, `thinking`, `tool_call`, `tool_result`, `system`) in SQLite. The same document is in the `payload` column as SQLite JSONB. The spoken rows are `user_text` and `assistant_text`; tool output is kept for inspection and is not treated as something the human said.

The playbook learning pipeline (episodes, signals, reflections, bullets, retrieval, promotion) was removed in migration 7. The evaluation runtime that lets Aptsy call Cursor, Claude Code, Codex, Hermes, Goose, OpenCode, or an OpenAI-compatible endpoint is still configured at `aptsy init` or in the settings page. Cursor needs an API key and Claude Code needs a `claude setup-token` token; both are stored under `~/.aptsy`, not in `config.yml`. The daemon runs them with that key, including when nobody is logged into the desktop.

Runs local services in one process. Release builds (the installer and GitHub releases) require a free account at [aptsy.selfship.ai](https://aptsy.selfship.ai) before `aptsy init` or `aptsy start`. Sign in with `aptsy login`. Capture continues after that even if the token later expires. Builds from source (`make build`, `go build`) do not require an account: `init` and `start` print a notice and continue. GoReleaser turns the requirement on with `-X github.com/selfship-ai/selfship/internal/auth.loginRequired=true`. The hosted MCP for cloud agents is `https://aptsy.selfship.ai/mcp`.

| Service    | Default address      | Purpose                          |
|------------|----------------------|----------------------------------|
| WebServer  | `127.0.0.1:45117`     | Hook ingestion and a local session UI |
| MCP        | `127.0.0.1:45118/mcp` | MCP over streamable HTTP |

## Architecture

Both services run in **one OS process** as goroutines — not subprocesses:

- Shared lifecycle via `context.Context`
- Coordinated shutdown on `SIGINT` / `SIGTERM`
- `errgroup` propagates fatal errors from any service
- In-process `EventBus` in `internal/webserver` for wiring events to other components

```
┌─────────────────────────────────────────┐
│              aptsy (1 process)         │
│  ┌───────────┐ ┌───────────┐            │
│  │ webserver │ │    mcp    │            │
│  │ :45117    │ │ :45118    │            │
│  └───────────┘ └───────────┘            │
└─────────────────────────────────────────┘
```

## Install without the source tree

Releases are built by GitHub Actions when a new `VERSION` reaches `main`. The installer checks the OS and CPU, downloads the matching archive, installs `aptsy` and `aptsy-bridge`, starts the daemon, then configures tools. MCP entries are written after both listeners are healthy.

macOS and Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/selfship-ai/aptsy/main/install.sh | bash
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/selfship-ai/aptsy/main/install.ps1 | iex
```

The installers, `install.sh` and `install.ps1`, live in the public [`selfship-ai/aptsy`](https://github.com/selfship-ai/aptsy) repository. Release archives are published there.

macOS, Linux, and Windows (`amd64` or `arm64`) are supported. Pin a release with `APTSY_VERSION=v0.1.0`. Add `--non-interactive` on macOS and Linux to skip the questions. On Windows, set `APTSY_NONINTERACTIVE=1` in the same PowerShell command. Do not run the installer with sudo; it writes config into your home directory and only asks for sudo when copying `aptsy` into `/usr/local/bin` or registering the boot service. Windows installs `aptsy.exe` to `%USERPROFILE%\.local\bin` and adds that directory to the user PATH.

`aptsy init` writes hook config, then MCP entries once the server is listening. The bridge binary must already be at `~/.aptsy/hooks/aptsy-bridge`. `aptsy start` runs in the background, registers a boot service (systemd on Linux, launchd on macOS), and returns. On Windows it starts a background process for this sign-in. Run `aptsy start` again after the next sign-in. If init ran while the server was down, start writes the MCP entries after the server is healthy. Logs go to `~/Library/Logs/aptsy.log` on macOS, `/var/log/aptsy/aptsy.log` on Linux, and `%LOCALAPPDATA%\aptsy\aptsy.log` on Windows. Stop it with `aptsy stop`. `make dev` runs a local build in the terminal against that same `~/.aptsy` database and restarts it when Go files change. `aptsy start` brings the boot service back.

Remove Aptsy with either command:

macOS and Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/selfship-ai/aptsy/main/install.sh | bash -s -- --uninstall
```

Windows (PowerShell):

```powershell
$env:APTSY_UNINSTALL = '1'; irm https://raw.githubusercontent.com/selfship-ai/aptsy/main/install.ps1 | iex
```

Or, when `aptsy` is already on your PATH: `aptsy uninstall`.

`aptsy uninstall` asks first. The install-script command passes `--yes`. It stops and disables the boot service, takes Aptsy's hook and MCP entries out of the tool configs, and deletes `~/.aptsy`, the log, and the `aptsy` binary.

To upgrade, run the install command again. Existing databases migrate on open. Sessions captured before block storage stay flattened until you re-read them:

```bash
aptsy sync --rebuild
```

That deletes each session's stored messages, then extracts again from the tool's local files. If a tool store is gone, that session is left as it is.

## Quick start (from source)

```bash
# Build
make build

# One-time init: discovers installed tools and installs hooks.
# MCP entries are written once the server is listening, or by start below.
./dist/aptsy init

# Start the daemon. If init ran first, this adds the MCP entries after the server is up.
./dist/aptsy start

# Check health
./dist/aptsy status

# Custom ports
./dist/aptsy start \
  -webserver-addr=127.0.0.1:9000 \
  -mcp-addr=127.0.0.1:9001
```

Environment variables (override defaults, flags take precedence):

| Variable            | Default                          | Description |
|---------------------|----------------------------------|-------------|
| `WEBSERVER_ADDR`    | `127.0.0.1:45117`                 | Webserver listen address |
| `MCP_ADDR`          | `127.0.0.1:45118`                 | MCP listen address |
| `APTSY_DATA_DIR` | `~/.aptsy/ingest_data`  | SQLite data directory |
| `LOG_JSON`          | `false`                          | Structured JSON logs |

## WebServer

```bash
# Health
curl http://127.0.0.1:45117/health

# Ingest a tool hook (Claude Code example)
curl -X POST http://127.0.0.1:45117/webhook/claude_code \
  -H 'Content-Type: application/json' \
  -d '{"session_id":"abc123","hook_event_name":"Stop","cwd":"/project","status":"completed"}'

# Named path event
curl -X POST http://127.0.0.1:45117/webhook/deploy \
  -d '{"env":"prod"}'
```

## MCP (Cursor / Claude Desktop)

`aptsy init` writes MCP server entries into each discovered tool's config after the server is listening. `aptsy start` writes them if init ran first. To add manually:

```json
{
  "mcpServers": {
    "aptsy": {
      "url": "http://127.0.0.1:45118/mcp"
    }
  }
}
```

Built-in tools: `ping`, `echo`, `list_sessions`, `get_messages`.

Set `APTSY_TOKEN` to require that secret on the webserver and MCP. Leave it unset for local-only use.

## Development setup

### Prerequisites

- Go 1.25+
- No CGO required (uses `modernc.org/sqlite`, pure-Go SQLite driver)

### Build

```bash
git clone <repo-url>
cd aptsy
make build       # builds dist/aptsy + dist/aptsy-bridge
make dev         # rebuild and restart on change, using ~/.aptsy
```

`make dev` stops the boot service first, because both would want the same ports and the same database. It listens on `http://127.0.0.1:45117`, reads `~/.aptsy/config.yml`, and rewrites `dist/aptsy` plus `~/.aptsy/hooks/aptsy-bridge` after each successful build. Leave it running while you edit. Ctrl-C stops it. The boot service stays off until `aptsy start`.

### First-time setup

```bash
# 1. Run init (discovers tools, installs hooks, writes config.yml).
#    MCP entries are written once the server is listening, or by the next start.
./dist/aptsy init

# 2. Install the bridge binary (needed for Cursor, Codex, Hermes, Goose, OpenHands hooks)
cp dist/aptsy-bridge ~/.aptsy/hooks/aptsy-bridge
chmod +x ~/.aptsy/hooks/aptsy-bridge

# 3. Start the daemon
make run
# or: ./dist/aptsy start

# 4. Verify
./dist/aptsy status
```

Config is written to `~/.aptsy/config.yml`. SQLite data at `~/.aptsy/ingest_data/aptsy.db`.

### Running on custom ports (dev)

```bash
./dist/aptsy start \
  -webserver-addr=127.0.0.1:9000 \
  -mcp-addr=127.0.0.1:9001 \
  -data-dir /tmp/aptsy-dev
```

### Tests

```bash
make test        # go test ./...
make tidy        # go mod tidy
make clean       # rm -rf dist
```

### Uninstall

`aptsy uninstall` removes the boot service, Aptsy hook and MCP entries, `~/.aptsy`, the log file, and the `aptsy` binary. It asks for confirmation unless `--yes` is passed. The public installer runs that command.

macOS and Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/selfship-ai/aptsy/main/install.sh | bash -s -- --uninstall
```

Windows (PowerShell):

```powershell
$env:APTSY_UNINSTALL = '1'; irm https://raw.githubusercontent.com/selfship-ai/aptsy/main/install.ps1 | iex
```

Hook files for other tools are edited in place. Entries that mention `aptsy-bridge`, the Claude Code webhook, or the `aptsy` MCP server are removed. The rest of those configs stay.

## Versioning

Version is managed via the `VERSION` file in the repo root .

- **Dev builds** (no git tag): `0.1.0-g<commit>[-dirty]`
- **Tag builds**: `git tag v0.1.0` → clean version `0.1.0`
- **CI release**: every push to `main` runs the tests and builds every OS/arch target. If `selfship-ai/aptsy` has no release for `v<VERSION>` yet, GoReleaser publishes one there and the commit is tagged `v<VERSION>` here. Otherwise the run stops after the build.

Release workflow: bump `VERSION` in a pull request and merge it.

```bash
echo "0.4.0" > VERSION
git add VERSION && git commit -m "release: v0.4.0"
```

Pull requests run the same tests and the same cross-platform build, without publishing. Each build's archives are kept as a workflow artifact for 14 days. To retry a failed release, run the Release workflow on `main` from the Actions tab.

## Distribution

### GitHub Releases

1. Bump `VERSION` and merge it to `main` (see above). Do not push `v*` tags by hand.
2. The Release workflow runs GoReleaser and publishes `aptsy` plus `aptsy-bridge` for linux/darwin/windows (amd64 + arm64) to [selfship-ai/aptsy releases](https://github.com/selfship-ai/aptsy/releases). The secret `SS_GH_RELEASE_TOKEN` must be a fine-grained token with Contents read and write on that repository only.

Local snapshot build (needs [GoReleaser](https://goreleaser.com/install/) installed):

```bash
make release-snapshot
ls dist/
```

### Manual cross-compile

```bash
GOOS=linux GOARCH=amd64 make build
```

## Project layout

```
cmd/
  aptsy/             # CLI: init, start, stop, uninstall, status, sync, dev
  aptsy-bridge/     # Cross-platform bridge binary for tool hooks

internal/              # the daemon; not importable by other modules
  app/                 # orchestrates webserver + MCP
  auth/                # aptsy login, credentials
  config/              # flags + env + config.yml
  webserver/           # hook ingestion, raw events, spool replay, local UI
  mcp/                 # session and message inspect
  evaluation/          # evaluation runtime: ACP agents or an OpenAI-compatible endpoint
  init/                # tool discovery, hook + MCP install and uninstall
  version/             # ldflags version info

pkg/                   # importable by other modules, including the hosted service
  storage/             # SQLite migrations, sessions, messages (JSONB blocks), raw events
  extract/             # Claude Code, Cursor, Codex, Hermes, Goose, OpenHands
  inference/           # OpenAI-compatible client, CLI and ACP transports
  skills/              # skill discovery over stored chats
  cloudingest/         # hook body to hosted ingest body (bridge --cloud)
  hermes/              # Hermes state.db reader
  sync/cursor/         # Cursor bubble and transcript readers
```

## Extending

- **Add a tool extractor**: implement `extract.Extractor` in `pkg/extract/`, register in `GetExtractor()`
- **Add an MCP tool**: register in `internal/mcp/server.go` inside `registerTools()`
- **Wire webserver events**: use `webserver.NewEventBus()` — `Subscribe(event, handler)` and `Publish(ctx, evt)`
