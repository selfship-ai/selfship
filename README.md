# Selfship

Selfship makes everyday work with coding agents sharper. Bring the agent you already use — Claude Code, Cursor, Codex, Hermes, Goose, or OpenHands.

- Surfaces the blind spots you and your agents miss
- Optimize your everyday workflow
- Learn from your teammates. Raise the average quality of work (enterprise only)
- Use with cloud agents (enterprise only)

## Install

macOS and Linux (`amd64` or `arm64`):

```bash
curl -fsSL https://raw.githubusercontent.com/selfship-ai/selfship/main/install.sh | bash
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/selfship-ai/selfship/main/install.ps1 | iex
```

The script picks the matching release and installs `selfship` and the hook helper. It then starts the daemon and asks which tools to set up. MCP entries are written after the server is already listening. No account or sign-in is needed: chats are captured and kept on this machine.

- Pin a version with `SELFSHIP_VERSION=v0.1.0` in the same command.
- Skip the questions on macOS and Linux with `--non-interactive`. On Windows, set `SELFSHIP_NONINTERACTIVE=1` before the PowerShell command. That installs into `/usr/local/bin` when you can write there, otherwise `~/.local/bin`. Windows always uses `%USERPROFILE%\.local\bin` and adds it to your user PATH. It then starts the daemon and configures every tool it finds.
- Coming from Aptsy? Selfship is its new name. Run the same installer. It stops Aptsy, removes the `aptsy` command and boot service, and moves `~/.aptsy` and your hook and MCP entries over to Selfship. Your captured chats and settings carry over. `APTSY_*` environment variables still work as fallbacks for `SELFSHIP_*`.
- Run it as yourself. It writes config in your home directory and asks for sudo only when linking `selfship` into `/usr/local/bin` or registering the boot service. On macOS and Linux the binary itself lives in `~/.selfship/sship-oss/bin`, so the daemon can install updates without sudo.

## Use

```bash
selfship init      # find installed agents, write hooks and config; MCP entries wait until the server is up
selfship start     # run in the background
selfship stop      # stop until the next selfship start
selfship uninstall # remove Selfship from this machine
selfship status    # check that it is up, and whether an update is waiting
selfship update    # install the latest release now and restart the daemon
selfship version
```

`selfship start` returns as soon as the daemon is up. It does not stay in the terminal. On Linux it installs a systemd service so Selfship starts when the machine boots. On macOS it installs a launchd daemon that does the same. The first start asks for your password so it can register that service. There is no foreground mode. On Windows it starts a background process for this sign-in. Run `selfship start` again after you sign in next time.

After init, use your coding agent as usual. Selfship records each session locally. Browse them at `http://127.0.0.1:45117`.

To re-read chats that were captured by an older version:

```bash
selfship sync --rebuild
```

That replaces Selfship's copy of those chats with a fresh read from each tool. If a tool no longer has the chat, that copy is left as it is. Add `--tool claude_code` (or `cursor`, `codex`, `hermes`, `goose`, `openhands`) to limit the command to one tool.

Selfship listens on `127.0.0.1:45117` for hooks and `127.0.0.1:45118/mcp` for MCP. MCP entries are written only after that server is listening, either at the end of `selfship init` or by `selfship start` if init ran first.

Set `SELFSHIP_TOKEN` if you want that secret required on both local ports. Leave it unset when only you can reach this machine.

### Cloud sessions

A session that runs on another machine, such as a cloud VM, can post its chat to this daemon. The transcript stays on that machine, so `selfship-bridge --cloud` reads it there and sends the messages to `POST /api/v1/ingest`.

The local UI at `http://127.0.0.1:45117/cloud` walks through this one step at a time. Choose Claude Code, then Anthropic Hosted or Self Hosted, then the address, then the setup for that hosting. Start a chat, and the page confirms when this machine has stored it. The steps below are the same setup without the page.

