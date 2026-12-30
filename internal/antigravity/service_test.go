package antigravity

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func mockServiceRunner(t *testing.T, fn func(name string, args ...string) ([]byte, error)) {
	t.Helper()
	orig := runServiceCmd
	runServiceCmd = fn
	t.Cleanup(func() {
		runServiceCmd = orig
	})
}

func mockServiceStarter(t *testing.T, fn func(name string, args ...string) error) {
	t.Helper()
	orig := startServiceCmd
	startServiceCmd = fn
	t.Cleanup(func() {
		startServiceCmd = orig
	})
}

func setServiceTestHome(t *testing.T, home string) {
	t.Helper()
	// os.UserHomeDir uses HOME on Unix, but USERPROFILE on Windows.
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

func TestInstallSystemdUserSuccess(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)

	var calls [][]string
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		return nil, nil
	})

	binPath := `/opt/My "Apps"/agy-byom`
	msg, err := installSystemdUser(binPath)
	if err != nil {
		t.Fatalf("installSystemdUser: %v", err)
	}
	unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
	if !strings.Contains(msg, unitPath) {
		t.Fatalf("expected success message to mention %s, got %q", unitPath, msg)
	}
	raw, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatalf("read written unit: %v", err)
	}
	if !strings.Contains(string(raw), `ExecStart="/opt/My \"Apps\"/agy-byom" serve`) {
		t.Fatalf("unexpected unit content:\n%s", raw)
	}

	wantCalls := [][]string{
		{"systemctl", "--user", "daemon-reload"},
		{"systemctl", "--user", "enable", "agy-byom.service"},
		{"systemctl", "--user", "restart", "agy-byom.service"},
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("systemctl calls = %#v, want %#v", calls, wantCalls)
	}
}

func TestInstallSystemdUserFailuresSurfaceActionableErrors(t *testing.T) {
	cases := []struct {
		name      string
		failStep  string
		output    string
		wantCalls int
		wantCmd   string
	}{
		{
			name:      "daemon-reload fails without user bus",
			failStep:  "daemon-reload",
			output:    "Failed to connect to bus: No medium found\n",
			wantCalls: 1,
			wantCmd:   "systemctl --user daemon-reload",
		},
		{
			name:      "enable fails",
			failStep:  "enable",
			output:    "Failed to enable unit: permission denied\n",
			wantCalls: 2,
			wantCmd:   "systemctl --user enable agy-byom.service",
		},
		{
			name:      "restart fails",
			failStep:  "restart",
			output:    "Job for agy-byom.service failed because the control process exited with error code.\n",
			wantCalls: 3,
			wantCmd:   "systemctl --user restart agy-byom.service",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			setServiceTestHome(t, home)

			sentinel := errors.New("exit status 1")
			callCount := 0
			mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
				callCount++
				if name == "systemctl" && len(args) >= 2 && args[1] == tc.failStep {
					return []byte(tc.output), sentinel
				}
				return nil, nil
			})

			msg, err := installSystemdUser("/usr/local/bin/agy-byom")
			if err == nil {
				t.Fatalf("expected error when %s fails, got msg=%q", tc.failStep, msg)
			}
			if !errors.Is(err, sentinel) {
				t.Fatalf("expected wrapped sentinel error, got %v", err)
			}
			if callCount != tc.wantCalls {
				t.Fatalf("callCount = %d, want %d", callCount, tc.wantCalls)
			}
			unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
			if _, statErr := os.Stat(unitPath); statErr != nil {
				t.Fatalf("unit file should still be written before failure: %v", statErr)
			}
			errText := err.Error()
			for _, want := range []string{unitPath, tc.wantCmd, strings.TrimSpace(tc.output), "agy-byom serve"} {
				if !strings.Contains(errText, want) {
					t.Fatalf("error %q missing expected detail %q", errText, want)
				}
			}
		})
	}
}

