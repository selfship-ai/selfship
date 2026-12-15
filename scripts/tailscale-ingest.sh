#!/usr/bin/env bash
# Expose Selfship's cloud ingest endpoint through Tailscale Funnel, so a cloud
# session running selfship-bridge --cloud can post its chats to this machine.
#
#   scripts/tailscale-ingest.sh            install or update Tailscale, sign in, publish
#   scripts/tailscale-ingest.sh --off      stop publishing the endpoint
#
# Only /api/v1/ingest and /api/v1/otlp (OpenTelemetry from Claude Code) are
# published. Funnel forwards requests from 127.0.0.1, so publishing any other
# path of the Selfship webserver would expose the local UI (your chats and
# settings) to the internet. Both paths need the ingest key.
#
# An account already signed in to Tailscale on this machine is used as it is.
#
# Environment:
#   SELFSHIP_WEBSERVER_ADDR   local webserver (default 127.0.0.1:45117)
#   SELFSHIP_FUNNEL_PORT      public HTTPS port: 443, 8443 or 10000 (default 443)
#   SELFSHIP_SKIP_UPDATE=1    do not update an installed Tailscale

set -euo pipefail

INGEST_PATH=/api/v1/ingest
OTLP_PATH=/api/v1/otlp
LOCAL_ADDR="${SELFSHIP_WEBSERVER_ADDR:-127.0.0.1:45117}"
FUNNEL_PORT="${SELFSHIP_FUNNEL_PORT:-443}"
SKIP_UPDATE="${SELFSHIP_SKIP_UPDATE:-0}"
MODE=up

say() { printf '==> %s\n' "$*"; }
warn() { printf 'warning: %s\n' "$*" >&2; }
die() {
	printf 'error: %s\n' "$*" >&2
	exit 1
}

# SELF is how to run this script again; piped into bash, $0 is "bash".
if [ -f "$0" ] && [ "$(basename "$0")" = tailscale-ingest.sh ]; then
	SELF="$0"
else
	SELF="bash tailscale-ingest.sh"
fi

usage() {
	cat <<EOF
Publish Selfship's cloud ingest endpoint ($INGEST_PATH) with Tailscale Funnel.

  $SELF            install or update Tailscale, sign in, publish
  $SELF --off      stop publishing the endpoint

An account already signed in to Tailscale on this machine is used as it is.

Environment:
  SELFSHIP_WEBSERVER_ADDR   local webserver (default 127.0.0.1:45117)
  SELFSHIP_FUNNEL_PORT      public HTTPS port: 443, 8443 or 10000 (default 443)
  SELFSHIP_SKIP_UPDATE=1    do not update an installed Tailscale
EOF
}

for arg in "$@"; do
	case "$arg" in
	--off) MODE=off ;;
	--skip-update) SKIP_UPDATE=1 ;;
	-h | --help)
		usage
		exit 0
		;;
	*) die "unknown argument $arg (try --help)" ;;
	esac
done

case "$FUNNEL_PORT" in
443 | 8443 | 10000) ;;
*) die "SELFSHIP_FUNNEL_PORT must be 443, 8443 or 10000 (Funnel allows no other port)" ;;
esac

OS="$(uname -s)"
case "$OS" in
Darwin | Linux) ;;
*) die "this script supports macOS and Linux; on Windows use the Tailscale app and 'tailscale funnel'" ;;
esac

TS=""      # tailscale CLI
TS_SUDO="" # "sudo" when the CLI must run as root to change serve settings
TS_KIND="" # app | brew | linux

as_root() {
	if [ "$(id -u)" -eq 0 ]; then
		"$@"
	else
		sudo "$@"
	fi
}

ts() { $TS_SUDO "$TS" "$@"; }

find_tailscale() {
	TS=""
	if [ "$OS" = Darwin ] && [ -x /Applications/Tailscale.app/Contents/MacOS/Tailscale ]; then
		# The Mac app (standalone or App Store) runs its own daemon as the user.
		TS=/Applications/Tailscale.app/Contents/MacOS/Tailscale
		TS_KIND=app
	elif command -v tailscale >/dev/null 2>&1; then
		TS="$(command -v tailscale)"
		if [ "$OS" = Darwin ]; then
			TS_KIND=brew
		else
			TS_KIND=linux
		fi
	fi
	if [ "$TS_KIND" = brew ] || [ "$TS_KIND" = linux ]; then
		# tailscaled runs as root here; changing serve settings needs root.
		if [ "$(id -u)" -ne 0 ]; then
			TS_SUDO=sudo
		fi
	fi
	[ -n "$TS" ]
}

