//go:build !windows

package main

import (
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func openSupervisorLogStreams() (stdout, stderr io.Writer, closeFn func()) {
	return os.Stdout, os.Stderr, func() {}
}

func startSupervisorChild(exe string, args []string, stdout, stderr io.Writer) (supervisorChild, error) {
	cmd := exec.Command(exe, args...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &execSupervisorChild{cmd: cmd, done: make(chan struct{})}, nil
}

func stopChildProcess(proc *os.Process, done <-chan struct{}, timeout time.Duration) {
	_ = proc.Signal(syscall.SIGTERM)
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-done:
		return
	case <-t.C:
		_ = proc.Kill()
	}
}
