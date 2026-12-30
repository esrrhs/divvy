#!/bin/zsh
# 一次性安装 divvy 的固定自签名证书身份。
#
# 原因：go build / swiftc 产出的都是 ad-hoc（linker-signed）二进制，
# macOS 的辅助功能授权绑定的是 cdhash，重新编译后 cdhash 变了，
# 「系统设置 → 隐私与安全性 → 辅助功能」里那条旧记录就匹配不上
# （tccd 日志：Failed to match existing code requirement），表现为
# 勾还在但 AXIsProcessTrusted() 返回 false。
#
# 用固定自签名证书签名后，代码要求变成
#   designated => identifier "com.esrrhs.divvy" and certificate root = H"..."
# 只依赖证书，不依赖 cdhash，所以以后重编译不用重新授权。
#
# 证书和私钥会留在 ~/Library/Application Support/divvy/codesign/，
# 千万别删：删掉后重新生成会得到不同证书，已有授权又会失效。
set -euo pipefail

NAME="${DIVVY_CODESIGN_IDENTITY:-Divvy Local Signing}"
DIR="$HOME/Library/Application Support/divvy/codesign"
KEYCHAIN="$HOME/Library/Keychains/login.keychain-db"
PASS="${DIVVY_CODESIGN_PASS:-divvy-local}"

if security find-identity -v -p codesigning 2>/dev/null | grep -qF "$NAME"; then
  echo "✅ 签名身份已存在：$NAME"
  exit 0
fi

mkdir -p "$DIR"
chmod 700 "$DIR"
if [[ ! -f "$DIR/id.p12" ]]; then
  echo "→ 生成自签名证书：$NAME"
  openssl req -x509 -newkey rsa:2048 -sha256 -days 3650 -nodes \
    -keyout "$DIR/key.pem" -out "$DIR/cert.pem" \
    -subj "/CN=$NAME/O=Divvy/C=CN" \
    -addext "basicConstraints=critical,CA:false" \
    -addext "keyUsage=critical,digitalSignature" \
    -addext "extendedKeyUsage=critical,codeSigning" 2>/dev/null
  openssl pkcs12 -export -inkey "$DIR/key.pem" -in "$DIR/cert.pem" \
    -out "$DIR/id.p12" -passout "pass:$PASS" -name "$NAME"
  chmod 600 "$DIR/cert.pem" "$DIR/key.pem" "$DIR/id.p12"
fi

echo "→ 导入登录钥匙串（如弹出授权框请输入登录密码并允许）"
security import "$DIR/id.p12" -k "$KEYCHAIN" -f pkcs12 -P "$PASS" \
  -T /usr/bin/codesign -T /usr/bin/security >/dev/null
security add-trusted-cert -p codeSign -r trustRoot -k "$KEYCHAIN" "$DIR/cert.pem"

security find-identity -v -p codesigning 2>/dev/null | grep -qF "$NAME" || {
  echo "❌ 导入失败：未在钥匙串中找到「$NAME」" >&2
  exit 1
}
echo "✅ 已就绪：$NAME（之后重编译无需重新授权）"
