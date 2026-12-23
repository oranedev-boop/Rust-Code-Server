#!/bin/sh
# 纯 POSIX sh，Android 的 mksh 也能跑。Android 上如果没有 /bin/sh，就用: sh ./start.sh
# 用法：cd 到本目录后 ./start.sh
DIR="$(cd "$(dirname "$0")" && pwd)"
cd "$DIR" || exit 1

if [ ! -x ./rustcode-go ]; then
  echo "[start][错误] 当前目录找不到可执行的 rustcode-go" >&2
  echo "             提示：不要放在 /sdcard（noexec），请放在 \$HOME 或 /data/local/tmp" >&2
  exit 1
fi
if [ ! -f ./vscweb/index.html ]; then
  echo "[start][警告] 缺少 vscweb/index.html，浏览器打开会 404" >&2
fi

mkdir -p logs
exec ./rustcode-go -config ./config/rustcode.json