func TestInstallLaunchAgentSuccess(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)

	var calls [][]string
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		// Best-effort teardown commands commonly fail on first install.
		if name == "launchctl" && len(args) > 0 && (args[0] == "bootout" || args[0] == "unload") {
			return []byte("Could not find specified service"), errors.New("exit status 113")
		}
		return nil, nil
	})

	msg, err := installLaunchAgent("/usr/local/bin/agy-byom")
	if err != nil {
		t.Fatalf("installLaunchAgent: %v", err)
	}
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "io.agy.byom.plist")
	if !strings.Contains(msg, plistPath) {
		t.Fatalf("expected message to mention %s, got %q", plistPath, msg)
	}
	if _, err := os.Stat(plistPath); err != nil {
		t.Fatalf("expected plist written at %s: %v", plistPath, err)
	}
	// bootstrap succeeded, so legacy load must not be called.
	if len(calls) != 3 || calls[2][1] != "bootstrap" {
		t.Fatalf("expected 3 calls ending in bootstrap, got %#v", calls)
	}
}

func TestInstallLaunchAgentFallbackToLoad(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)

	var calls [][]string
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		if name == "launchctl" && len(args) > 0 && args[0] == "bootstrap" {
			return []byte("Bootstrap failed: 5: Input/output error"), errors.New("exit status 5")
		}
		return nil, nil
	})

	msg, err := installLaunchAgent("/usr/local/bin/agy-byom")
	if err != nil {
		t.Fatalf("expected fallback load to succeed, got %v", err)
	}
	if !strings.Contains(msg, "io.agy.byom.plist") {
		t.Fatalf("unexpected msg: %q", msg)
	}
	if len(calls) != 4 || calls[3][1] != "load" {
		t.Fatalf("expected 4 calls ending in load fallback, got %#v", calls)
	}
}

func TestInstallLaunchAgentFailureSurfacesActionableError(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)

	bootErr := errors.New("exit status 5")
	loadErr := errors.New("exit status 1")
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		if name == "launchctl" && len(args) > 0 {
			switch args[0] {
			case "bootstrap":
				return []byte("Bootstrap failed: 5: Input/output error\n"), bootErr
			case "load":
				return []byte("Load failed: 125: Domain does not support specified action\n"), loadErr
			}
		}
		return nil, nil
	})

	msg, err := installLaunchAgent("/usr/local/bin/agy-byom")
	if err == nil {
		t.Fatalf("expected error when both bootstrap and load fail, got msg=%q", msg)
	}
	if !errors.Is(err, loadErr) {
		t.Fatalf("expected wrapped load fallback error, got %v", err)
	}
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "io.agy.byom.plist")
	if _, statErr := os.Stat(plistPath); statErr != nil {
		t.Fatalf("plist should still be written before failure: %v", statErr)
	}
	errText := err.Error()
	for _, want := range []string{
		plistPath,
		"Bootstrap failed: 5: Input/output error",
		"Load failed: 125: Domain does not support specified action",
		"launchctl bootstrap",
		"agy-byom serve",
	} {
		if !strings.Contains(errText, want) {
			t.Fatalf("error %q missing expected detail %q", errText, want)
		}
	}
}

func mockWindowsRunKey(t *testing.T, initial string) *string {
	t.Helper()
	val := initial
	origRead := readWindowsRunKey
	origWrite := writeWindowsRunKey
	origDel := deleteWindowsRunKey
	readWindowsRunKey = func() (string, error) { return val, nil }
	writeWindowsRunKey = func(v string) error { val = v; return nil }
	deleteWindowsRunKey = func() error { val = ""; return nil }
	t.Cleanup(func() {
		readWindowsRunKey = origRead
		writeWindowsRunKey = origWrite
		deleteWindowsRunKey = origDel
	})
	return &val
}

