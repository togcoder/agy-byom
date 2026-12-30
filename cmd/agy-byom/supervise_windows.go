//go:build windows

package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"agy-byom/internal/antigravity"
)

const winCreateNoWindow = 0x08000000

var (
	kernel32Supervise = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleWin = kernel32Supervise.NewProc("GetConsoleWindow")
	procConsoleProcs  = kernel32Supervise.NewProc("GetConsoleProcessList")
	procFreeConsole   = kernel32Supervise.NewProc("FreeConsole")
)

// leaveOwnConsole closes the terminal window that Windows opens for a console
// program started from the Run key at sign-in. In a shell the user opened, the
// shell is attached too, so the count is above one and nothing changes.
func leaveOwnConsole() {
	var pids [2]uint32
	if n, _, _ := procConsoleProcs.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids))); n == 1 {
		_, _, _ = procFreeConsole.Call()
	}
}

func hasWindowsConsole() bool {
	hwnd, _, _ := procGetConsoleWin.Call()
	return hwnd != 0
}

func openSupervisorLogStreams() (stdout, stderr io.Writer, closeFn func()) {
	leaveOwnConsole()
	if hasWindowsConsole() {
		return os.Stdout, os.Stderr, func() {}
	}
	logPath := antigravity.WindowsGatewayLogPath()
	if logPath == "" {
		return os.Stdout, os.Stderr, func() {}
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return os.Stdout, os.Stderr, func() {}
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return os.Stdout, os.Stderr, func() {}
	}
	return f, f, writeCloserNop(f)
}

func startSupervisorChild(exe string, args []string, stdout, stderr io.Writer) (supervisorChild, error) {
	cmd := exec.Command(exe, args...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: winCreateNoWindow,
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &execSupervisorChild{cmd: cmd, done: make(chan struct{})}, nil
}

func stopChildProcess(proc *os.Process, done <-chan struct{}, timeout time.Duration) {
	antigravity.SignalShutdownEvent(proc.Pid)
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-done:
		return
	case <-t.C:
		_ = proc.Kill()
	}
}
