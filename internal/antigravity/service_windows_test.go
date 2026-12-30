//go:build windows

package antigravity

import (
	"os"
	"testing"
	"time"
)

func TestShutdownEventRoundtrip(t *testing.T) {
	signaled := make(chan struct{}, 1)
	stop, err := ListenShutdownEvent(func() {
		signaled <- struct{}{}
	})
	if err != nil {
		t.Fatalf("ListenShutdownEvent: %v", err)
	}
	defer stop()

	if !SignalShutdownEvent(os.Getpid()) {
		t.Fatal("SignalShutdownEvent returned false for active event")
	}
	select {
	case <-signaled:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for shutdown event callback")
	}
}

func TestShutdownEventStopDoesNotInvokeCallback(t *testing.T) {
	called := make(chan struct{}, 1)
	stop, err := ListenShutdownEvent(func() {
		called <- struct{}{}
	})
	if err != nil {
		t.Fatalf("ListenShutdownEvent: %v", err)
	}
	stop()

	select {
	case <-called:
		t.Fatal("callback must not fire on stop()")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestListWindowsProcessesFindsSelf(t *testing.T) {
	procs, err := ListWindowsProcesses()
	if err != nil {
		t.Fatalf("ListWindowsProcesses: %v", err)
	}
	self := os.Getpid()
	for _, p := range procs {
		if p.PID == self {
			if p.Exe == "" {
				t.Fatal("expected non-empty Exe for self process")
			}
			if p.CommandLine == "" {
				t.Fatal("expected non-empty CommandLine for self process")
			}
			return
		}
	}
	t.Fatalf("did not find self pid %d among %d processes", self, len(procs))
}
