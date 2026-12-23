// RustCode-Server :: cmd/patchweb
// 把 pty 桥接补丁应用到 vscweb 的 VS Code Web bundle 上（幂等）。
//
// 用法（项目根目录）：dist/rustcode-patch
// 只做两件确定性的事：
//  1. 在 RemoteTerminalBackendContribution 构造函数里加一个 else 分支，
//     让"没有 remoteAuthority 的纯本地场景"也注册一个 pty 后端；
//  2. 把 vscweb/rustcode/rustcode-pty-bridge.js 原样内联到 bundle 末尾
//     （同一模块作用域，因此能复用 BasePty / Registry / ITerminalService 等符号）。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	beginMarker = "/* RUSTCODE-PATCH-BEGIN"
	endMarker   = "/* RUSTCODE-PATCH-END */"

	anchorOriginal = "      terminalInstanceService.didRegisterBackend(backend);\n    }\n  }\n};"

	anchorPatched = "      terminalInstanceService.didRegisterBackend(backend);\n" +
		"    } else {\n" +
		"      __rustcodeRegisterLocalPtyBackend(instantiationService, terminalInstanceService);\n" +
		"    }\n" +
		"  }\n" +
		"};"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "[patch][错误] %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	root, err := projectRoot()
	if err != nil {
		return err
	}

	bundlePath := filepath.Join(root, "vscweb", "out", "vs", "workbench", "workbench.web.main.internal.js")
	bridgePath := filepath.Join(root, "vscweb", "rustcode", "rustcode-pty-bridge.js")

	rawBundle, err := os.ReadFile(bundlePath)
	if err != nil {
		return fmt.Errorf("读取 bundle 失败 %s: %w", bundlePath, err)
	}
	rawBridge, err := os.ReadFile(bridgePath)
	if err != nil {
		return fmt.Errorf("读取桥接脚本失败 %s: %w", bridgePath, err)
	}

	source := string(rawBundle)
	bridge := string(rawBridge)

	// 1) 先撤掉可能已经存在的补丁（保证幂等）
	if strings.Contains(source, beginMarker) {
		start := strings.Index(source, beginMarker)
		endIdx := strings.LastIndex(source, endMarker)
		if endIdx < start {
			return fmt.Errorf("bundle 中存在 BEGIN 但没有对应的 END，已停止，不写入任何内容")
		}
		source = source[:start] + source[endIdx+len(endMarker):]
		source = strings.Replace(source, anchorPatched, anchorOriginal, 1)
		fmt.Println("[patch] 已移除旧补丁")
	}

	// 2) 注入注册调用
	count := strings.Count(source, anchorOriginal)
	if count != 1 {
		return fmt.Errorf(
			"注入点匹配到 %d 处，期望 1 处。说明 vscweb 的版本与预期不一致，已停止，不写入任何内容",
			count,
		)
	}
	source = strings.Replace(source, anchorOriginal, anchorPatched, 1)

	// 3) 内联桥接脚本
	header := "\n\n/* RUSTCODE-PATCH-BEGIN\n" +
		" * 来源: vscweb/rustcode/rustcode-pty-bridge.js\n" +
		" * 由 dist/rustcode-patch 内联，请勿直接编辑 bundle。\n" +
		" */\n"
	if !strings.HasSuffix(source, "\n") {
		source += "\n"
	}
	source += header + bridge + "\n" + endMarker + "\n"

	if err := os.WriteFile(bundlePath, []byte(source), 0o644); err != nil {
		return fmt.Errorf("写回 bundle 失败: %w", err)
	}

	fmt.Printf("[patch] 已写入 %s（原始大小之外的增量: %d 字节桥接代码）\n", bundlePath, len(bridge))
	return nil
}

// projectRoot 从可执行文件位置向上找，直到看到 vscweb/ 与 config/。
// dist/rustcode-patch 的上两级就是项目根目录。
func projectRoot() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(exe)
	for i := 0; i < 4; i++ {
		if isRoot(dir) {
			return dir, nil
		}
		dir = filepath.Dir(dir)
	}
	if wd, err := os.Getwd(); err == nil && isRoot(wd) {
		return wd, nil
	}
	return "", fmt.Errorf("无法定位项目根目录（需要在 dist/ 下运行，或在项目根目录执行）")
}

func isRoot(dir string) bool {
	mustDir := filepath.Join(dir, "vscweb")
	mustFile := filepath.Join(dir, "config", "rustcode.json")
	if st, err := os.Stat(mustDir); err != nil || !st.IsDir() {
		return false
	}
	if st, err := os.Stat(mustFile); err != nil || st.IsDir() {
		return false
	}
	return true
}