func mockWindowsStopAndStart(t *testing.T, stopFn func(int) error, startFn func(string, ...string) error) {
	t.Helper()
	origStop := stopWindowsServeProcesses
	origStart := startHiddenServiceCmd
	stopWindowsServeProcesses = stopFn
	startHiddenServiceCmd = startFn
	t.Cleanup(func() {
		stopWindowsServeProcesses = origStop
		startHiddenServiceCmd = origStart
	})
}

func TestRestartServiceNoopWhenNotInstalled(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData"))
	mockWindowsRunKey(t, "")

	called := false
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		called = true
		return nil, nil
	})
	mockServiceStarter(t, func(name string, args ...string) error {
		called = true
		return nil
	})
	mockWindowsStopAndStart(t,
		func(int) error { called = true; return nil },
		func(string, ...string) error { called = true; return nil },
	)

	for _, goos := range []string{"linux", "darwin", "windows", "freebsd"} {
		restarted, err := restartServiceForOS(goos)
		if err != nil {
			t.Fatalf("restartServiceForOS(%s) unexpected error: %v", goos, err)
		}
		if restarted {
			t.Fatalf("restartServiceForOS(%s) = true when not installed", goos)
		}
	}
	if called {
		t.Fatal("service runner must not be called when no service is installed")
	}
}

func TestRestartServiceLinuxSystemd(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
	if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unitPath, []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var calls [][]string
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		return nil, nil
	})

	restarted, err := restartServiceForOS("linux")
	if err != nil || !restarted {
		t.Fatalf("restartServiceForOS(linux) = (%v, %v), want (true, nil)", restarted, err)
	}
	want := [][]string{{"systemctl", "--user", "restart", "agy-byom.service"}}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %#v, want %#v", calls, want)
	}

	sentinel := errors.New("exit status 1")
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		return []byte("Unit failed"), sentinel
	})
	restarted, err = restartServiceForOS("linux")
	if restarted || !errors.Is(err, sentinel) {
		t.Fatalf("restartServiceForOS(linux) failure = (%v, %v), want (false, sentinel)", restarted, err)
	}
}

func TestRestartServiceMacOSLaunchAgent(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	plistPath := filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist")
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath, []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	uid := strconv.Itoa(os.Getuid())
	target := "gui/" + uid + "/" + launchAgentLabel

	t.Run("kickstart succeeds", func(t *testing.T) {
		var calls [][]string
		mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{name}, args...))
			return nil, nil
		})
		restarted, err := restartServiceForOS("darwin")
		if err != nil || !restarted {
			t.Fatalf("restartServiceForOS(darwin) = (%v, %v)", restarted, err)
		}
		want := [][]string{{"launchctl", "kickstart", "-k", target}}
		if !reflect.DeepEqual(calls, want) {
			t.Fatalf("calls = %#v, want %#v", calls, want)
		}
	})

	t.Run("falls back to bootout and bootstrap", func(t *testing.T) {
		var calls [][]string
		mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{name}, args...))
			if len(args) > 0 && args[0] == "kickstart" {
				return []byte("service not loaded"), errors.New("exit status 113")
			}
			return nil, nil
		})
		restarted, err := restartServiceForOS("darwin")
		if err != nil || !restarted {
			t.Fatalf("restartServiceForOS(darwin) = (%v, %v)", restarted, err)
		}
		want := [][]string{
			{"launchctl", "kickstart", "-k", target},
			{"launchctl", "bootout", "gui/" + uid, plistPath},
			{"launchctl", "bootstrap", "gui/" + uid, plistPath},
		}
		if !reflect.DeepEqual(calls, want) {
			t.Fatalf("calls = %#v, want %#v", calls, want)
		}
	})

	t.Run("falls back to unload and load", func(t *testing.T) {
		var calls [][]string
		mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{name}, args...))
			if len(args) > 0 && (args[0] == "kickstart" || args[0] == "bootstrap") {
				return []byte("failed"), errors.New("exit status 5")
			}
			return nil, nil
		})
		restarted, err := restartServiceForOS("darwin")
		if err != nil || !restarted {
			t.Fatalf("restartServiceForOS(darwin) = (%v, %v)", restarted, err)
		}
		want := [][]string{
			{"launchctl", "kickstart", "-k", target},
			{"launchctl", "bootout", "gui/" + uid, plistPath},
			{"launchctl", "bootstrap", "gui/" + uid, plistPath},
			{"launchctl", "unload", plistPath},
			{"launchctl", "load", plistPath},
		}
		if !reflect.DeepEqual(calls, want) {
			t.Fatalf("calls = %#v, want %#v", calls, want)
		}
	})
}

