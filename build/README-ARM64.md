# RustCode-Server · arm64 静态版

适用于 Linux arm64（树莓派、ARM 服务器、电视盒子）与 Android / Termux。

**整包自包含**：5 个二进制全部静态链接（无 glibc、无 musl 依赖、无 Python/Node），
并且**自带 `vscweb/` 完整前端**（VS Code Web 原版产物 + RustCode 终端桥补丁 + 品牌图标），
解压即可跑，不需要再拿源码或联网拉前端。

```
RustCode-Server-arm64\
  rustcode-server      Rust：静态文件服务 + /ws/pty 转发
  rustcode-go          Go：会话与 PTY 管理
  rustcode-patch       重新打前端补丁（幂等，一般用不到）
  rustcode-icons       重新生成品牌图标（一般用不到）
  rustcode-verify      验收工具（协议级自测）
  config/rustcode.json 配置
  vscweb/              前端（已打补丁）
  start.sh             启动脚本
  logs/                运行日志（自动创建）
```

## 1. 先确认能跑

```
./rustcode-server --help    # 不存在这个参数也没关系，只要不是 "cannot execute binary file"
```

静态二进制的正常报错是用法提示或配置错误，不会出现 `No such file or directory`（那是动态链接器缺失）。

## 2. 放哪里（Android 特别注意）

- **不要放 `/sdcard`**：那是 FUSE 挂载，`noexec` + SELinux 限制，二进制根本执行不了。
- 推荐：Termux 里 `cp -r RustCode-Server-arm64 ~/`，然后在 `~/RustCode-Server-arm64` 下跑。
- 也可以放 `/data/local/tmp/`（adb push 进去，记得 `chmod 755`）。

## 3. 启动

```sh
cd RustCode-Server-arm64
./start.sh
# Android 上没有 /bin/sh 时改用：
sh ./start.sh
```

控制台会打印：

```
RUSTCODE_READY {"port":8765,"token":"...","urls":["http://127.0.0.1:8765/?token=...","http://192.168.x.x:8765/?token=..."]}
```

浏览器打开带 token 的地址即可。`urls` 里第二条是内网地址，同一 Wi-Fi 下的手机、电脑都能访问
（`config/rustcode.json` 里 `network.mode` 默认 `lan`）。

## 4. 终端用的 shell

按顺序探测：请求指定 → `linux_shell` → `$SHELL` → `shell_candidates` → `$PREFIX/bin/{bash,sh}` →
`/data/data/com.termux/files/usr/bin/{bash,sh}` → `/system/bin/sh` → `/bin/bash` → `/bin/sh`。
全都不存在时会报错并列出所有尝试过的路径。

想固定用 bash：把 `config/rustcode.json` 里 `"linux_shell"` 改成 `/data/data/com.termux/files/usr/bin/bash`。

## 5. 已知限制

1. **没有在 arm64 真机跑过**。构建机是 x86_64，只验证了「编译通过 + `readelf` 显示完全静态（无 NEEDED、无 INTERP）」。
   真机结论以你实测为准。
2. Android 10+ 后台限制可能杀进程，长时间跑建议 `termux-wake-lock`。
3. 个别 ROM 的 SELinux 会拒绝 `/dev/ptmx`，此时终端报 `打开 /dev/ptmx 失败: permission denied`。
4. 对外无 TLS、无多用户，只有单个共享 token；公网暴露需自己加反代。
5. token 每次启动都变，刷新页面要用新的地址。

## 6. 重新打补丁 / 换前端

替换 `vscweb` 为官方 VS Code Web 产物后，跑一次：

```sh
./rustcode-patch
./rustcode-icons
```

`rustcode-patch` 是幂等的，重复执行不会重复注入。
