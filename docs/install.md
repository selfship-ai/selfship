# Install

## macOS and Linux

`amd64` or `arm64`:

```bash
curl -fsSL https://raw.githubusercontent.com/selfship-ai/selfship/main/install.sh | bash
```

## Windows

PowerShell:

```powershell
irm https://raw.githubusercontent.com/selfship-ai/selfship/main/install.ps1 | iex
```

## What the installer does

The script picks the matching release and installs `selfship` and the hook helper. It then starts the daemon and asks which tools to set up. MCP entries are written after the server is already listening. No account or sign-in is needed: chats are captured and kept on this machine.

- Pin a version with `SELFSHIP_VERSION=v0.1.0` in the same command.
- Skip the questions on macOS and Linux with `--non-interactive`. On Windows, set `SELFSHIP_NONINTERACTIVE=1` before the PowerShell command. That installs into `/usr/local/bin` when you can write there, otherwise `~/.local/bin`. Windows always uses `%USERPROFILE%\.local\bin` and adds it to your user PATH. It then starts the daemon and configures every tool it finds.
- Run it as yourself. It writes config in your home directory and asks for sudo only when linking `selfship` into `/usr/local/bin` or registering the boot service. On macOS and Linux the binary itself lives in `~/.selfship/sship-oss/bin`, so the daemon can install updates without sudo.

Running the install command again also upgrades. It replaces `selfship` and `selfship-bridge`, and leaves an existing config in place unless you ask it to set the hooks up again.

## Coming from Aptsy

Selfship is Aptsy's new name. Run the same installer. It stops Aptsy, removes the `aptsy` command and boot service, and moves `~/.aptsy` and your hook and MCP entries over to Selfship. Your captured chats and settings carry over. `APTSY_*` environment variables still work as fallbacks for `SELFSHIP_*`.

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

That stops the boot service, removes the hook, MCP and Claude Code telemetry entries Selfship added, and deletes `~/.selfship/sship-oss`, the log file, and the `selfship` command. `selfship uninstall` asks before it deletes anything. The install-script command does not ask again.

## Build from source

You need Go 1.25 or later. Node is not needed.

```bash
git clone https://github.com/selfship-ai/selfship.git
cd selfship
make build
```

That writes `dist/selfship` and `dist/selfship-bridge`. `make test` runs the tests, and `make dev` runs a local build against `~/.selfship/sship-oss` and restarts it when Go files change. See [DEVELOPMENT.md](../DEVELOPMENT.md) and [AGENTS.md](../AGENTS.md) for how the code is laid out.

The packages under `pkg/` (transcript extractors, storage, cloud ingest bodies) are importable by other Go modules. Everything under `internal/` is the daemon itself.

Builds from source never update themselves.
