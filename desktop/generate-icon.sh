#!/bin/sh
# Regenerate the application icon on macOS using only built-in tools.
set -eu
cd "$(dirname "$0")"
work=$(mktemp -d "${TMPDIR:-/tmp}/relay-icon.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
iconset="$work/Relay.iconset"
mkdir "$iconset"
sips -s format png Relay.svg --out "$work/source.png" >/dev/null
for size in 16 32 128 256 512; do
  sips -z "$size" "$size" "$work/source.png" --out "$iconset/icon_${size}x${size}.png" >/dev/null
  pixels=$((size * 2))
  sips -z "$pixels" "$pixels" "$work/source.png" --out "$iconset/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns -o "$work/Relay.icns" "$iconset"
mv "$work/Relay.icns" Relay.icns
