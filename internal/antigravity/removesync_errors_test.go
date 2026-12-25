package antigravity

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestRemoveSyncReportsUnreadableIDESettings makes sure a cleanup that
// silently failed is reported: the user must know that something is left
// behind instead of being told everything is clean.
func TestRemoveSyncReportsUnreadableIDESettings(t *testing.T) {
	dir, cfg := isolateSyncEnv(t)
	cfg.Antigravity.IDESettingsPath = filepath.Join(dir, "ide-settings.json")
	// A directory where the settings file should be: reading it fails.
	if err := os.MkdirAll(cfg.Antigravity.IDESettingsPath, 0o700); err != nil {
		t.Fatal(err)
	}

	if _, err := RemoveSync(cfg); err == nil {
		t.Fatal("RemoveSync must report that the IDE settings could not be cleaned")
	}
}

// TestRemoveSyncReportsUndeletableEnvScript covers the desktop hook: the
// env.sh file is removed by the same call, and a failure there must surface.
func TestRemoveSyncReportsUndeletableEnvScript(t *testing.T) {
	_, cfg := isolateSyncEnv(t)

	envPath, err := envScriptPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(envPath, 0o700); err != nil {
		t.Fatal(err)
	}
	// A non-empty directory cannot be removed with os.Remove.
	if err := os.WriteFile(filepath.Join(envPath, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err = RemoveSync(cfg)
	if err == nil {
		t.Fatal("RemoveSync must report that the desktop hook could not be removed")
	}
	if !strings.Contains(err.Error(), "desktop") && !strings.Contains(err.Error(), "hook") {
		t.Fatalf("error should name the desktop hook: %v", err)
	}
}

// TestRemoveDesktopHookReportsUnresolvableHome makes sure a home directory
// that cannot be resolved is reported instead of silently skipping the shell
// RC files.
func TestRemoveDesktopHookReportsUnresolvableHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the home directory is resolved from USERPROFILE on Windows")
	}
	dir := t.TempDir()
	t.Setenv("AGY_BYOM_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")

	_, err := RemoveDesktopHook()
	if err == nil {
		t.Fatal("an unresolvable home directory must be reported")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "home") {
		t.Fatalf("the error should name the home directory: %v", err)
	}
}

// TestRemoveSyncLeavesMalformedSettingsUntouched makes sure the cleanup never
// overwrites a settings file it could not parse.
func TestRemoveSyncLeavesMalformedSettingsUntouched(t *testing.T) {
	dir, cfg := isolateSyncEnv(t)
	cfg.Antigravity.IDESettingsPath = filepath.Join(dir, "ide-settings.json")
	broken := []byte(`{ "jetski.cloudCodeUrl": "http://127.0.0.1:24180", `)
	if err := os.WriteFile(cfg.Antigravity.IDESettingsPath, broken, 0o600); err != nil {
		t.Fatal(err)
	}

	RemoveSync(cfg)

	after, err := os.ReadFile(cfg.Antigravity.IDESettingsPath)
	if err != nil {
		t.Fatalf("the malformed settings file must survive: %v", err)
	}
	if string(after) != string(broken) {
		t.Fatalf("the malformed settings file was rewritten:\n%s", after)
	}
}
