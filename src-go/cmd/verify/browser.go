// RustCode-Server :: cmd/verify/browser.go
// 浏览器级验收：用 CDP 驱动 Chromium，确认原版底部 Panel 的 Terminal 能跑起我们的 pty。
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"rustcode-server/src-go/internal/wsclient"
)

type cdpTarget struct {
	Type                 string `json:"type"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	URL                  string `json:"url"`
}

type cdpClient struct {
	ws      *wsclient.Conn
	nextID  int
	logs    []string
	timeout time.Duration
}

func verifyBrowser(url, cdpPort string) error {
	target, err := findTarget(cdpPort)
	if err != nil {
		return err
	}

	client, err := dialCDP(target.WebSocketDebuggerURL)
	if err != nil {
		return err
	}
	defer client.ws.Close()

	if _, err := client.call("Runtime.enable", nil); err != nil {
		return err
	}
	if _, err := client.call("Page.enable", nil); err != nil {
		return err
	}
	if _, err := client.call("Page.navigate", map[string]any{"url": url}); err != nil {
		return err
	}

	// 1) 等 workbench
	ready := false
	for i := 0; i < 90; i++ {
		v, err := client.evaluate("!!document.querySelector('.monaco-workbench')")
		if err == nil && truthy(v) {
			ready = true
			break
		}
		time.Sleep(1 * time.Second)
	}
	if !ready {
		return fmt.Errorf("workbench 未在 90s 内加载，最近日志:\n%s", client.tailLogs(40))
	}
	fmt.Println("[browser] workbench 已加载")

	backendLog := ""
	for _, l := range client.logs {
		if strings.Contains(l, "本地 pty 后端已注册") {
			backendLog = l
			break
		}
	}
	if backendLog == "" {
		backendLog = "(未捕获到)"
	}
	fmt.Println("[browser] 后端注册日志:", backendLog)

	// 2) Ctrl+` 打开原版终端面板
	key := map[string]any{
		"modifiers": 2, "key": "`", "code": "Backquote",
		"windowsVirtualKeyCode": 192, "nativeVirtualKeyCode": 192,
	}
	down := map[string]any{"type": "keyDown"}
	for k, v := range key {
		down[k] = v
	}
	up := map[string]any{"type": "keyUp"}
	for k, v := range key {
		up[k] = v
	}
	if _, err := client.call("Input.dispatchKeyEvent", down); err != nil {
		return err
	}
	if _, err := client.call("Input.dispatchKeyEvent", up); err != nil {
		return err
	}

	// 3) 等 xterm 出现
	hasTerminal := false
	for i := 0; i < 40; i++ {
		v, err := client.evaluate("!!document.querySelector('.xterm')")
		if err == nil && truthy(v) {
			hasTerminal = true
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	fmt.Println("[browser] 原版面板中出现 xterm:", hasTerminal)
	if !hasTerminal {
		return fmt.Errorf("终端未出现，最近日志:\n%s", client.tailLogs(30))
	}

	// 4) 输入 echo hello
	time.Sleep(1500 * time.Millisecond)
	if _, err := client.call("Input.insertText", map[string]any{"text": "echo hello"}); err != nil {
		return err
	}
	time.Sleep(300 * time.Millisecond)
	enter := map[string]any{"key": "Enter", "code": "Enter", "windowsVirtualKeyCode": 13, "nativeVirtualKeyCode": 13}
	downEnter := map[string]any{"type": "keyDown"}
	for k, v := range enter {
		downEnter[k] = v
	}
	upEnter := map[string]any{"type": "keyUp"}
	for k, v := range enter {
		upEnter[k] = v
	}
	client.call("Input.dispatchKeyEvent", downEnter)
	client.call("Input.dispatchKeyEvent", upEnter)

	text := ""
	for i := 0; i < 30; i++ {
		time.Sleep(500 * time.Millisecond)
		v, err := client.evaluate("document.querySelector('.xterm-rows') ? document.querySelector('.xterm-rows').innerText : ''")
		if err == nil {
			text = asString(v)
		}
		if strings.Contains(text, "hello") {
			break
		}
	}

	panel := false
	if v, err := client.evaluate("!!document.querySelector('.part.panel')"); err == nil {
		panel = truthy(v)
	}

	fmt.Println("[browser] 底部 Panel 存在:", panel)
	fmt.Println("[browser] 终端屏幕文本:\n" + firstLines(text, 12))

	if !(hasTerminal && panel && strings.Contains(text, "hello") && strings.Contains(text, "echo hello")) {
		return fmt.Errorf("断言失败，最近日志:\n%s", client.tailLogs(30))
	}
	fmt.Println("[browser] PASS")
	return nil
}

func findTarget(port string) (*cdpTarget, error) {
	endpoint := fmt.Sprintf("http://127.0.0.1:%s/json", port)
	httpClient := &http.Client{Timeout: 3 * time.Second}

	for i := 0; i < 60; i++ {
		resp, err := httpClient.Get(endpoint)
		if err == nil {
			var list []cdpTarget
			dec := json.NewDecoder(resp.Body)
			decErr := dec.Decode(&list)
			resp.Body.Close()
			if decErr == nil {
				for _, t := range list {
					if t.Type == "page" && t.WebSocketDebuggerURL != "" {
						return &t, nil
					}
				}
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return nil, fmt.Errorf("找不到 Chromium 的调试目标（端口 %s）", port)
}

func dialCDP(wsURL string) (*cdpClient, error) {
	conn, err := wsclient.DialOrigin(wsURL, 10*time.Second, "http://127.0.0.1")
	if err != nil {
		return nil, err
	}
	return &cdpClient{ws: conn, timeout: 30 * time.Second}, nil
}

type cdpReply struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// call 发送一条 CDP 命令并等待同 id 的响应；期间收到的事件会被收集。
func (c *cdpClient) call(method string, params map[string]any) (json.RawMessage, error) {
	c.nextID++
	id := c.nextID

	payload, err := json.Marshal(map[string]any{
		"id":     id,
		"method": method,
		"params": params,
	})
	if err != nil {
		return nil, err
	}
	if err := c.ws.WriteText(payload); err != nil {
		return nil, err
	}

	deadline := time.Now().Add(c.timeout)
	for time.Now().Before(deadline) {
		_, raw, err := c.ws.ReadMessage()
		if err != nil {
			return nil, err
		}

		var reply cdpReply
		if err := json.Unmarshal(raw, &reply); err != nil {
			continue
		}

		if reply.ID == id {
			if len(reply.Error) > 0 && string(reply.Error) != "null" {
				return nil, fmt.Errorf("CDP %s 失败: %s", method, string(reply.Error))
			}
			return reply.Result, nil
		}

		if reply.Method != "" {
			c.collectEvent(reply)
		}
	}
	return nil, fmt.Errorf("CDP %s 超时", method)
}

// collectEvent 收集控制台与异常事件，便于失败时定位。
func (c *cdpClient) collectEvent(reply cdpReply) {
	switch reply.Method {
	case "Runtime.consoleAPICalled":
		var p struct {
			Type string            `json:"type"`
			Args []json.RawMessage `json:"args"`
		}
		if json.Unmarshal(reply.Params, &p) != nil {
			return
		}
		var parts []string
		for _, a := range p.Args {
			var v struct {
				Value       any    `json:"value"`
				Description string `json:"description"`
			}
			if json.Unmarshal(a, &v) != nil {
				continue
			}
			if v.Value != nil {
				parts = append(parts, fmt.Sprint(v.Value))
			} else if v.Description != "" {
				parts = append(parts, v.Description)
			}
		}
		c.logs = append(c.logs, fmt.Sprintf("[console.%s] %s", p.Type, strings.Join(parts, " ")))
	case "Runtime.exceptionThrown":
		var p struct {
			ExceptionDetails struct {
				Text      string `json:"text"`
				Exception struct {
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		if json.Unmarshal(reply.Params, &p) != nil {
			return
		}
		c.logs = append(c.logs, fmt.Sprintf("[exception] %s %s", p.ExceptionDetails.Text, p.ExceptionDetails.Exception.Description))
	}
}

// evaluate 执行一段表达式并取回值（returnByValue=true）。
func (c *cdpClient) evaluate(expression string) (any, error) {
	result, err := c.call("Runtime.evaluate", map[string]any{
		"expression":    expression,
		"returnByValue": true,
		"awaitPromise":  true,
	})
	if err != nil {
		return nil, err
	}

	var parsed struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(result, &parsed); err != nil {
		return nil, err
	}
	if len(parsed.ExceptionDetails) > 0 && string(parsed.ExceptionDetails) != "null" {
		return nil, fmt.Errorf("evaluate 异常: %s", string(parsed.ExceptionDetails))
	}
	return parsed.Result.Value, nil
}

func (c *cdpClient) tailLogs(n int) string {
	logs := c.logs
	if len(logs) > n {
		logs = logs[len(logs)-n:]
	}
	return strings.Join(logs, "\n")
}

func truthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t != ""
	case float64:
		return t != 0
	case nil:
		return false
	default:
		return true
	}
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func firstLines(s string, n int) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		out = append(out, l)
		if len(out) >= n {
			break
		}
	}
	return strings.Join(out, "\n")
}
