# RustCode-Server

仅在本机运行的 Web IDE 服务：**前端是 VS Code Web 原件**（底部 Panel 的 Terminal 标签），
**Rust** 负责静态资源与 WebSocket 转发，**Golang** 负责 PTY（伪终端）与 shell 生命周期。

> PTY ≠ TTY。本项目代码、变量名、协议字段与文档中一律使用 `pty`。

## 为什么比原版 code-server 快

原版 code-server 是 **Node 进程**：HTTP、WebSocket、静态文件、终端全都排在一个事件循环里，
终端还依赖 `node-pty` 这个原生模块。本项目把这一层整个拿掉：

| 环节 | 原版 code-server | 本项目 |
| --- | --- | --- |
| 静态文件 | Node `fs.createReadStream` + stream 管道 | Rust 直接 `open`/`read`/`write` 到 socket |
| 终端 | `node-pty` 原生模块 + Node 回调 | Go 直接 `read`/`write` pty 主设备 fd |
| 转发 | 单进程内多跳 | Rust `/ws/pty` ↔ Go `/pty`，两跳固定路径 |
| 运行时 | 需要 Node + `node_modules` | 静态二进制，无解释器、无依赖 |
| 扩展宿主 | 另起进程 | 不启动 |

没有 JS 运行时、没有 GC 抖动、没有 `node_modules` 解析，也没有事件循环把
28.7MB 的 `workbench.web.main.internal.js` 和终端字节流排在一个队列里。

**关于"快 3.5 倍"这个数**：是使用者在自己的机器上实测得出的（对比原版 code-server），
本仓库没有内置基准测试，也没有把它写成通用结论。要可复现的数字，就跑 `src-go/cmd/bench`（待补）。

## 数据流

```
VS Code Web 原版 Terminal Panel
              ↕
       xterm.js 终端实例
              ↕
       WebSocket /ws/pty           (Rust, 默认 127.0.0.1:8765，可开内网/公网)
              ↕
          Rust 后端
              ↕
   回环 WebSocket ws://127.0.0.1:8766/pty   (纯转发，不解码)
              ↕
        Golang PTY
              ↕
      本机 shell 及子进程
```

## 目录

```
RustCode-Server/
├── build/          构建与启动脚本（build.sh / start.sh / build-arm64.sh / build-windows.sh）
├── config/         rustcode.json（唯一配置来源）
├── dist/           构建产物：rustcode-go、rustcode-server
├── dist-arm64/     Linux / Android arm64 静态产物
├── dist-windows/   Windows x64 产物（含 start.bat）
├── tools/          构建辅助（unwind-stub：Windows 交叉链接用的符号桩）
├── lib/            随项目分发的依赖说明（见 lib/README.md）
├── logs/           go.log、rustcode-server.log
├── src-go/         Golang：PTY、WebSocket 服务、Rust 后端守护
├── src-rs/         Rust：静态服务、/ws/pty 转发、令牌校验
└── vscweb/         VS Code Web（原版产物 + 本项目的 pty 桥接补丁）
```

## 构建

在项目根目录执行：

```bash
./build/build.sh
```

它会做五件事：

1. 检查 `lib/`、`vscweb/`、`config/` 与工具链（优先 `lib/toolchain/`，否则回退系统并告警）；
2. 编译 `src-go/` → `dist/rustcode-go`；
3. 编译 `src-rs/` → `dist/rustcode-server`（`cargo build --release --offline`，零第三方 crate）；
4. 运行 `dist/rustcode-patch`（Go 工具），把 pty 桥接代码内联进 VS Code Web bundle（幂等）；
5. 运行 `dist/rustcode-icons`（Go 工具），由主图生成 favicon 与 PWA 图标。

三平台分别用哪个脚本：

| 目标 | 命令 | 产物目录 | 链接方式 |
| --- | --- | --- | --- |
| Linux / Android arm64 | `./build/build-arm64.sh` | `dist-arm64/` | 全静态（Go `CGO_ENABLED=0`；Rust `aarch64-unknown-linux-musl` + `rust-lld` 自包含） |
| Windows x64 | `./build/build-windows.sh` | `dist-windows/` | `x86_64-pc-windows-gnullvm` + `panic=abort` + `tools/unwind-stub` 符号桩 |
| 本机（Linux x64） | `./build/build.sh` | `dist/` | 本机动态链接 |

