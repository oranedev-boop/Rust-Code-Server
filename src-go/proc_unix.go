// RustCode-Server :: proc_unix.go
// Unix（Linux/Android/macOS）侧的进程启动与回收。
// 与 Windows（ConPTY）分开实现，session.go 只依赖 process 接口。
//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

type unixProc struct {
	cmd *exec.Cmd
}

// newProcess 启动 shell，并把它的 stdio 全部接到 pty 从设备上。
func newProcess(shell string, args []string, cwd string, env []string, pty *PTY) (process, error) {
	cmd := exec.Command(shell, args...)
	cmd.Stdin = pty.Slave
	cmd.Stdout = pty.Slave
	cmd.Stderr = pty.Slave
	cmd.Dir = cwd
	cmd.Env = env

	// Setsid + Setctty：让 shell 成为新会话的首进程，并控制该 pty。
	// Ctty 为 0，表示使用子进程的 0 号 fd（即 pty 从设备）。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}

	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &unixProc{cmd: cmd}, nil
}

func (p *unixProc) pid() int { return p.cmd.Process.Pid }

func (p *unixProc) wait() error { return p.cmd.Wait() }

// killTree 杀掉整个进程组（pid 是 Setsid 后的会话首进程，等同进程组 id）。
func (p *unixProc) killTree() error {
	err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	if err != nil && errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func (p *unixProc) exitStatus(err error) (int, int) {
	if err == nil {
		return 0, 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok {
			if ws.Signaled() {
				return 128 + int(ws.Signal()), int(ws.Signal())
			}
			return ws.ExitStatus(), 0
		}
		return ee.ExitCode(), 0
	}
	return 1, 0
}

// isExecutable 在 Unix 上看可执行位。
func isExecutable(st os.FileInfo) bool {
	return st.Mode().Perm()&0o111 != 0
}
