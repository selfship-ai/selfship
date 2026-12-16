# Cloud sessions

A session that runs on another machine, such as a cloud VM, can post its chat to this daemon. The transcript stays on that machine, so `selfship-bridge --cloud` reads it there and sends the messages to `POST /api/v1/ingest`.

The local UI at `http://127.0.0.1:45117/cloud` walks through this one step at a time. Choose Claude Code, then Anthropic Hosted or Self Hosted, then the address, then the setup for that hosting. Start a chat, and the page confirms when this machine has stored it. The steps below are the same setup without the page.

1. On this machine, run `selfship ingest-key`. It prints a key and saves it in `~/.selfship/sship-oss/ingest_key`. The endpoint is off until a key exists. `selfship ingest-key --rotate` replaces it.
2. Give the cloud machine an HTTPS address that reaches `127.0.0.1:45117`, for example with a tunnel. [Tailscale](#tailscale) below does this with one script.
3. On the cloud machine, install `selfship-bridge` and set the agent's Stop and SessionEnd hook command to `selfship-bridge --cloud claude_code` (or the agent's tool name), with `APTSY_INGEST_URL=https://<that address>` and `APTSY_INGEST_KEY=<the key>`.
4. On a self-hosted Claude Code runner, if the hooks are in `/etc/claude-code/managed-settings.json` and your claude.ai organization also sets managed settings (Organization settings > Claude Code > Managed settings), add `"managedSourcesBehavior": "merge"` to the organization's managed settings. Without it Claude Code uses only the organization's settings, skips the runner's file, and the bridge never runs.

The key is the only check on `/api/v1/ingest` and `/api/v1/otlp`. Anyone who has it can add chats here. A tunnel makes every request look like it came from this machine, so a tunnel that forwards every path also exposes the local UI (your chats and settings). Forward only `/api/v1/ingest` and `/api/v1/otlp`. If this machine is offline, the bridge saves the hook on the cloud machine and that chat arrives only if the bridge runs there again. `selfship sync --rebuild` keeps these chats as they are.

## Who ran a session, and what it cost

Claude Code's hooks do not say who is signed in. Its OpenTelemetry events do, along with cost and tokens. Point its exporter at this machine and Selfship stores the account on the session (`human_id`), with email, organization, where the session started, cost and tokens, and shows them on the session page. Prompt and response text is never stored from telemetry: the bridge already sends the transcript. Set these where Claude Code runs (the Cloud page includes them). On this machine, `selfship init` sets them for you; see [Claude Code usage](usage.md#claude-code-usage).

```
CLAUDE_CODE_ENABLE_TELEMETRY=1
OTEL_LOGS_EXPORTER=otlp
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
OTEL_EXPORTER_OTLP_ENDPOINT=https://<that address>/api/v1/otlp
OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer <the key>
OTEL_LOGS_EXPORT_INTERVAL=1000
```

For a session on this machine, use `http://127.0.0.1:45117/api/v1/otlp`. Telemetry that arrives before the session's hook is kept and added when the hook stores the session. A session started from Slack runs under the organization's shared identity, so no person is stored for it.

## Tailscale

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