构建 Windows 版需要 MSYS2 的 mingw64 导入库（`libkernel32.a` 等），用 `RUSTCODE_MINGW_LIB` 指向它：

```bash
RUSTCODE_MINGW_LIB=/path/to/mingw64/lib ./build/build-windows.sh
```

## 分发包

三个 zip 都由 `./build/package.sh` 生成，**运行时包都自带完整 `vscweb`**（解压即用，不用再拉前端）：

| 包 | 体积 | 内容 |
| --- | --- | --- |
| `RustCode-Server-arm64.zip` | 约 40 MB | 5 个 arm64 静态二进制 + `vscweb/` + `config/` + `start.sh` + `README-ARM64.md` |
| `RustCode-Server-Windows-x64.zip` | 约 40 MB | 5 个 `.exe` + `vscweb/` + `config/` + `start.bat` + `README-Windows.md` |
| `RustCode-Server-src.zip` | 约 430 KB | 源码；不含 `vscweb` 主体（见包内 `SOURCE-README.md`） |

包内的 `vscweb` 已经打好终端桥补丁、换好品牌图标，所以解压后不需要再跑 `rustcode-patch`。

## 启动

在项目根目录执行：

```bash
./build/start.sh
```

启动后终端会打印带令牌的访问地址（绑定 `0.0.0.0` 时会同时打印内网地址与本机地址），形如：

```
Rust 后端已就绪 (pid=1234)
访问地址: http://192.168.1.23:8765/?token=xxxxxxxx
访问地址: http://127.0.0.1:8765/?token=xxxxxxxx
pty WebSocket 监听于 ws://127.0.0.1:8766/pty
```

用浏览器打开该地址即可。**必须带 `?token=`**，否则返回 403；首次访问会写入 `rustcode_token` Cookie，后续静态资源与 `/ws/pty` 依赖该 Cookie。

## 网络访问（内网 / 公网）

由 `config/rustcode.json` 的 `network.mode` 控制，启动时由 Rust 校验：

| mode | `rust.host` 允许值 | 行为 |
| --- | --- | --- |
| `loopback`（最安全，原行为） | `127.0.0.1` / `::1` | 只有本机能访问 |
| `lan`（默认） | `0.0.0.0` / `::` / 任一网卡 IP | 同一局域网的其它设备可用该机器 IP 访问 |
| `any` | 同上 | 与 `lan` 同义，语义上表示"可能被公网暴露" |

```jsonc
{
  "rust":    { "host": "0.0.0.0", "port": 8765 },
  "go":      { "host": "127.0.0.1", "port": 8766 },
  "network": { "mode": "lan" },
  "security":{ "token": true }
}
```

要点：

1. **Go 的 `/pty` 永远只监听回环**，绝不对外；外部流量只进 Rust，由 Rust 转发，PTY 不直接暴露。
2. 非 `loopback` 模式下 Rust **强制要求** `security.token=true`，否则拒绝启动（避免裸奔的远程 shell）。
3. 令牌仍是唯一凭证：内网里任何人拿到带 `?token=` 的 URL 就能拿到 shell，等价于把本机 shell 交给对方。**不要把该 URL 发到公开场合**。
4. 当前没有 TLS。走公网时明文 WebSocket 可被同链路嗅探（含令牌），公网使用请自行置于反代（Caddy/Nginx）+ HTTPS/`wss` 之后，或改用 SSH 隧道。
5. Go 侧启动时会把 Rust 打印的每个地址原样转发到 `logs/go.log`，便于复制给同网络的其它设备。

## 令牌与免登录

默认 `security.token = true`：每次启动随机生成 32 位十六进制令牌，必须带 `?token=` 或
先访问过带 token 的地址（服务端会种 `rustcode_token` HttpOnly Cookie）才能打开页面，否则 403。

`network.mode` 是 `lan` / `any` 时，令牌是强制项——这是防止"把 IDE 连同 shell 一起挂到内网上"的兜底。
要改，有三个正当做法：

