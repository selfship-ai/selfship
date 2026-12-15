# Selfship

**Vision:** improve how efficiently humans and agents work together.

**Mission:** agents that learn how you work, the way a colleague does.

## Why

A colleague who has worked with you for months knows your habits, remembers what you had to correct last time, and has learned from the rest of the team. A coding agent starts every session knowing none of that. You re-explain the same jobs, correct the same mistakes, and each teammate works out the same workflows alone.

Selfship closes that gap. It runs quietly beside the agent you already use (Claude Code, Cursor, Codex, Hermes, Goose, or OpenHands), watches how you and your agents actually work, and turns that into something the agent can use.

## How it helps

- **See**: every session from every agent, captured locally in one place.
- **Understand**: the [Behaviour](docs/behaviour.md) page shows how and why you steer your agents: your top friction points, your most repeated workflows, and what makes you change course.
- **Teach**: [Skills](docs/skills.md) turns jobs you have done in at least three sessions into skills your agent can follow. Each skill includes the mistakes you corrected along the way, and Selfship checks every skill against the sessions it came from.
- **Share**: capture [cloud sessions](docs/cloud.md) along with who ran them and what they cost. Learning from your teammates to raise the average quality of work is part of the enterprise version.

## Your data stays with you

No account or sign-in. Chats are captured and stored on your machine, and the local UI listens only on `127.0.0.1`. Selfship makes model calls only through the runtime and provider you choose in [Settings](docs/configuration.md), and step-label calls have common secret formats removed before they are sent.

## Quick start

macOS and Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/selfship-ai/selfship/main/install.sh | bash
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/selfship-ai/selfship/main/install.ps1 | iex
```

The installer starts Selfship and asks which agents to set up. After that, use your agent as usual and open `http://127.0.0.1:45117` to see your sessions, skills, and behaviour.

Other install options, moving from Aptsy, and building from source are in [Install](docs/install.md).

## Supported agents

| Agent | Tool name |
|---|---|
| Claude Code | `claude_code` |
| Cursor | `cursor` |
| Codex | `codex` |
| Hermes | `hermes` |
| Goose | `goose` |
| OpenHands | `openhands` |

## Docs

- [Install](docs/install.md): install options, uninstall, build from source
- [Using Selfship](docs/usage.md): commands, the local UI, ports
- [Skills](docs/skills.md): how repeated jobs become skills
- [Behaviour](docs/behaviour.md): how you steer your agents
- [Configuration](docs/configuration.md): evaluation runtime, step labels, decision providers
- [Cloud sessions](docs/cloud.md): sessions from other machines, telemetry, Tailscale
- [Updates](docs/updates.md): automatic and manual updates

## Uninstall

```bash
selfship uninstall
```

The [Install](docs/install.md#uninstall) page has the install-script version for when `selfship` is not on your PATH.

## Contributing

See [DEVELOPMENT.md](DEVELOPMENT.md) and [AGENTS.md](AGENTS.md). The packages under `pkg/` are importable by other Go modules; everything under `internal/` is the daemon itself.

## License

MIT. See [LICENSE](LICENSE).
