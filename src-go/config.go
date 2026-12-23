// RustCode-Server :: config.go
// 读取 config/rustcode.json。Go 侧不使用任何第三方库，因此这里手写配置结构体，
// 只使用标准库 encoding/json。
package main

import (
	"encoding/json"
	"fmt"
	"os"
)

// Endpoint 是监听地址配置。host 只允许 127.0.0.1 / ::1 / localhost。
type Endpoint struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// TerminalConfig 描述本机 shell 的启动方式。
type TerminalConfig struct {
	LinuxShell   string `json:"linux_shell"`
	WindowsShell string `json:"windows_shell"`
	MacShell     string `json:"mac_shell"`
	// ShellCandidates 是 shell 兜底顺序。Android/Termux 上 /bin/bash 可能不存在，
	// 因此先按本列顺序尝试，最后再试内置常见路径（Termux、/system/bin/sh 等）。
	ShellCandidates []string          `json:"shell_candidates"`
	Args            []string          `json:"args"`
	Cwd             string            `json:"cwd"`
	Env             map[string]string `json:"env"`
	MaxSessions     int               `json:"max_sessions"`
	// BufferSize 是每次从 pty 主设备读取的字节数。按字节读取，绝不按字符切分。
	BufferSize int `json:"buffer_size"`
	// KillGraceMS 是关闭会话时，SIGHUP 之后等待多少毫秒再 SIGKILL 整个进程组。
	KillGraceMS int `json:"kill_grace_ms"`
}

// BackendConfig 描述由 Go 托管的 Rust 后端进程。
type BackendConfig struct {
	Binary string   `json:"binary"`
	Args   []string `json:"args"`
}

// LogConfig 描述日志文件位置。
type LogConfig struct {
	Dir string `json:"dir"`
}

// Config 是 config/rustcode.json 的完整结构。
type Config struct {
	Rust     Endpoint       `json:"rust"`
	Go       Endpoint       `json:"go"`
	Static   string         `json:"static"`
	Terminal TerminalConfig `json:"terminal"`
	Backend  BackendConfig  `json:"backend"`
	Log      LogConfig      `json:"log"`
}

func defaultConfig() Config {
	var c Config
	c.Rust.Host = "127.0.0.1"
	c.Rust.Port = 8765
	c.Go.Host = "127.0.0.1"
	c.Go.Port = 8766
	c.Static = "vscweb"
	c.Terminal.LinuxShell = "/bin/bash"
	c.Terminal.MacShell = "/bin/zsh"
	c.Terminal.ShellCandidates = []string{}
	c.Terminal.Args = []string{}
	c.Terminal.MaxSessions = 32
	c.Terminal.BufferSize = 32768
	c.Terminal.KillGraceMS = 2000
	c.Backend.Binary = "dist/rustcode-server"
	c.Log.Dir = "logs"
	return c
}

// LoadConfig 读取并校验配置。路径不存在时返回错误，避免静默使用错误配置。
func LoadConfig(path string) (Config, error) {
	cfg := defaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("无法读取配置文件 %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("配置文件 %s 不是合法 JSON: %w", path, err)
	}
	if cfg.Go.Port <= 0 || cfg.Go.Port > 65535 {
		return cfg, fmt.Errorf("配置项 go.port 非法: %d", cfg.Go.Port)
	}
	if cfg.Rust.Port <= 0 || cfg.Rust.Port > 65535 {
		return cfg, fmt.Errorf("配置项 rust.port 非法: %d", cfg.Rust.Port)
	}
	if cfg.Terminal.BufferSize <= 0 {
		cfg.Terminal.BufferSize = 32768
	}
	if cfg.Terminal.MaxSessions <= 0 {
		cfg.Terminal.MaxSessions = 32
	}
	if cfg.Terminal.KillGraceMS <= 0 {
		cfg.Terminal.KillGraceMS = 2000
	}
	return cfg, nil
}

// ShellForOS 返回当前平台上应当启动的 shell。
func (c Config) ShellForOS(goos string) string {
	if goos == "darwin" {
		if c.Terminal.MacShell != "" {
			return c.Terminal.MacShell
		}
		return "/bin/zsh"
	}
	if goos == "windows" {
		if c.Terminal.WindowsShell != "" {
			return c.Terminal.WindowsShell
		}
		return `C:\Windows\System32\cmd.exe`
	}
	if c.Terminal.LinuxShell != "" {
		return c.Terminal.LinuxShell
	}
	return "/bin/bash"
}

// IsAndroid 判断当前是否运行在 Android（Bionic）上。
// Android 的 Go 运行时 GOOS=linux，因此只能靠系统特征判断：
// 存在 /system/build.prop 或 /system/bin/sh 且 /system 下无 /etc/os-release。
func IsAndroid() bool {
	if _, err := os.Stat("/system/build.prop"); err == nil {
		return true
	}
	if _, err := os.Stat("/system/bin/sh"); err == nil {
		if _, err := os.Stat("/etc/os-release"); err != nil {
			return true
		}
	}
	return false
}
