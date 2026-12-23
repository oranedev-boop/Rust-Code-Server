# RustCode-Server 源码包说明

这是**源码**。`vscweb/`（VS Code Web 构建产物）已经整份放进仓库，克隆下来就能直接跑。

## 关于 vscweb/

不需要再去任何地方拉前端：

```bash
git clone https://github.com/oranedev-boop/Rust-Code-Server
cd Rust-Code-Server
ls vscweb/index.html      # 在，就是完整前端
```

只有一种情况需要补：你手上是“轻量源码包”（不含 vscweb），那就再克隆一次本仓库，
把 `vscweb/` 复制过去。

## 目录

```
src-go/     Golang：PTY 会话、WebSocket、Rust 后端守护
src-rs/     Rust：静态服务、/ws/pty 反向转发、令牌校验
build/      build.sh  build-arm64.sh  build-windows.sh  package.sh  start.sh  windows/
config/     rustcode.json
tools/      unwind-stub（Windows 交叉链接的符号桩 crate）
lib/        工具链放置说明
```

## 构建（按目标选一个，都在项目根目录执行）

```bash
./build/build.sh            # 本机 Linux x64
./build/build-arm64.sh      # Linux / Android arm64，全静态
./build/build-windows.sh    # Windows x64（需要 mingw 导入库）
./build/package.sh          # 打三个 zip
```

Windows 交叉构建额外需要：

```bash
rustup target add x86_64-pc-windows-gnullvm
export RUSTCODE_MINGW_LIB=/path/to/mingw64/lib   # 里面要有 libkernel32.a
```

## 只用 Go 与 Rust

构建链里没有任何 Python / Node / Bun 调用。补丁、图标生成、验收都是 `src-go/cmd/` 下的 Go 程序，
打包用 `bash` + `zip`。