func TestIsWindowsServeCommandLineSparesOtherSubcommands(t *testing.T) {
	for cmdline, want := range map[string]bool{
		`"C:\Users\a\AppData\Local\agy-byom\bin\agy-byom.exe" serve`:             true,
		`"C:\Users\a\AppData\Local\agy-byom\bin\agy-byom.exe" serve --supervise`: true,
		`"C:\Users\a\AppData\Local\agy-byom\bin\agy-byom.exe" serve --port 1`:    true,
		`agy-byom.exe serve --supervise --config "C:\cfg dir\config.json"`:       true,
		`"C:\Users\a\AppData\Local\agy-byom\bin\agy-byom.exe" mcp`:               false,
		`agy-byom.exe restart-service`:                                           false,
		`agy-byom.exe install`:                                                   false,
		`agy-byom.exe --help serve`:                                              false,
		`agy-byom.exe`:                                                           false,
		``:                                                                       false,
	} {
		if got := isWindowsServeCommandLine(cmdline); got != want {
			t.Errorf("isWindowsServeCommandLine(%q) = %v, want %v", cmdline, got, want)
		}
	}
}

func TestBuildWindowsRunCommand(t *testing.T) {
	t.Run("without AGY_BYOM_CONFIG_DIR", func(t *testing.T) {
		t.Setenv("AGY_BYOM_CONFIG_DIR", "")
		cmdLine, args, err := buildWindowsRunCommand(`C:\My Apps\agy-byom.exe`)
		if err != nil {
			t.Fatalf("buildWindowsRunCommand: %v", err)
		}
		wantCmd := `"C:\My Apps\agy-byom.exe" serve --supervise`
		if cmdLine != wantCmd {
			t.Fatalf("cmdLine = %q, want %q", cmdLine, wantCmd)
		}
		wantArgs := []string{"serve", "--supervise"}
		if !reflect.DeepEqual(args, wantArgs) {
			t.Fatalf("args = %#v, want %#v", args, wantArgs)
		}
	})

	t.Run("with AGY_BYOM_CONFIG_DIR", func(t *testing.T) {
		cfgDir := t.TempDir()
		t.Setenv("AGY_BYOM_CONFIG_DIR", cfgDir)
		cmdLine, args, err := buildWindowsRunCommand(`C:\bin\agy-byom.exe`)
		if err != nil {
			t.Fatalf("buildWindowsRunCommand: %v", err)
		}
		absDir, _ := filepath.Abs(cfgDir)
		cfgPath := filepath.Join(absDir, "config.json")
		wantCmd := `"C:\bin\agy-byom.exe" serve --supervise --config "` + cfgPath + `"`
		if cmdLine != wantCmd {
			t.Fatalf("cmdLine = %q, want %q", cmdLine, wantCmd)
		}
		wantArgs := []string{"serve", "--supervise", "--config", cfgPath}
		if !reflect.DeepEqual(args, wantArgs) {
			t.Fatalf("args = %#v, want %#v", args, wantArgs)
		}
	})

	t.Run("rejects control characters", func(t *testing.T) {
		if _, _, err := buildWindowsRunCommand("C:\\bin\\agy-byom.exe\r\nevil"); err == nil {
			t.Fatal("expected error for control characters in binary path")
		}
	})
}

