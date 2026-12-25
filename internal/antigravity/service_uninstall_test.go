//go:build linux

package antigravity

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// systemdUnitFixture is a fake systemd --user session: it answers the
// commands agy-byom runs and records them.
type systemdUnitFixture struct {
	showOut    string
	showErr    error
	disableErr error
	reloadErr  error
	calls      [][]string
}

func (f *systemdUnitFixture) run(name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	if name == "systemctl" && len(args) >= 2 {
		switch args[1] {
		case "show":
			return []byte(f.showOut), f.showErr
		case "disable":
			return nil, f.disableErr
		case "daemon-reload":
			return nil, f.reloadErr
		}
	}
	return nil, nil
}

// writeUnit creates the unit file the fixture pretends to have installed.
func (f *systemdUnitFixture) writeUnit(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInstallSystemdUserPersistsConfigDir(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	dir := filepath.Join(home, "custom cfg", "agy-byom")
	t.Setenv("AGY_BYOM_CONFIG_DIR", dir)

	mockServiceRunner(t, func(string, ...string) ([]byte, error) { return nil, nil })

	if _, err := installSystemdUser("/usr/local/bin/agy-byom"); err != nil {
		t.Fatalf("installSystemdUser: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", "agy-byom.service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	want := `Environment="AGY_BYOM_CONFIG_DIR=` + dir + `"`
	if !strings.Contains(string(raw), want) {
		t.Fatalf("unit does not pin the config dir:\n%s", raw)
	}
}

// TestInstallSystemdUserResolvesRelativeConfigDir makes sure a relative
// override is pinned as an absolute path, because the systemd manager starts
// in its own working directory.
func TestInstallSystemdUserResolvesRelativeConfigDir(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	t.Setenv("AGY_BYOM_CONFIG_DIR", "relative/agy-byom")

	mockServiceRunner(t, func(string, ...string) ([]byte, error) { return nil, nil })

	if _, err := installSystemdUser("/usr/local/bin/agy-byom"); err != nil {
		t.Fatalf("installSystemdUser: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", "agy-byom.service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	text := string(raw)
	dir, err := filepath.Abs("relative/agy-byom")
	if err != nil {
		t.Fatalf("resolve the relative config dir: %v", err)
	}
	want := `Environment="AGY_BYOM_CONFIG_DIR=` + dir + `"`
	if !strings.Contains(text, want) {
		t.Fatalf("the config dir must be pinned as an absolute path:\n%s", text)
	}
}

// TestInstallSystemdUserUsesXDGConfigDir makes sure the unit follows the
// XDG configuration directory when no override is exported, so the background
// gateway and the CLI read the same vault.
func TestInstallSystemdUserUsesXDGConfigDir(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	xdg := filepath.Join(home, "xdg")
	if err := os.MkdirAll(xdg, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("AGY_BYOM_CONFIG_DIR", "")

	mockServiceRunner(t, func(string, ...string) ([]byte, error) { return nil, nil })

	if _, err := installSystemdUser("/usr/local/bin/agy-byom"); err != nil {
		t.Fatalf("installSystemdUser: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", "agy-byom.service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	want := `Environment="AGY_BYOM_CONFIG_DIR=` + filepath.Join(xdg, "agy-byom") + `"`
	if !strings.Contains(string(raw), want) {
		t.Fatalf("the unit does not pin the XDG config dir:\n%s", raw)
	}
}

// TestInstallSystemdUserEscapesConfigDir checks the quoting rules systemd
// applies to Environment= values: backslashes, double quotes and the percent
// sign (a specifier) must not be able to break out of the value.
func TestInstallSystemdUserEscapesConfigDir(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	t.Setenv("AGY_BYOM_CONFIG_DIR", `/tmp/od"d\dir%home/agy-byom`)

	mockServiceRunner(t, func(string, ...string) ([]byte, error) { return nil, nil })

	if _, err := installSystemdUser("/usr/local/bin/agy-byom"); err != nil {
		t.Fatalf("installSystemdUser: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", "agy-byom.service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	text := string(raw)
	want := `Environment="AGY_BYOM_CONFIG_DIR=/tmp/od\"d\\dir%%home/agy-byom"`
	if !strings.Contains(text, want) {
		t.Fatalf("config dir is not escaped for systemd:\n%s", text)
	}
}

// TestInstallSystemdUserRejectsNewlineInConfigDir makes sure a hostile path
// cannot inject extra directives into the unit file.
func TestInstallSystemdUserRejectsNewlineInConfigDir(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	t.Setenv("AGY_BYOM_CONFIG_DIR", "/tmp/agy\nExecStartPre=/bin/false")

	mockServiceRunner(t, func(string, ...string) ([]byte, error) { return nil, nil })

	if _, err := installSystemdUser("/usr/local/bin/agy-byom"); err == nil {
		t.Fatal("a config dir with a newline must be rejected")
	}
}

// TestInstallSystemdUserRejectsNewlineInBinaryPath closes the same hole on
// the ExecStart line.
func TestInstallSystemdUserRejectsNewlineInBinaryPath(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)

	mockServiceRunner(t, func(string, ...string) ([]byte, error) { return nil, nil })

	if _, err := installSystemdUser("/usr/local/bin/agy\nExecStartPre=/bin/false"); err == nil {
		t.Fatal("a binary path with a newline must be rejected")
	}
}

func TestUninstallSystemdUser(t *testing.T) {
	cases := []struct {
		name string
		// fixture state
		unitExists bool
		showOut    string
		showErr    error
		disableErr error
		reloadErr  error
		// expectations
		wantErr    bool
		wantUnit   bool // unit file must still exist afterwards
		wantReload bool
	}{
		{
			name:       "stopped and disabled unit is removed",
			unitExists: true,
			showOut:    "ActiveState=inactive\nUnitFileState=disabled\nLoadState=loaded\n",
			wantReload: true,
		},
		{
			name:       "failed unit counts as stopped",
			unitExists: true,
			showOut:    "ActiveState=failed\nUnitFileState=disabled\nLoadState=loaded\n",
			wantReload: true,
		},
		{
			name:       "still active keeps the unit",
			unitExists: true,
			showOut:    "ActiveState=active\nUnitFileState=enabled\nLoadState=loaded\n",
			wantErr:    true,
			wantUnit:   true,
			wantReload: false,
		},
		{
			name:       "still enabled keeps the unit",
			unitExists: true,
			showOut:    "ActiveState=inactive\nUnitFileState=enabled\nLoadState=loaded\n",
			wantErr:    true,
			wantUnit:   true,
		},
		{
			name:       "unknown active state keeps the unit",
			unitExists: true,
			showOut:    "ActiveState=activating\nUnitFileState=disabled\nLoadState=loaded\n",
			wantErr:    true,
			wantUnit:   true,
		},
		{
			name:       "missing properties are not success",
			unitExists: true,
			showOut:    "\n",
			wantErr:    true,
			wantUnit:   true,
		},
		{
			name:       "unknown load state keeps the unit",
			unitExists: true,
			showOut:    "ActiveState=inactive\nUnitFileState=disabled\nLoadState=masked\n",
			wantErr:    true,
			wantUnit:   true,
		},
		{
			name:       "not found while the file exists is not success",
			unitExists: true,
			showOut:    "LoadState=not-found\n",
			showErr:    errors.New("exit status 1"),
			wantErr:    true,
			wantUnit:   true,
		},
		{
			name:       "disable failure keeps the unit",
			unitExists: true,
			showOut:    "ActiveState=inactive\nUnitFileState=disabled\nLoadState=loaded\n",
			disableErr: errors.New("exit status 1"),
			wantErr:    true,
			wantUnit:   true,
		},
		{
			name:       "unreachable user bus keeps the unit",
			unitExists: true,
			showOut:    "Failed to connect to bus: No medium found\n",
			showErr:    errors.New("exit status 1"),
			wantErr:    true,
			wantUnit:   true,
		},
		{
			name:       "daemon reload failure is reported",
			unitExists: true,
			showOut:    "ActiveState=inactive\nUnitFileState=disabled\nLoadState=loaded\n",
			reloadErr:  errors.New("exit status 1"),
			wantErr:    true,
			wantReload: true,
		},
		{
			name:       "no unit installed is not a failure",
			unitExists: false,
			showOut:    "LoadState=not-found\nActiveState=inactive\nUnitFileState=\n",
			showErr:    errors.New("exit status 1"),
		},
		{
			name:       "an incomplete not-found answer is refused",
			unitExists: false,
			showOut:    "LoadState=not-found\n",
			showErr:    errors.New("exit status 1"),
			wantErr:    true,
		},
		{
			name:       "a complete not-found answer is not a failure",
			unitExists: false,
			showOut:    "LoadState=not-found\nActiveState=inactive\nUnitFileState=\n",
		},
		{
			name:       "a value with an extra equals sign is refused",
			unitExists: true,
			showOut:    "ActiveState=inactive=extra\nUnitFileState=disabled\nLoadState=loaded\n",
			wantErr:    true,
			wantUnit:   true,
		},
		{
			name:       "absent unit that systemd still reports active is an error",
			unitExists: false,
			showOut:    "LoadState=not-found\nActiveState=active\n",
			showErr:    errors.New("exit status 1"),
			wantErr:    true,
		},
		{
			name:       "absent unit with an unreachable bus is an error",
			unitExists: false,
			showOut:    "Failed to connect to bus: No medium found\n",
			showErr:    errors.New("exit status 1"),
			wantErr:    true,
		},
		{
			name:       "absent unit that systemd still has loaded is an error",
			unitExists: false,
			showOut:    "ActiveState=inactive\nUnitFileState=disabled\nLoadState=loaded\n",
			wantErr:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			setServiceTestHome(t, home)
			unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
			fx := &systemdUnitFixture{
				showOut:    tc.showOut,
				showErr:    tc.showErr,
				disableErr: tc.disableErr,
				reloadErr:  tc.reloadErr,
			}
			if tc.unitExists {
				fx.writeUnit(t, unitPath)
			}
			mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
				return fx.run(name, args...)
			})

			msg, err := uninstallSystemdUser(unitPath)
			if tc.wantErr != (err != nil) {
				t.Fatalf("err = %v, want error = %v (msg=%q)", err, tc.wantErr, msg)
			}
			if tc.wantErr && !strings.Contains(err.Error(), unitPath) {
				t.Fatalf("error should name the unit: %v", err)
			}
			_, statErr := os.Stat(unitPath)
			if tc.wantUnit && statErr != nil {
				t.Fatalf("unit file must be kept: %v", statErr)
			}
			if !tc.wantUnit && tc.unitExists && statErr == nil {
				t.Fatal("unit file should be gone")
			}
			reloaded := false
			disabled := false
			for _, c := range fx.calls {
				if len(c) >= 3 && c[0] == "systemctl" && c[1] == "--user" && c[2] == "daemon-reload" {
					reloaded = true
				}
				if len(c) >= 3 && c[0] == "systemctl" && c[1] == "--user" && c[2] == "disable" {
					disabled = true
				}
			}
			if reloaded != tc.wantReload {
				t.Fatalf("daemon-reload ran = %v, want %v (calls=%#v)", reloaded, tc.wantReload, fx.calls)
			}
			if !tc.unitExists && disabled {
				t.Fatalf("there is no unit file, so it must not be disabled (calls=%#v)", fx.calls)
			}
		})
	}
}

// TestInstallSystemdUserEscapesPercentInBinaryPath makes sure a percent sign
// in the binary path cannot be read as a systemd specifier.
func TestInstallSystemdUserEscapesPercentInBinaryPath(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)

	mockServiceRunner(t, func(string, ...string) ([]byte, error) { return nil, nil })

	if _, err := installSystemdUser("/opt/100%bin/agy-byom"); err != nil {
		t.Fatalf("installSystemdUser: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", "agy-byom.service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	want := `ExecStart="/opt/100%%bin/agy-byom" serve`
	if !strings.Contains(string(raw), want) {
		t.Fatalf("the percent sign is not escaped for systemd:\n%s", raw)
	}
}

// TestUninstallSystemdUserRefusesContradictoryShowOutput makes sure a
// `systemctl show` answer that contradicts itself is never trusted.
func TestUninstallSystemdUserRefusesContradictoryShowOutput(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
	fx := &systemdUnitFixture{
		showOut: "ActiveState=active\nActiveState=inactive\nUnitFileState=disabled\nLoadState=loaded\n",
	}
	fx.writeUnit(t, unitPath)
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		return fx.run(name, args...)
	})

	if _, err := uninstallSystemdUser(unitPath); err == nil {
		t.Fatal("contradictory properties must not be trusted")
	}
	if _, statErr := os.Stat(unitPath); statErr != nil {
		t.Fatalf("the unit file must be kept: %v", statErr)
	}
}

// TestUninstallSystemdUserRefusesMalformedShowOutput makes sure a garbled
// `systemctl show` answer is refused instead of being read as "nothing to do".
func TestUninstallSystemdUserRefusesMalformedShowOutput(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
	fx := &systemdUnitFixture{
		showOut: "ActiveState=inactive\nUnitFileState=disabled\nLoadState=loaded\nthis line is not a property\n",
	}
	fx.writeUnit(t, unitPath)
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		return fx.run(name, args...)
	})

	if _, err := uninstallSystemdUser(unitPath); err == nil {
		t.Fatal("a malformed answer must not be trusted")
	}
	if _, statErr := os.Stat(unitPath); statErr != nil {
		t.Fatalf("the unit file must be kept: %v", statErr)
	}
}

// TestUninstallSystemdUserRefusesActiveUnitWithoutLoad makes sure the
// contradictory combination "active" and "not-found" is refused.
func TestUninstallSystemdUserRefusesActiveUnitWithoutLoad(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
	fx := &systemdUnitFixture{
		showOut: "ActiveState=active\nLoadState=not-found\n",
	}
	fx.writeUnit(t, unitPath)
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		return fx.run(name, args...)
	})

	if _, err := uninstallSystemdUser(unitPath); err == nil {
		t.Fatal("an active unit that systemd does not know must be refused")
	}
	if _, statErr := os.Stat(unitPath); statErr != nil {
		t.Fatalf("the unit file must be kept: %v", statErr)
	}
}

// TestUninstallSystemdUserRefusesSymlinkedUnitPath makes sure a unit path
// that is a symbolic link is not removed.
func TestUninstallSystemdUserRefusesSymlinkedUnitPath(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(unitDir, "agy-byom.service.real")
	if err := os.WriteFile(real, []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	unitPath := filepath.Join(unitDir, "agy-byom.service")
	if err := os.Symlink(real, unitPath); err != nil {
		t.Skipf("symlinks are not supported here: %v", err)
	}
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		if name == "systemctl" && len(args) >= 2 && args[1] == "show" {
			return []byte("ActiveState=inactive\nUnitFileState=disabled\nLoadState=loaded\n"), nil
		}
		return nil, nil
	})

	if _, err := uninstallSystemdUser(unitPath); err == nil {
		t.Fatal("a symbolic link must not be removed")
	}
	if _, statErr := os.Lstat(unitPath); statErr != nil {
		t.Fatalf("the symbolic link must survive: %v", statErr)
	}
	if _, statErr := os.Stat(real); statErr != nil {
		t.Fatalf("the file behind the link must survive: %v", statErr)
	}
}

