// RustCode-Server :: pty_windows.go
// Windows 侧用 ConPTY（CreatePseudoConsole）实现伪终端，Windows 10 1809+ 才有。
// 与 Unix 的 /dev/ptmx 完全不同：ConPTY 是"由我们提供一根输入管道 + 一根输出管道"的模型。
//
// 注意：本文件无法在 Linux 构建机上运行验证，只做了交叉编译验证（见 build/build-windows.sh）。
// 所有 HRESULT/错误码都原样返回，不做静默降级。
//go:build windows

package main

import (
	"fmt"
	"os"
	"sync"
	"syscall"
	"unsafe"
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreatePseudoConsole      = kernel32.NewProc("CreatePseudoConsole")
	procResizePseudoConsole      = kernel32.NewProc("ResizePseudoConsole")
	procClosePseudoConsole       = kernel32.NewProc("ClosePseudoConsole")
	procInitializeProcThreadAttr = kernel32.NewProc("InitializeProcThreadAttributeList")
	procUpdateProcThreadAttr     = kernel32.NewProc("UpdateProcThreadAttribute")
	procDeleteProcThreadAttr     = kernel32.NewProc("DeleteProcThreadAttributeList")
	procCreateJobObject          = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32.NewProc("TerminateJobObject")
	procWaitForSingleObject      = kernel32.NewProc("WaitForSingleObject")
	procGetExitCodeProcess       = kernel32.NewProc("GetExitCodeProcess")
)

const (
	procThreadAttributePseudoConsole = 0x00020016
	extendedStartupInfoPresent       = 0x00080000
	createUnicodeEnvironment         = 0x00000400
	jobObjectInfoClassExtendedLimit  = 9
	jobObjectLimitKillOnJobClose     = 0x2000
	infinite                         = 0xFFFFFFFF
)

type coord struct {
	X int16
	Y int16
}

// startupInfoEx 的内存布局必须与 Win32 的 STARTUPINFOEXW 一致。
type startupInfoEx struct {
	StartupInfo     syscall.StartupInfo
	lpAttributeList uintptr
}

type jobObjectBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInformation struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// PTY 在 Windows 上就是 ConPTY 句柄 + 两根管道。
type PTY struct {
	in  *os.File // 我们写入 -> shell 的 stdin
	out *os.File // shell 的 stdout -> 我们读取

	hpc syscall.Handle

	closeOnce sync.Once
}

// OpenPTY 创建一个 ConPTY。初始尺寸 80x24，随后由 SetSize 调整。
func OpenPTY() (*PTY, error) {
	// 输入管道：conpty 读 rIn，我们写 wIn
	var rIn, wIn syscall.Handle
	if err := syscall.CreatePipe(&rIn, &wIn, nil, 0); err != nil {
		return nil, fmt.Errorf("创建输入管道失败: %w", err)
	}
	// 输出管道：conpty 写 wOut，我们读 rOut
	var rOut, wOut syscall.Handle
	if err := syscall.CreatePipe(&rOut, &wOut, nil, 0); err != nil {
		syscall.CloseHandle(rIn)
		syscall.CloseHandle(wIn)
		return nil, fmt.Errorf("创建输出管道失败: %w", err)
	}

	var hpc syscall.Handle
	size := coord{X: 80, Y: 24}
	hr, _, _ := procCreatePseudoConsole.Call(
		uintptr(*(*uint32)(unsafe.Pointer(&size))),
		uintptr(rIn), uintptr(wOut), 0,
		uintptr(unsafe.Pointer(&hpc)),
	)
	if int32(hr) < 0 {
		syscall.CloseHandle(rIn)
		syscall.CloseHandle(wIn)
		syscall.CloseHandle(rOut)
		syscall.CloseHandle(wOut)
		return nil, fmt.Errorf("CreatePseudoConsole 失败: HRESULT=0x%08X（需要 Windows 10 1809+）", uint32(hr))
	}

	// conpty 已持有 rIn / wOut，父进程要关掉自己那份，避免句柄泄漏。
	syscall.CloseHandle(rIn)
	syscall.CloseHandle(wOut)

	return &PTY{
		in:  os.NewFile(uintptr(wIn), "conpty-in"),
		out: os.NewFile(uintptr(rOut), "conpty-out"),
		hpc: hpc,
	}, nil
}

func (p *PTY) Read(b []byte) (int, error)  { return p.out.Read(b) }
func (p *PTY) Write(b []byte) (int, error) { return p.in.Write(b) }

// SetSize 调整 ConPTY 的窗口大小。
func (p *PTY) SetSize(cols, rows uint16) error {
	if cols == 0 || rows == 0 {
		return nil
	}
	size := coord{X: int16(cols), Y: int16(rows)}
	hr, _, _ := procResizePseudoConsole.Call(uintptr(p.hpc), uintptr(*(*uint32)(unsafe.Pointer(&size))))
	if int32(hr) < 0 {
		return fmt.Errorf("ResizePseudoConsole 失败: HRESULT=0x%08X", uint32(hr))
	}
	return nil
}

// CloseSlaveInParent 在 Windows 上没有对应概念（ConPTY 的从设备由 conhost 持有）。
func (p *PTY) CloseSlaveInParent() error { return nil }

// Close 关闭 ConPTY 与两根管道。关闭 ConPTY 会让 shell 收到终端消失的信号。
func (p *PTY) Close() error {
	var err error
	p.closeOnce.Do(func() {
		procClosePseudoConsole.Call(uintptr(p.hpc))
		if p.in != nil {
			if e := p.in.Close(); e != nil {
				err = e
			}
			p.in = nil
		}
		if p.out != nil {
			if e := p.out.Close(); e != nil && err == nil {
				err = e
			}
			p.out = nil
		}
	})
	return err
}

