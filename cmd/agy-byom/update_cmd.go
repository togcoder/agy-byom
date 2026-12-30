package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/config"
	"agy-byom/internal/version"
)

// Test seams for update CLI and _finish-update helper.
var (
	updateAPIBaseURL string
	updateStdin      io.Reader = os.Stdin
	stageReleaseFn             = version.StageRelease
	startDetachedFn            = version.StartDetached
	waitForPIDExitFn           = version.WaitForPIDExit
	swapBinaryFn               = version.SwapBinary
	runTargetCmdFn             = func(exe string, args ...string) error {
		cmd := exec.Command(exe, args...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	restartServiceFn   = antigravity.RestartService
	migrateAutostartFn = antigravity.MigrateLegacyAutostart
)

func cmdUpdate(args []string) error {
	jsonRequested := hasJSONFlag(args)

	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}

	checkOnly := fs.Bool("check", false, "Check for updates without installing")
	yes := false
	fs.BoolVar(&yes, "yes", false, "Skip interactive confirmation prompt")
	fs.BoolVar(&yes, "y", false, "Skip interactive confirmation prompt")
	force := fs.Bool("force", false, "Reinstall even if already on the latest version")
	repoFlag := fs.String("repo", version.DefaultUpdateRepo, "GitHub repository (owner/repo) to update from")
	jsonOut := fs.Bool("json", false, "Emit machine-readable JSON")
	cfgPath := fs.String("config", "", "Path to config.json vault")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUpdateUsage()
			return nil
		}
		return updateCLIError(jsonRequested, err)
	}
	if fs.NArg() > 0 && fs.Arg(0) == "help" {
		printUpdateUsage()
		return nil
	}

	rawRepo := strings.TrimSpace(*repoFlag)
	if rawRepo == "" {
		rawRepo = version.DefaultUpdateRepo
	}
	repo, err := version.NormalizeRepo(rawRepo)
	if err != nil {
		return updateCLIError(*jsonOut, err)
	}

	var customRepoWarning string
	if repo != version.DefaultUpdateRepo {
		customRepoWarning = fmt.Sprintf("updating from custom repository %q instead of official %q", repo, version.DefaultUpdateRepo)
		fmt.Fprintf(os.Stderr, "! Warning: %s — binaries from third-party repositories are not signed by the official project.\n", customRepoWarning)
	}

	if *checkOnly {
		return runUpdateCheck(*jsonOut, repo, customRepoWarning)
	}

	if !yes {
		if *jsonOut {
			return updateCLIError(true, errors.New("confirmation required: re-run with --yes"))
		}
		if !confirmUpdatePrompt(repo) {
			fmt.Println("Update cancelled.")
			return nil
		}
	}

	targetExe, err := resolveTargetExecutable()
	if err != nil {
		return updateCLIError(*jsonOut, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	result, err := stageReleaseFn(ctx, version.ApplyOptions{
		Repo:           repo,
		CurrentVersion: version.Version,
		TargetBinary:   targetExe,
		Force:          *force,
		APIBaseURL:     updateAPIBaseURL,
	})
	if err != nil {
		return updateCLIError(*jsonOut, err)
	}
	if result.CustomRepoWarning == "" && customRepoWarning != "" {
		result.CustomRepoWarning = customRepoWarning
	}

	if result.UpToDate && !*force {
		if *jsonOut {
			printJSONIndent(struct {
				OK bool `json:"ok"`
				version.ApplyResult
			}{OK: true, ApplyResult: result})
			return nil
		}
		fmt.Printf("agy-byom v%s — up to date (latest release v%s)\n", result.CurrentVersion, result.LatestVersion)
		return nil
	}

	if strings.TrimSpace(result.BinaryPath) != "" {
		targetExe = result.BinaryPath
	}

	syncActive := false
	if store, serr := config.NewStore(*cfgPath); serr == nil {
		syncActive = antigravity.GetSyncStatus(store.Get()).Active()
	}

	currentExe, _ := osExecutable()
	if runtime.GOOS == "windows" && sameExecutablePath(targetExe, currentExe) {
		helperArgs := []string{
			"_finish-update",
			"--staged", result.StagedPath,
			"--target", targetExe,
			"--pid", strconv.Itoa(os.Getpid()),
		}
		if trimmedCfg := strings.TrimSpace(*cfgPath); trimmedCfg != "" {
			helperArgs = append(helperArgs, "--config", trimmedCfg)
		}
		if syncActive {
			helperArgs = append(helperArgs, "--sync")
		}
		helperArgs = append(helperArgs, "--restart")
		if err := startDetachedFn(result.StagedPath, helperArgs); err != nil {
			return updateCLIError(*jsonOut, fmt.Errorf("launch update helper: %w", err))
		}
		result.NeedsRestart = true
		if *jsonOut {
			printJSONIndent(struct {
				OK               bool `json:"ok"`
				Applying         bool `json:"applying"`
				RestartScheduled bool `json:"restartScheduled"`
				version.ApplyResult
			}{
				OK:               true,
				Applying:         true,
				RestartScheduled: true,
				ApplyResult:      result,
			})
			return nil
		}
		fmt.Printf("Staged agy-byom v%s; finishing update in background and restarting service.\n", result.TargetVersion)
		return nil
	}

	restarted, err := finishUpdate(finishUpdateOpts{
		StagedPath: result.StagedPath,
		TargetPath: targetExe,
		ConfigPath: strings.TrimSpace(*cfgPath),
		Sync:       syncActive,
		Restart:    true,
	})
	if err != nil {
		return updateCLIError(*jsonOut, err)
	}
	result.NeedsRestart = !restarted
	if *jsonOut {
		printJSONIndent(struct {
			OK        bool `json:"ok"`
			Updated   bool `json:"updated"`
			Restarted bool `json:"restarted"`
			version.ApplyResult
		}{
			OK:          true,
			Updated:     true,
			Restarted:   restarted,
			ApplyResult: result,
		})
		return nil
	}
	fmt.Printf("✓ Updated agy-byom v%s → v%s (%s)\n", result.CurrentVersion, result.TargetVersion, targetExe)
	if restarted {
		fmt.Println("✓ Background service restarted.")
	}
	return nil
}

func runUpdateCheck(jsonOut bool, repo, customRepoWarning string) error {
	apiURL := resolveCheckAPIURL(updateAPIBaseURL, repo)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	info := version.CheckLatest(ctx, nil, apiURL, version.Version)
	if info.Error != "" {
		return updateCLIError(jsonOut, errors.New(info.Error))
	}
	if jsonOut {
		printJSONIndent(struct {
			OK                bool   `json:"ok"`
			Repo              string `json:"repo"`
			CustomRepoWarning string `json:"customRepoWarning,omitempty"`
			version.UpdateInfo
		}{
			OK:                true,
			Repo:              repo,
			CustomRepoWarning: customRepoWarning,
			UpdateInfo:        info,
		})
		return nil
	}
	if info.UpdateAvailable {
		fmt.Printf("Update available: v%s → v%s", info.CurrentVersion, info.LatestVersion)
		if info.ReleaseURL != "" {
			fmt.Printf(" (%s)", info.ReleaseURL)
		}
		fmt.Println()
		return nil
	}
	fmt.Printf("agy-byom v%s — up to date (latest release v%s)\n", info.CurrentVersion, info.LatestVersion)
	return nil
}

func resolveCheckAPIURL(apiBase, repo string) string {
	base := strings.TrimSpace(apiBase)
	if base == "" {
		return version.ReleaseAPIURLForRepo(repo)
	}
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(base, "/releases/latest") {
		return base
	}
	return base + "/repos/" + repo + "/releases/latest"
}

func confirmUpdatePrompt(repo string) bool {
	fmt.Fprintf(os.Stderr, "Update agy-byom (currently v%s) from %s? [y/N]: ", version.Version, repo)
	reader := bufio.NewReader(updateStdin)
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

func resolveTargetExecutable() (string, error) {
	exe, err := osExecutable()
	if err != nil {
		return "", fmt.Errorf("resolve current executable: %w", err)
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		return "", fmt.Errorf("resolve executable path: %w", err)
	}
	if resolved, rerr := filepath.EvalSymlinks(abs); rerr == nil {
		return resolved, nil
	}
	return abs, nil
}

func cmdFinishUpdate(args []string) error {
	fs := flag.NewFlagSet("_finish-update", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}

	staged := fs.String("staged", "", "Path to staged binary")
	target := fs.String("target", "", "Path to target executable")
	pid := fs.Int("pid", 0, "Optional PID to wait for before swapping")
	cfgPath := fs.String("config", "", "Optional config.json path to pass to sync-antigravity")
	delayMs := fs.Int("delay-ms", 0, "Optional delay in milliseconds before swapping and restarting")
	syncAgy := fs.Bool("sync", false, "Run sync-antigravity after updating")
	restart := fs.Bool("restart", false, "Restart installed background service after updating")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Println("Usage: agy-byom _finish-update --staged <path> --target <exe> [--pid <pid>] [--config <path>] [--delay-ms <ms>] [--sync] [--restart]")
			return nil
		}
		return err
	}
	if strings.TrimSpace(*staged) == "" || strings.TrimSpace(*target) == "" {
		return errors.New("--staged and --target are required")
	}
	var delay time.Duration
	if *delayMs > 0 {
		delay = time.Duration(min(*delayMs, 5000)) * time.Millisecond
	}

	_, err := finishUpdate(finishUpdateOpts{
		StagedPath: *staged,
		TargetPath: *target,
		PID:        *pid,
		ConfigPath: strings.TrimSpace(*cfgPath),
		Delay:      delay,
		Sync:       *syncAgy,
		Restart:    *restart,
	})
	return err
}