// TestUninstallSystemdUserDoesNotClaimAKeptFileWithoutUnit makes sure the
// error message does not claim that a unit file was kept when there was none.
func TestUninstallSystemdUserDoesNotClaimAKeptFileWithoutUnit(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		if name == "systemctl" && len(args) >= 2 && args[1] == "show" {
			return []byte("Failed to connect to bus: No medium found\n"), errors.New("exit status 1")
		}
		return nil, nil
	})

	_, err := uninstallSystemdUser(unitPath)
	if err == nil {
		t.Fatal("an unreachable user bus must fail the uninstall")
	}
	if strings.Contains(err.Error(), "kept the unit file") {
		t.Fatalf("no unit file exists, so none may be reported as kept: %v", err)
	}
}

// TestUninstallSystemdUserKeepsUnitWhenRemovalFails makes sure a unit path
// that cannot be deleted is reported instead of being swallowed.
func TestUninstallSystemdUserKeepsUnitWhenRemovalFails(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
	if err := os.MkdirAll(unitPath, 0o755); err != nil {
		t.Fatal(err)
	}
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		if name == "systemctl" && len(args) >= 2 && args[1] == "show" {
			return []byte("ActiveState=inactive\nUnitFileState=disabled\nLoadState=loaded\n"), nil
		}
		return nil, nil
	})
	if _, err := uninstallSystemdUser(unitPath); err == nil {
		t.Fatal("a unit path that is a directory must not be reported as removed")
	}
}

// TestUninstallSystemdUserReportsRemovalFailure makes sure a unit file that
// cannot be deleted is reported instead of being swallowed.
func TestUninstallSystemdUserReportsRemovalFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the directory permissions this fixture relies on")
	}
	home := t.TempDir()
	setServiceTestHome(t, home)
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	unitPath := filepath.Join(unitDir, "agy-byom.service")
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unitPath, []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		if name == "systemctl" && len(args) >= 2 && args[1] == "show" {
			return []byte("ActiveState=inactive\nUnitFileState=disabled\nLoadState=loaded\n"), nil
		}
		return nil, nil
	})
	if err := os.Chmod(unitDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unitDir, 0o755) })

	_, err := uninstallSystemdUser(unitPath)
	if err == nil {
		t.Fatal("a unit file that cannot be removed must be reported")
	}
	if !strings.Contains(err.Error(), "removing") {
		t.Fatalf("error should explain the failure: %v", err)
	}
	if _, statErr := os.Stat(unitPath); statErr != nil {
		t.Fatalf("the unit file must still be there: %v", statErr)
	}
}
