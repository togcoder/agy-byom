//go:build !windows

package antigravity

import (
	"errors"
	"os/exec"
)

func runHiddenCmd(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

func readWinEnvRegistry(bool, []string) (map[string]string, error) {
	return nil, errors.New("the Windows user environment exists only on Windows")
}

func writeWinEnvRegistry([]winEnvChange) error {
	return errors.New("the Windows user environment exists only on Windows")
}

func ensureWindowsUserPath(string) (bool, error) {
	return false, nil
}