func TestInstallWindowsStartupWritesRunKeyAndCleansLegacyVBS(t *testing.T) {
	home := t.TempDir()
	appData := filepath.Join(home, "AppData")
	t.Setenv("APPDATA", appData)
	t.Setenv("AGY_BYOM_CONFIG_DIR", "")

	vbsPath := legacyWindowsStartupVBSPath()
	if err := os.MkdirAll(filepath.Dir(vbsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vbsPath, []byte("legacy"), 0o644); err != nil {
		t.Fatal(err)
	}

	regVal := mockWindowsRunKey(t, "")
	var order []string
	var startedName string
	var startedArgs []string
	mockWindowsStopAndStart(t,
		func(self int) error {
			if self != os.Getpid() {
				t.Errorf("stop self = %d, want %d", self, os.Getpid())
			}
			order = append(order, "stop")
			return nil
		},
		func(name string, args ...string) error {
			order = append(order, "start")
			startedName = name
			startedArgs = args
			return nil
		},
	)

	bin := `C:\Users\dev\AppData\Local\agy-byom\bin\agy-byom.exe`
	msg, err := installWindowsStartup(bin)
	if err != nil {
		t.Fatalf("installWindowsStartup: %v", err)
	}
	if !strings.Contains(msg, windowsRunKeyPath) {
		t.Fatalf("unexpected msg: %q", msg)
	}
	if *regVal != `"`+bin+`" serve --supervise` {
		t.Fatalf("Run key = %q", *regVal)
	}
	if _, err := os.Stat(vbsPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy VBS should be removed, stat err = %v", err)
	}
	if !reflect.DeepEqual(order, []string{"stop", "start"}) {
		t.Fatalf("order = %#v, want [stop start]", order)
	}
	if startedName != bin || !reflect.DeepEqual(startedArgs, []string{"serve", "--supervise"}) {
		t.Fatalf("started = %q %#v", startedName, startedArgs)
	}
}

func TestUninstallWindowsStartup(t *testing.T) {
	t.Run("removes legacy VBS, Run key, and stops serve processes", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("APPDATA", filepath.Join(home, "AppData"))
		vbsPath := legacyWindowsStartupVBSPath()
		if err := os.MkdirAll(filepath.Dir(vbsPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(vbsPath, []byte("legacy"), 0o644); err != nil {
			t.Fatal(err)
		}
		regVal := mockWindowsRunKey(t, `"C:\bin\agy-byom.exe" serve --supervise`)
		stopped := false
		mockWindowsStopAndStart(t,
			func(int) error { stopped = true; return nil },
			func(string, ...string) error { return nil },
		)

		msg, err := uninstallWindowsStartup()
		if err != nil {
			t.Fatalf("uninstallWindowsStartup: %v", err)
		}
		if !stopped || *regVal != "" {
			t.Fatalf("stopped=%v regVal=%q", stopped, *regVal)
		}
		if _, err := os.Stat(vbsPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("legacy VBS should be removed, stat err = %v", err)
		}
		if !strings.Contains(msg, windowsRunKeyPath) {
			t.Fatalf("unexpected msg: %q", msg)
		}
	})

	t.Run("returns error when stop fails", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("APPDATA", filepath.Join(home, "AppData"))
		mockWindowsRunKey(t, `"C:\bin\agy-byom.exe" serve --supervise`)
		sentinel := errors.New("still running")
		mockWindowsStopAndStart(t,
			func(int) error { return sentinel },
			func(string, ...string) error { return nil },
		)

		_, err := uninstallWindowsStartup()
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want wrapped %v", err, sentinel)
		}
	})

	t.Run("returns error when registry delete fails", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("APPDATA", filepath.Join(home, "AppData"))
		origDel := deleteWindowsRunKey
		sentinel := errors.New("access denied")
		deleteWindowsRunKey = func() error { return sentinel }
		t.Cleanup(func() { deleteWindowsRunKey = origDel })
		mockWindowsStopAndStart(t,
			func(int) error { return nil },
			func(string, ...string) error { return nil },
		)

		_, err := uninstallWindowsStartup()
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want wrapped %v", err, sentinel)
		}
	})
}

