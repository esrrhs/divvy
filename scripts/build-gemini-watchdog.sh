#!/bin/zsh
# Build the Loop Gemini helper and install it next to divvy.
# Requires Xcode Command Line Tools (swiftc) and macOS.
set -e
HERE="$(cd "$(dirname "$0")" && pwd)"
OUT="${1:-$HOME/Library/Application Support/divvy/bin}"
mkdir -p "$OUT"
swiftc -O -o "$OUT/gemini-watchdog" "$HERE/gemini-watchdog.swift"
cp "$HERE/gemini-watchdog-config.json" "$OUT/config.json"
echo "✅ installed: $OUT/gemini-watchdog"
