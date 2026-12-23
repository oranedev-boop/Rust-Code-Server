// RustCode-Server :: cmd/verify
// 本机验收工具（纯 Go 标准库，替代原来的 Node 脚本）。
//
// 用法：
//
//	dist/rustcode-verify pty     <token> [wsUrl]
//	dist/rustcode-verify browser <url> [cdpPort]
//
// pty:     连接 /ws/pty -> pty.create -> echo hello / echo 中文测试 -> resize -> stty size -> pty.close
// browser: 用 CDP 驱动 Chromium，验证原版底部 Panel 的 Terminal 能跑起我们的 pty
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"rustcode-server/src-go/internal/wsclient"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "用法: rustcode-verify pty <token> [wsUrl] | rustcode-verify browser <url> [cdpPort]")
		os.Exit(2)
	}

	var err error
	switch os.Args[1] {
	case "pty":
		err = verifyPty(os.Args[2], argOr(os.Args, 3, ""))
	case "browser":
		err = verifyBrowser(os.Args[2], argOr(os.Args, 3, "9222"))
	default:
		fmt.Fprintf(os.Stderr, "未知子命令: %s\n", os.Args[1])
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "[verify][FAIL] %v\n", err)
		os.Exit(1)
	}
}

func argOr(args []string, i int, def string) string {
	if len(args) > i && args[i] != "" {
		return args[i]
	}
	return def
}

// ---------------- pty 验收 ----------------

type wsMsg struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	PID     int    `json:"pid"`
	Cwd     string `json:"cwd"`
	Data    string `json:"data"`
	Code    *int   `json:"code"`
	Signal  *int   `json:"signal"`
	Message string `json:"message"`
	Version string `json:"version"`
	Shell   string `json:"shell"`
}

func verifyPty(token, wsURL string) error {
	if wsURL == "" {
		wsURL = "ws://127.0.0.1:8765/ws/pty?token=" + token
	}

	conn, err := wsclient.Dial(wsURL, 10*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()

	// 整体硬超时：到时直接判失败，避免读阻塞拖死整个验收。
	timer := time.AfterFunc(20*time.Second, func() {
		fmt.Fprintln(os.Stderr, "[verify][FAIL] 超时（20s）")
		os.Exit(1)
	})
	defer timer.Stop()

	send := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return conn.WriteText(b)
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

	var output strings.Builder
	var created, exited, sentCreate, sentClose bool
	sizeRe := regexp.MustCompile(`30\s+100`)
	gotHello, gotChinese, gotSize := false, false, false

	runSteps := func(id string) {
		send(map[string]any{"type": "pty.input", "id": id, "data": b64("echo hello\n")})
		time.Sleep(400 * time.Millisecond)
		send(map[string]any{"type": "pty.input", "id": id, "data": b64("echo 中文测试\n")})
		time.Sleep(400 * time.Millisecond)
		send(map[string]any{"type": "pty.resize", "id": id, "cols": 100, "rows": 30})
		time.Sleep(400 * time.Millisecond)
		send(map[string]any{"type": "pty.input", "id": id, "data": b64("stty size\n")})
	}

loop:
	for {
		_, payload, err := conn.ReadMessage()
		if err != nil {
			break
		}

		var msg wsMsg
		if err := json.Unmarshal(payload, &msg); err != nil {
			continue
		}

		switch msg.Type {
		case "hello":
			fmt.Printf("[verify] 服务端: version=%s shell=%s\n", msg.Version, msg.Shell)
			// 收到 hello 后再建会话，避免和握手抢时序。
			if !created && !sentCreate {
				sentCreate = true
				if err := send(map[string]any{
					"type": "pty.create", "id": "t1",
					"cols": 80, "rows": 24, "shell": "/bin/bash",
				}); err != nil {
					return err
				}
			}
		case "pty.created":
			created = true
			fmt.Printf("[verify] pty 已创建 id=%s pid=%d cwd=%s\n", msg.ID, msg.PID, msg.Cwd)
			go runSteps(msg.ID)
		case "pty.output":
			raw, err := base64.StdEncoding.DecodeString(msg.Data)
			if err != nil {
				continue
			}
			output.WriteString(string(raw))
			text := output.String()
			gotHello = strings.Contains(text, "hello")
			gotChinese = strings.Contains(text, "中文测试")
			gotSize = sizeRe.MatchString(text)
			if gotHello && gotChinese && gotSize && created && !sentClose {
				sentClose = true
				fmt.Println("[verify] 收到 hello 与中文测试，且 resize 后 stty size = 30 100")
				send(map[string]any{"type": "pty.close", "id": msg.ID})
			}
		case "pty.exit":
			exited = true
			code, sig := -1, -1
			if msg.Code != nil {
				code = *msg.Code
			}
			if msg.Signal != nil {
				sig = *msg.Signal
			}
			fmt.Printf("[verify] pty 退出 code=%d signal=%d\n", code, sig)
			break loop
		case "pty.error":
			fmt.Printf("[verify] 服务端错误: %s\n", msg.Message)
		}
	}

	fmt.Println("[verify] 终端输出片段:\n" + sanitizeOutput(output.String()))

	if !(created && exited && gotHello && gotChinese && gotSize) {
		return fmt.Errorf("断言失败 created=%v exited=%v hello=%v 中文=%v resize=%v",
			created, exited, gotHello, gotChinese, gotSize)
	}
	fmt.Println("[verify] PASS")
	return nil
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

func sanitizeOutput(s string) string {
	s = ansiRe.ReplaceAllString(s, "")
	lines := strings.Split(s, "\n")
	if len(lines) > 12 {
		lines = lines[:12]
	}
	return strings.Join(lines, "\n")
}
