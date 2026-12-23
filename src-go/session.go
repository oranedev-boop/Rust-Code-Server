// RustCode-Server :: session.go
// 终端会话：创建 pty、启动本机 shell、转发字节、调整尺寸、关闭并回收子进程。
package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// request 是浏览器 -> Rust -> Go 的控制消息。data 一律是 base64，保证字节级透传。
type request struct {
	Type  string            `json:"type"`
	ID    string            `json:"id"`
	Cols  uint16            `json:"cols"`
	Rows  uint16            `json:"rows"`
	Shell string            `json:"shell"`
	Args  []string          `json:"args"`
	Cwd   string            `json:"cwd"`
	Term  string            `json:"term"`
	Data  string            `json:"data"`
	T     int64             `json:"t"`
	Env   map[string]string `json:"env"`
}

// process 抽象"被 pty 控制的 shell 进程"。
// Unix 用 exec.Cmd（proc_unix.go），Windows 用 CreateProcess + ConPTY（pty_windows.go）。
type process interface {
	pid() int
	wait() error
	exitStatus(err error) (int, int)
	killTree() error
}

// Session 表示一个 pty 会话，生命周期与浏览器里的一个终端实例一致。
type Session struct {
	ID     string
	pty    *PTY
	proc   process
	Pid    int
	client *Client
	// startCwd 是 shell 实际启动的工作目录，用于回报给前端。
	startCwd string

	writeMu   sync.Mutex
	closeOnce sync.Once
	exited    chan struct{}
}

// Client 表示一条 WebSocket 连接（一个浏览器标签页）上的全部会话。
type Client struct {
	conn *wsConn
	cfg  Config
	log  *log.Logger

	mu       sync.Mutex
	sessions map[string]*Session

	writeMu sync.Mutex
	closed  bool
}

// allClients 用于进程退出时统一清理，保证不留下孤儿 shell。
var (
	allClientsMu sync.Mutex
	allClients   = map[*Client]struct{}{}
)

func newClient(conn *wsConn, cfg Config, logger *log.Logger) *Client {
	c := &Client{conn: conn, cfg: cfg, log: logger, sessions: map[string]*Session{}}
	allClientsMu.Lock()
	allClients[c] = struct{}{}
	allClientsMu.Unlock()
	return c
}

func (c *Client) send(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		c.log.Printf("序列化响应失败: %v", err)
		return
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return
	}
	if err := c.conn.WriteText(data); err != nil {
		c.log.Printf("写入 WebSocket 失败: %v", err)
	}
}

func (c *Client) sendError(id, msg string) {
	c.send(map[string]any{"type": "pty.error", "id": id, "message": msg})
}

// Serve 读取该连接上的所有消息，直到对端关闭。
func (c *Client) Serve() {
	defer func() {
		c.shutdownAll("connection closed")
		allClientsMu.Lock()
		delete(allClients, c)
		allClientsMu.Unlock()
	}()

	c.send(map[string]any{
		"type":     "hello",
		"version":  version,
		"shell":    c.defaultShell(),
		"platform": platformName(),
	})

	for {
		payload, opcode, err := c.conn.ReadMessage()
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				c.log.Printf("读取 WebSocket 消息结束: %v", err)
			}
			return
		}
		if opcode != opText {
			continue
		}
		var req request
		if err := json.Unmarshal(payload, &req); err != nil {
			c.sendError("", fmt.Sprintf("无法解析消息: %v", err))
			continue
		}
		switch req.Type {
		case "ping":
			c.send(map[string]any{"type": "pong", "t": req.T})
		case "pty.create":
			c.handleCreate(req)
		case "pty.input":
			c.handleInput(req)
		case "pty.resize":
			c.handleResize(req)
		case "pty.close":
			c.handleClose(req)
		default:
			c.sendError(req.ID, fmt.Sprintf("未知消息类型: %s", req.Type))
		}
	}
}

func (c *Client) handleCreate(req request) {
	if req.ID == "" {
		c.sendError("", "pty.create 缺少 id")
		return
	}
	c.mu.Lock()
	if len(c.sessions) >= c.cfg.Terminal.MaxSessions {
		c.mu.Unlock()
		c.sendError(req.ID, fmt.Sprintf("会话数量超过上限 %d", c.cfg.Terminal.MaxSessions))
		return
	}
	if _, ok := c.sessions[req.ID]; ok {
		c.mu.Unlock()
		c.sendError(req.ID, "会话 id 已存在")
		return
	}
	c.mu.Unlock()

	sess, err := c.startSession(req)
	if err != nil {
		c.log.Printf("创建 pty 会话失败: %v", err)
		c.sendError(req.ID, err.Error())
		return
	}

	c.mu.Lock()
	c.sessions[req.ID] = sess
	c.mu.Unlock()

	c.send(map[string]any{
		"type": "pty.created",
		"id":   req.ID,
		"pid":  sess.Pid,
		"cwd":  sess.startCwd,
		"cols": req.Cols,
		"rows": req.Rows,
	})

	go sess.readLoop()
	go sess.waitLoop()
}

