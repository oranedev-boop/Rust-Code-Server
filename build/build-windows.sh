#!/usr/bin/env bash
# RustCode-Server Windows 交叉构建脚本。必须在项目根目录执行：./build/build-windows.sh
#
# 产物（dist-windows/，可直接 zip 分发）：
#   bin/rustcode-server.exe   Rust 静态文件服务 + /ws/pty（x86_64-pc-windows-gnullvm）
#   bin/rustcode-go.exe       Go 会话/PTY 服务（Windows 走 ConPTY）
#   bin/rustcode-patch.exe    给 vscweb 打补丁
#   bin/rustcode-icons.exe    生成品牌图标
#   bin/rustcode-verify.exe   验收工具
#   config/rustcode.json      配置（backend.binary 指向 bin/rustcode-server.exe）
#   start.bat / README-Windows.md
#
# 前置条件：
#   1) rustup target add x86_64-pc-windows-gnullvm
#   2) Windows 导入库（libkernel32.a / libadvapi32.a / libntdll.a ...）
#      Linux 上来自 MSYS2 的 mingw-w64-x86_64-crt 解压目录；Windows 上是 C:\msys64\mingw64\lib。
#      用 RUSTCODE_MINGW_LIB=/path/to/mingw64/lib 指定，脚本也会自动探测常见位置。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

OUT="$ROOT/dist-windows"
TARGET="x86_64-pc-windows-gnullvm"
STUB_OUT="$ROOT/build/.cache/windows/lib"

log() { printf '[build-windows] %s\n' "$*"; }
die() { printf '[build-windows][错误] %s\n' "$*" >&2; exit 1; }

[ -f "$ROOT/vscweb/index.html" ] || die "vscweb/index.html 不存在"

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

# ---------- 0. 找 Windows 导入库 ----------
MINGW_LIB="${RUSTCODE_MINGW_LIB:-}"
if [ -z "$MINGW_LIB" ]; then
  for cand in \
    "/tmp/mingw/mingw64/lib" \
    "/usr/x86_64-w64-mingw32/lib" \
    "/c/msys64/mingw64/lib" \
    "C:/msys64/mingw64/lib"
  do
    if [ -f "$cand/libkernel32.a" ]; then MINGW_LIB="$cand"; break; fi
  done
fi
if [ -z "$MINGW_LIB" ] || [ ! -f "$MINGW_LIB/libkernel32.a" ]; then
  die "找不到 Windows 导入库（libkernel32.a）。请安装 MSYS2 mingw-w64-x86_64-crt，或设置 RUSTCODE_MINGW_LIB=<...>/mingw64/lib"
fi
log "Windows 导入库: $MINGW_LIB"

rm -rf "$OUT"
mkdir -p "$OUT/bin" "$OUT/config" "$OUT/logs" "$STUB_OUT"

# ---------- 1. _Unwind_* 桩库，伪装成 libunwind.a ----------
log "构建链接桩库 tools/unwind-stub"
(
  cd "$ROOT/tools/unwind-stub"
  RUSTFLAGS="-C panic=abort" "$CARGO_BIN" build --release --offline --target "$TARGET"
)
cp "$ROOT/tools/unwind-stub/target/$TARGET/release/libunwind_stub.a" "$STUB_OUT/libunwind.a"

# ---------- 2. Rust：静态服务 ----------
log "编译 Rust 目标 $TARGET -> bin/rustcode-server.exe"
(
  cd "$ROOT/src-rs"
  RUSTFLAGS="-C linker=rust-lld -C link-self-contained=yes -C panic=abort -L $STUB_OUT -L $MINGW_LIB" \
    "$CARGO_BIN" build --release --offline --target "$TARGET"
)
cp "$ROOT/src-rs/target/$TARGET/release/rustcode-server.exe" "$OUT/bin/rustcode-server.exe"

# ---------- 3. Go：会话服务 + 三个工具 ----------
log "编译 Go 目标 windows/amd64"
(
  cd "$ROOT/src-go"
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 "$GO_BIN" build -trimpath -ldflags "-s -w" -o "$OUT/bin/rustcode-go.exe" .
)
for pair in "patchweb:rustcode-patch" "makeicons:rustcode-icons" "verify:rustcode-verify"; do
  dir="${pair%%:*}"; name="${pair##*:}"
  (
    cd "$ROOT/src-go"
    CGO_ENABLED=0 GOOS=windows GOARCH=amd64 "$GO_BIN" build -trimpath -ldflags "-s -w" -o "$OUT/bin/$name.exe" "./cmd/$dir"
  )
done

# ---------- 4. 配置与脚本 ----------
cp "$ROOT/build/windows/rustcode.json" "$OUT/config/rustcode.json"
cp "$ROOT/build/windows/start.bat" "$OUT/start.bat"
cp "$ROOT/build/windows/README-Windows.md" "$OUT/README-Windows.md"

log "产物："
ls -lh "$OUT/bin"
log "文件类型："
for f in "$OUT"/bin/*.exe; do printf '  %-26s ' "$(basename "$f")"; file -b "$f"; done

log "完成。要出可分发的 zip 请执行 ./build/package.sh"
