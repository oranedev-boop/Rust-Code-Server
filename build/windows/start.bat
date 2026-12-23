@echo off
rem RustCode-Server Windows 启动脚本
rem 用法：双击，或在 cmd/终端里执行  start.bat
rem 监听地址由 config\rustcode.json 的 network.mode 决定（默认 lan：内网可访问）。
setlocal
cd /d "%~dp0"

if not exist "bin\rustcode-go.exe" (
  echo [start][error] 缺少 bin\rustcode-go.exe
  pause
  exit /b 1
)
if not exist "vscweb\index.html" (
  echo [start][warn] 没找到 vscweb\index.html
  echo              请把 VS Code Web 构建出来的 vscweb 目录放到本目录下，
  echo              或修改 config\rustcode.json 里的 "static" 指向它的绝对路径。
)
if not exist "logs" mkdir "logs"

bin\rustcode-go.exe -config "config\rustcode.json"
pause
