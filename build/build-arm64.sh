#!/usr/bin/env bash
# RustCode-Server ARM64 交叉构建脚本（在 amd64/x86_64 机器上产出 linux/arm64 可执行文件）。
# 必须在项目根目录执行：./build/build-arm64.sh
#
# 产物全部是静态链接（不依赖目标机的 glibc / musl / 任何运行时）：
#   dist-arm64/rustcode-go        Go  + CGO_ENABLED=0        -> linux/arm64
#   dist-arm64/rustcode-server    Rust + aarch64-unknown-linux-musl（rust-lld 自包含链接）
#   dist-arm64/rustcode-patch / rustcode-icons / rustcode-verify  Go 工具
#
# 前置条件：
#   rustup target add aarch64-unknown-linux-musl
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

OUT="$ROOT/dist-arm64"
RUST_TARGET="aarch64-unknown-linux-musl"

log() { printf '[build-arm64] %s\n' "$*"; }
die() { printf '[build-arm64][错误] %s\n' "$*" >&2; exit 1; }

[ -f "$ROOT/vscweb/index.html" ] || die "vscweb/index.html 不存在"
[ -d "$ROOT/lib" ] || die "lib/ 目录不存在"

GO_BIN=""
if [ -x "$ROOT/lib/toolchain/go/bin/go" ]; then
  GO_BIN="$ROOT/lib/toolchain/go/bin/go"
elif command -v go >/dev/null 2>&1; then
  GO_BIN="$(command -v go)"
else
  die "找不到 Go 工具链"
fi

CARGO_BIN=""
if [ -x "$ROOT/lib/toolchain/cargo/bin/cargo" ]; then
  CARGO_BIN="$ROOT/lib/toolchain/cargo/bin/cargo"
elif [ -x "$HOME/.cargo/bin/cargo" ]; then
  CARGO_BIN="$HOME/.cargo/bin/cargo"
elif command -v cargo >/dev/null 2>&1; then
  CARGO_BIN="$(command -v cargo)"
else
  die "找不到 cargo"
fi

mkdir -p "$OUT"

# ---------- 1. Go：linux/arm64 静态 ----------
log "编译 Go 目标 linux/arm64 -> $OUT"
(
  cd "$ROOT/src-go"
  CGO_ENABLED=0 GOOS=linux GOARCH=arm64 "$GO_BIN" build -trimpath -ldflags "-s -w" -o "$OUT/rustcode-go" .
)
for pair in "patchweb:rustcode-patch" "makeicons:rustcode-icons" "verify:rustcode-verify"; do
  dir="${pair%%:*}"; name="${pair##*:}"
  log "编译 src-go/cmd/$dir -> $OUT/$name"
  (
    cd "$ROOT/src-go"
    CGO_ENABLED=0 GOOS=linux GOARCH=arm64 "$GO_BIN" build -trimpath -ldflags "-s -w" -o "$OUT/$name" "./cmd/$dir"
  )
done

# ---------- 2. Rust：aarch64-unknown-linux-musl 静态 ----------
log "编译 Rust 目标 $RUST_TARGET -> $OUT/rustcode-server"
(
  cd "$ROOT/src-rs"
  CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld \
  RUSTFLAGS="-C linker=rust-lld -C link-self-contained=yes" \
    "$CARGO_BIN" build --release --offline --target "$RUST_TARGET"
)
cp "$ROOT/src-rs/target/$RUST_TARGET/release/rustcode-server" "$OUT/rustcode-server"

chmod +x "$OUT"/*

log "产物："
ls -lh "$OUT"
log "校验（应全部为 aarch64 静态 ELF）："
for f in "$OUT"/rustcode-*; do
  printf '  %-28s ' "$(basename "$f")"
  if command -v file >/dev/null 2>&1; then file -b "$f"; else echo "(无 file 命令)"; fi
done
