# lib/ 说明

本目录用于存放随项目分发的运行时与预编译依赖。**不得默认依赖系统全局的 Node、Go、Rust、Bun。**

## 1. 运行时实际需要什么

| 组件 | 运行阶段是否需要 | 说明 |
| --- | --- | --- |
| Node.js / Bun | **不需要** | `vscweb/` 是已经构建好的 VS Code Web 产物（含 `node_modules/`），浏览器直接加载，服务端不执行 JS。 |
| Go | **不需要**（运行） / 需要（构建） | `dist/rustcode-go` 是编译好的静态二进制。 |
| Rust | **不需要**（运行） / 需要（构建） | `dist/rustcode-server` 是编译好的二进制。 |

也就是说：**运行 `./build/start.sh` 只需要 `dist/rustcode-go`、`dist/rustcode-server` 和 `vscweb/` 目录**，不需要任何语言工具链。

构建与验收同样只用 Go 和 Rust：

| 工具 | 语言 | 用途 |
| --- | --- | --- |
| `dist/rustcode-patch` | Go | 把 pty 桥接补丁内联进 VS Code Web bundle（幂等） |
| `dist/rustcode-icons` | Go | 由 `vscweb/rustcode/brand/logo-master.png` 生成 favicon / PWA 图标 |
| `dist/rustcode-verify` | Go | 本机验收：`pty`（协议级）与 `browser`（CDP 驱动 Chromium） |

项目不使用 Python、Node.js 或 Bun 参与构建或验收。

## 2. 已随项目分发的依赖

| 名称 | 版本 | 来源 | 许可证 | 放置路径 |
| --- | --- | --- | --- | --- |
| VS Code Web（code-oss 未压缩 Web 构建） | product `1.107.0`（`package.json` 中的 `code-oss` 版本） | <https://github.com/oranedev-boop/code-web-server>（上游为 `YieldRay/code-oss` 的 VS Code Web 构建） | MIT（VS Code 本体） | `vscweb/` |
| xterm.js 等前端依赖 | 见 `vscweb/package.json` 的 `dependencies` 与 `bundledDependencies` | 同上，已包含在 `vscweb/node_modules/` | MIT | `vscweb/node_modules/` |

`vscweb/` 是原样使用的微软 VS Code Web 产物，本项目只对其中的一个 bundle 做了补丁（见 `vscweb/RUSTCODE_PATCHES.md`）。

## 3. 未随项目分发的依赖（构建工具链）

当前阶段**没有**把 Go 与 Rust 工具链放进 `lib/`。本机实测使用的是：

| 工具 | 实测版本 | 获取方式 |
| --- | --- | --- |
| Go | `go1.23.0 linux/amd64` | <https://go.dev/dl/> |
| Rust / Cargo | `rustc 1.100.0` / `cargo 1.100.0` | <https://rustup.rs/> |

如果你希望完全自包含（不依赖系统工具链），把工具链解压到下列路径即可，`build/build.sh` 会优先使用它们：

```
lib/toolchain/go/bin/go
lib/toolchain/cargo/bin/cargo
```

**关于校验值**：本阶段没有下载并校验这些工具链，因此这里**不提供 SHA-256**。请以官方发布页提供的 `SHA256SUMS` 为准自行校验，不要使用来源不明的二进制。

## 4. 零第三方代码依赖的原因

- Go 侧：PTY 通过 `/dev/ptmx` + `ioctl` 直接创建，WebSocket 按 RFC6455 手写（`src-go/ws.go`），`src-go/go.mod` 中**没有任何 require**。
- Rust 侧：HTTP、WebSocket、SHA-1、Base64、JSON 解析全部在本仓库内实现（`src-rs/src/*.rs`），`Cargo.toml` 的 `[dependencies]` 为空，构建时使用 `cargo build --offline`。

验收工具同样只用标准库：WebSocket 客户端在 `src-go/internal/wsclient/`，CDP 交互在 `src-go/cmd/verify/`，PNG 缩放与 ICO 封装在 `src-go/cmd/makeicons/`。

因此两者都不需要访问包仓库，也不需要 `lib/` 里的预编译库。
