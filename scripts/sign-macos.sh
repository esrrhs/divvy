#!/bin/zsh
# 用固定自签名身份签名一个 macOS 二进制，使辅助功能授权不随重编失效。
# 用法：sign-macos.sh <二进制路径> <identifier>
# 没有安装签名身份时只告警并返回 0，保证非 macOS / 没装证书的机器照常构建。
set -euo pipefail

BIN="${1:?用法: sign-macos.sh <二进制路径> <identifier>}"
IDENT="${2:?用法: sign-macos.sh <二进制路径> <identifier>}"
NAME="${DIVVY_CODESIGN_IDENTITY:-Divvy Local Signing}"

[[ "$(uname -s)" == "Darwin" ]] || exit 0
[[ -f "$BIN" ]] || { echo "❌ 找不到文件：$BIN" >&2; exit 1; }

if ! security find-identity -v -p codesigning 2>/dev/null | grep -qF "$NAME"; then
  echo "⚠️  未找到签名身份「$NAME」，跳过签名（先运行 scripts/setup-codesign.sh）"
  exit 0
fi

codesign --force --sign "$NAME" --identifier "$IDENT" --timestamp=none "$BIN"
echo "✅ signed: $BIN ($IDENT)"