| 需求 | 配置 | 效果 |
| --- | --- | --- |
| 完全不要令牌，只本机用 | `"network": {"mode": "loopback"}` + `"security": {"token": false}` | 只有 127.0.0.1 能连，无鉴权 |
| 地址要能长期收藏 | `"security": {"token": true, "fixed_token": "你的口令"}` | 令牌固定，重启不变；内网仍可访问 |
| 内网彻底不要令牌 | `"security": {"token": false, "allow_insecure_lan": true}` | 同网段任何人可直接打开（启动会打警告） |

第三种必须显式写 `allow_insecure_lan: true`，否则拒绝启动并提示缺哪一项——
不是报个错让你猜，而是直接告诉你该加什么。

## 本机验收

```bash
# 1) 协议级：pty.create / input / resize / close
./dist/rustcode-verify pty <token>

# 2) 浏览器级：需要先启动带调试端口的 Chromium
chromium --headless=new --no-sandbox --disable-gpu \
         --remote-debugging-port=9222 --user-data-dir=/tmp/chr-profile about:blank &
./dist/rustcode-verify browser "http://127.0.0.1:8765/?token=<token>" 9222
```

`rustcode-verify browser` 会：等 workbench 加载 → 按 `Ctrl+`` → 等待 `.xterm` → 输入 `echo hello` → 断言屏幕出现 `hello`。

## 品牌图标

`vscweb/` 里 Code-OSS 的社区图标已就地替换为本项目商标（同名覆盖，引用路径不变）：

| 文件 | 用途 |
| --- | --- |
| `vscweb/favicon.ico` | 浏览器标签页图标，多尺寸 16/32/48/64/128/256 |
| `vscweb/code-192.png` | PWA 192×192，同时被 `index.html` 用作 `apple-touch-icon` |
| `vscweb/code-512.png` | PWA 512×512 |
| `vscweb/rustcode/brand/logo-master.png` | 主图 938×938，已裁掉黑边与"AI生成"角标、右下角水印 |

`manifest.json` 的 `name` / `short_name` 已改为 `RustCode-Server` / `RustCode`。
换标时只需替换 `vscweb/rustcode/brand/logo-master.png` 后重新生成三个尺寸：

```bash
./dist/rustcode-icons
```

## 在 Android / Termux 上运行

`build/build-arm64.sh` 产出的 5 个二进制是**完全静态**的：

- `rustcode-server`：`aarch64-unknown-linux-musl`，musl libc 静态链接；
- `rustcode-go` 等 Go 程序：`CGO_ENABLED=0`，不链接 libc。

核验方式（应看不到 `NEEDED` 也没有 `INTERP`）：

```bash
readelf -d dist-arm64/rustcode-server | grep NEEDED   # 无输出
readelf -l dist-arm64/rustcode-server | grep interpreter  # 无输出
```

### 放置位置（重要）

Android 的 `/sdcard` 是 `noexec` 且有 SELinux 限制，二进制放在那里**一定**跑不起来。放在：

- Termux 家目录：`/data/data/com.termux/files/home/RustCode-Server`
- 或 adb shell：`/data/local/tmp/RustCode-Server`

```bash
chmod +x rustcode-go rustcode-server rustcode-patch rustcode-icons rustcode-verify start.sh
./rustcode-patch      # 首次：给 vscweb 打 pty 桥接补丁
./start.sh            # 启动，打印 http://127.0.0.1:8765/?token=...
```

Android 上监听 8765（>1024）不需要 root；想在手机浏览器里打开就用 `127.0.0.1`，想让同一 Wi-Fi 的电脑访问就用打印出来的局域网地址。

### shell 兜底

Android 没有 `/bin/bash`。`src-go/session.go` 的 `resolveShell()` 会按顺序找一个真实存在且可执行的 shell：

1. 前端请求指定的 shell；
2. `terminal.linux_shell`；
3. `$SHELL`；
4. `terminal.shell_candidates` 列表；
5. `$PREFIX/bin/bash`、`$PREFIX/bin/sh`（Termux 前缀可能被改）；
6. `/data/data/com.termux/files/usr/bin/bash`、`.../sh`；
7. `/system/bin/sh`、`/bin/bash`、`/usr/bin/bash`、`/bin/sh`、`/usr/bin/sh`。

全部不存在时报错会列出所有尝试过的路径，不会静默失败。

### 已知的 Android 限制

1. **PTY 依赖 `/dev/ptmx` 与 `/dev/pts/N`**。绝大多数 ROM 允许普通应用使用；个别 ROM 的 SELinux 策略会拒绝，此时启动终端会明确报 `打开 /dev/ptmx 失败: permission denied`，只能刷允许的 ROM 或用 root。
2. **未在真机验证**：构建机是 x86_64，只验证了编译成功、`file`/`readelf` 显示完全静态。真机结论以你实测为准。
3. Android 10+ 的后台限制可能杀掉 Go 进程，长时间运行建议配合 Termux 的 `termux-wake-lock`。

## Windows 版

`./build/build-windows.sh` 产出 `RustCode-Server-Windows-x64.zip`，解压后：

```
bin\rustcode-server.exe   Rust 静态服务 + /ws/pty 转发
bin\rustcode-go.exe       Go 会话服务，Windows 下用 ConPTY
bin\rustcode-patch.exe    给 vscweb 打补丁
config\rustcode.json      已把 backend.binary 指向 bin\rustcode-server.exe
start.bat                  双击启动
```

终端实现换成 ConPTY（`CreatePseudoConsole` + `ResizePseudoConsole`），因为 Windows 没有 `/dev/ptmx`：

- `src-go/pty_windows.go`：ConPTY 创建/读写/改尺寸/关闭，`CreateProcess` 用
  `PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE` 把伪终端交给子进程；
- 子进程放进 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` 的 Job Object，会话关闭时整棵树一起结束；
- `src-go/proc_unix.go`（`!windows`）与 `pty_windows.go` 各自实现 `process` 接口，`session.go` 不再直接碰 `syscall`；
- 令牌熵源：Unix 读 `/dev/urandom`，Windows 调 `advapi32!SystemFunction036`（RtlGenRandom）。