1. On this machine, run `selfship ingest-key`. It prints a key and saves it in `~/.selfship/sship-oss/ingest_key`. The endpoint is off until a key exists. `selfship ingest-key --rotate` replaces it.
2. Give the cloud machine an HTTPS address that reaches `127.0.0.1:45117`, for example with a tunnel. [Tailscale](#tailscale) below does this with one script.
3. On the cloud machine, install `selfship-bridge` and set the agent's Stop and SessionEnd hook command to `selfship-bridge --cloud claude_code` (or the agent's tool name), with `APTSY_INGEST_URL=https://<that address>` and `APTSY_INGEST_KEY=<the key>`.
4. On a self-hosted Claude Code runner, if the hooks are in `/etc/claude-code/managed-settings.json` and your claude.ai organization also sets managed settings (Organization settings > Claude Code > Managed settings), add `"managedSourcesBehavior": "merge"` to the organization's managed settings. Without it Claude Code uses only the organization's settings, skips the runner's file, and the bridge never runs.

The key is the only check on `/api/v1/ingest` and `/api/v1/otlp`. Anyone who has it can add chats here. A tunnel makes every request look like it came from this machine, so a tunnel that forwards every path also exposes the local UI (your chats and settings). Forward only `/api/v1/ingest` and `/api/v1/otlp`. If this machine is offline, the bridge saves the hook on the cloud machine and that chat arrives only if the bridge runs there again. `selfship sync --rebuild` keeps these chats as they are.

#### Who ran a session, and what it cost

Claude Code's hooks do not say who is signed in. Its OpenTelemetry events do, along with cost and tokens. Point its exporter at this machine and Selfship stores the account on the session (`human_id`), with email, organization, where the session started, cost and tokens, and shows them on the session page. Prompt and response text is never stored from telemetry: the bridge already sends the transcript. Set these where Claude Code runs (the Cloud page includes them):

```
CLAUDE_CODE_ENABLE_TELEMETRY=1
OTEL_LOGS_EXPORTER=otlp
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
OTEL_EXPORTER_OTLP_ENDPOINT=https://<that address>/api/v1/otlp
OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer <the key>
OTEL_LOGS_EXPORT_INTERVAL=1000
```

For a session on this machine, use `http://127.0.0.1:45117/api/v1/otlp`. Telemetry that arrives before the session's hook is kept and added when the hook stores the session. A session started from Slack runs under the organization's shared identity, so no person is stored for it.

#### Tailscale

`scripts/tailscale-ingest.sh` publishes the ingest endpoint with Tailscale Funnel on macOS or Linux. Funnel is free on every Tailscale plan and gives this machine a stable address such as `https://<machine>.<tailnet>.ts.net`. Run it from a checkout, or download it:

```bash
curl -fsSLO https://raw.githubusercontent.com/selfship-ai/selfship/main/scripts/tailscale-ingest.sh
bash tailscale-ingest.sh
```

The script:

1. Installs Tailscale if it is missing (Homebrew on macOS, Tailscale's installer on Linux), or updates it. The Mac app updates itself, so the script leaves it alone.
2. Uses the account already signed in on this machine. If Tailscale is stopped, it connects. If no account is signed in, `tailscale up` prints a login link.
3. Publishes only `/api/v1/ingest` and `/api/v1/otlp`, forwarded to `127.0.0.1:45117`. If Funnel is not enabled on your tailnet yet, Tailscale prints a link to enable it, and the script waits. Enabling it changes the tailnet policy, so it may need a tailnet admin.
4. Runs `selfship ingest-key`, then checks the public address: a POST to `/api/v1/ingest` or `/api/v1/otlp/v1/logs` without the key must get 401, and `/` must not show the Selfship UI.
5. Prints `APTSY_INGEST_URL` and `APTSY_INGEST_KEY`, and the telemetry variables, for the cloud machine.

The Funnel rules survive restarts. Everything except `/api/v1/ingest` and `/api/v1/otlp` answers 404, so a 404 on `/` is expected. This machine must be awake, connected to Tailscale, and running Selfship for chats to arrive. The cloud machine does not need Tailscale, only outbound HTTPS to `*.ts.net`. Set `APTSY_INGEST_URL` to the address with no path; the bridge adds `/api/v1/ingest`.

To stop publishing, run `bash tailscale-ingest.sh --off`. Do not use `tailscale funnel --https=443 off`: it removes every Funnel rule on port 443, not just Selfship's. Set `SELFSHIP_FUNNEL_PORT` to `8443` or `10000` to use another port, or `SELFSHIP_SKIP_UPDATE=1` to skip updating Tailscale.

Selfship's own model calls use the agent runtime you choose during `selfship init`, or later in the local UI at `http://127.0.0.1:45117/settings`. That choice is stored under `evaluation:` in `~/.selfship/sship-oss/config.yml`. Ready runtimes are prompted through the Agent Client Protocol when their command speaks it, and the model you pick is applied after the session opens. Claude Code and Codex use their own commands when an ACP adapter is not installed. Otherwise you set an OpenAI-compatible base URL and model; the API key goes in `~/.selfship/sship-oss/evaluation_api_key`, not in the yaml. Selfship does not read `OPENAI_API_KEY`. Chats are recorded whether or not a runtime is chosen.

### Skills

The Skills page at `http://127.0.0.1:45117/skills` lists jobs Selfship saw you do with your agents in at least three sessions, written up as skills you can edit, accept, or ignore. Selfship looks every 6 hours, or when you press **Analyse Now** (`selfship analyse` does the same). It uses the runtime chosen in Settings.

Selfship reads what you asked, what the agent answered, and what the agent did: the commands it ran, the files it read and edited, and the calls that failed. Your next message decides how each step went. "No", "wait", or "still broken" marks it corrected. "Perfect", "works", "ship it", or "commit and push" marks it a success. Anything else is neutral.

To have a model label steps instead of word lists, open Settings (`http://127.0.0.1:45117/settings`), choose **Jev (LLM)** under **Step labels**, pick a **Provider** (**TypeSafe** or **OpenRouter**) and **Model**, and paste that provider's API key. Selfship checks the key when you save, stores it in its own mode-0600 key file (never in `config.yml`), and uses Jev from the next discovery pass. For each step, Selfship sends what you and the agent said in that session up to your next message, without tool calls and with common secret formats removed. A step whose call fails falls back to the word lists. See [Decision providers](#decision-providers) below for supported providers, models, config keys, and environment overrides.

### Decision providers

Structured decision calls (step labels and decision experiments) use a pluggable provider layer (`pkg/inference`). Each provider exposes a static list of supported models.

| Provider (`labels.provider`) | Endpoint | Supported models (`labels.model`) | Key file (mode `0600`) | Env variable |
|---|---|---|---|---|
| `typesafe` (default) | `https://api.typesafe.ai/v1/systemone` | `jev-1.14.0` (Jev 1.14) | `~/.selfship/sship-oss/typesafe_key` | `TYPESAFE_API_KEY` |
| `openrouter` | `https://openrouter.ai/api/alpha/decisions` | `typesafe/jev-1.14` (Jev 1.14) | `~/.selfship/sship-oss/openrouter_key` | `OPENROUTER_API_KEY` |

Configure in the local UI at `http://127.0.0.1:45117/settings` → **Evaluation** → **Step labels**, or in `~/.selfship/sship-oss/config.yml`:

```yaml
labels:
  classifier: llm            # words | llm
  provider: openrouter       # typesafe | openrouter
  model: typesafe/jev-1.14   # optional; defaults to the provider's first model
```

Environment variables override `config.yml` and key files (useful under `selfship dev` or hosted deployments):

- `DIRECTION_CLASSIFIER=llm` (or `words`)
- `DIRECTION_PROVIDER=openrouter` (or `typesafe`)
- `OPENROUTER_API_KEY` / `TYPESAFE_API_KEY`

Each proposed skill has these parts:

- **Steps** that name the commands and files the sessions used.
- **Verification**: how to check the job worked. A proposal without one is not shown.
- **Failure modes**: mistakes you corrected in those sessions, each with the fix that followed.

Before a new or changed skill is shown, Selfship checks it against the sessions it came from. Steps, commands, or failure modes those sessions do not show are removed, and so is a skill those sessions do not support. Each card shows:

- **Why this was proposed**: what repeats across the sessions.
- How many steps in those sessions succeeded and how many you corrected.
- What the check found. "Checked against its sessions" means the skill passed as written. "Corrected after checking against its sessions" means parts the sessions did not support were removed.

Skills you accept, ignore, or edit are never changed by later passes.

### Behaviour

The Behaviour page at `http://127.0.0.1:45117/behaviour` shows how and why you steer your coding agents across multi-turn sessions:

- **Key insights** highlighting your top friction driver, how failed tool calls affect distrust, which work types trigger POV or scope adjustments, and your most repeated workflow.
- **Common workflows**: phase paths that are not just a slice of a longer path, two-phase loops such as `Research ↔ Build`, and short sessions whose whole path is two or three phases. The top patterns are shown first, with an option to expand the rest.
- **Decision drivers, steering moves, triggers, and chains** across all post-agent turns.

Behaviour analysis runs automatically after `selfship sync`, after skill discovery passes (`selfship analyse` / **Analyse Now**), and every 6 hours, using the decision provider configured under **Settings → Step labels** (TypeSafe or OpenRouter). Labels are cached locally by content hash so incremental runs only call the provider for new turns.

## Updates

Selfship updates itself. The daemon checks GitHub for a new release once a day. When it finds one, it downloads it, checks it against the release's `checksums.txt`, runs the new binary once to confirm it starts, then replaces `selfship` and `selfship-bridge` and restarts. If the new version does not answer on its port within two starts, the daemon puts the previous binaries back and does not install that version again on its own.

Change this in `~/.selfship/sship-oss/config.yml`, or under Settings → Service → Updates in the local UI:

```yaml
update:
  mode: auto      # auto installs updates; off only checks and tells you
  interval: 24h   # how often to check: 1h or 24h
```

With `mode: off`, `selfship status` and the settings page show when a release is available. Install it with:

```bash
selfship update           # install the latest release and restart the daemon
selfship update --check   # only say whether one is available
```

`selfship update` works whatever `mode` says. If `selfship` was installed in a folder you cannot write, such as `/usr/local/bin` from an older installer, the first `selfship update` asks for sudo once. It moves the binary to `~/.selfship/sship-oss/bin` and leaves a link in its place, so later updates install themselves.

Running the install command again also upgrades. It replaces `selfship` and `selfship-bridge`, and leaves an existing config in place unless you ask it to set the hooks up again.

Builds from source never update themselves.

## Uninstall

macOS and Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/selfship-ai/selfship/main/install.sh | bash -s -- --uninstall
```

Windows (PowerShell):

```powershell
$env:SELFSHIP_UNINSTALL = '1'; irm https://raw.githubusercontent.com/selfship-ai/selfship/main/install.ps1 | iex
```

If `selfship` is already on your PATH:

```bash
selfship uninstall
```

That stops the boot service, removes the hook and MCP entries Selfship added, and deletes `~/.selfship/sship-oss`, the log file, and the `selfship` command. `selfship uninstall` asks before it deletes anything. The install-script command does not ask again.

## Build from source

You need Go 1.25 or later. Node is not needed.

```bash
git clone https://github.com/selfship-ai/selfship.git
cd selfship
make build
```

That writes `dist/selfship` and `dist/selfship-bridge`. `make test` runs the tests, and `make dev` runs a local build against `~/.selfship/sship-oss` and restarts it when Go files change. See [DEVELOPMENT.md](DEVELOPMENT.md) and [AGENTS.md](AGENTS.md) for how the code is laid out.

The packages under `pkg/` (transcript extractors, storage, cloud ingest bodies) are importable by other Go modules. Everything under `internal/` is the daemon itself.

## License

MIT. See [LICENSE](LICENSE).