install_tailscale() {
	say "Installing Tailscale"
	if [ "$OS" = Linux ]; then
		command -v curl >/dev/null 2>&1 || die "curl is required to install Tailscale"
		curl -fsSL https://tailscale.com/install.sh | sh
		if command -v systemctl >/dev/null 2>&1; then
			as_root systemctl enable --now tailscaled
		fi
	else
		if ! command -v brew >/dev/null 2>&1; then
			die "install Tailscale from https://tailscale.com/download/mac (or install Homebrew), then run this again"
		fi
		brew install tailscale
		sudo brew services start tailscale
	fi
	find_tailscale || die "Tailscale was installed but its command was not found"
}

update_tailscale() {
	[ "$SKIP_UPDATE" = 1 ] && return 0
	say "Updating Tailscale to the latest release ($("$TS" version | head -n1) installed)"
	case "$TS_KIND" in
	brew)
		if brew list --formula tailscale >/dev/null 2>&1; then
			brew upgrade tailscale || warn "brew upgrade tailscale failed; continuing with the installed version"
			sudo brew services restart tailscale || true
		else
			ts update --yes || warn "could not update Tailscale; continuing with the installed version"
		fi
		;;
	app)
		# Recent Mac apps update themselves; 'tailscale update' refuses there.
		"$TS" update --yes >/dev/null 2>&1 ||
			say "The Tailscale Mac app updates itself (menu bar icon, Check for Updates, or the App Store); using $("$TS" version | head -n1)"
		;;
	linux)
		ts update --yes || warn "could not update Tailscale; continuing with the installed version"
		;;
	esac
}

# status_json is `tailscale status` for this machine only, or "" when the daemon is down.
status_json() { ts status --json --peers=false 2>/dev/null || true; }

backend_state() {
	status_json | sed -n 's/^[[:space:]]*"BackendState":[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1
}

self_dns_name() {
	local json name
	json="$(status_json)"
	if command -v jq >/dev/null 2>&1; then
		name="$(printf '%s' "$json" | jq -r '.Self.DNSName // empty')"
	else
		# With --peers=false the only DNSName in the document is this machine's.
		name="$(printf '%s' "$json" | sed -n 's/^[[:space:]]*"DNSName":[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)"
	fi
	printf '%s' "${name%.}"
}

tailnet_name() {
	if command -v jq >/dev/null 2>&1; then
		status_json | jq -r '.CurrentTailnet.Name // empty'
	fi
}

wait_for_daemon() {
	for _ in $(seq 1 20); do
		[ -n "$(backend_state)" ] && return 0
		sleep 1
	done
	if [ "$TS_KIND" = app ]; then
		open -a Tailscale 2>/dev/null || true
		for _ in $(seq 1 20); do
			[ -n "$(backend_state)" ] && return 0
			sleep 1
		done
	fi
	die "the Tailscale daemon is not answering; start Tailscale and run this again"
}

sign_in() {
	local state
	state="$(backend_state)"
	case "$state" in
	Running)
		local tailnet
		tailnet="$(tailnet_name)"
		say "Using the Tailscale account already signed in${tailnet:+ ($tailnet)}"
		return 0
		;;
	Stopped)
		say "Tailscale is signed in but stopped; connecting"
		ts up || die "tailscale up failed; connect from the Tailscale app or run 'tailscale up', then run this again"
		;;
	NeedsMachineAuth)
		say "This machine is waiting for an admin to approve it in the Tailscale admin console"
		;;
	*)
		say "Signing in to Tailscale (a login link opens or is printed below)"
		ts up || die "tailscale up failed"
		;;
	esac
	for _ in $(seq 1 120); do
		[ "$(backend_state)" = Running ] && return 0
		sleep 2
	done
	die "Tailscale did not connect (state: $(backend_state)); finish signing in and run this again"
}

public_url() {
	local host="$1"
	if [ "$FUNNEL_PORT" = 443 ]; then
		printf 'https://%s' "$host"
	else
		printf 'https://%s:%s' "$host" "$FUNNEL_PORT"
	fi
}

ingest_key() {
	command -v selfship >/dev/null 2>&1 || return 1
	selfship ingest-key 2>/dev/null
}