func (c *Client) startSession(req request) (*Session, error) {
	shell, err := c.resolveShell(strings.TrimSpace(req.Shell))
	if err != nil {
		return nil, err
	}
	args := req.Args
	if args == nil {
		args = c.cfg.Terminal.Args
	}

	ptyDev, err := OpenPTY()
	if err != nil {
		return nil, err
	}
	if err := ptyDev.SetSize(req.Cols, req.Rows); err != nil {
		ptyDev.Close()
		return nil, fmt.Errorf("设置初始窗口大小失败: %w", err)
	}

	cwd := req.Cwd
	if cwd != "" {
		if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
			cwd = ""
		}
	}
	if cwd == "" {
		cwd = c.cfg.Terminal.Cwd
	}
	if cwd == "" {
		if wd, err := os.Getwd(); err == nil {
			cwd = wd
		}
	}

	proc, err := newProcess(shell, args, cwd, buildEnv(c.cfg, req), ptyDev)
	if err != nil {
		ptyDev.Close()
		return nil, fmt.Errorf("启动 shell %q 失败: %w", shell, err)
	}
	if err := ptyDev.CloseSlaveInParent(); err != nil {
		c.log.Printf("关闭父进程持有的从设备失败: %v", err)
	}

	c.log.Printf("pty 会话已创建 id=%s pid=%d shell=%s cwd=%s", req.ID, proc.pid(), shell, cwd)

	return &Session{
		ID:       req.ID,
		pty:      ptyDev,
		proc:     proc,
		Pid:      proc.pid(),
		client:   c,
		startCwd: cwd,
		exited:   make(chan struct{}),
	}, nil
}

func (c *Client) handleInput(req request) {
	sess := c.lookup(req.ID)
	if sess == nil {
		c.sendError(req.ID, "会话不存在")
		return
	}
	if req.Data == "" {
		return
	}
	raw, err := base64.StdEncoding.DecodeString(req.Data)
	if err != nil {
		c.sendError(req.ID, fmt.Sprintf("输入数据不是合法 base64: %v", err))
		return
	}
	sess.writeMu.Lock()
	defer sess.writeMu.Unlock()
	if _, err := sess.pty.Write(raw); err != nil {
		c.log.Printf("写入 pty 失败 id=%s: %v", req.ID, err)
	}
}

func (c *Client) handleResize(req request) {
	sess := c.lookup(req.ID)
	if sess == nil {
		c.sendError(req.ID, "会话不存在")
		return
	}
	if err := sess.pty.SetSize(req.Cols, req.Rows); err != nil {
		c.log.Printf("调整 pty 尺寸失败 id=%s: %v", req.ID, err)
	}
}

func (c *Client) handleClose(req request) {
	c.mu.Lock()
	sess := c.sessions[req.ID]
	delete(c.sessions, req.ID)
	c.mu.Unlock()
	if sess == nil {
		c.sendError(req.ID, "会话不存在")
		return
	}
	sess.Close(c.cfg.Terminal.KillGraceMS)
}

func (c *Client) lookup(id string) *Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessions[id]
}

// shutdownAll 在连接断开时释放该连接上的全部 pty。
func (c *Client) shutdownAll(reason string) {
	c.mu.Lock()
	sessions := make([]*Session, 0, len(c.sessions))
	for id, s := range c.sessions {
		sessions = append(sessions, s)
		delete(c.sessions, id)
	}
	c.mu.Unlock()

	c.writeMu.Lock()
	c.closed = true
	c.writeMu.Unlock()

	for _, s := range sessions {
		c.log.Printf("释放 pty 会话 id=%s (%s)", s.ID, reason)
		s.Close(c.cfg.Terminal.KillGraceMS)
	}
}

func (c *Client) defaultShell() string {
	return c.cfg.ShellForOS(platformName())
}

