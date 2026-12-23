#!/bin/zsh
# Build the Loop Gemini helper and install it next to divvy.
# Requires Xcode Command Line Tools (swiftc) and macOS.
set -e
HERE="$(cd "$(dirname "$0")" && pwd)"
OUT="${1:-$HOME/Library/Application Support/divvy/bin}"
mkdir -p "$OUT"
# Build to a temp path first: overwriting a running binary in place can
# invalidate its code signature and make exec fail with SIGKILL (137).
swiftc -O -o "$OUT/.gemini-watchdog.new" "$HERE/gemini-watchdog.swift"
rm -f "$OUT/gemini-watchdog"
mv "$OUT/.gemini-watchdog.new" "$OUT/gemini-watchdog"
cp "$HERE/gemini-watchdog-config.json" "$OUT/config.json"
echo "✅ installed: $OUT/gemini-watchdog"
