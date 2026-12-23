#!/usr/bin/env bash
# RustCode-Server 启动脚本。必须在项目根目录执行：./build/start.sh
# 监听地址由 config/rustcode.json 的 network.mode 决定；启动后会打印带 token 的访问地址。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

[ -x "$ROOT/dist/rustcode-go" ] || {
  echo "[start][错误] 找不到 dist/rustcode-go，请先执行 ./build/build.sh" >&2
  exit 1
}

mkdir -p "$ROOT/logs"
exec "$ROOT/dist/rustcode-go" -config "$ROOT/config/rustcode.json"
