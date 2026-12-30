// Package testenv keeps tests away from the developer's real user profile.
package testenv

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

const sandboxed = "AGY_BYOM_TEST_SANDBOXED"

// AndroidRoot returns a directory that passes for Android's $ANDROID_ROOT.
func AndroidRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin", "linker64"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

// Run runs a package's tests with every user-profile location inside a
// temporary directory. Call it from TestMain.
func Run(m *testing.M) int {
	// A test that re-executes its binary hands the child its own profile.
	if os.Getenv(sandboxed) != "" {
		return m.Run()
	}
	home, err := os.MkdirTemp("", "agy-byom-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "testenv:", err)
		return 1
	}
	defer os.RemoveAll(home)
	for key, value := range map[string]string{
		sandboxed:             "1",
		"HOME":                home,
		"USERPROFILE":         home,
		"APPDATA":             filepath.Join(home, "AppData", "Roaming"),
		"LOCALAPPDATA":        filepath.Join(home, "AppData", "Local"),
		"XDG_CONFIG_HOME":     filepath.Join(home, ".config"),
		"AGY_BYOM_CONFIG_DIR": "",
		"ZDOTDIR":             "",
		"PREFIX":              "", // with ANDROID_ROOT: not Termux
		"ANDROID_ROOT":        "",
	} {
		if err := os.Setenv(key, value); err != nil {
			fmt.Fprintln(os.Stderr, "testenv:", err)
			return 1
		}
	}
	return m.Run()
}
