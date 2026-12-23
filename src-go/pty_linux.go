// RustCode-Server :: pty_linux.go
// 直接使用 /dev/ptmx 与 /dev/pts/N 创建 pty（伪终端），不依赖任何第三方库。
// 注意：本文件只实现 Linux；其它平台见 pty_unsupported.go。
//go:build linux

package main

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	// 来自 asm-generic/ioctl.h
	ioctlTIOCSPTLCK = 0x40045431 // 解锁 pty 从设备
	ioctlTIOCGPTN   = 0x80045430 // 取从设备编号
	ioctlTIOCSWINSZ = 0x5414     // 设置窗口大小
)

type winsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

// PTY 是一对主/从设备。主设备用于读写终端数据，从设备交给 shell 作为 stdio。
type PTY struct {
	Master *os.File
	Slave  *os.File
	Name   string
}

func ioctlPtr(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

// OpenPTY 打开一个 pty，并返回尚未关闭的从设备句柄。
func OpenPTY() (*PTY, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, fmt.Errorf("打开 /dev/ptmx 失败: %w", err)
	}
	var unlock int32
	if err := ioctlPtr(master.Fd(), ioctlTIOCSPTLCK, unsafe.Pointer(&unlock)); err != nil {
		master.Close()
		return nil, fmt.Errorf("解锁 pty 失败: %w", err)
	}
	var ptyno uint32
	if err := ioctlPtr(master.Fd(), ioctlTIOCGPTN, unsafe.Pointer(&ptyno)); err != nil {
		master.Close()
		return nil, fmt.Errorf("获取 pty 编号失败: %w", err)
	}
	name := fmt.Sprintf("/dev/pts/%d", ptyno)
	slave, err := os.OpenFile(name, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		return nil, fmt.Errorf("打开 %s 失败: %w", name, err)
	}
	return &PTY{Master: master, Slave: slave, Name: name}, nil
}

// SetSize 调整 pty 的窗口大小。cols/rows 为 0 时忽略。
func (p *PTY) SetSize(cols, rows uint16) error {
	if cols == 0 || rows == 0 {
		return nil
	}
	ws := winsize{Row: rows, Col: cols}
	return ioctlPtr(p.Master.Fd(), ioctlTIOCSWINSZ, unsafe.Pointer(&ws))
}

// CloseSlaveInParent 关闭父进程持有的从设备句柄。
// 若不关闭，shell 退出后主设备的 Read 不会返回 EIO，会导致读协程悬挂。
// Read 从主设备读取 shell 输出。
func (p *PTY) Read(b []byte) (int, error) { return p.Master.Read(b) }

// Write 把输入写到主设备（等价于用户敲键盘）。
func (p *PTY) Write(b []byte) (int, error) { return p.Master.Write(b) }

func (p *PTY) CloseSlaveInParent() error {
	if p.Slave == nil {
		return nil
	}
	err := p.Slave.Close()
	p.Slave = nil
	return err
}

// Close 关闭主设备。
func (p *PTY) Close() error {
	if p.Master == nil {
		return nil
	}
	err := p.Master.Close()
	p.Master = nil
	return err
}