Windows 相关已知限制见 `build/windows/README-Windows.md`：本机是 Linux，ConPTY 部分只做到了交叉编译通过 + PE32+ 结构正确，**没有在 Windows 真机跑过**。

## 当前阶段范围

已完成：PTY 服务、静态服务、`/ws/pty` 转发、原版 Terminal 面板接入、构建/启动/验收脚本、默认配置。

未做（按计划留到后续阶段）：扩展宿主、扩展市场本地化、LSP 管理、自动更新、云端同步、移动端适配、公网部署、性能优化。

## 已知问题

见本文件末尾"已知问题"一节（与每次交付回复中的清单保持一致）。

## 已知问题

1. **Go 侧 PTY 实现 Linux 与 Windows**：Linux 用 `/dev/ptmx`，Windows 用 ConPTY；macOS 等其它平台由 `src-go/pty_unsupported.go` 显式报错，不做静默降级。
2. **会话不可接管**。`attachToProcess` / `reviveTerminalProcesses` 目前返回 `undefined`，浏览器刷新后旧终端不会被重新附着（旧 pty 随连接关闭被回收）。
3. **没有文件系统 provider**。纯 VS Code Web 无法打开本地文件夹，本阶段只保证 Terminal 面板可用。
4. **Shell Integration 能力有限**。命令装饰、命令导航依赖远端注入脚本，本实现未注入，相关 UI 可能不显示。
5. **无流控**。终端输出直接转发，依赖 TCP 背压；超大输出（如 `yes`）可能让页面变慢。
6. **对外访问无 TLS、无账号体系**。`network.mode=lan/any` 只靠单个共享令牌鉴权，没有用户名/密码、没有按人撤销、没有登录失败限速；明文 `ws://` 在公网可被嗅探。公网暴露必须自行加 HTTPS 反代或 SSH 隧道。
7. **内网地址探测取的是出口网卡地址**（UDP connect 到 1.1.1.1 取 `local_addr`），多网卡或没有外网时可能打印 `169.254.x.x`，需自行换成真实的局域网 IP。
8. **构建依赖系统 Go/Rust**。尚未把工具链放进 `lib/toolchain/`，`lib/README.md` 已写明版本与放置路径。
9. **关闭终端的退出码是 129**（SIGHUP），这是关闭主设备后的正常现象，不是错误。
10. **Windows 版未真机验证**。能交叉编出 PE32+ 可执行文件，ConPTY 逻辑只经过编译检查；也没有做多终端并发压力测试。
