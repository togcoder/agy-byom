package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/config"
	"agy-byom/internal/version"
)

func withUpdateTestSeams(t *testing.T, apiBase string) {
	t.Helper()
	origAPI := updateAPIBaseURL
	origStdin := updateStdin
	origStage := stageReleaseFn
	origDetach := startDetachedFn
	origWait := waitForPIDExitFn
	origSwap := swapBinaryFn
	origRun := runTargetCmdFn
	origRestart := restartServiceFn
	origMigrate := migrateAutostartFn
	migrateAutostartFn = func(string) error { return nil }
	origExe := osExecutable

	updateAPIBaseURL = apiBase
	t.Cleanup(func() {
		updateAPIBaseURL = origAPI
		updateStdin = origStdin
		stageReleaseFn = origStage
		startDetachedFn = origDetach
		waitForPIDExitFn = origWait
		swapBinaryFn = origSwap
		runTargetCmdFn = origRun
		restartServiceFn = origRestart
		migrateAutostartFn = origMigrate
		osExecutable = origExe
	})
}

func TestUpdateUsageAndHelp(t *testing.T) {
	stdout, _, err := runCLI(t, func() error {
		printUsage()
		return nil
	})
	if err != nil {
		t.Fatalf("printUsage: %v", err)
	}
	if !strings.Contains(stdout, "agy-byom update") {
		t.Fatalf("usage missing update command: %s", stdout)
	}
	if strings.Contains(stdout, "_finish-update") {
		t.Fatalf("usage must not advertise hidden _finish-update: %s", stdout)
	}

	for _, args := range [][]string{{"--help"}, {"-h"}, {"help"}} {
		out, _, err := runCLI(t, func() error { return cmdUpdate(args) })
		if err != nil {
			t.Fatalf("cmdUpdate(%v): %v", args, err)
		}
		if !strings.Contains(out, "Usage: agy-byom update") {
			t.Fatalf("cmdUpdate(%v) missing usage text: %s", args, out)
		}
	}

	out, _, err := runCLI(t, func() error { return cmdFinishUpdate([]string{"--help"}) })
	if err != nil || !strings.Contains(out, "_finish-update") {
		t.Fatalf("cmdFinishUpdate(--help) unexpected: err=%v out=%s", err, out)
	}
}

func TestUpdateCheckAndCustomRepoWarning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/custom-org/agy-fork/releases/latest" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v99.1.0","html_url":"https://example.test/v99.1.0"}`))
	}))
	defer srv.Close()

	withUpdateTestSeams(t, srv.URL)

	stdout, stderr, err := runCLI(t, func() error {
		return cmdUpdate([]string{"--check", "--repo", "custom-org/agy-fork", "--json"})
	})
	if err != nil {
		t.Fatalf("update --check --repo --json: %v (stderr: %s)", err, stderr)
	}
	if !strings.Contains(stderr, "Warning") || !strings.Contains(stderr, "custom-org/agy-fork") {
		t.Fatalf("expected security warning on stderr for custom --repo, got: %q", stderr)
	}

	var out struct {
		OK                bool   `json:"ok"`
		Repo              string `json:"repo"`
		CustomRepoWarning string `json:"customRepoWarning"`
		UpdateAvailable   bool   `json:"updateAvailable"`
		LatestVersion     string `json:"latestVersion"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("decode JSON output: %v (%s)", err, stdout)
	}
	if !out.OK || !out.UpdateAvailable || out.LatestVersion != "99.1.0" {
		t.Fatalf("unexpected check JSON output: %+v", out)
	}
	if out.Repo != "custom-org/agy-fork" {
		t.Fatalf("repo = %q, want custom-org/agy-fork", out.Repo)
	}
	if !strings.Contains(out.CustomRepoWarning, "custom-org/agy-fork") {
		t.Fatalf("expected customRepoWarning in JSON output, got: %+v", out)
	}
}

