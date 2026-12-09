#!/bin/sh
# Rebuild dist/selfship when Go files change and restart it against ~/.selfship.
set -eu
cd "$(dirname "$0")/.."

bin=./dist/selfship
bridge=./dist/selfship-bridge
hook_bridge="${HOME}/.selfship/sship-oss/hooks/selfship-bridge"
pid=""

copy_bridge() {
	if [ -d "$(dirname "$hook_bridge")" ]; then
		cp "$bridge" "$hook_bridge"
		chmod +x "$hook_bridge"
	fi
}

stop_child() {
	if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
		kill -TERM "$pid" 2>/dev/null || true
		wait "$pid" 2>/dev/null || true
	fi
	pid=""
}

start_child() {
	"$bin" dev &
	pid=$!
}

cleanup() {
	stop_child
	printf '\nDev server stopped. The boot service stays off until you run: selfship start\n'
	exit 0
}

sources_newer_than() {
	find cmd internal go.mod go.sum \
		\( -name '*.go' -o -name 'go.mod' -o -name 'go.sum' \
			-o -name '*.templ' -o -name 'input.css' -o -name 'settings.js' \) \
		! -name '*_templ.go' \
		! -name '*_test.go' \
		-newer "$1" -print 2>/dev/null | head -n 1 || true
}

running() {
	"$bin" status 2>/dev/null | grep -q 'webserver: RUNNING'
}

make build

if running; then
	echo "Stopping the boot service so this process can use ~/.selfship."
	"$bin" stop
	i=0
	while running; do
		i=$((i + 1))
		if [ "$i" -gt 20 ]; then
			echo "The boot service is still running. Stop it with: selfship stop" >&2
			exit 1
		fi
		sleep 0.3
	done
fi

copy_bridge
stamp=$(mktemp)
touch "$stamp"
trap cleanup INT TERM
start_child
echo "Watching for Go changes. Dashboard: http://127.0.0.1:45117"

while true; do
	if [ -n "$(sources_newer_than "$stamp")" ]; then
		echo "Change detected, rebuilding."
		stop_child
		if make build; then
			touch "$stamp"
			copy_bridge
			start_child
		else
			echo "Build failed. The previous process is stopped until the next change." >&2
			touch "$stamp"
		fi
	elif [ -n "$pid" ] && ! kill -0 "$pid" 2>/dev/null; then
		echo "Dev server exited. It will start again after the next change." >&2
		pid=""
	fi
	sleep 0.5
done
