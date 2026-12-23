# RustCode-Server · Windows 版说明

本目录是 Windows x64 的可运行包，只依赖 Windows 自带的组件，不需要装 Go / Rust / Node / Python。

```
RustCode-Server-Windows\
  bin\
    rustcode-server.exe   Rust：静态文件服务 + WebSocket 转发（/ws/pty）
    rustcode-go.exe       Go：会话与 PTY 管理（Windows 用 ConPTY）
    rustcode-patch.exe    给 vscweb 打补丁（首次准备前端时用一次）
    rustcode-icons.exe    生成品牌图标（可选）
    rustcode-verify.exe   验收工具（可选）
  config\rustcode.json    配置：端口、网络模式、shell、静态目录
  start.bat               启动
  logs\                   运行日志（自动创建）
  vscweb\                 前端（已自带：原版产物 + 补丁 + 品牌图标）
```

## 1. 系统要求

- Windows 10 1809 及以上，或 Windows 11（ConPTY 从 1809 才有）
- x64

## 2. 前端目录（已自带）

包内 `vscweb\` 就是完整前端，开箱可用，不需要再拉源码。

只有在你要换前端版本时才需要：把新的 `vscweb` 覆盖进来，然后跑一次补丁工具（幂等）：

```
bin\rustcode-patch.exe
bin\rustcode-icons.exe
```

## 3. 启动

双击 `start.bat`，或在终端里：

```
start.bat
```

启动后控制台会打印一行 `RUSTCODE_READY {...}`，里面有带 token 的访问地址，例如：

```
http://127.0.0.1:8765/?token=xxxxxxxx
http://192.168.1.23:8765/?token=xxxxxxxx
```

第二条就是内网地址：同一局域网内的手机、平板、别的电脑，用这个地址就能打开同一个 IDE
（不是只限本机）。token 每次启动都会变。

## 4. 网络模式

`config\rustcode.json` 里 `network.mode`：

| 值 | 含义 |
| --- | --- |
| `loopback` | 只监听 127.0.0.1，仅本机可访问 |
| `lan` | 监听 0.0.0.0，同一内网可访问（默认） |
| `any` | 监听 0.0.0.0，公网可达（需要自己保证 token 不外泄） |

`lan` / `any` 强制要求 `security.token = true`，否则拒绝启动。

Windows 防火墙第一次会弹窗，要允许 `rustcode-server.exe` 访问专用网络，否则内网设备连不上。

## 5. 终端用的是哪个 shell

默认 `cmd.exe`。改成 PowerShell 7：

```json
"windows_shell": "C:\\Program Files\\PowerShell\\7\\pwsh.exe"
```

Windows 版终端走 ConPTY，`vim`、`top`（GOW/Cygwin 版）、`ssh` 这类全屏程序可以正常用。

## 6. 已知限制（务必先看）

- **Windows 侧的 ConPTY 代码没有在真机上验证过**：本项目在 Linux 上交叉编译，能编出 PE32+ 可执行文件，
  但没有 Windows 机器实跑。第一次跑如果终端不工作，看 `logs\go.log`，把报错发我。
- Rust 二进制用 `panic=abort` + 符号桩链接（`tools/unwind-stub`），所以 Rust 侧 panic 会直接退出进程而不是展开栈；
  Go 侧会检测到子进程退出并打印日志。
- 单个 Rust 进程同时服务静态文件和 `/ws/pty` 转发；Go 只监听 127.0.0.1，不对外暴露。
- 包里的 `vscweb` 已含终端桥补丁与品牌图标；如果被替换成原版，必须重跑 `bin\rustcode-patch.exe`。

## 7. 从源码重新构建

在项目根目录（需要 Go、Rust、MSYS2 的 mingw64 导入库）：

```
bash build/build-windows.sh
```

Windows 本机也可以构建：装 rustup + Go + MSYS2，设 `RUSTCODE_MINGW_LIB=C:\msys64\mingw64\lib` 后跑同一个脚本。
用 MSVC 工具链时把目标换成 `x86_64-pc-windows-msvc` 并去掉 `-L` 相关参数。