check_public() {
	local url="$1" ingest otlp root
	say "Checking $url (the first request can take a minute while Tailscale gets a certificate)"
	for _ in $(seq 1 12); do
		ingest="$(curl -s -o /dev/null -w '%{http_code}' --max-time 15 -X POST "$url$INGEST_PATH" || true)"
		case "$ingest" in
		401 | 403) break ;;
		esac
		sleep 5
	done
	case "$ingest" in
	401) say "Ingest endpoint answers and requires the key (401 without it)" ;;
	403) warn "Ingest endpoint answers but has no key yet; run 'selfship ingest-key'" ;;
	502) warn "Funnel is up but Selfship is not answering on $LOCAL_ADDR; run 'selfship start'" ;;
	*) warn "Ingest endpoint returned ${ingest:-no answer}; Funnel may still be starting. Retry: curl -X POST $url$INGEST_PATH" ;;
	esac

	otlp="$(curl -s -o /dev/null -w '%{http_code}' --max-time 15 -X POST "$url$OTLP_PATH/v1/logs" || true)"
	case "$otlp" in
	401 | 403) say "Telemetry endpoint answers and requires the key" ;;
	*) warn "Telemetry endpoint returned ${otlp:-no answer}; update Selfship if it is older than this script. Retry: curl -X POST $url$OTLP_PATH/v1/logs" ;;
	esac

	root="$(curl -s --max-time 15 "$url/" || true)"
	if printf '%s' "$root" | grep -qi 'selfship'; then
		warn "$url/ shows the Selfship UI. Another Funnel or serve rule publishes this webserver."
		warn "Run 'tailscale funnel status' and remove that rule; this script publishes only $INGEST_PATH and $OTLP_PATH."
		return 1
	fi
	say "The Selfship UI is not published at $url/"
}

turn_off() {
	find_tailscale || die "Tailscale is not installed"
	say "Removing the Funnel rules for $INGEST_PATH and $OTLP_PATH on port $FUNNEL_PORT"
	ts funnel --https="$FUNNEL_PORT" --set-path="$INGEST_PATH" off
	# An install from before $OTLP_PATH was published has no rule for it.
	ts funnel --https="$FUNNEL_PORT" --set-path="$OTLP_PATH" off 2>/dev/null || true
	say "Done. Cloud sessions can no longer post to this machine through Tailscale."
}

main() {
	if [ "$MODE" = off ]; then
		turn_off
		return
	fi

	command -v curl >/dev/null 2>&1 || die "curl is required"

	if find_tailscale; then
		update_tailscale
		find_tailscale
	else
		install_tailscale
	fi
	wait_for_daemon
	sign_in

	local host url key
	host="$(self_dns_name)"
	[ -n "$host" ] || die "could not read this machine's Tailscale name; turn on MagicDNS in the Tailscale admin console"

	if ! curl -sf --max-time 3 "http://$LOCAL_ADDR/health" >/dev/null; then
		warn "Selfship is not answering on $LOCAL_ADDR; run 'selfship start' (Funnel is set up either way)"
	fi

	say "Publishing $INGEST_PATH and $OTLP_PATH with Tailscale Funnel"
	say "If Funnel or HTTPS is not enabled on your tailnet, Tailscale prints a link to turn it on; open it and wait"
	ts funnel --bg --https="$FUNNEL_PORT" --set-path="$INGEST_PATH" "http://$LOCAL_ADDR$INGEST_PATH"
	ts funnel --bg --https="$FUNNEL_PORT" --set-path="$OTLP_PATH" "http://$LOCAL_ADDR$OTLP_PATH"

	url="$(public_url "$host")"
	key="$(ingest_key || true)"
	[ -n "$key" ] || warn "could not create the ingest key; install Selfship and run 'selfship ingest-key'"

	check_public "$url" || true

	cat <<EOF

Set these on the cloud machine, and use 'selfship-bridge --cloud <tool>' as the
agent's hook command (for example selfship-bridge --cloud claude_code):

  APTSY_INGEST_URL=$url
  APTSY_INGEST_KEY=${key:-<run: selfship ingest-key>}

To also record who ran each Claude Code session, its cost and tokens, set:

  CLAUDE_CODE_ENABLE_TELEMETRY=1
  OTEL_LOGS_EXPORTER=otlp
  OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
  OTEL_EXPORTER_OTLP_ENDPOINT=$url$OTLP_PATH
  OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer ${key:-<run: selfship ingest-key>}
  OTEL_LOGS_EXPORT_INTERVAL=1000

Anyone with the key can add chats to this machine. Rotate it with
'selfship ingest-key --rotate'. The Funnel rule stays after a reboot; remove it
with: $SELF --off
EOF
}

main
