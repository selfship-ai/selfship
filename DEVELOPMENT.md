# Developing Selfship

This is the developer guide. The user-facing install guide is [README.md](README.md).


Single-binary daemon that ingests AI coding agent chats (Claude Code, Cursor, Codex, Hermes, Goose, OpenHands) and keeps them in a local SQLite database you can browse and query. See [releases](https://github.com/selfship-ai/selfship/releases) for the current version.

Hooks notify the daemon. Extractors then read each tool's local transcript and store one row per block (`user_text`, `assistant_text`, `thinking`, `tool_call`, `tool_result`, `system`) in SQLite. The same document is in the `payload` column as SQLite JSONB. The spoken rows are `user_text` and `assistant_text`; tool output is kept for inspection and is not treated as something the human said.

The playbook learning pipeline (episodes, signals, reflections, bullets, retrieval, promotion) was removed in migration 7. The evaluation runtime that lets Selfship call Cursor, Claude Code, Codex, Hermes, Goose, OpenCode, or an OpenAI-compatible endpoint is still configured at `selfship init` or in the settings page. Cursor needs an API key and Claude Code needs a `claude setup-token` token; both are stored under `~/.selfship/sship-oss`, not in `config.yml`. The daemon runs them with that key, including when nobody is logged into the desktop.

Runs local services in one process. Release builds (the installer and GitHub releases) require a free account at [aptsy.selfship.ai](https://aptsy.selfship.ai) before `selfship init` or `selfship start`. Sign in with `selfship login`. Capture continues after that even if the token later expires. Builds from source (`make build`, `go build`) do not require an account: `init` and `start` print a notice and continue. GoReleaser turns the requirement on with `-X github.com/selfship-ai/selfship/internal/auth.loginRequired=true`. The hosted MCP for cloud agents is `https://aptsy.selfship.ai/mcp`.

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
│              selfship (1 process)         │
│  ┌───────────┐ ┌───────────┐            │
│  │ webserver │ │    mcp    │            │
│  │ :45117    │ │ :45118    │            │
│  └───────────┘ └───────────┘            │
└─────────────────────────────────────────┘
```

## Install without the source tree

Releases are built by GitHub Actions when a new `VERSION` reaches `main`. The installer checks the OS and CPU, downloads the matching archive, installs `selfship` and `selfship-bridge`, starts the daemon, then configures tools. MCP entries are written after both listeners are healthy.

macOS and Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/selfship-ai/selfship/main/install.sh | bash
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/selfship-ai/selfship/main/install.ps1 | iex
```

The installers, `install.sh` and `install.ps1`, live at the root of this repository, and release archives are published to its releases. Anonymous installs need the repository to be public.

macOS, Linux, and Windows (`amd64` or `arm64`) are supported. Pin a release with `SELFSHIP_VERSION=v0.1.0`. Add `--non-interactive` on macOS and Linux to skip the questions. On Windows, set `SELFSHIP_NONINTERACTIVE=1` in the same PowerShell command. Do not run the installer with sudo; it writes config into your home directory and only asks for sudo when copying `selfship` into `/usr/local/bin` or registering the boot service. Windows installs `selfship.exe` to `%USERPROFILE%\.local\bin` and adds that directory to the user PATH.

`selfship init` writes hook config, then MCP entries once the server is listening. The bridge binary must already be at `~/.selfship/sship-oss/hooks/selfship-bridge`. `selfship start` runs in the background, registers a boot service (systemd on Linux, launchd on macOS), and returns. On Windows it starts a background process for this sign-in. Run `selfship start` again after the next sign-in. If init ran while the server was down, start writes the MCP entries after the server is healthy. Logs go to `~/Library/Logs/selfship.log` on macOS, `/var/log/selfship/selfship.log` on Linux, and `%LOCALAPPDATA%\selfship\selfship.log` on Windows. Stop it with `selfship stop`. `make dev` runs a local build in the terminal against that same `~/.selfship/sship-oss` database and restarts it when Go files change. `selfship start` brings the boot service back.

Remove Selfship with either command:

macOS and Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/selfship-ai/selfship/main/install.sh | bash -s -- --uninstall
```

Windows (PowerShell):

```powershell
$env:SELFSHIP_UNINSTALL = '1'; irm https://raw.githubusercontent.com/selfship-ai/selfship/main/install.ps1 | iex
```

Or, when `selfship` is already on your PATH: `selfship uninstall`.

`selfship uninstall` asks first. The install-script command passes `--yes`. It stops and disables the boot service, takes Selfship's hook and MCP entries out of the tool configs, and deletes `~/.selfship/sship-oss`, the log, and the `selfship` binary.

To upgrade, run the install command again. Existing databases migrate on open. Sessions captured before block storage stay flattened until you re-read them:

```bash
selfship sync --rebuild
```

That deletes each session's stored messages, then extracts again from the tool's local files. If a tool store is gone, that session is left as it is.

## Quick start (from source)

```bash
# Build
make build

# One-time init: discovers installed tools and installs hooks.
# MCP entries are written once the server is listening, or by start below.
./dist/selfship init

# Start the daemon. If init ran first, this adds the MCP entries after the server is up.
./dist/selfship start

# Check health
./dist/selfship status

# Custom ports
./dist/selfship start \
  -webserver-addr=127.0.0.1:9000 \
  -mcp-addr=127.0.0.1:9001
```

Environment variables (override defaults, flags take precedence):

| Variable            | Default                          | Description |
|---------------------|----------------------------------|-------------|
| `WEBSERVER_ADDR`    | `127.0.0.1:45117`                 | Webserver listen address |
| `MCP_ADDR`          | `127.0.0.1:45118`                 | MCP listen address |
| `SELFSHIP_DATA_DIR` | `~/.selfship/sship-oss/ingest_data`  | SQLite data directory |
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

`selfship init` writes MCP server entries into each discovered tool's config after the server is listening. `selfship start` writes them if init ran first. To add manually:

```json
{
  "mcpServers": {
    "selfship": {
      "url": "http://127.0.0.1:45118/mcp"
    }
  }
}
```

Built-in tools: `ping`, `echo`, `list_sessions`, `get_messages`.

Set `SELFSHIP_TOKEN` to require that secret on the webserver and MCP. Leave it unset for local-only use.

## Development setup

### Prerequisites

- Go 1.25+
- No CGO required (uses `modernc.org/sqlite`, pure-Go SQLite driver)

### Build

```bash
git clone <repo-url>
cd selfship
make build       # builds dist/selfship + dist/selfship-bridge
make dev         # rebuild and restart on change, using ~/.selfship/sship-oss
```

`make dev` stops the boot service first, because both would want the same ports and the same database. It listens on `http://127.0.0.1:45117`, reads `~/.selfship/sship-oss/config.yml`, and rewrites `dist/selfship` plus `~/.selfship/sship-oss/hooks/selfship-bridge` after each successful build. Leave it running while you edit. Ctrl-C stops it. The boot service stays off until `selfship start`.

### First-time setup

```bash
# 1. Run init (discovers tools, installs hooks, writes config.yml).
#    MCP entries are written once the server is listening, or by the next start.
./dist/selfship init

# 2. Install the bridge binary (needed for Cursor, Codex, Hermes, Goose, OpenHands hooks)
cp dist/selfship-bridge ~/.selfship/sship-oss/hooks/selfship-bridge
chmod +x ~/.selfship/sship-oss/hooks/selfship-bridge

# 3. Start the daemon
make run
# or: ./dist/selfship start

# 4. Verify
./dist/selfship status
```

Config is written to `~/.selfship/sship-oss/config.yml`. SQLite data at `~/.selfship/sship-oss/ingest_data/selfship.db`.

### Running on custom ports (dev)

```bash
./dist/selfship start \
  -webserver-addr=127.0.0.1:9000 \
  -mcp-addr=127.0.0.1:9001 \
  -data-dir /tmp/selfship-dev
```

### Tests

```bash
make test        # go test ./...
make tidy        # go mod tidy
make clean       # rm -rf dist
```

### Uninstall

`selfship uninstall` removes the boot service, Selfship hook and MCP entries, `~/.selfship/sship-oss`, the log file, and the `selfship` binary. It asks for confirmation unless `--yes` is passed. The public installer runs that command.

macOS and Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/selfship-ai/selfship/main/install.sh | bash -s -- --uninstall
```

Windows (PowerShell):

```powershell
$env:SELFSHIP_UNINSTALL = '1'; irm https://raw.githubusercontent.com/selfship-ai/selfship/main/install.ps1 | iex
```

Hook files for other tools are edited in place. Entries that mention `selfship-bridge`, the Claude Code webhook, or the `selfship` MCP server are removed. The rest of those configs stay.

## Versioning

Version is managed via the `VERSION` file in the repo root .

- **Dev builds** (no git tag): `0.1.0-g<commit>[-dirty]`
- **Tag builds**: `git tag v0.1.0` → clean version `0.1.0`
- **CI release**: every push to `main` runs the tests and builds every OS/arch target. If this repository has no release for `v<VERSION>` yet, the commit is tagged `v<VERSION>` and GoReleaser publishes the release here. Otherwise the run stops after the build.

Release workflow: bump `VERSION` in a pull request and merge it.

```bash
echo "0.4.0" > VERSION
git add VERSION && git commit -m "release: v0.4.0"
```

Pull requests run the same tests and the same cross-platform build, without publishing. Each build's archives are kept as a workflow artifact for 14 days. To retry a failed release, run the Release workflow on `main` from the Actions tab.

## Distribution

### GitHub Releases

1. Bump `VERSION` and merge it to `main` (see above). Do not push `v*` tags by hand.
2. The Release workflow runs GoReleaser and publishes `selfship` plus `selfship-bridge` for linux/darwin/windows (amd64 + arm64) to [selfship-ai/selfship releases](https://github.com/selfship-ai/selfship/releases). The workflow's own `GITHUB_TOKEN` publishes it; no extra secret is needed.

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
  selfship/             # CLI: init, start, stop, uninstall, status, sync, dev
  selfship-bridge/     # Cross-platform bridge binary for tool hooks

internal/              # the daemon; not importable by other modules
  app/                 # orchestrates webserver + MCP
  auth/                # selfship login, credentials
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

## Rename from Aptsy

This app keeps its files in `~/.selfship/sship-oss`. Other Selfship products get their own folders under `~/.selfship`. The login is `~/.selfship/credentials.json`, so one `selfship login` covers every product, and `selfship logout` signs them all out. Uninstall removes `~/.selfship` and the login only when no other product folder is left. A login an older build kept in `~/.selfship/sship-oss` moves to `~/.selfship` on the next command.

Selfship was called Aptsy. The first `selfship` command on a machine with `~/.aptsy` (except `version`, `help`, and `uninstall`) moves it into `~/.selfship/sship-oss`, keeping anything `~/.selfship/sship-oss` already has. It then points hook commands at `selfship-bridge`, renames the `aptsy` MCP entry to `selfship`, and renames the `# aptsy …` blocks in Codex, Hermes, and Goose config, the Goose plugin folder, and the installer's PATH comment. Other settings in those files are left alone. `aptsy.db` is renamed to `selfship.db` when the database is opened. `selfship start` removes the Aptsy boot service (`aptsy.service`, `ai.aptsy.daemon`) and stops a daemon recorded in `aptsy.pid`. `selfship uninstall` removes both names. `SELFSHIP_*` variables fall back to their `APTSY_*` spelling.

The hosted service keeps its Aptsy names for now: `aptsy.selfship.ai`, the `X-Aptsy-*` headers, and `APTSY_INGEST_KEY`/`APTSY_INGEST_URL` set by its cloud hook script.