func TestRestartServiceWindowsStartup(t *testing.T) {
	mockWindowsRunKey(t, `"C:\My Apps\agy-byom.exe" serve --supervise --config "C:\cfg\config.json"`)

	var order []string
	var startedName string
	var startedArgs []string
	mockWindowsStopAndStart(t,
		func(self int) error {
			if self != os.Getpid() {
				t.Errorf("self = %d, want %d", self, os.Getpid())
			}
			order = append(order, "stop")
			return nil
		},
		func(name string, args ...string) error {
			order = append(order, "start")
			startedName = name
			startedArgs = args
			return nil
		},
	)

	restarted, err := restartServiceForOS("windows")
	if err != nil || !restarted {
		t.Fatalf("restartServiceForOS(windows) = (%v, %v), want (true, nil)", restarted, err)
	}
	if !reflect.DeepEqual(order, []string{"stop", "start"}) {
		t.Fatalf("order = %#v, want [stop start]", order)
	}
	if startedName != `C:\My Apps\agy-byom.exe` {
		t.Fatalf("startedName = %q", startedName)
	}
	wantArgs := []string{"serve", "--supervise", "--config", `C:\cfg\config.json`}
	if !reflect.DeepEqual(startedArgs, wantArgs) {
		t.Fatalf("startedArgs = %#v, want %#v", startedArgs, wantArgs)
	}
}

