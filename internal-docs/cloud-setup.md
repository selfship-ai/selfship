# Cloud setup for Claude Code on the web

## What shipped

The local UI has a Cloud page at `http://127.0.0.1:45117/cloud`. It sets up capture for Claude Code on the web and confirms that this machine stored a chat.

The page shows one step. The person chooses Claude Code, then Anthropic Hosted or Self Hosted, then the address and key, then one setup card at a time, then **I've started a session**. The page says the chat arrived only after `/api/v1/ingest` accepts a Claude Code session that showed up after that press. Success links to the session and says when OpenTelemetry last arrived, or that it has not. If nothing arrives within three minutes, that same screen shows a one-shot command to run in the cloud session and links to GitHub issues. **Back** returns to the previous step. **Set up again** clears the check and keeps the address and key. Closing the page and opening it later returns to the saved step, or to the check when one is in progress.

## Why

Cloud sessions do not hit the local webhook. The bridge on the cloud machine has to be installed, given this machine's address and ingest key, and run as Stop and SessionEnd hooks. That used to be a README procedure. The page turns the procedure that was verified against a live Claude Code cloud session into a flow that can be repeated.

## Impact

- Users: a Cloud item in the sidebar, and a line under Settings → Agent capture. Local agent hooks are unchanged.
- Systems: `~/.selfship/sship-oss/cloud_setup.json` stores the wizard. Each accepted `POST /api/v1/ingest` updates the last ingest recorded there. The ingest response body is unchanged.
- Adjacent features: Sessions shows the stored chat. The ingest key is still `selfship ingest-key`. Tailscale Funnel is still `scripts/tailscale-ingest.sh`. The page reads a published Funnel address and does not start Tailscale. The daemon adds only the missing `/api/v1/otlp` route at startup (see How to operate).

## How it works

1. `GET /cloud` renders the current step (`internal/webserver/cloud_page.go`, `cloud.templ`). It is loopback-only, like the rest of the UI. The step is stored on `cloud_setup.json` as `step`.
2. Anthropic Hosted is three copy steps after the address: a setup script that runs `go install` of `selfship-bridge` pinned to this build's `MAJOR.MINOR.PATCH`, the `APTSY_INGEST_URL` and `APTSY_INGEST_KEY` variables with Claude Code's OpenTelemetry exporter variables (see `cloud-telemetry.md`), and Stop and SessionEnd hooks for the repository's `.claude/settings.json`. The script only installs the binary. The variables are set on the Claude environment, because the setup script runs before those variables exist.
3. Self Hosted is one prompt, on its own step, for the person who runs the runners. The page does not change that infrastructure. The prompt puts both hooks in the runner's `/etc/claude-code/managed-settings.json`, and has the organization add `"managedSourcesBehavior": "merge"` to its claude.ai managed settings (see Managed settings precedence).
4. `POST /cloud/wait` records the time. `handleCloudIngest` then records each accepted post. A match is a `claude_code` post at or after that time. A post from before the press, or from another tool, does not count.
5. `GET /cloud/wait` is the poll fragment. It does not look up Tailscale. A direct visit redirects to `/cloud`.

A local build version such as `0.13.0-g<commit>` still pins `@v0.13.0`. A version that is not a semver, such as `dev`, tells the person to use a release build instead of inventing a module version.

## How to operate

- Open `http://127.0.0.1:45117/cloud` on the machine running Selfship.
- The key comes from `~/.selfship/sship-oss/ingest_key`. The page creates it on first view if it is missing. Rotate it with `selfship ingest-key --rotate`, then open the page again so the snippets show the new key.
- Save the HTTPS address. A detected Funnel URL is only a suggestion until it is saved.
- Watch `cloud setup waiting`, `cloud setup captured a session`, and `cloud setup timed out` in the daemon log.
- At startup, if Tailscale Funnel publishes `/api/v1/ingest` for this daemon but not `/api/v1/otlp`, the daemon publishes `/api/v1/otlp` on the same origin. Funnels set up before telemetry only had the ingest path, so telemetry got a 404. It logs `funnel published the telemetry path`, or `funnel could not publish the telemetry path` with the command to run by hand. It does nothing when Funnel is off or both paths are published.
- Delete `cloud_setup.json` to drop the saved choice. A file that is not JSON is replaced the next time the page saves.

## Managed settings precedence

Claude Code reads one managed settings source by default (`managedSourcesBehavior: "first-wins"`): the claude.ai organization's managed settings, then MDM, then `/etc/claude-code/managed-settings.json`. The first that sets any policy key wins and the rest are ignored. So when the organization sets anything under claude.ai > Organization settings > Claude Code > Managed settings, a runner's file is skipped, its bridge hooks never run, and nothing reports an error.

The fix is `{"managedSourcesBehavior": "merge"}` in the organization's managed settings. It must be in the highest-ranked source, and it needs Claude Code 2.1.242 or newer. Hook lists then combine across sources, so the runner's file applies and the hooks stay on the runner image rather than reaching every member's machine.

Seen on a self-hosted runner on 2026-12-15. Before the change, every `stop_hook_summary` in the transcript had `hookCount: 1`, only the repository hook. The debug log never ran the bridge and warned that `managed-settings.json` keys were "not applied". The spool did not exist, and the bridge spools on every failed post, so the bridge never started. After the change, a new session showed `hookCount: 2`, logged `Hooks: Stop [/usr/local/bin/selfship-bridge --cloud claude_code] finished with status 0`, and the session arrived without a manual replay.

To check a runner, look for `selfship-bridge` in the `Hooks: Stop` lines of `$CLAUDE_CONFIG_DIR/claude-code-debug.txt`. `/status` in an interactive session also lists which managed sources were used and which were skipped.

## Stop and SessionEnd

Stop runs after each turn. SessionEnd runs when the session ends, so a last turn that was interrupted before Stop still posts. Both run the same bridge command. The daemon upserts by session id, so the second post updates the same row. Claude Code gives all SessionEnd hooks a shared budget of about 1.5 seconds; the bridge took about 1.1 seconds on the runner above. If SessionEnd runs out of time, the post fails and the bridge spools it, and the Stop posts before it still stand.

## Limits and follow-ups

- Claude Code on the web is the only agent. Cursor Cloud is not in this flow.
- The Default Anthropic environment has no setup script and no variables. The page says to use an environment that can be edited.
- A Stop hook in the repository runs for a cloud session that uses one repository. A thread inside a project does not run it. On one self-hosted runner, a Stop hook in `/etc/claude-code/managed-settings.json` that runs the bridge directly posted the full transcript at the end of two turns. It did not post on two earlier turns of the same session. Organization managed settings taking precedence over the file is the likely cause (see Managed settings precedence). A second hook on that session read stdin with `tee` before running the bridge, and its bridge got an empty payload and sent nothing, so the self-hosted prompt says to leave stdin to the bridge. Claude Code passes `transcript_path` on stdin, and on that runner it was under `$CLAUDE_CONFIG_DIR/projects`. The timeout command looks under `$CLAUDE_CONFIG_DIR/projects` before `~/.claude/projects`.
- The page does not publish Tailscale Funnel and does not send chats to `https://aptsy.selfship.ai`.