type finishUpdateOpts struct {
	StagedPath string
	TargetPath string
	PID        int
	ConfigPath string
	Delay      time.Duration
	Sync       bool
	Restart    bool
	WaitPID    bool // force PID wait in cross-platform unit tests
}

func finishUpdate(opts finishUpdateOpts) (bool, error) {
	if opts.Delay > 0 {
		time.Sleep(opts.Delay)
	}
	if opts.PID > 0 && opts.PID != os.Getpid() && (runtime.GOOS == "windows" || opts.WaitPID) {
		if err := waitForPIDExitFn(opts.PID, 15*time.Second); err != nil {
			return false, fmt.Errorf("wait for process %d to exit: %w", opts.PID, err)
		}
	}

	if err := installStagedBinary(opts.StagedPath, opts.TargetPath); err != nil {
		return false, err
	}

	var postErrs []error
	if err := runTargetCmdFn(opts.TargetPath, "install-plugin", "--if-installed"); err != nil {
		postErrs = append(postErrs, fmt.Errorf("install-plugin: %w", err))
	}
	if opts.Sync {
		syncArgs := []string{"sync-antigravity"}
		if opts.ConfigPath != "" {
			syncArgs = append(syncArgs, "--config", opts.ConfigPath)
		}
		if err := runTargetCmdFn(opts.TargetPath, syncArgs...); err != nil {
			postErrs = append(postErrs, fmt.Errorf("sync-antigravity: %w", err))
		}
	}

	restarted := false
	if opts.Restart {
		// v1.5.13 hands the update to this binary with only a Startup .vbs, which
		// RestartService does not read. Move it to the Run key first.
		if err := migrateAutostartFn(opts.TargetPath); err != nil {
			postErrs = append(postErrs, fmt.Errorf("migrate autostart: %w", err))
		}
		var rerr error
		restarted, rerr = restartServiceFn()
		if rerr != nil {
			postErrs = append(postErrs, fmt.Errorf("restart service: %w", rerr))
		}
	}
	return restarted, errors.Join(postErrs...)
}