func TestMigrateLegacyWindowsStartup(t *testing.T) {
	setup := func(t *testing.T, vbs bool, runValue string) (*string, *[]string) {
		t.Setenv("APPDATA", filepath.Join(t.TempDir(), "AppData"))
		t.Setenv("AGY_BYOM_CONFIG_DIR", "")
		if vbs {
			p := legacyWindowsStartupVBSPath()
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("legacy"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var started []string
		mockWindowsStopAndStart(t,
			func(int) error { return nil },
			func(name string, args ...string) error {
				started = append([]string{name}, args...)
				return nil
			},
		)
		return mockWindowsRunKey(t, runValue), &started
	}
	target := filepath.Join(t.TempDir(), "agy-byom.exe")

	t.Run("v1.5.13 autostart moves to the Run key and restarts the target", func(t *testing.T) {
		reg, started := setup(t, true, "")
		if !serviceInstalledForOS("windows") {
			t.Fatal("a legacy .vbs must count as installed")
		}
		if err := migrateLegacyWindowsStartup(target); err != nil {
			t.Fatal(err)
		}
		if want := `"` + target + `" serve --supervise`; *reg != want {
			t.Fatalf("Run key = %q, want %q", *reg, want)
		}
		if hasLegacyWindowsStartupVBS() {
			t.Fatal("legacy .vbs should be removed")
		}
		if len(*started) != 0 {
			t.Fatalf("migration must not start anything, started %q", *started)
		}
		if ok, err := restartServiceForOS("windows"); !ok || err != nil {
			t.Fatalf("restart = (%v, %v)", ok, err)
		}
		if want := []string{target, "serve", "--supervise"}; !reflect.DeepEqual(*started, want) {
			t.Fatalf("started = %q, want %q", *started, want)
		}
	})

	t.Run("no autostart stays that way", func(t *testing.T) {
		reg, started := setup(t, false, "")
		if err := migrateLegacyWindowsStartup(target); err != nil {
			t.Fatal(err)
		}
		if ok, err := restartServiceForOS("windows"); ok || err != nil {
			t.Fatalf("restart = (%v, %v), want (false, nil)", ok, err)
		}
		if *reg != "" || len(*started) != 0 {
			t.Fatalf("Run key = %q, started = %q", *reg, *started)
		}
	})

	t.Run("existing Run value is kept", func(t *testing.T) {
		reg, _ := setup(t, true, "custom")
		if err := migrateLegacyWindowsStartup(target); err != nil {
			t.Fatal(err)
		}
		if *reg != "custom" || !hasLegacyWindowsStartupVBS() {
			t.Fatalf("Run key = %q, vbs present = %v", *reg, hasLegacyWindowsStartupVBS())
		}
	})

	t.Run("failed Run key write keeps the .vbs", func(t *testing.T) {
		setup(t, true, "")
		sentinel := errors.New("access denied")
		writeWindowsRunKey = func(string) error { return sentinel }
		if err := migrateLegacyWindowsStartup(target); !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want %v", err, sentinel)
		}
		if !hasLegacyWindowsStartupVBS() {
			t.Fatal("legacy .vbs must survive a failed migration")
		}
	})
}

func TestServiceInstalledForOS(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	appData := filepath.Join(home, "AppData")
	t.Setenv("APPDATA", appData)
	regVal := mockWindowsRunKey(t, "")

	if serviceInstalledForOS("linux") {
		t.Fatal("linux should report false when unit is missing")
	}
	if serviceInstalledForOS("darwin") {
		t.Fatal("darwin should report false when plist is missing")
	}
	if serviceInstalledForOS("windows") {
		t.Fatal("windows should report false when Run key is empty")
	}
	if serviceInstalledForOS("plan9") {
		t.Fatal("unsupported OS should report false")
	}

	unit := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
	plist := filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist")
	for _, p := range []string{unit, plist} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	*regVal = `"C:\bin\agy-byom.exe" serve --supervise`

	for _, goos := range []string{"linux", "darwin", "windows"} {
		if !serviceInstalledForOS(goos) {
			t.Fatalf("serviceInstalledForOS(%s) = false, want true", goos)
		}
	}
}

func TestShutdownEventNameAndGatewayLogPath(t *testing.T) {
	if got := ShutdownEventName(4242); got != `Local\agy-byom-shutdown-4242` {
		t.Fatalf("ShutdownEventName(4242) = %q", got)
	}
	t.Setenv("APPDATA", filepath.Join("C:\\", "Users", "dev", "AppData", "Roaming"))
	got := WindowsGatewayLogPath()
	want := filepath.Join("C:\\", "Users", "dev", "AppData", "Roaming", "agy-byom", "logs", "gateway.log")
	if got != want {
		t.Fatalf("WindowsGatewayLogPath() = %q, want %q", got, want)
	}
}

func TestInstallAndRestartWindowsStartupWaitForGateway(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData"))
	regVal := mockWindowsRunKey(t, "")

	origStop := stopWindowsServeProcesses
	stopWindowsServeProcesses = func(int) error { return nil }
	t.Cleanup(func() { stopWindowsServeProcesses = origStop })

	var events []string
	origStart := startHiddenServiceCmd
	startHiddenServiceCmd = func(name string, args ...string) error {
		events = append(events, "start")
		return nil
	}
	t.Cleanup(func() { startHiddenServiceCmd = origStart })

	origWait := waitForWindowsGateway
	waitForWindowsGateway = func() {
		events = append(events, "wait")
	}
	t.Cleanup(func() { waitForWindowsGateway = origWait })

	if _, err := installWindowsStartup(`C:\bin\agy-byom.exe`); err != nil {
		t.Fatalf("installWindowsStartup: %v", err)
	}
	if !reflect.DeepEqual(events, []string{"start", "wait"}) {
		t.Fatalf("install events = %v, want [start wait]", events)
	}
	if *regVal == "" {
		t.Fatal("expected Run key to be written")
	}

	events = nil
	ok, err := restartWindowsStartup()
	if err != nil || !ok {
		t.Fatalf("restartWindowsStartup = (%v, %v), want (true, nil)", ok, err)
	}
	if !reflect.DeepEqual(events, []string{"start", "wait"}) {
		t.Fatalf("restart events = %v, want [start wait]", events)
	}
}