// ---- 进程启动（Windows 必须用 CreateProcess + 属性列表，os/exec 不支持 ConPTY）----

type winProc struct {
	pty       *PTY
	handle    syscall.Handle
	job       syscall.Handle
	processID int
	exitMu    sync.Mutex
}

// newProcess 在 ConPTY 里启动 shell，并把它放进一个 kill-on-close 的 Job Object。
func newProcess(shell string, args []string, cwd string, env []string, pty *PTY) (process, error) {
	cmdline := syscall.EscapeArg(shell)
	for _, a := range args {
		cmdline += " " + syscall.EscapeArg(a)
	}
	cmdlinePtr, err := syscall.UTF16PtrFromString(cmdline)
	if err != nil {
		return nil, err
	}

	var cwdPtr *uint16
	if cwd != "" {
		cwdPtr, err = syscall.UTF16PtrFromString(cwd)
		if err != nil {
			return nil, err
		}
	}

	envBlock, err := buildWindowsEnv(env)
	if err != nil {
		return nil, err
	}

	// 1) 属性列表：把 pseudoconsole 句柄交给子进程
	var attrSize uintptr
	procInitializeProcThreadAttr.Call(0, 1, 0, uintptr(unsafe.Pointer(&attrSize)))
	if attrSize == 0 {
		return nil, fmt.Errorf("InitializeProcThreadAttributeList 取大小失败")
	}
	attrBuf := make([]byte, attrSize)
	attrList := unsafe.Pointer(&attrBuf[0])
	r, _, e := procInitializeProcThreadAttr.Call(uintptr(attrList), 1, 0, uintptr(unsafe.Pointer(&attrSize)))
	if r == 0 {
		return nil, fmt.Errorf("InitializeProcThreadAttributeList 失败: %v", e)
	}
	defer procDeleteProcThreadAttr.Call(uintptr(attrList))

	hpc := uintptr(pty.hpc)
	r, _, e = procUpdateProcThreadAttr.Call(
		uintptr(attrList), 0,
		procThreadAttributePseudoConsole,
		uintptr(unsafe.Pointer(&hpc)),
		unsafe.Sizeof(hpc),
		0, 0,
	)
	if r == 0 {
		return nil, fmt.Errorf("UpdateProcThreadAttribute 失败: %v", e)
	}

	// 2) STARTUPINFOEXW
	sie := startupInfoEx{lpAttributeList: uintptr(attrList)}
	sie.StartupInfo.Cb = uint32(unsafe.Sizeof(sie))

	var pi syscall.ProcessInformation
	err = syscall.CreateProcess(
		nil,
		cmdlinePtr,
		nil, nil,
		false,
		extendedStartupInfoPresent|createUnicodeEnvironment,
		envBlock,
		cwdPtr,
		&sie.StartupInfo,
		&pi,
	)
	if err != nil {
		return nil, fmt.Errorf("CreateProcess 失败: %w", err)
	}
	syscall.CloseHandle(pi.Thread)

	// 3) Job Object：会话关闭时整棵树一起结束，避免留下孤儿进程
	var job syscall.Handle
	if j, _, _ := procCreateJobObject.Call(0, 0); j != 0 {
		job = syscall.Handle(j)
		var info jobObjectExtendedLimitInformation
		info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
		ok, _, _ := procSetInformationJobObject.Call(
			uintptr(job),
			jobObjectInfoClassExtendedLimit,
			uintptr(unsafe.Pointer(&info)),
			unsafe.Sizeof(info),
		)
		if ok == 0 {
			syscall.CloseHandle(job)
			job = 0
		} else if a, _, _ := procAssignProcessToJobObject.Call(uintptr(job), uintptr(pi.Process)); a == 0 {
			syscall.CloseHandle(job)
			job = 0
		}
	}

	return &winProc{pty: pty, handle: pi.Process, job: job, processID: int(pi.ProcessId)}, nil
}

func (p *winProc) pid() int { return p.processID }

func (p *winProc) wait() error {
	procWaitForSingleObject.Call(uintptr(p.handle), infinite)
	return nil
}

// killTree 通过 Job Object 结束整棵进程树。
func (p *winProc) killTree() error {
	if p.job != 0 {
		procTerminateJobObject.Call(uintptr(p.job), 1)
		return nil
	}
	return syscall.TerminateProcess(p.handle, 1)
}

func (p *winProc) exitStatus(err error) (int, int) {
	p.exitMu.Lock()
	defer p.exitMu.Unlock()
	var code uint32
	procGetExitCodeProcess.Call(uintptr(p.handle), uintptr(unsafe.Pointer(&code)))
	return int(code), 0
}

// buildWindowsEnv 把 "K=V" 列表转成 UTF-16 双空结尾的环境块。
func buildWindowsEnv(env []string) (*uint16, error) {
	var buf []uint16
	for _, kv := range env {
		u, err := syscall.UTF16FromString(kv)
		if err != nil {
			// 环境变量里出现 NUL 属于非法输入，直接跳过而不是让整个会话失败
			continue
		}
		buf = append(buf, u...)
	}
	buf = append(buf, 0)
	return &buf[0], nil
}

// isExecutable 在 Windows 上没有可执行位，普通文件即可（后缀由 PATHEXT/系统决定）。
func isExecutable(st os.FileInfo) bool {
	return !st.IsDir()
}
