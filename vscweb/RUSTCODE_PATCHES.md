# vscweb/ 修改记录（RUSTCODE_PATCHES）

本文件记录 RustCode-Server 对 VS Code Web 原版产物做的**全部**修改。除本文件列出的内容外，`vscweb/` 是原样使用。

## 0. 基线

| 项目 | 值 |
| --- | --- |
| 来源 | `https://github.com/oranedev-boop/code-web-server`（单 commit `79fea16 add code-oss web files`） |
| 内容 | VS Code Web 的**未压缩、未混淆**构建产物（`out/vs/workbench/workbench.web.main.internal.js`，约 28.7 MB） |
| 上游版本 | `package.json` 中 `code-oss` 版本为 `1.107.0` |
| 许可证 | MIT（VS Code 本体） |

因为是不混淆的构建产物，补丁可以直接打在真实函数体上，不需要重写 VS Code，也不需要额外覆盖一层浮窗终端。

## 1. 修改文件清单

| # | 文件 | 修改方式 | 目的 |
| --- | --- | --- | --- |
| 1 | `vscweb/out/vs/workbench/workbench.web.main.internal.js` | 在 `RemoteTerminalBackendContribution` 构造函数中插入一个 `else` 分支（1 处，3 行） | 在没有 `remoteAuthority` 的纯本地场景下也注册 pty 后端 |
| 2 | `vscweb/out/vs/workbench/workbench.web.main.internal.js` | 在 bundle **末尾**内联 `vscweb/rustcode/rustcode-pty-bridge.js`（约 480 行） | 提供 `RustcodeTerminalBackend` / `RustcodePty`，通过 `/ws/pty` 与 Rust 通信 |
| 3 | `vscweb/rustcode/rustcode-pty-bridge.js` | 新增文件（补丁源码，不直接被浏览器加载） | 上一条的源码，便于审阅与版本管理 |

`index.html` **未修改**。其中的 `{{WORKBENCH_WEB_CONFIGURATION}}` / `{{WORKBENCH_AUTH_SESSION}}` 占位符由 Rust 在返回 HTML 时替换（见 `src-rs/src/http.rs::render_index`）。

## 2. 注入点 1：注册本地 pty 后端

**上游对应文件**：`src/vs/workbench/contrib/terminal/browser/remoteTerminalBackend.ts`（`RemoteTerminalBackendContribution`）
**修改原因**：原版只有在 `connection?.remoteAuthority` 存在时才注册终端后端；纯 Web 本地场景下 `TerminalService` 的 `isProcessSupportRegistered` 为 false，Terminal 标签不可用。

补丁前：

```js
      terminalInstanceService.didRegisterBackend(backend);
    }
  }
};
```

补丁后：

```js
      terminalInstanceService.didRegisterBackend(backend);
    } else {
      __rustcodeRegisterLocalPtyBackend(instantiationService, terminalInstanceService);
    }
  }
};
```

`__rustcodeRegisterLocalPtyBackend` 是内联在 bundle 末尾的函数声明（函数声明会提升，因此可以在此处调用）。它做三件事：

1. `Registry.as(TerminalExtensions.Backend).registerTerminalBackend(backend)`（`remoteAuthority` 为 `undefined`，即注册为本地后端）；
2. `terminalInstanceService.didRegisterBackend(backend)`；
3. `ITerminalService.registerProcessSupport(true)`，打开原版终端支持开关。

## 3. 注入点 2：内联桥接实现

**上游对应文件**：
- `src/vs/workbench/contrib/terminal/common/basePty.ts`（`BasePty`）
- `src/vs/workbench/contrib/terminal/browser/remotePty.ts`（`RemotePty` 的接口形状参考）
- `src/vs/workbench/contrib/terminal/browser/terminalProcessManager.ts`（调用约定参考）

**修改原因**：VS Code 的终端流程是 `TerminalProcessManager` → `backend.createProcess(...)` → `IPty`（`onProcessData` / `onProcessReady` / `onProcessExit` / `input` / `resize` / `shutdown`）。只要提供一个形状一致的 `IPty` 与 backend，原版 UI（底部 Panel、Terminal 标签、拆分、关闭、xterm.js）全部照常工作，无需改 UI。

关键点：

- `class RustcodePty extends BasePty`：复用原版属性与事件约定；
- `handleData({ data, trackCommit: true })`：把数据交给原版渲染管线（xterm.js）；
- `resize(cols, rows)`：面板尺寸变化时发 `pty.resize`；
- `shutdown()`：发 `pty.close`；
- 输出使用 `TextDecoder(..., { stream: true })`，跨数据块的 UTF-8 多字节序列不会被截断。

## 4. 如何重新应用 / 回滚

```bash
# 重新应用（幂等，会先移除旧补丁再写入新补丁）
./dist/rustcode-patch

# 完全回滚：重新拉取干净的 vscweb
rm -rf vscweb && git clone --depth 1 https://github.com/oranedev-boop/code-web-server.git vscweb && rm -rf vscweb/.git
```

补丁内容以 `/* RUSTCODE-PATCH-BEGIN` 与 `/* RUSTCODE-PATCH-END */` 包裹，可用 `grep -n "RUSTCODE-PATCH" vscweb/out/vs/workbench/workbench.web.main.internal.js` 快速定位。


## 附：非 bundle 的资产替换

| 文件 | 修改原因 | 对应上游文件 |
| --- | --- | --- |
| `vscweb/favicon.ico` | 换成项目商标，多尺寸 16/32/48/64/128/256 | Code-OSS Web `favicon.ico` |
| `vscweb/code-192.png` | 同上（PWA 图标 + `apple-touch-icon`） | Code-OSS Web `code-192.png` |
| `vscweb/code-512.png` | 同上（PWA 图标） | Code-OSS Web `code-512.png` |
| `vscweb/manifest.json` | `name`/`short_name` 改为 `RustCode-Server`/`RustCode` | Code-OSS Web `manifest.json` |
| `vscweb/rustcode/brand/logo-master.png` | 新增：商标主图（938×938） | 无（本项目自有资源） |

这些文件是**同名覆盖**，`index.html`（`rel="icon"`、`rel="apple-touch-icon"`）与 `manifest.json` 的 `src` 均无需改动，因此不涉及 bundle 内的代码注入。
