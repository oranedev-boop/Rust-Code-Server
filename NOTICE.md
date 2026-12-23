# 第三方组件

## vscweb/

本目录是 Microsoft VS Code 的 Web 构建产物（`code-oss` 1.107.0），
版权归 Microsoft Corporation 所有，按 MIT License 分发，原始许可证见
<https://github.com/microsoft/vscode/blob/main/LICENSE.txt>。

本项目的改动只有两处，都记录在 `vscweb/RUSTCODE_PATCHES.md`：

1. `out/vs/workbench/workbench.web.main.internal.js` 内联了 `vscweb/rustcode/rustcode-pty-bridge.js`，
   让原版 Terminal 面板走本项目的本地 PTY 后端；
2. `favicon.ico` / `code-192.png` / `code-512.png` / `manifest.json` 换成 RustCode 的品牌资源。

## Go / Rust 依赖

`src-go` 只用标准库；`src-rs` 零第三方 crate（见 `src-rs/Cargo.lock`）。
