# Using Selfship

## Commands

```bash
selfship init      # find installed agents, write hooks and config; MCP entries wait until the server is up
selfship start     # run in the background
selfship stop      # stop until the next selfship start
selfship uninstall # remove Selfship from this machine
selfship status    # check that it is up, and whether an update is waiting
selfship update    # install the latest release now and restart the daemon
selfship analyse   # look for skills and behaviour in your chats now
selfship version
```

`selfship start` returns as soon as the daemon is up. It does not stay in the terminal. On Linux it installs a systemd service so Selfship starts when the machine boots. On macOS it installs a launchd daemon that does the same. The first start asks for your password so it can register that service. There is no foreground mode. On Windows it starts a background process for this sign-in. Run `selfship start` again after you sign in next time.

After init, use your coding agent as usual. Selfship records each session locally.

## Claude Code usage

`selfship init` asks whether to record who ran each Claude Code session, what it cost and how many tokens it used. If you set Selfship up before this question existed, `selfship start` asks it once instead. Both ask only when run in a terminal, and a no is remembered until you run `selfship init` again and say yes. Say yes and Selfship turns on Claude Code's OpenTelemetry export and points it at the daemon. The session page then shows the account, where the session started (CLI, desktop app or IDE), cost and tokens. Prompt and response text is not sent: the hook already records the chat.

The settings go in the `env` block of `~/.claude/settings.json`, which Claude Code reads in the CLI, the desktop app's Code tab and the IDE extensions. Sessions that were already open start sending after a restart. The block holds the ingest key (see `selfship ingest-key`), so init makes the file readable only by you. `selfship ingest-key --rotate` updates the key there too.

Init leaves telemetry alone when Claude Code already sends it somewhere else, in `~/.claude/settings.json` or in a managed settings file, because Claude Code sends to one place. It cannot see managed settings that your claude.ai organization pushes to Claude Code; if those set an exporter, they win.

To turn it off, delete the `CLAUDE_CODE_ENABLE_TELEMETRY` and `OTEL_*` entries from that `env` block. `selfship uninstall` removes them.

## The local UI

Open `http://127.0.0.1:45117`:

| Page | What it shows |
|---|---|
| `/` | Your sessions, from every agent |
| `/skills` | Proposed skills. See [Skills](skills.md) |
| `/behaviour` | How you steer your agents. See [Behaviour](behaviour.md) |
| `/settings` | Evaluation runtime, step labels, updates. See [Configuration](configuration.md) |
| `/cloud` | Setup for sessions on other machines. See [Cloud sessions](cloud.md) |

## Re-reading chats

To re-read chats that were captured by an older version:

```bash
selfship sync --rebuild
```

That replaces Selfship's copy of those chats with a fresh read from each tool. If a tool no longer has the chat, that copy is left as it is. Add `--tool claude_code` (or `cursor`, `codex`, `hermes`, `goose`, `openhands`) to limit the command to one tool.

## Ports and access

Selfship listens on `127.0.0.1:45117` for hooks and `127.0.0.1:45118/mcp` for MCP. MCP entries are written only after that server is listening, either at the end of `selfship init` or by `selfship start` if init ran first.

Set `SELFSHIP_TOKEN` if you want that secret required on both local ports. Leave it unset when only you can reach this machine.
