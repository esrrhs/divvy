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
# 固定身份签名：否则重编后 cdhash 变化会让辅助功能授权失效。
"$HERE/sign-macos.sh" "$OUT/gemini-watchdog" com.esrrhs.divvy.gemini-watchdog
echo "✅ installed: $OUT/gemini-watchdog"