// resolveShell 按顺序挑一个真实存在且可执行的 shell。
// 顺序：请求指定 -> 配置的默认 shell -> $SHELL -> 配置的候选 -> Android/Termux 常见路径 -> 通用路径。
// 这样同一份二进制在桌面 Linux、Android/Termux 上都能直接起终端，不需要改配置。
func (c *Client) resolveShell(requested string) (string, error) {
	candidates := make([]string, 0, 12)

	add := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" {
			candidates = append(candidates, p)
		}
	}

	add(requested)
	add(c.defaultShell())
	add(os.Getenv("SHELL"))
	for _, p := range c.cfg.Terminal.ShellCandidates {
		add(p)
	}
	// Termux 的前缀可能被用户改过，优先用 $PREFIX。
	if prefix := os.Getenv("PREFIX"); prefix != "" {
		add(prefix + "/bin/bash")
		add(prefix + "/bin/sh")
	}
	add("/data/data/com.termux/files/usr/bin/bash")
	add("/data/data/com.termux/files/usr/bin/sh")
	add("/system/bin/sh")
	add("/bin/bash")
	add("/usr/bin/bash")
	add("/bin/sh")
	add("/usr/bin/sh")
	// Windows：不存在 $SHELL，只能按固定路径找
	for _, p := range []string{
		`C:\Windows\System32\cmd.exe`,
		`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
		`C:\Program Files\PowerShell\7\pwsh.exe`,
	} {
		add(p)
	}

	tried := make([]string, 0, len(candidates))
	seen := make(map[string]bool, len(candidates))
	for _, p := range candidates {
		if seen[p] {
			continue
		}
		seen[p] = true
		tried = append(tried, p)

		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			continue
		}
		if !isExecutable(st) {
			continue
		}
		return p, nil
	}

	return "", fmt.Errorf("找不到可执行的 shell，已尝试: %s", strings.Join(tried, ", "))
}

// readLoop 按字节读取 pty 主设备，并用 base64 透传给上层。
// 关键点：不在 Go 侧做任何 UTF-8 解码或定长切分，避免把多字节字符截断。
func (s *Session) readLoop() {
	buf := make([]byte, s.client.cfg.Terminal.BufferSize)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			s.client.send(map[string]any{
				"type": "pty.output",
				"id":   s.ID,
				"data": base64.StdEncoding.EncodeToString(buf[:n]),
			})
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				s.client.log.Printf("pty 读取结束 id=%s: %v", s.ID, err)
			}
			return
		}
	}
}

// waitLoop 回收 shell 及其子进程，并把退出码送回浏览器。
func (s *Session) waitLoop() {
	err := s.proc.wait()
	code, sig := s.proc.exitStatus(err)

	s.client.mu.Lock()
	delete(s.client.sessions, s.ID)
	s.client.mu.Unlock()

	s.client.send(map[string]any{
		"type":   "pty.exit",
		"id":     s.ID,
		"code":   code,
		"signal": sig,
	})
	close(s.exited)

	// 主设备可能在 shell 退出后仍然可读，这里显式关掉，避免 fd 泄漏。
	s.pty.Close()
	s.client.log.Printf("pty 会话退出 id=%s code=%d signal=%d", s.ID, code, sig)
}

// Close 关闭会话：先关闭主设备（内核向控制进程组发送 SIGHUP），
// 宽限期后若进程仍在，则对整个进程组 SIGKILL，确保不留孤儿进程。
func (s *Session) Close(graceMS int) {
	s.closeOnce.Do(func() {
		s.pty.Close()
		go func() {
			select {
			case <-s.exited:
				return
			case <-time.After(time.Duration(graceMS) * time.Millisecond):
			}
			if err := s.proc.killTree(); err != nil {
				s.client.log.Printf("强制结束进程树失败 pid=%d: %v", s.Pid, err)
			}
		}()
	})
}

// buildEnv 构造 shell 的环境变量：本机环境 + 配置覆盖 + 请求覆盖（仅 TERM）。
func buildEnv(cfg Config, req request) []string {
	env := map[string]string{}
	order := []string{}

	set := func(k, v string) {
		if _, ok := env[k]; !ok {
			order = append(order, k)
		}
		env[k] = v
	}

	for _, kv := range os.Environ() {
		if i := strings.IndexByte(kv, '='); i > 0 {
			set(kv[:i], kv[i+1:])
		}
	}
	for k, v := range cfg.Terminal.Env {
		set(k, v)
	}
	if req.Term != "" {
		set("TERM", req.Term)
	} else if _, ok := env["TERM"]; !ok {
		set("TERM", "xterm-256color")
	}
	if _, ok := env["HOME"]; !ok {
		if home, err := os.UserHomeDir(); err == nil {
			set("HOME", home)
		}
	}
	if _, ok := env["LANG"]; !ok {
		set("LANG", "C.UTF-8")
	}

	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+env[k])
	}
	return out
}

func platformName() string {
	return runtimeGOOS
}

// shutdownEverything 在进程退出前关闭全部 pty。
func shutdownEverything(cfg Config) {
	allClientsMu.Lock()
	clients := make([]*Client, 0, len(allClients))
	for c := range allClients {
		clients = append(clients, c)
	}
	allClientsMu.Unlock()

	for _, c := range clients {
		c.log.Printf("进程退出，关闭连接上的全部 pty")
		c.shutdownAll("server shutdown")
		if err := c.conn.Close(); err != nil {
			c.log.Printf("关闭 WebSocket 失败: %v", err)
		}
	}
}

// baseName 用于 profile 名称。
func baseName(p string) string {
	return filepath.Base(p)
}
