//go:build windows

package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"agy-byom/internal/antigravity"
)

const winCreateNoWindow = 0x08000000

var (
	kernel32Supervise = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleWin = kernel32Supervise.NewProc("GetConsoleWindow")
)

func hasWindowsConsole() bool {
	hwnd, _, _ := procGetConsoleWin.Call()
	return hwnd != 0
}

func openSupervisorLogStreams() (stdout, stderr io.Writer, closeFn func()) {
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