func TestUpdateRejectsInvalidRepo(t *testing.T) {
	withUpdateTestSeams(t, "http://127.0.0.1:1")

	for _, bad := range []string{"../evil/repo", "https://github.com/a/b", "onlyowner", "a/b/c"} {
		_, _, err := runCLI(t, func() error {
			return cmdUpdate([]string{"--check", "--repo", bad})
		})
		if err == nil {
			t.Fatalf("expected invalid repo %q to be rejected", bad)
		}

		stdout, _, jerr := runCLI(t, func() error {
			return cmdUpdate([]string{"--check", "--repo", bad, "--json"})
		})
		if !errors.Is(jerr, errSilent) {
			t.Fatalf("expected errSilent in --json mode for %q, got %v", bad, jerr)
		}
		var doc map[string]any
		if uerr := json.Unmarshal([]byte(stdout), &doc); uerr != nil || doc["ok"] != false {
			t.Fatalf("expected JSON error object for %q, got %s", bad, stdout)
		}
	}
}

func TestUpdateApplyEndToEndVerifiedStageAndFinish(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("AGY_BYOM_CONFIG_DIR", filepath.Join(dir, "cfg"))

	newPayload := []byte("#!/bin/sh\necho updated\n")
	sum := sha256.Sum256(newPayload)
	sumHex := hex.EncodeToString(sum[:])

	assetName := fmt.Sprintf("agy-byom-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}

	var releaseSrv *httptest.Server
	releaseSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + version.DefaultUpdateRepo + "/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{
  "tag_name": "v99.2.0",
  "html_url": "https://github.com/%s/releases/tag/v99.2.0",
  "assets": [
    {"name": %q, "browser_download_url": %q, "size": %d},
    {"name": "SHA256SUMS.txt", "browser_download_url": %q, "size": 128}
  ]
}`, version.DefaultUpdateRepo, assetName, releaseSrv.URL+"/dl/"+assetName, len(newPayload), releaseSrv.URL+"/dl/SHA256SUMS.txt")
		case "/dl/SHA256SUMS.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", sumHex, assetName)
		case "/dl/" + assetName:
			_, _ = w.Write(newPayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer releaseSrv.Close()

	targetExe := filepath.Join(dir, "bin", "agy-byom")
	if runtime.GOOS == "windows" {
		targetExe += ".exe"
	}
	if err := os.MkdirAll(filepath.Dir(targetExe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetExe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Compare against the canonical path the updater uses (macOS /var is a symlink).
	targetExe, err := filepath.EvalSymlinks(targetExe)
	if err != nil {
		t.Fatal(err)
	}

	// Mark Antigravity sync active so --sync path is exercised.
	store, err := config.NewStore("")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	settingsPath := filepath.Join(dir, "cli-settings.json")
	cfg := store.Get()
	cfg.Antigravity.SettingsPath = settingsPath
	cfg.Providers = []config.ProviderConfig{{
		ID:       "p1",
		Name:     "P1",
		Enabled:  true,
		API:      "openai-compatible",
		BaseURL:  "https://api.example.com",
		AuthType: "apiKey",
		APIKey:   config.NewSecret("sk-test"),
		Models:   []config.ModelConfig{{ID: "m1", Alias: "m1", Name: "M1", Enabled: true}},
	}}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("store.Save: %v", err)
	}
	desired := antigravity.BuildCustomModelsList(cfg)
	settingsRaw, _ := json.Marshal(map[string]any{
		"customModelsConfig": map[string]any{"customModels": desired},
	})
	if err := os.WriteFile(settingsPath, settingsRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	withUpdateTestSeams(t, releaseSrv.URL)
	osExecutable = func() (string, error) { return targetExe, nil }

	var helperPath string
	var helperArgs []string
	startDetachedFn = func(path string, args []string) error {
		if helperPath != "" {
			return fmt.Errorf("second update helper launch: %s", path)
		}
		helperPath, helperArgs = path, slices.Clone(args)
		return nil
	}

	var ranCmds [][]string
	runTargetCmdFn = func(exe string, args ...string) error {
		ranCmds = append(ranCmds, append([]string{exe}, args...))
		return nil
	}
	restarted := false
	restartServiceFn = func() (bool, error) {
		restarted = true
		return true, nil
	}

	// Declining interactive prompt cancels cleanly without touching binary.
	updateStdin = strings.NewReader("n\n")
	stdout, _, err := runCLI(t, func() error {
		return cmdUpdate(nil)
	})
	if err != nil || !strings.Contains(stdout, "cancelled") {
		t.Fatalf("expected clean cancellation on 'n', got err=%v stdout=%q", err, stdout)
	}
	if got, _ := os.ReadFile(targetExe); string(got) != "old-binary" {
		t.Fatalf("target binary changed after cancel: %q", string(got))
	}

	// Running with --yes --json downloads, verifies SHA-256, swaps binary, refreshes plugin & sync, and restarts service.
	stdout, stderr, err := runCLI(t, func() error {
		return cmdUpdate([]string{"--yes", "--json"})
	})
	if err != nil {
		t.Fatalf("update --yes --json failed: %v (stderr=%s stdout=%s)", err, stderr, stdout)
	}
	// On Windows the real launcher starts the staged .exe after the CLI
	// returns. Capture that invocation, then exercise its actual CLI
	// handler in-process instead of trying to execute the fixture bytes.
	if runtime.GOOS == "windows" {
		var pending map[string]any
		if err := json.Unmarshal([]byte(stdout), &pending); err != nil {
			t.Fatalf("decode staged update JSON: %v (%s)", err, stdout)
		}
		if pending["ok"] != true || pending["applying"] != true || pending["restartScheduled"] != true || pending["targetVersion"] != "99.2.0" {
			t.Fatalf("unexpected staged update result: %+v", pending)
		}
		wantArgs := []string{"_finish-update", "--staged", helperPath, "--target", targetExe, "--pid", fmt.Sprint(os.Getpid()), "--sync", "--restart"}
		if helperPath == "" || !slices.Equal(helperArgs, wantArgs) {
			t.Fatalf("detached update invocation = %q %v, want %v", helperPath, helperArgs, wantArgs)
		}
		if got, err := os.ReadFile(helperPath); err != nil || string(got) != string(newPayload) {
			t.Fatalf("staged payload mismatch: %q (%v)", got, err)
		}
		if got, err := os.ReadFile(targetExe); err != nil || string(got) != "old-binary" || restarted || len(ranCmds) != 0 {
			t.Fatalf("update applied before the detached helper ran: %q (%v)", got, err)
		}
		osExecutable = func() (string, error) { return helperPath, nil }
		if err := cmdFinishUpdate(helperArgs[1:]); err != nil {
			t.Fatalf("finish detached update: %v", err)
		}
	} else if helperPath != "" {
		t.Fatalf("unexpected detached update: %s", helperPath)
	}
	gotBin, err := os.ReadFile(targetExe)
	if err != nil {
		t.Fatalf("read updated target: %v", err)
	}
	if string(gotBin) != string(newPayload) {
		t.Fatalf("updated binary mismatch: got %q, want %q", string(gotBin), string(newPayload))
	}
	if !restarted {
		t.Fatal("expected RestartService to be called")
	}
	wantCmds := [][]string{
		{targetExe, "install-plugin", "--if-installed"},
		{targetExe, "sync-antigravity"},
	}
	if len(ranCmds) != len(wantCmds) || !slices.Equal(ranCmds[0], wantCmds[0]) || !slices.Equal(ranCmds[1], wantCmds[1]) {
		t.Fatalf("post-update commands = %v, want %v", ranCmds, wantCmds)
	}

	if runtime.GOOS == "windows" {
		return // The staged JSON was asserted above; the helper finishes without JSON.
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("decode update JSON: %v (%s)", err, stdout)
	}
	if res["ok"] != true || res["updated"] != true || res["restarted"] != true || res["targetVersion"] != "99.2.0" {
		t.Fatalf("unexpected update JSON response: %+v", res)
	}
}

// v1.5.13 starts the new binary with `_finish-update --restart` while its only
// autostart is Startup\agy-byom.vbs, so the migration must precede the restart.
func TestFinishUpdateMigratesAutostartBeforeRestart(t *testing.T) {
	for _, restart := range []bool{true, false} {
		withUpdateTestSeams(t, "")
		var order []string
		swapBinaryFn = func(string, string) error { return nil }
		runTargetCmdFn = func(string, ...string) error { return nil }
		migrateAutostartFn = func(target string) error {
			order = append(order, "migrate "+target)
			return nil
		}
		restartServiceFn = func() (bool, error) {
			order = append(order, "restart")
			return true, nil
		}
		if _, err := finishUpdate(finishUpdateOpts{StagedPath: "staged", TargetPath: "target", Restart: restart}); err != nil {
			t.Fatalf("finishUpdate: %v", err)
		}
		var want []string
		if restart {
			want = []string{"migrate target", "restart"}
		}
		if !slices.Equal(order, want) {
			t.Fatalf("restart=%v: order = %q, want %q", restart, order, want)
		}
	}
}

func TestFinishUpdateHelperExecutionAndSelfCopySwap(t *testing.T) {
	dir := t.TempDir()
	staged := filepath.Join(dir, ".agy-byom-stage-test")
	target := filepath.Join(dir, "agy-byom")

	if err := os.WriteFile(staged, []byte("new-binary-contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old-binary-contents"), 0o755); err != nil {
		t.Fatal(err)
	}

	withUpdateTestSeams(t, "")
	// Simulate staged == current executable (Windows self-executing staged helper).
	osExecutable = func() (string, error) { return staged, nil }

	waitedPID := 0
	waitForPIDExitFn = func(pid int, _ time.Duration) error {
		waitedPID = pid
		return nil
	}
	var ran [][]string
	runTargetCmdFn = func(exe string, args ...string) error {
		ran = append(ran, append([]string{exe}, args...))
		return nil
	}
	restarted := false
	restartServiceFn = func() (bool, error) {
		restarted = true
		return true, nil
	}

	gotRestarted, err := finishUpdate(finishUpdateOpts{
		StagedPath: staged,
		TargetPath: target,
		PID:        424242,
		Sync:       true,
		Restart:    true,
		WaitPID:    true,
	})
	if err != nil {
		t.Fatalf("finishUpdate: %v", err)
	}
	if !gotRestarted || !restarted {
		t.Fatal("expected service restart to run")
	}
	if waitedPID != 424242 {
		t.Fatalf("waitedPID = %d, want 424242", waitedPID)
	}
	gotTarget, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(gotTarget) != "new-binary-contents" {
		t.Fatalf("target contents = %q, want %q", string(gotTarget), "new-binary-contents")
	}
	if len(ran) != 2 || ran[0][1] != "install-plugin" || !slices.Contains(ran[0], "--if-installed") || ran[1][1] != "sync-antigravity" {
		t.Fatalf("unexpected helper subcommands: %v", ran)
	}

	// Also verify direct CLI cmdFinishUpdate entrypoint when staged != currentExe, including --config forwarding.
	staged2 := filepath.Join(dir, ".agy-byom-stage-2")
	if err := os.WriteFile(staged2, []byte("third-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	osExecutable = func() (string, error) { return filepath.Join(dir, "other-exe"), nil }
	ran = nil
	restarted = false
	cfgFile := filepath.Join(dir, "custom-config.json")
	if err := cmdFinishUpdate([]string{"--staged", staged2, "--target", target, "--config", cfgFile, "--delay-ms", "1", "--sync", "--restart"}); err != nil {
		t.Fatalf("cmdFinishUpdate: %v", err)
	}
	gotTarget, _ = os.ReadFile(target)
	if string(gotTarget) != "third-binary" {
		t.Fatalf("target after cmdFinishUpdate = %q, want third-binary", string(gotTarget))
	}
	wantFinish := [][]string{
		{target, "install-plugin", "--if-installed"},
		{target, "sync-antigravity", "--config", cfgFile},
	}
	if !reflect.DeepEqual(ran, wantFinish) || !restarted {
		t.Fatalf("expected %v + restart, got ran=%v restarted=%v", wantFinish, ran, restarted)
	}
}

func TestResolveTargetExecutableResolvesSymlinks(t *testing.T) {
	dir := t.TempDir()
	realBin := filepath.Join(dir, "real", "agy-byom")
	if err := os.MkdirAll(filepath.Dir(realBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(realBin, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkBin := filepath.Join(dir, "agy-byom-link")
	if err := os.Symlink(realBin, linkBin); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	withUpdateTestSeams(t, "")
	osExecutable = func() (string, error) { return linkBin, nil }

	got, err := resolveTargetExecutable()
	if err != nil {
		t.Fatalf("resolveTargetExecutable: %v", err)
	}
	wantReal, _ := filepath.EvalSymlinks(realBin)
	if got != wantReal {
		t.Fatalf("resolveTargetExecutable() = %q, want %q", got, wantReal)
	}
}

func TestServeReleaseStartupPluginAutoSync(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	withUpdateTestSeams(t, "")

	origOrigin := cliBuildOrigin
	t.Cleanup(func() { cliBuildOrigin = origOrigin })

	// Create an installed plugin with an outdated version.
	pluginDir := installedPluginDir(home)
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pluginJSON := filepath.Join(pluginDir, "plugin.json")
	if err := os.WriteFile(pluginJSON, []byte(`{"name":"agy-byom","version":"0.0.1"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Source builds must NOT auto-sync on serve startup.
	cliBuildOrigin = "source"
	syncInstalledPluginOnStartup()
	raw, _ := os.ReadFile(pluginJSON)
	if !strings.Contains(string(raw), `"0.0.1"`) {
		t.Fatalf("source build unexpectedly modified plugin.json: %s", string(raw))
	}

	// Release builds MUST refresh an outdated installed plugin.
	cliBuildOrigin = "release"
	stdout, _, err := runCLI(t, func() error {
		syncInstalledPluginOnStartup()
		return nil
	})
	if err != nil {
		t.Fatalf("syncInstalledPluginOnStartup: %v", err)
	}
	raw, err = os.ReadFile(pluginJSON)
	if err != nil {
		t.Fatalf("read refreshed plugin.json: %v", err)
	}
	if !strings.Contains(string(raw), `"`+embeddedPluginVersion()+`"`) {
		t.Fatalf("expected plugin.json to be refreshed to %s, got: %s", embeddedPluginVersion(), string(raw))
	}
	if !strings.Contains(stdout, "Refreshed Antigravity plugin") {
		t.Fatalf("expected refresh message on stdout, got: %q", stdout)
	}

	// Calling again when version already matches must be a quiet no-op.
	stdout2, _, err := runCLI(t, func() error {
		syncInstalledPluginOnStartup()
		return nil
	})
	if err != nil {
		t.Fatalf("second syncInstalledPluginOnStartup: %v", err)
	}
	if stdout2 != "" {
		t.Fatalf("expected no-op when plugin already matches version, got: %q", stdout2)
	}
}

func TestServeStartupCleansStaleUpdateFiles(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "agy-byom.exe")
	if err := os.WriteFile(exe, []byte("current-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	staleStage := filepath.Join(dir, ".agy-byom-stage-leftover.exe")
	staleOld := filepath.Join(dir, "agy-byom.exe.old")
	if err := os.WriteFile(staleStage, []byte("stage"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staleOld, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	withUpdateTestSeams(t, "")
	osExecutable = func() (string, error) { return exe, nil }

	cleanupStaleUpdateFilesOnStartup()

	if _, err := os.Stat(exe); err != nil {
		t.Fatalf("expected target binary to remain: %v", err)
	}
	if _, err := os.Stat(staleStage); !os.IsNotExist(err) {
		t.Fatalf("expected stale stage file to be removed, err=%v", err)
	}
	if _, err := os.Stat(staleOld); !os.IsNotExist(err) {
		t.Fatalf("expected stale .old file to be removed, err=%v", err)
	}
}
