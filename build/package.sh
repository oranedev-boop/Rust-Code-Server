#!/usr/bin/env bash
# 打三个分发包（必须在项目根目录执行：./build/package.sh）
#   RustCode-Server-arm64.zip         Linux/Android arm64 运行时
#   RustCode-Server-Windows-x64.zip   Windows x64 运行时
#   RustCode-Server-src.zip           源码（不含 185MB 的 vscweb 主体）
# 只用 bash + zip，不引入 Python/Node。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/rustcode-pkg.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT

log() { printf '[package] %s\n' "$*"; }

# ---------- 1. arm64 运行时（自带 vscweb） ----------
log "打包 arm64（含 vscweb）"
A="$TMP/RustCode-Server-arm64"
mkdir -p "$A/config"
cp dist-arm64/* "$A/"
cp build/arm64/rustcode.json "$A/config/rustcode.json"
cp build/arm64/start.sh "$A/start.sh"
chmod +x "$A/start.sh"
cp build/README-ARM64.md "$A/README-ARM64.md"
cp -a vscweb "$A/vscweb"
rm -f RustCode-Server-arm64.zip
( cd "$TMP" && zip -qr -9 "$ROOT/RustCode-Server-arm64.zip" RustCode-Server-arm64 )

# ---------- 2. Windows 运行时（自带 vscweb） ----------
if [ -d dist-windows ] && [ -f dist-windows/bin/rustcode-server.exe ]; then
  log "打包 windows（含 vscweb）"
  rm -rf dist-windows/vscweb
  cp -a vscweb dist-windows/vscweb
  rm -f RustCode-Server-Windows-x64.zip
  ( cd dist-windows && zip -qr -9 "$ROOT/RustCode-Server-Windows-x64.zip" . )
else
  log "跳过 windows（先跑 ./build/build-windows.sh）"
fi

# ---------- 3. 源码 ----------
log "打包源码"
S="$TMP/RustCode-Server-src"
mkdir -p "$S"
cp README.md SOURCE-README.md "$S/"
cp -r src-go src-rs build config lib tools "$S/"
rm -rf "$S/src-rs/target" "$S/build/.cache"
find "$S" -type d -name target -prune -exec rm -rf {} + 2>/dev/null || true
cp build/README-ARM64.md "$S/" 2>/dev/null || true
mkdir -p "$S/vscweb"
cp -r vscweb/rustcode "$S/vscweb/"
cp vscweb/RUSTCODE_PATCHES.md vscweb/manifest.json "$S/vscweb/" 2>/dev/null || true
cp vscweb/favicon.ico vscweb/code-192.png vscweb/code-512.png "$S/vscweb/" 2>/dev/null || true
rm -f RustCode-Server-src.zip
( cd "$TMP" && zip -qr "$ROOT/RustCode-Server-src.zip" RustCode-Server-src )

log "完成："
ls -lh RustCode-Server-*.zip
log "sha256："
sha256sum RustCode-Server-*.zip
