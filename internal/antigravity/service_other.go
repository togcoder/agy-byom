//go:build !windows

package antigravity

import (
	"fmt"
	"os/exec"
)

func writeWindowsRunKeyPlatform(string) error {
	return fmt.Errorf("windows Run registry key is not supported on this OS")
}

func readWindowsRunKeyPlatform() (string, error) {
	return "", nil
}

func deleteWindowsRunKeyPlatform() error {
	return nil
}

func stopWindowsServeProcessesPlatform(int) error {
	return nil
}

func startHiddenServiceCmdPlatform(name string, args ...string) error {
	return exec.Command(name, args...).Start()
}

// SignalShutdownEvent is a no-op on non-Windows platforms.
func SignalShutdownEvent(int) bool {
	return false
}

// ListenShutdownEvent is a no-op on non-Windows platforms.
func ListenShutdownEvent(func()) (stop func(), err error) {
	return func() {}, nil
}