func installStagedBinary(stagedPath, targetPath string) error {
	currentExe, _ := osExecutable()
	if !sameExecutablePath(currentExe, stagedPath) {
		return swapBinaryFn(stagedPath, targetPath)
	}

	// When the staged binary itself is running `_finish-update` (e.g. on
	// Windows), copy it to a sibling temp file first so SwapBinary can move or
	// rename an unlocked file into targetPath while this process continues.
	copyPath, err := copyFileToTemp(stagedPath, filepath.Dir(targetPath))
	if err != nil {
		return fmt.Errorf("prepare staged copy for swap: %w", err)
	}
	if err := swapBinaryFn(copyPath, targetPath); err != nil {
		_ = os.Remove(copyPath)
		return err
	}
	if runtime.GOOS != "windows" {
		_ = os.Remove(stagedPath)
	}
	return nil
}

func copyFileToTemp(srcPath, dstDir string) (string, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	defer src.Close()

	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return "", err
	}
	pattern := ".agy-byom-copy-*"
	if runtime.GOOS == "windows" {
		pattern = ".agy-byom-copy-*.exe"
	}
	dst, err := os.CreateTemp(dstDir, pattern)
	if err != nil {
		return "", err
	}
	dstPath := dst.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(dstPath)
		}
	}()

	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return "", err
	}
	if runtime.GOOS != "windows" {
		if err := dst.Chmod(0o755); err != nil {
			_ = dst.Close()
			return "", err
		}
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		return "", err
	}
	if err := dst.Close(); err != nil {
		return "", err
	}
	cleanup = false
	return dstPath, nil
}

func sameExecutablePath(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return false
	}
	if resolvedA, err := filepath.EvalSymlinks(absA); err == nil {
		absA = resolvedA
	}
	if resolvedB, err := filepath.EvalSymlinks(absB); err == nil {
		absB = resolvedB
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(absA, absB)
	}
	return absA == absB
}

func printJSONIndent(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}

func printUpdateUsage() {
	fmt.Printf(`Usage: agy-byom update [--check] [--yes] [--force] [--repo owner/repo] [--json] [--config path]

  Download, SHA-256 verify, and install the latest agy-byom release from GitHub.
  Defaults to the official repository (%s).

Flags:
  --check             Check the latest release without installing
  --yes, -y           Skip the interactive confirmation prompt
  --force             Reinstall even if already on the latest version
  --repo owner/repo   Override the GitHub repository (prints a security warning)
  --json              Emit machine-readable JSON output
  --config path       Path to config.json vault (used to detect Antigravity sync)
`, version.DefaultUpdateRepo)
}
