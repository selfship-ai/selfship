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

The script picks the matching release and installs `selfship` and the hook helper. It then signs in to a free account at [aptsy.selfship.ai](https://aptsy.selfship.ai). A browser opens only when this machine has no usable sign-in; an update keeps the existing one. After that it starts the daemon and asks which tools to set up. MCP entries are written after the server is already listening. If sign-in does not finish, run `selfship login`, then `selfship init` and `selfship start`.

- Pin a version with `SELFSHIP_VERSION=v0.1.0` in the same command.
- Skip the questions on macOS and Linux with `--non-interactive`. On Windows, set `SELFSHIP_NONINTERACTIVE=1` before the PowerShell command. That installs into `/usr/local/bin` when you can write there, otherwise `~/.local/bin`. Windows always uses `%USERPROFILE%\.local\bin` and adds it to your user PATH. It then starts the daemon and configures every tool it finds.
- Coming from Aptsy? Selfship is its new name. Run the same installer. It stops Aptsy, removes the `aptsy` command and boot service, and moves `~/.aptsy` and your hook and MCP entries over to Selfship. Your captured chats, settings, and sign-in carry over. `APTSY_*` environment variables still work as fallbacks for `SELFSHIP_*`.
- Run it as yourself. It writes config in your home directory and asks for sudo only when copying `selfship` into `/usr/local/bin` or registering the boot service.

## Use

```bash
selfship init      # find installed agents, write hooks and config; MCP entries wait until the server is up
selfship start     # run in the background
selfship stop      # stop until the next selfship start
selfship uninstall # remove Selfship from this machine
selfship status    # check that it is up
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

Selfship's own model calls use the agent runtime you choose during `selfship init`, or later in the local UI at `http://127.0.0.1:45117/settings`. That choice is stored under `evaluation:` in `~/.selfship/sship-oss/config.yml`. Ready runtimes are prompted through the Agent Client Protocol when their command speaks it, and the model you pick is applied after the session opens. Claude Code and Codex use their own commands when an ACP adapter is not installed. Otherwise you set an OpenAI-compatible base URL and model; the API key goes in `~/.selfship/sship-oss/evaluation_api_key`, not in the yaml. Selfship does not read `OPENAI_API_KEY`. Chats are recorded whether or not a runtime is chosen.

## Upgrade

Run the install command again. It replaces `selfship` and `selfship-bridge`, keeps an existing sign-in, and leaves an existing config in place unless you ask it to set the hooks up again. Restart a daemon that was already running so it picks up the new binary.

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

That writes `dist/selfship` and `dist/selfship-bridge`. A build from source does not need an Selfship account: `selfship init` and `selfship start` work signed out, and chats stay on this machine. `selfship login` adds the hosted service. Release builds from the installer require the sign-in. `make test` runs the tests, and `make dev` runs a local build against `~/.selfship/sship-oss` and restarts it when Go files change. See [DEVELOPMENT.md](DEVELOPMENT.md) and [AGENTS.md](AGENTS.md) for how the code is laid out.

The packages under `pkg/` (transcript extractors, storage, cloud ingest bodies) are importable by other Go modules. Everything under `internal/` is the daemon itself.

## License

MIT. See [LICENSE](LICENSE).
