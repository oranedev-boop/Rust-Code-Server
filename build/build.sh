#!/usr/bin/env bash
# RustCode-Server 构建脚本。必须在项目根目录执行：./build/build.sh
# 设计原则：
#   - 只依赖 Go 与 Rust 两套工具链，不依赖 Python / Node / Bun；
#   - 优先使用 lib/toolchain 下随项目分发的工具链，找不到才回退 PATH 并告警；
#   - 产物只写入 dist/，不改动源码（vscweb 补丁是幂等重写，属于构建步骤）。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

log() { printf '[build] %s\n' "$*"; }
die() { printf '[build][错误] %s\n' "$*" >&2; exit 1; }

log "项目根目录: $ROOT"

# ---------- 1. 依赖检查 ----------
[ -f "$ROOT/vscweb/index.html" ] || die "vscweb/index.html 不存在，无法构建"
[ -f "$ROOT/config/rustcode.json" ] || die "config/rustcode.json 不存在"
[ -d "$ROOT/lib" ] || die "lib/ 目录不存在"

GO_BIN=""
if [ -x "$ROOT/lib/toolchain/go/bin/go" ]; then
  GO_BIN="$ROOT/lib/toolchain/go/bin/go"
elif command -v go >/dev/null 2>&1; then
  GO_BIN="$(command -v go)"
  log "告警: 未找到 lib/toolchain/go，回退到系统 Go（$(go version)）。要完全自包含，请把 Go 工具链放到 lib/toolchain/go/"
else
  die "找不到 Go 工具链（既不使用 lib/toolchain/go，也没有系统 Go）"
fi

CARGO_BIN=""
if [ -x "$ROOT/lib/toolchain/cargo/bin/cargo" ]; then
  CARGO_BIN="$ROOT/lib/toolchain/cargo/bin/cargo"
elif [ -x "$HOME/.cargo/bin/cargo" ]; then
  CARGO_BIN="$HOME/.cargo/bin/cargo"
elif command -v cargo >/dev/null 2>&1; then
  CARGO_BIN="$(command -v cargo)"
else
  die "找不到 cargo。请安装 Rust 工具链，或放到 lib/toolchain/cargo/"
fi
log "Go: $GO_BIN"
log "Cargo: $CARGO_BIN"

mkdir -p "$ROOT/dist" "$ROOT/logs"

# ---------- 2. 编译 Go（pty 服务 + 三个构建/验收工具） ----------
log "编译 src-go           -> dist/rustcode-go"
(
  cd "$ROOT/src-go"
  CGO_ENABLED=0 "$GO_BIN" build -trimpath -ldflags "-s -w" -o "$ROOT/dist/rustcode-go" .
)

build_tool() { # $1=cmd 目录名  $2=产物名
  log "编译 src-go/cmd/$1 -> dist/$2"
  (
    cd "$ROOT/src-go"
    CGO_ENABLED=0 "$GO_BIN" build -trimpath -ldflags "-s -w" -o "$ROOT/dist/$2" "./cmd/$1"
  )
}

build_tool patchweb  rustcode-patch
build_tool makeicons rustcode-icons
build_tool verify    rustcode-verify

# ---------- 3. 编译 Rust（静态服务 + /ws/pty 转发） ----------
log "编译 src-rs           -> dist/rustcode-server"
(
  cd "$ROOT/src-rs"
  "$CARGO_BIN" build --release --offline
)
cp "$ROOT/src-rs/target/release/rustcode-server" "$ROOT/dist/rustcode-server"

chmod +x "$ROOT/dist/rustcode-go" "$ROOT/dist/rustcode-server" \
         "$ROOT/dist/rustcode-patch" "$ROOT/dist/rustcode-icons" "$ROOT/dist/rustcode-verify"

# ---------- 4. 应用 vscweb 补丁（Go 工具，幂等） ----------
log "应用 vscweb 补丁（幂等）"
"$ROOT/dist/rustcode-patch"

# ---------- 5. 生成品牌图标（Go 工具） ----------
log "生成品牌图标"
"$ROOT/dist/rustcode-icons"

log "构建完成："
ls -lh "$ROOT/dist"
