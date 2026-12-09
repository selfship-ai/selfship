#!/bin/sh
# Build the local UI without Node.
# templ generates Go from .templ files.
# The Tailwind standalone executable plus the daisyUI plugin file compile CSS.
set -eu
cd "$(dirname "$0")/.."

ui="internal/webserver/uiassets"
tw_version="v4.3.3"
daisy_version="v5.7.46"

go tool templ generate ./internal/webserver

os=$(uname -s)
arch=$(uname -m)
case "$os-$arch" in
Darwin-arm64) asset="tailwindcss-macos-arm64" ;;
Darwin-x86_64) asset="tailwindcss-macos-x64" ;;
Linux-x86_64) asset="tailwindcss-linux-x64" ;;
Linux-aarch64 | Linux-arm64) asset="tailwindcss-linux-arm64" ;;
*)
	echo "No Tailwind standalone build for $os-$arch" >&2
	exit 1
	;;
esac

mkdir -p "$ui/bin"
bin="$ui/bin/tailwindcss"
if [ ! -x "$bin" ] || ! grep -q "$tw_version" "$ui/bin/VERSION" 2>/dev/null; then
	curl -fsSL -o "$bin" "https://github.com/tailwindlabs/tailwindcss/releases/download/${tw_version}/${asset}"
	chmod +x "$bin"
	printf '%s\n' "$tw_version" >"$ui/bin/VERSION"
fi

if [ ! -f "$ui/daisyui.mjs" ] || ! grep -q "$daisy_version" "$ui/daisyui.version" 2>/dev/null; then
	curl -fsSL -o "$ui/daisyui.mjs" "https://github.com/saadeghi/daisyui/releases/download/${daisy_version}/daisyui.mjs"
	curl -fsSL -o "$ui/daisyui-theme.mjs" "https://github.com/saadeghi/daisyui/releases/download/${daisy_version}/daisyui-theme.mjs"
	printf '%s\n' "$daisy_version" >"$ui/daisyui.version"
fi

"$bin" -i "$ui/input.css" -o "$ui/app.css" --minify
