package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/auth"
	"agy-byom/internal/config"
	byomplugin "agy-byom/internal/plugin"
	"agy-byom/internal/server"
	"agy-byom/internal/telemetry"
	"agy-byom/internal/termux"
	"agy-byom/internal/version"
)

// errSilent marks a failure the command already reported itself (e.g. as a
// JSON error object under --json). main() exits non-zero without printing a
// second, plain-text "Error:" line that would corrupt the JSON stream.
var errSilent = errors.New("command failed (already reported)")

// printCLIErrorJSON writes a machine-readable failure for --json callers.
func printCLIErrorJSON(msg string) {
	b, _ := json.MarshalIndent(map[string]any{"ok": false, "error": msg}, "", "  ")
	fmt.Println(string(b))
}

func main() {
	termux.Setup()
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(0)
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "serve":
		err = cmdServe(args)
	case "add-provider":
		err = cmdAddProvider(args)
	case "presets":
		err = cmdPresets(args)
	case "settings":
		err = cmdSettings(args)
	case "export-config":
		err = cmdExportConfig(args)
	case "import-config":
		err = cmdImportConfig(args)
	case "detect-local":
		err = cmdDetectLocal(args)
	case "test-tools":
		err = cmdTestTools(args)
	case "chatgpt":
		err = cmdChatGPT(args)
	case "sync-antigravity":
		err = cmdSyncAntigravity(args)
	case "status":
		err = cmdStatus(args)
	case "check-update":
		err = cmdCheckUpdate(args)
	case "update":
		err = cmdUpdate(args)
	case "_finish-update":
		err = cmdFinishUpdate(args)
	case "doctor":
		err = cmdDoctor(args)
	case "install":
		err = cmdInstall(args)
	case "uninstall":
		err = cmdUninstall(args, defaultUninstallDeps())
	case "install-plugin":
		err = cmdInstallPlugin(args)
	case "agy":
		err = cmdLaunchAgy(args)
	case "env":
		err = cmdEnv(args)
	case "verify":
		err = cmdVerify(args)
	case "fix":
		err = cmdFix(args)
	case "restart-antigravity":
		err = cmdRestartAntigravity(args)
	case "report":
		err = cmdReport(args)
	case "mcp":
		err = cmdMCP(args)
	case "hook":
		err = cmdHook(args)
	case "version", "-v", "--version":
		fmt.Printf("agy-byom v%s\n", version.Version)
	case "help", "-h", "--help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n\n", cmd)
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		if !errors.Is(err, errSilent) {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		}
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Printf(`agy-byom v%s — Local BYOM / BYOK Gateway & Studio for Google Antigravity

Usage:
  agy-byom serve [--port 24180] [--config path] [--supervise]  Start loopback gateway (UI: BYOM Studio plugin)
  agy-byom add-provider [flags] [--account-id id]    Add or update a provider & model (great for scripts/agents)
  agy-byom presets [--json]                          List provider preset keys
  agy-byom settings [--proxy-url url|--clear-proxy] [--fallback-on-statuses list] [--hide|--unhide provider/model] [--sync] [--json]  Show or change proxy, fallback statuses & hidden models
  agy-byom export-config [--format json|base64] [--out path]  Export redacted configuration
  agy-byom import-config (--file path|--data value) [--mode merge|replace]  Import configuration
  agy-byom detect-local [--add] [--sync] [--json]    Detect local Ollama / LM Studio / vLLM / llama.cpp runtimes
  agy-byom test-tools --provider <id> [--model id]   Verify tool-calling compatibility for a provider model
  agy-byom chatgpt <login|import-codex|status|models|pool|enable|disable|reset-cooldown|use|logout>  Manage ChatGPT accounts, pool & models
  agy-byom agy [--model <alias>] [agy args...]       Launch an isolated agy CLI session routed via agy-byom
  agy-byom env [--shell sh|fish|powershell] [--json] Print shell exports for plain agy (no GEMINI_API_KEY)
  agy-byom sync-antigravity [--remove] [--unlock-orchestrator] [--vscode]  Sync models; optionally enable BYOM Orchestrator mode / VS Code extension routing
  agy-byom status [--json]                                      Show live gateway status & metrics (JSON)
  agy-byom check-update [--json]                                Check GitHub Releases for a newer version (no gateway needed)
  agy-byom update [--check] [--yes] [--force] [--repo owner/repo] [--json]  Self-update agy-byom from verified GitHub Releases
  agy-byom doctor [--json] [--no-picker]                        Verify vault security, plugin version, Antigravity sync, live upstreams & the agy model picker
  agy-byom verify [--json]                                      Check that agy actually lists your BYOM models (and what to do if it does not)
  agy-byom fix [--json]                                         Check and repair what is safe to repair: service, sync, plugin, dangling fallback entries, vault permissions
  agy-byom restart-antigravity [--yes]                          Quit Antigravity normally and reopen it so it loads your models, then confirm the catalog request arrived
  agy-byom report [--print]                                     Prepare a redacted problem report you can send (nothing is sent automatically)
  agy-byom install [--sync] [--unlock-orchestrator] [--vscode]  Install background service, refresh the Studio plugin & optionally enable Orchestrator mode / VS Code extension routing
  agy-byom install-plugin [--source ./plugin]        Install BYOM Studio plugin (Sidecar UI, MCP, Rules, Skill)
  agy-byom uninstall [--keep-settings] [--purge]     Remove service (--purge also deletes vault, metrics & plugin)
  agy-byom mcp                                       Run read-only stdio MCP server for Antigravity
    Tools: byom_status, byom_stats, byom_routes, byom_models
`, version.Version)
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Path to config.json vault")
	portFlag := fs.Int("port", 0, "Override listen port on 127.0.0.1")
	supervise := fs.Bool("supervise", false, "Run crash-recovery supervisor loop for the gateway")
	_ = fs.Parse(args)

	if *supervise {
		return cmdServeSupervise(*cfgPath, *portFlag)
	}

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		return err
	}

	cfg := store.Get()
	if *portFlag > 0 {
		cfg.Server.Port = *portFlag
		if err := store.Save(cfg); err != nil {
			return fmt.Errorf("apply --port %d: %w", *portFlag, err)
		}
	}

	dataDir, err := config.DefaultDataDir()
	if err != nil {
		return err
	}
	cleanupStaleUpdateFilesOnStartup()
	syncInstalledPluginOnStartup()
	tel := telemetry.NewStore(dataDir)
	srv := server.New(store, tel)

	addr := srv.ListenAddr()
	tlsCfg, certPaths, tlsErr := server.LoadDualTLSConfig(filepath.Dir(store.Path()))
	if tlsErr != nil {
		fmt.Fprintf(os.Stderr, "! Warning: local TLS setup skipped (%v); HTTP-only mode\n", tlsErr)
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	dualLn := server.WrapDualListener(ln, tlsCfg)

	// Windows: Antigravity has no shell hook to check the gateway at launch,
	// so the gateway itself puts its URL in the user environment while it
	// runs and takes it out on a clean stop.
	releaseUserEnv, envErr := antigravity.ClaimWindowsUserEnvWithBundle(cfg, certPaths.BundlePath)
	if envErr != nil {
		fmt.Fprintf(os.Stderr, "! Warning: could not update the Windows user environment: %v\n", envErr)
	}
	defer releaseUserEnv()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	stopShutdownEvent, evErr := antigravity.ListenShutdownEvent(stop)
	if evErr != nil {
		fmt.Fprintf(os.Stderr, "! Warning: could not create Windows shutdown event: %v\n", evErr)
	}
	defer stopShutdownEvent()

	srv.SetShutdownFunc(stop)

	// Bind the background update refresher to the signal context so the
	// goroutine (and its ticker) stops cleanly on shutdown. The gateway
	// auto-starts the refresher in New(); this call rebinds it to ctx.
	srv.StartUpdateChecker(ctx)

	return serveUntilSignalled(ctx, httpServerFor(srv, addr, tlsCfg), dualLn, tel, addr, store.Path())
}

// flushTelemetry is the shutdown flush seam: tests replace it to observe that
// cmdServe waits for the flush before returning.
var flushTelemetry = func(tel *telemetry.Store) { tel.Flush() }

// httpServerFor builds the gateway HTTP server.
//
// ReadHeaderTimeout bounds how long a client may take to send its headers
// (slowloris protection). ReadTimeout is deliberately 0: a whole-request
// read deadline would cut off large or slow uploads (audio/video bodies)
// that are proxied to the upstream provider, and the header timeout above
// already bounds the phase where an attacker can hold a connection open
// without sending anything.
func httpServerFor(srv *server.Server, addr string, tlsCfg *tls.Config) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout:       0,
		// WriteTimeout=0 so long SSE streams (/api/v1/events & :streamGenerateContent) are never cut off.
		WriteTimeout: 0,
		IdleTimeout:  120 * time.Second,
	}
}

// serveUntilSignalled runs the HTTP server until ctx is cancelled (SIGINT /
// SIGTERM), then shuts it down and flushes telemetry. Serve returns
// ErrServerClosed as soon as Shutdown *starts*, so the flush must be awaited
// before returning or main() would exit with metrics still in memory.
func serveUntilSignalled(ctx context.Context, httpServer *http.Server, ln net.Listener, tel *telemetry.Store, addr, vaultPath string) error {
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutCtx)
		flushTelemetry(tel)
	}()

	fmt.Printf("agy-byom v%s listening on http://%s\n", version.Version, addr)
	fmt.Printf("  BYOM Studio   : Open the BYOM Studio panel in Antigravity\n")
	fmt.Printf("  Gemini Proxy  : http://%s/v1beta/models\n", addr)
	fmt.Printf("  Config Vault  : %s\n", vaultPath)

	serveErr := httpServer.Serve(ln)
	// Serve returns ErrServerClosed as soon as Shutdown *starts*, so returning
	// here would let main() exit before the telemetry flush finishes. Wait for
	// the shutdown goroutine on the signal path.
	select {
	case <-ctx.Done():
		<-shutdownDone
	default:
	}
	if serveErr != nil && serveErr != http.ErrServerClosed {
		return serveErr
	}
	return nil
}

func cmdSyncAntigravity(args []string) error {
	fs := flag.NewFlagSet("sync-antigravity", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Path to config.json vault")
	remove := fs.Bool("remove", false, "Remove agy-byom entries from settings.json")
	unlock := fs.Bool("unlock-orchestrator", false, "Unlock Orchestrator/Executor mode for tiers whose catalog lacks it (persists to config; =false to disable)")
	vscode := fs.Bool("vscode", false, "Also route the VS Code Antigravity extension through the gateway (persists to config; =false to disable)")
	_ = fs.Parse(args)

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		return err
	}
	cfg := store.Get()
	if *remove {
		if flagWasSet(fs, "unlock-orchestrator") {
			fmt.Fprintln(os.Stderr, "! Ignoring --unlock-orchestrator because --remove was specified; the setting is unchanged.")
		}
		if flagWasSet(fs, "vscode") {
			fmt.Fprintln(os.Stderr, "! Ignoring --vscode because --remove was specified; the setting is unchanged.")
		}
		st, err := antigravity.RemoveSync(cfg)
		if err != nil {
			return err
		}
		fmt.Printf("Removed agy-byom models from %s and %s (Google OAuth untouched).\n", st.SettingsPath, st.Hub.SettingsPath)
		return nil
	}
	if flagWasSet(fs, "unlock-orchestrator") {
		if err := saveUnlockOrchestratorSetting(store, *unlock); err != nil {
			return err
		}
	}
	if flagWasSet(fs, "vscode") {
		if err := saveVSCodeExtensionSetting(store, *vscode); err != nil {
			return err
		}
	}
	st, err := antigravity.ApplySync(store.Get())
	if err != nil {
		return err
	}
	fmt.Printf("Synced %d models into %s (backup saved, Google OAuth untouched):\n", len(st.SyncedKeys), st.SettingsPath)
	for _, k := range st.SyncedKeys {
		fmt.Printf("  - %s\n", k)
	}
	if st.Hub.SettingsExists {
		fmt.Printf("Antigravity IDE hub: %d models in %s\n", len(st.Hub.SyncedKeys), st.Hub.SettingsPath)
	}
	return nil
}

func flagWasSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}

func persistUnlockOrchestratorSetting(store *config.Store, enabled bool) error {
	return persistAntigravitySetting(store, "unlock-orchestrator", func(a *config.AntigravityConfig) {
		a.UnlockOrchestrator = enabled
	})
}

// persistAntigravitySetting applies mutate to the antigravity section of the
// local vault and saves it.
func persistAntigravitySetting(store *config.Store, name string, mutate func(*config.AntigravityConfig)) error {
	cfg := store.Get()
	mutate(&cfg.Antigravity)
	if err := store.Save(cfg); err != nil {
		return fmt.Errorf("persist %s setting: %w", name, err)
	}
	return nil
}

// saveVSCodeExtensionSetting persists antigravity.vscodeExtension and pushes it
// to a running gateway so the next sync regenerates the env hook with it.
func saveVSCodeExtensionSetting(store *config.Store, enabled bool) error {
	if err := persistAntigravitySetting(store, "vscode", func(a *config.AntigravityConfig) {
		a.VSCodeExtension = enabled
	}); err != nil {
		return err
	}
	cfg := store.Get()
	if err := pushAntigravityToRunningGateway(cfg, func(a *config.AntigravityConfig) {
		a.VSCodeExtension = enabled
	}); err != nil {
		fmt.Fprintf(os.Stderr, "! VS Code setting saved locally, but the running gateway could not be updated: %v. It will take effect after the gateway restarts.\n", err)
	}
	state := map[bool]string{true: "enabled", false: "disabled"}[enabled]
	fmt.Printf("✓ VS Code extension routing %s. Quit VS Code (Cmd+Q / Alt+F4) and reopen it to apply.\n", state)
	return nil
}

func saveUnlockOrchestratorSetting(store *config.Store, enabled bool) error {
	if err := persistUnlockOrchestratorSetting(store, enabled); err != nil {
		return err
	}
	cfg := store.Get()
	if err := pushUnlockToRunningGateway(cfg, enabled); err != nil {
		fmt.Fprintf(os.Stderr, "! Unlock setting saved locally, but the running gateway could not be updated: %v. It will take effect after the gateway restarts.\n", err)
		return nil
	}
	state := map[bool]string{true: "enabled", false: "disabled"}[enabled]
	fmt.Printf("✓ Orchestrator unlock %s (saved and applied to the running gateway; restart Antigravity to apply).\n", state)
	return nil
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "Path to config.json vault")
	jsonOut := fs.Bool("json", false, "Emit machine-readable JSON status")
	if stop, err := parseDiagnosticFlags(fs, args); stop {
		if errors.Is(err, flag.ErrHelp) {
			printFlagSetUsage(fs)
			return nil
		}
		return diagnosticFlagError(hasJSONFlag(args), "status", err)
	}

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		return updateCLIError(*jsonOut, err)
	}
	base := antigravity.EndpointBase(store.Get())
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(base + "/api/v1/overview")
	if err != nil {
		return updateCLIError(*jsonOut, fmt.Errorf("gateway offline at %s (start with `agy-byom serve`): %w", base, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return updateCLIError(*jsonOut, fmt.Errorf("the gateway at %s answered HTTP %d for /api/v1/overview", base, resp.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return updateCLIError(*jsonOut, fmt.Errorf("the answer of the gateway at %s could not be read: %w", base, err))
	}

	var ov map[string]any
	if err := json.Unmarshal(body, &ov); err != nil {
		return updateCLIError(*jsonOut, fmt.Errorf("the gateway at %s returned an unreadable status: %w", base, err))
	}
	if ov == nil {
		return updateCLIError(*jsonOut, fmt.Errorf("the gateway at %s returned a status that is not a JSON object", base))
	}
	pretty, _ := json.MarshalIndent(map[string]any{
		"endpoint":    ov["endpoint"],
		"ui":          "BYOM Studio plugin",
		"uptimeSec":   ov["uptimeSec"],
		"inFlight":    ov["inFlight"],
		"health":      ov["health"],
		"antigravity": ov["antigravity"],
		"update":      ov["update"],
	}, "", "  ")
	fmt.Println(string(pretty))
	if !*jsonOut {
		// Human mode keeps stdout machine-readable (the JSON payload above),
		// so the advisory notice goes to stderr.
		if notice := updateNotice(ov["update"]); notice != "" {
			fmt.Fprintln(os.Stderr, notice)
		}
	}
	return nil
}

// updateNotice renders a one-line advisory for the `update` object carried by
// the gateway overview payload. It returns "" when there is nothing to say
// (no update object, or no newer release).
func updateNotice(raw any) string {
	m, ok := raw.(map[string]any)
	if !ok {
		return ""
	}
	if available, _ := m["updateAvailable"].(bool); !available {
		return ""
	}
	latest, _ := m["latestVersion"].(string)
	if strings.TrimSpace(latest) == "" {
		return ""
	}
	current, _ := m["currentVersion"].(string)
	releaseURL, _ := m["releaseUrl"].(string)
	notice := fmt.Sprintf("Update available: v%s → v%s", current, latest)
	if releaseURL != "" {
		notice += " (" + releaseURL + ")"
	}
	return notice
}

// updateCheckAPIURL is the release-API endpoint used by `agy-byom
// check-update`. It is empty by default, meaning "use the public GitHub
// releases API"; tests point it at a local httptest server so the CLI test
// suite never reaches the network.
var updateCheckAPIURL = ""

// cmdCheckUpdate forces an on-demand release check. It is deliberately
// standalone: it needs neither a running gateway nor the config vault, so it
// works as a pre-install escape hatch.
func cmdCheckUpdate(args []string) error {
	fs := flag.NewFlagSet("check-update", flag.ContinueOnError)
	// The flag package writes its own usage dump; we render the help text
	// ourselves so it always lands on stdout in the same shape as the other
	// subcommands.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	// --config is accepted for parity with status/doctor; the check does not
	// read the vault.
	_ = fs.String("config", "", "Path to config.json vault (accepted for parity; unused)")
	jsonOut := fs.Bool("json", false, "Emit machine-readable JSON")
	if stop, err := parseDiagnosticFlags(fs, args); stop {
		if errors.Is(err, flag.ErrHelp) {
			printCheckUpdateUsage()
			return nil
		}
		return diagnosticFlagError(hasJSONFlag(args), "check-update", err)
	}
	if fs.NArg() > 0 && fs.Arg(0) == "help" {
		printCheckUpdateUsage()
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	info := version.CheckLatest(ctx, nil, updateCheckAPIURL, version.Version)
	if info.Error != "" {
		return updateCLIError(*jsonOut, fmt.Errorf("%s", info.Error))
	}
	if *jsonOut {
		b, _ := json.MarshalIndent(info, "", "  ")
		fmt.Println(string(b))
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

func printCheckUpdateUsage() {
	fmt.Print(`Usage: agy-byom check-update [--json] [--config path]

  Check GitHub Releases for a newer agy-byom version. The check is
  standalone: it needs no running gateway and no config vault.

Flags:
  --json            Emit machine-readable JSON
  --config path     Accepted for parity with the other subcommands (unused)

Environment:
  AGY_BYOM_NO_UPDATE_CHECK=1   Disable every update check
`)
}

func cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "Path to config.json vault")
	jsonOut := fs.Bool("json", false, "Emit machine-readable JSON diagnostics")
	noPicker := fs.Bool("no-picker", false, "Skip running `agy models` to check the model picker")
	fixFirst := fs.Bool("fix", false, "Repair what is safe to repair (like `agy-byom fix`) before diagnosing")
	if stop, err := parseDiagnosticFlags(fs, args); stop {
		if errors.Is(err, flag.ErrHelp) {
			// The user asked for the help: print it and stop, like the
			// flag package did with flag.ExitOnError.
			printFlagSetUsage(fs)
			return nil
		}
		// A parse error is one failure: under --json exactly one JSON
		// error object, in human mode the plain message.
		return diagnosticFlagError(hasJSONFlag(args), "doctor", err)
	}
	// The repair and the diagnostics are two commands. Under --json they
	// cannot be combined: the repair has its own JSON output. The
	// combination is refused here, before any vault read, any network
	// call and any repair.
	if *fixFirst && *jsonOut {
		return updateCLIError(true, errors.New("doctor --fix --json is not supported: run `agy-byom fix --json` and then `agy-byom doctor --json`"))
	}
	if *fixFirst {
		if err := cmdFix([]string{"--config", *cfgPath}); err != nil && !errors.Is(err, errSilent) {
			return err
		}
		fmt.Println()
	}

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		return updateCLIError(*jsonOut, err)
	}
	cfg := store.Get()
	base := antigravity.EndpointBase(cfg)
	valErr := config.ValidateConfig(&cfg)
	dangling := danglingRoutingRefs(cfg)
	plugin := installedPluginStatus()
	st := antigravity.GetSyncStatus(cfg)

	siwc := auth.NewSIWCManager(auth.DefaultChatGPTAccountsPath(filepath.Dir(store.Path())), nil)
	chatgptAccounts, _ := siwc.List()

	// Read-only macOS health probes. They are informational only: they never
	// change the doctor exit status and never touch launchd/Keychain state.
	// The LaunchAgent probe is macOS-only (the JSON key is null elsewhere).
	var launchd *antigravity.LaunchAgentStatus
	if runtime.GOOS == "darwin" {
		la := antigravity.GetLaunchAgentStatus()
		launchd = &la
	}
	trust := antigravity.InspectTrustStoreGap(doctorTrustStoreBundlePath(store.Path()))

	client := &http.Client{Timeout: 3 * time.Second}
	gatewayOnline := false
	if resp, err := client.Get(base + "/healthz"); err == nil {
		resp.Body.Close()
		gatewayOnline = resp.StatusCode == http.StatusOK
	}

	var probes []map[string]any
	probeFailures := 0
	if gatewayOnline {
		for _, p := range cfg.Providers {
			if !p.Enabled || len(p.Models) == 0 {
				continue
			}
			probe := probeProviderModel(base, p.ID, p.Models[0].ID)
			if ok, _ := probe["ok"].(bool); !ok {
				probeFailures++
			}
			probes = append(probes, probe)
		}
	}

	// The picker probe runs `agy models` (read-only, no tokens). It is advisory:
	// it never changes the doctor exit status; `agy-byom verify` is the gate.
	var picker *pickerReport
	var appCheck *appReport
	if gatewayOnline && !*noPicker {
		r := probeAgyPicker(context.Background(), cfg, base, existingCertBundle(store.Path()), defaultPickerDeps())
		picker = &r
		a := evaluateApp(appInputFn(base, len(expectedPickerModels(cfg))), time.Now())
		appCheck = &a
	}

	// The live gateway caches the release check; surface it so a pending
	// update is visible in doctor too. A missing or unreachable gateway is
	// never fatal here.
	gatewayOverview, hasGatewayOverview := doctorGatewayOverview(base, gatewayOnline)
	gatewayUpdate, hasGatewayUpdate := doctorGatewayUpdate(gatewayOverview, hasGatewayOverview)
	gatewayConfigPath, configPathMismatch := doctorConfigPathWarning(store.Path(), gatewayOverview, hasGatewayOverview)

	critical := valErr != nil || !gatewayOnline || probeFailures > 0

	warnings := append([]string{}, dangling...)
	if configPathMismatch != "" {
		warnings = append(warnings, configPathMismatch)
	}

	if *jsonOut {
		out := map[string]any{
			"version":           version.Version,
			"build":             version.CurrentBuildInfo(),
			"configPath":        store.Path(),
			"configExists":      store.Exists(),
			"providers":         len(cfg.Providers),
			"validationOk":      valErr == nil,
			"antigravity":       st,
			"plugin":            plugin,
			"chatgptAccounts":   chatgptAccounts,
			"trustStore":        trust,
			"launchd":           launchd,
			"gatewayOnline":     gatewayOnline,
			"gatewayConfigPath": gatewayConfigPath,
			"endpoint":          base,
			"probes":            probes,
			"picker":            picker,
			"app":               appCheck,
			"warnings":          warnings,
			"ok":                !critical,
		}
		if hasGatewayUpdate {
			out["update"] = gatewayUpdate
		}
		if valErr != nil {
			out["validationError"] = valErr.Error()
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		if critical {
			return errSilent
		}
		return nil
	}

	fmt.Println("agy-byom Doctor Diagnostics")
	fmt.Println("===========================")
	fmt.Printf("[Build]            %s\n", buildLine(version.CurrentBuildInfo()))
	fmt.Printf("[Config Vault]     %s (exists=%v, providers=%d)\n", store.Path(), store.Exists(), len(cfg.Providers))
	if gatewayConfigPath != "" {
		fmt.Printf("[Gateway Vault]   %s\n", gatewayConfigPath)
	} else if hasGatewayOverview {
		fmt.Printf("[Gateway Vault]   unknown (the running gateway did not report which vault it reads)\n")
	}
	if valErr != nil {
		fmt.Printf("  ✗ Validation error: %v\n", valErr)
	} else {
		fmt.Println("  ✓ Security & SSRF validation passed")
	}
	for _, w := range warnings {
		fmt.Printf("  ! %s\n", w)
	}
	for _, line := range launchAgentLines(launchd) {
		fmt.Println(line)
	}
	fmt.Printf("[Antigravity Plugin] %s\n", plugin.Summary())
	fmt.Printf("[ChatGPT OAuth]    %d account(s) saved\n", len(chatgptAccounts))
	fmt.Printf("[Antigravity App]  %s (inSync=%v, synced=%d, pending=%d)\n", st.SettingsPath, st.InSync, len(st.SyncedKeys), len(st.PendingKeys))
	fmt.Printf("[Antigravity Hub]  %s (inSync=%v, synced=%d, pending=%d)\n", st.Hub.SettingsPath, st.Hub.InSync, len(st.Hub.SyncedKeys), len(st.Hub.PendingKeys))
	if st.IDE.Installed {
		fmt.Printf("[Antigravity IDE]  %s (inSync=%v)\n", st.IDE.SettingsPath, st.IDE.InSync)
		if st.IDE.Note != "" {
			fmt.Printf("  ! %s\n", st.IDE.Note)
		}
	} else {
		fmt.Println("[Antigravity IDE]  - Not detected (App 2.0 / CLI integration only)")
	}
	for _, line := range trustStoreLines(trust) {
		fmt.Println(line)
	}

	if gatewayOnline {
		fmt.Printf("[Gateway]          ✓ Running at %s (UI: BYOM Studio plugin)\n", base)
		for _, res := range probes {
			if ok, _ := res["ok"].(bool); ok {
				fmt.Printf("  ✓ Probe %v/%v OK (%vms)\n", res["providerId"], res["modelId"], res["latencyMs"])
			} else {
				fmt.Printf("  ✗ Probe %v/%v FAILED: %v\n", res["providerId"], res["modelId"], res["error"])
			}
		}
		if appCheck != nil {
			printAppReport(os.Stdout, *appCheck, time.Now())
		}
		if picker != nil {
			printPickerReport(os.Stdout, *picker)
		}
		if hasGatewayUpdate {
			if notice := updateNotice(gatewayUpdate); notice != "" {
				fmt.Printf("[Update]           %s\n", notice)
			}
		}
	} else {
		fmt.Printf("[Gateway]          ✗ Offline at %s (start with `agy-byom serve` or `agy-byom install`)\n", base)
	}
	if critical {
		return errSilent
	}
	return nil
}

// buildLine renders the concise build identity for human `doctor` output,
// e.g. "v1.4.2 (source, linux/amd64, rev 99d4b41)". The revision is shortened
// to 7 chars and ", dirty" is appended only for a modified checkout; unknown
// VCS data is omitted, never fabricated.
func buildLine(bi version.BuildInfo) string {
	parts := []string{bi.Origin, bi.OS + "/" + bi.Arch}
	if bi.VCSRevision != "" {
		rev := bi.VCSRevision
		if len(rev) > 7 {
			rev = rev[:7]
		}
		parts = append(parts, "rev "+rev)
	}
	if bi.VCSModified != nil && *bi.VCSModified {
		parts = append(parts, "dirty")
	}
	return bi.Version + " (" + strings.Join(parts, ", ") + ")"
}

// doctorTrustStoreBundlePath returns the SSL_CERT_FILE bundle the gateway
// actually uses for the given vault path. It mirrors cmdServe, which loads the
// dual TLS config from filepath.Dir(store.Path()): the vault's own directory
// always wins, so `serve --config /custom/config.json` is inspected against
// /custom and never against AGY_BYOM_CONFIG_DIR.
func doctorTrustStoreBundlePath(vaultPath string) string {
	return filepath.Join(antigravity.DefaultCertsDir(filepath.Dir(vaultPath)), "ca-bundle.pem")
}

// doctorConfigPathWarning compares the vault the CLI reads with the vault the
// running gateway reports. A mismatch means the two show different provider
// lists, which is the single most confusing report a Linux user can get.
//
// The comparison is path-based: the same file reached through a symlink or a
// relative path is still the same vault, so the paths are cleaned first.
func doctorConfigPathWarning(cliPath string, overview map[string]any, hasOverview bool) (string, string) {
	if !hasOverview {
		return "", ""
	}
	gatewayPath, _ := overview["configPath"].(string)
	if strings.TrimSpace(gatewayPath) == "" {
		return "", ""
	}
	// A relative path cannot be resolved confidently: it depends on the
	// working directory of the gateway process. Reporting a mismatch would
	// be a guess, so the path is treated as unknown.
	if !filepath.IsAbs(gatewayPath) {
		return "", ""
	}
	if sameConfigPath(cliPath, gatewayPath) {
		return gatewayPath, ""
	}
	return gatewayPath, fmt.Sprintf("the CLI reads %q but the running gateway reads %q: they are different vaults, so the gateway may serve a different model list - start the gateway with AGY_BYOM_CONFIG_DIR set to %q (the directory of the CLI's vault) and restart it", cliPath, gatewayPath, filepath.Dir(cliPath))
}

// sameConfigPath reports whether two paths point at the same file. It
// compares the cleaned absolute paths and, when both exist, the files
// themselves.
func sameConfigPath(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA == nil && errB == nil {
		if absA == absB {
			return true
		}
	}
	if infoA, err := os.Stat(a); err == nil {
		if infoB, err := os.Stat(b); err == nil {
			return os.SameFile(infoA, infoB)
		}
	}
	return false
}

// doctorGatewayOverview reads the running gateway's overview payload. It is
// best-effort: an offline gateway or an unreadable answer simply means "no
// gateway details", never a doctor failure.
//
// The payload carries the vault the GATEWAY actually reads, so the CLI can
// show both paths and warn when they differ (a gateway started from a
// systemd unit with a different AGY_BYOM_CONFIG_DIR sees another provider
// list than the CLI).
func doctorGatewayOverview(base string, gatewayOnline bool) (map[string]any, bool) {
	if !gatewayOnline {
		return nil, false
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(base + "/api/v1/overview")
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var ov map[string]any
	if json.Unmarshal(body, &ov) != nil {
		return nil, false
	}
	return ov, true
}

// doctorGatewayUpdate extracts the update block from a gateway overview.
func doctorGatewayUpdate(ov map[string]any, hasOverview bool) (map[string]any, bool) {
	if !hasOverview {
		return nil, false
	}
	upd, ok := ov["update"].(map[string]any)
	if !ok || len(upd) == 0 {
		return nil, false
	}
	return upd, true
}

// launchAgentLines renders the read-only LaunchAgent health lines for
// `doctor`. It is a pure function so every branch (including the macOS-only
// ones) can be unit-tested on any platform.
//
// Two rules the plain "if !PlistExists" chain got wrong:
//   - A job that is STILL LOADED is reported as such even when its plist file
//     is gone: printing "Not installed" would hide a live gateway.
//   - `lastExit` is only printed when the job actually exited; launchctl
//     prints "last exit code = (never exited)" for a job that never ran to
//     completion, which must not be reported as exit code 0.
func launchAgentLines(st *antigravity.LaunchAgentStatus) []string {
	if st == nil {
		return nil
	}
	var lines []string
	switch {
	case st.Loaded && !st.PlistExists:
		lines = append(lines, fmt.Sprintf("[LaunchAgent]      ! Job is STILL loaded (%s) but its plist file is missing: %s", launchAgentState(st), st.PlistPath))
		lines = append(lines, "  ! The job will not be restored after logout/reboot until the plist exists again (run `agy-byom install`)")
	case !st.PlistExists:
		lines = append(lines, "[LaunchAgent]      - Not installed (gateway will not survive logout/reboot; run `agy-byom install`)")
	case !st.Loaded:
		detail := st.PrintError
		if detail == "" {
			detail = "not loaded"
		}
		lines = append(lines, fmt.Sprintf("[LaunchAgent]      ✗ Plist at %s but job not loaded (%s)", st.PlistPath, detail))
	default:
		lines = append(lines, fmt.Sprintf("[LaunchAgent]      ✓ %s", launchAgentState(st)))
	}
	if st.PlistExists && !st.PlistValid && st.PlistError != "" {
		if reason, skipped := plistLintSkipReason(st.PlistError); skipped {
			// The plist was never linted (no plutil): that is a note, not a
			// lint failure.
			lines = append(lines, fmt.Sprintf("  · Plist lint skipped: %s", reason))
		} else {
			lines = append(lines, fmt.Sprintf("  ! Plist failed lint: %s", st.PlistError))
		}
	}
	if st.LogPath != "" {
		lines = append(lines, fmt.Sprintf("  Log: %s (%d bytes, no rotation)", st.LogPath, st.LogSizeBytes))
	}
	return lines
}

// launchAgentState summarises the loaded job: state, pid, run count and —
// only when the job really exited — the last exit code.
func launchAgentState(st *antigravity.LaunchAgentStatus) string {
	state := st.State
	if state == "" {
		state = "loaded"
	}
	out := fmt.Sprintf("%s (pid=%d, runs=%d", state, st.PID, st.Runs)
	if st.HasLastExit {
		out += fmt.Sprintf(", lastExit=%d", st.LastExitCode)
	}
	out += fmt.Sprintf(", keepAlive=%v)", st.KeepAlive)
	return out
}

// plistLintSkipReason reports whether the plist lint was skipped because the
// linter is unavailable (instead of the plist actually being invalid) and
// returns the reason to show. A skipped lint is a note; only a real lint
// failure is an error.
func plistLintSkipReason(plistError string) (string, bool) {
	lower := strings.ToLower(plistError)
	if !strings.Contains(lower, "lint skipped") && !strings.Contains(lower, "plutil not available") {
		return "", false
	}
	reason := strings.TrimSpace(plistError)
	if i := strings.Index(strings.ToLower(reason), "lint skipped"); i >= 0 {
		reason = strings.TrimSpace(reason[:i])
	}
	reason = strings.TrimRight(reason, ";,:- ")
	if reason == "" {
		reason = "the linter (plutil) is unavailable"
	}
	return reason, true
}

// trustStoreLines renders the read-only Keychain-vs-bundle comparison. The
// probe is macOS-only; on other platforms nothing is printed.
func trustStoreLines(trust antigravity.TrustStoreStatus) []string {
	if !trust.Checked {
		return nil
	}
	var lines []string
	if trust.Available {
		lines = append(lines, fmt.Sprintf("[Trust Store]      bundle=%d certs, keychain=%d certs, keychain-only CAs=%d", trust.BundleCerts, trust.KeychainCerts, trust.MissingSubjects))
		for _, s := range trust.MissingSample {
			lines = append(lines, fmt.Sprintf("  ! Keychain-only CA not in SSL_CERT_FILE bundle: %s", s))
		}
	} else {
		lines = append(lines, "[Trust Store]      - Not compared (no macOS Keychain data available)")
	}
	if trust.Note != "" {
		lines = append(lines, fmt.Sprintf("  ! %s", trust.Note))
	}
	return lines
}

// probeProviderModel asks the running gateway to probe one model and always
// returns a result object: a transport error, a non-2xx status or a non-JSON
// body becomes {ok:false,error:...} instead of a nil entry in the report.
func probeProviderModel(base, providerID, modelID string) map[string]any {
	out := map[string]any{"providerId": providerID, "modelId": modelID, "ok": false}
	payload := fmt.Sprintf(`{"providerId":%q,"modelId":%q}`, providerID, modelID)
	tClient := &http.Client{Timeout: 25 * time.Second}
	resp, err := tClient.Post(base+"/api/v1/providers/test", "application/json", strings.NewReader(payload))
	if err != nil {
		out["error"] = err.Error()
		return out
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var res map[string]any
	if err := json.Unmarshal(raw, &res); err != nil || res == nil {
		out["error"] = fmt.Sprintf("gateway returned HTTP %d with a non-JSON probe response", resp.StatusCode)
		return out
	}
	for k, v := range res {
		out[k] = v
	}
	out["providerId"] = providerID
	out["modelId"] = modelID
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		out["ok"] = false
		if _, has := out["error"]; !has {
			out["error"] = fmt.Sprintf("gateway returned HTTP %d", resp.StatusCode)
		}
	}
	return out
}

// danglingRoutingRefs lists routing settings that point at a provider or model
// the vault no longer has. These are silently skipped by the router, so a stale
// fallbackOrder entry looks like a working config while every fallback fails.
func danglingRoutingRefs(cfg config.Config) []string {
	providers := make(map[string]config.ProviderConfig, len(cfg.Providers))
	aliases := make(map[string]bool)
	modelIDs := make(map[string]bool)
	for _, p := range cfg.Providers {
		providers[strings.ToLower(p.ID)] = p
		for _, m := range p.Models {
			modelIDs[strings.ToLower(m.ID)] = true
			if a := strings.TrimSpace(m.Alias); a != "" {
				aliases[strings.ToLower(a)] = true
			}
		}
	}
	resolves := func(ref string) bool {
		r := strings.ToLower(strings.TrimSpace(ref))
		r = strings.TrimPrefix(r, "models/")
		if r == "" {
			return false
		}
		if aliases[r] || modelIDs[r] {
			return true
		}
		idx := strings.IndexByte(r, '/')
		if idx <= 0 {
			return false
		}
		p, ok := providers[r[:idx]]
		if !ok {
			return false
		}
		want := r[idx+1:]
		for _, m := range p.Models {
			if strings.EqualFold(m.ID, want) || strings.EqualFold(strings.TrimSpace(m.Alias), want) {
				return true
			}
		}
		return false
	}

	// The router matches pool entries only as provider/modelID, so bare IDs and
	// aliases are dangling there.
	resolvesFull := func(ref string) bool {
		pid, id, _ := strings.Cut(strings.TrimSpace(ref), "/")
		for _, m := range providers[strings.ToLower(pid)].Models {
			if strings.EqualFold(m.ID, id) {
				return true
			}
		}
		return false
	}

	var out []string
	report := func(field, ref string) {
		out = append(out, fmt.Sprintf("routing.%s points at %q, which is not a configured provider/model", field, ref))
	}
	check := func(field, ref string) {
		if strings.TrimSpace(ref) != "" && !resolves(ref) {
			report(field, ref)
		}
	}
	check("defaultModel", cfg.Routing.DefaultModel)
	check("backgroundModel", cfg.Routing.BackgroundModel)
	check("multimodalModel", cfg.Routing.MultimodalModel)
	for _, tier := range []string{"flash", "flash_lite", "pro"} {
		check("tierMap."+tier, cfg.Routing.TierMap[tier])
	}
	for k, v := range cfg.Routing.TierMap {
		if k == "flash" || k == "flash_lite" || k == "pro" {
			continue
		}
		check("tierMap."+k, v)
	}
	for i, ref := range cfg.Routing.FallbackOrder {
		check(fmt.Sprintf("fallbackOrder[%d]", i), ref)
	}
	if len(cfg.Routing.FallbackPools) > 0 {
		poolNames := make([]string, 0, len(cfg.Routing.FallbackPools))
		for name := range cfg.Routing.FallbackPools {
			poolNames = append(poolNames, name)
		}
		sort.Strings(poolNames)
		for _, poolName := range poolNames {
			for i, ref := range cfg.Routing.FallbackPools[poolName].Models {
				if !resolvesFull(ref) {
					report(fmt.Sprintf("fallbackPools.%s[%d]", poolName, i), ref)
				}
			}
		}
	}
	return out
}

// pluginStatus describes the BYOM Studio plugin installed for Antigravity next
// to the copy embedded in this binary, so `doctor` can spot version drift.
type pluginStatus struct {
	Path             string `json:"path"`
	Installed        bool   `json:"installed"`
	InstalledVersion string `json:"installedVersion,omitempty"`
	EmbeddedVersion  string `json:"embeddedVersion,omitempty"`
	UpToDate         bool   `json:"upToDate"`
	Note             string `json:"note,omitempty"`
}

func (p pluginStatus) Summary() string {
	if !p.Installed {
		return fmt.Sprintf("- Not installed at %s (run `agy-byom install-plugin`)", p.Path)
	}
	ver := p.InstalledVersion
	if ver == "" {
		ver = "unknown version"
	}
	if p.UpToDate {
		return fmt.Sprintf("✓ %s (v%s, matches this binary)", p.Path, ver)
	}
	note := p.Note
	if note == "" {
		note = fmt.Sprintf("this binary ships v%s; run `agy-byom install-plugin` to refresh", p.EmbeddedVersion)
	}
	return fmt.Sprintf("! %s (v%s) — %s", p.Path, ver, note)
}

func installedPluginStatus() pluginStatus {
	st := pluginStatus{EmbeddedVersion: embeddedPluginVersion()}
	home, err := os.UserHomeDir()
	if err != nil {
		st.Note = "cannot locate the home directory to check the installed plugin"
		return st
	}
	st.Path = installedPluginDir(home)
	raw, err := os.ReadFile(filepath.Join(st.Path, "plugin.json"))
	if err != nil {
		st.Note = "run `agy-byom install-plugin` to install the BYOM Studio plugin"
		return st
	}
	st.Installed = true
	var doc struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		st.Note = "plugin.json is unreadable; run `agy-byom install-plugin` to reinstall"
		return st
	}
	st.InstalledVersion = strings.TrimSpace(doc.Version)
	st.UpToDate = st.InstalledVersion != "" && st.InstalledVersion == st.EmbeddedVersion
	return st
}

func embeddedPluginVersion() string {
	raw, err := byomplugin.Assets.ReadFile("dist/plugin.json")
	if err != nil {
		return ""
	}
	var doc struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	return strings.TrimSpace(doc.Version)
}

func installedPluginDir(home string) string {
	return filepath.Join(home, ".gemini", "config", "plugins", "agy-byom")
}

func cmdInstall(args []string) error {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	syncAgy := fs.Bool("sync", true, "Also install Antigravity desktop hook & sync customModelsConfig")
	unlock := fs.Bool("unlock-orchestrator", false, "Unlock Orchestrator/Executor mode for tiers whose catalog lacks it (persists to config)")
	vscode := fs.Bool("vscode", false, "Also route the VS Code Antigravity extension through the gateway (persists to config; =false to disable)")
	_ = fs.Parse(args)

	store, storeErr := config.NewStore("")
	unlockRequested := flagWasSet(fs, "unlock-orchestrator")
	vscodeRequested := flagWasSet(fs, "vscode")
	if (unlockRequested || vscodeRequested) && storeErr != nil {
		return fmt.Errorf("load config vault for --unlock-orchestrator/--vscode: %w", storeErr)
	}
	if storeErr == nil && !store.Exists() {
		if serr := store.Save(store.Get()); serr != nil {
			if unlockRequested || vscodeRequested {
				return fmt.Errorf("initialize config vault for --unlock-orchestrator/--vscode: %w", serr)
			}
		} else {
			fmt.Printf("✓ Initialized 0600 config vault: %s\n", store.Path())
		}
	}
	if unlockRequested {
		if err := persistUnlockOrchestratorSetting(store, *unlock); err != nil {
			return err
		}
		state := map[bool]string{true: "enabled", false: "disabled"}[*unlock]
		fmt.Printf("✓ Orchestrator unlock %s saved locally before service installation.\n", state)
	}
	if vscodeRequested {
		if err := persistAntigravitySetting(store, "vscode", func(a *config.AntigravityConfig) {
			a.VSCodeExtension = *vscode
		}); err != nil {
			return err
		}
		state := map[bool]string{true: "enabled", false: "disabled"}[*vscode]
		fmt.Printf("✓ VS Code extension routing %s saved locally. Quit VS Code (Cmd+Q / Alt+F4) and reopen it to apply.\n", state)
	}

	msg, err := antigravity.InstallService("")
	if err != nil {
		return err
	}
	fmt.Println("✓", msg)

	if runtime.GOOS == "windows" {
		if exe, eerr := os.Executable(); eerr == nil {
			if added, perr := antigravity.EnsureWindowsUserPath(filepath.Dir(exe)); perr != nil {
				fmt.Fprintf(os.Stderr, "! Warning: could not update Windows user PATH: %v\n", perr)
			} else if added {
				fmt.Printf("✓ Added %s to Windows user PATH\n", filepath.Dir(exe))
			}
		}
	}

	if *syncAgy && store != nil {
		if st, serr := antigravity.ApplySync(store.Get()); serr == nil {
			fmt.Printf("✓ Antigravity integration active (%d models synced, %s)\n", len(st.SyncedKeys), st.SettingsPath)
		} else {
			fmt.Fprintf(os.Stderr, "! Antigravity sync note: %v\n", serr)
		}
	}
	refreshInstalledPlugin()
	return nil
}

// cleanupStaleUpdateFilesOnStartup best-effort removes leftover updater stage
// and .old files next to the running binary when `agy-byom serve` starts.
func cleanupStaleUpdateFilesOnStartup() {
	exe, err := osExecutable()
	if err != nil {
		return
	}
	version.CleanupStaleUpdateFiles(exe)
}

// syncInstalledPluginOnStartup keeps an already-installed BYOM Studio plugin
// aligned with release binaries when `agy-byom serve` starts. It never fails
// server startup.
func syncInstalledPluginOnStartup() {
	if cliBuildOrigin != "release" {
		return
	}
	st := installedPluginStatus()
	if !st.Installed || st.InstalledVersion == version.Version {
		return
	}
	refreshInstalledPlugin()
}

// refreshInstalledPlugin keeps an already-installed BYOM Studio plugin in step
// with this binary. `install` used to leave it alone, so upgrading agy-byom
// silently kept an old sidecar UI and MCP config until install-plugin was run
// by hand. A first-time install is left to `install-plugin` (or the user's
// choice not to use the plugin at all).
func refreshInstalledPlugin() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	dstDir := installedPluginDir(home)
	if _, err := os.Stat(filepath.Join(dstDir, "plugin.json")); err != nil {
		return
	}
	before := installedPluginStatus().InstalledVersion
	if err := installPluginFrom("", dstDir); err != nil {
		fmt.Fprintf(os.Stderr, "! Antigravity plugin refresh note: %v (run `agy-byom install-plugin` to retry)\n", err)
		return
	}
	after := installedPluginStatus().InstalledVersion
	if before != after {
		fmt.Printf("✓ Refreshed Antigravity plugin v%s → v%s: %s\n", before, after, dstDir)
		return
	}
	fmt.Printf("✓ Antigravity plugin refreshed (v%s): %s\n", after, dstDir)
}

// cmdLaunchAgy launches an isolated `agy` CLI session routed through our local
// gateway without modifying global OAuth settings.
func cmdLaunchAgy(args []string) error {
	// agy-byom's own help must not be swallowed by the gateway liveness check
	// or forwarded to agy as if it were an agy flag.
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "--help" || a == "-h" || a == "help" {
			printAgyUsage()
			return nil
		}
	}

	store, err := config.NewStore("")
	if err != nil {
		return err
	}
	cfg := store.Get()
	base := antigravity.EndpointBase(cfg)

	// Quick liveness check
	client := &http.Client{Timeout: 2 * time.Second}
	if resp, err := client.Get(base + "/healthz"); err != nil {
		return fmt.Errorf("agy-byom gateway is not running at %s — start it with `agy-byom serve` or `agy-byom install`", base)
	} else {
		resp.Body.Close()
	}

	agyBin, err := lookPathAgy("agy")
	if err != nil {
		return fmt.Errorf("`agy` CLI not found in PATH or ~/.gemini/bin: %w", err)
	}

	finalArgs := append([]string{}, args...)
	if !hasAgyModelFlag(args) {
		if defModel := agyDefaultModelArg(cfg); defModel != "" {
			finalArgs = append([]string{"--model", defModel}, finalArgs...)
		}
	}

	cmd := exec.Command(agyBin, finalArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	bundlePath := ""
	if certPaths, err := antigravity.EnsureLocalCerts(antigravity.DefaultCertsDir(filepath.Dir(store.Path()))); err == nil {
		bundlePath = certPaths.BundlePath
	}
	cmd.Env = append(os.Environ(), agyChildEnv(base, bundlePath)...)
	return cmd.Run()
}

// agyChildEnv builds the gateway environment for a child `agy` process. agy
// 1.5.30 discovers the BYOM catalog from CLOUD_CODE_URL, so without it `/model`
// lists no BYOM models; the full set mirrors the desktop env hook.
func agyChildEnv(base, bundlePath string) []string {
	env := []string{
		"GEMINI_API_KEY=agy-byom-local",
		"CLOUD_CODE_URL=" + base,
		"GOOGLE_GEMINI_BASE_URL=" + base,
		"GEMINI_API_BASE_URL=" + base,
		"AICODE_ENDPOINT_URL=" + base,
		"AGY_BYOM_ACTIVE=1",
	}
	if bundlePath != "" {
		env = append(env, "SSL_CERT_FILE="+bundlePath)
	}
	return env
}

func printAgyUsage() {
	fmt.Print(`Usage: agy-byom agy [--model <alias|provider/model>] [agy args...]

Launch the agy CLI with its Gemini endpoint pointed at the local agy-byom
gateway. Global Antigravity OAuth settings are left untouched.

  --model <ref>   Model to use; defaults to routing.defaultModel from the vault
  --help, -h      Show this help (agy-byom's, not agy's)
  --              Pass everything after it straight to agy

Any other arguments are forwarded to agy unchanged.
`)
}

func hasAgyModelFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return true // agy owns the rest, including any --model
		}
		if a == "--model" || a == "-model" || strings.HasPrefix(a, "--model=") || strings.HasPrefix(a, "-model=") {
			return true
		}
	}
	return false
}

// agyDefaultModelArg turns routing.defaultModel into something agy can resolve
// through the gateway. A "provider/model" ref is a vault address, so only the
// model part is sent — but a bare ID that merely contains slashes (OpenRouter's
// "anthropic/claude-sonnet-4.5", "meta-llama/Llama-3.3-70B") is a real model name
// and must be passed through whole.
func agyDefaultModelArg(cfg config.Config) string {
	ref := strings.TrimSpace(cfg.Routing.DefaultModel)
	if ref == "" {
		return ""
	}
	idx := strings.IndexByte(ref, '/')
	if idx <= 0 {
		return ref
	}
	prefix := ref[:idx]
	for _, p := range cfg.Providers {
		if strings.EqualFold(p.ID, prefix) {
			return ref[idx+1:]
		}
	}
	return ref
}

// cliBuildOrigin mirrors version.BuildOrigin so tests can verify release vs source plugin selection.
var cliBuildOrigin = version.BuildOrigin

func cmdInstallPlugin(args []string) error {
	fset := flag.NewFlagSet("install-plugin", flag.ExitOnError)
	srcDir := fset.String("source", "", "Path to agy-byom plugin directory (default: embedded copy for release builds; ./plugin if present for source builds)")
	ifInstalled := fset.Bool("if-installed", false, "Only refresh the plugin when it is already installed")
	_ = fset.Parse(args)

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dstDir := installedPluginDir(home)
	if *ifInstalled {
		if _, err := os.Stat(filepath.Join(dstDir, "plugin.json")); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
	}
	if err := installPluginFrom(*srcDir, dstDir); err != nil {
		return err
	}
	fmt.Printf("✓ Installed Antigravity plugin (Sidecar UI, MCP, Rules, Skill) to:\n  %s\n", dstDir)
	return nil
}

// installPluginFrom uses an explicit path, a source checkout's ./plugin, or the
// embedded copy. Release builds default to embedded assets regardless of CWD.
// It is shared by `install-plugin` and the refresh `install` does.
func installPluginFrom(src, dstDir string) error {
	if src == "" && cliBuildOrigin != "release" {
		// A source checkout uses ./plugin/plugin.json when run from repo root;
		// release binaries always install their embedded copy unless --source is set.
		if _, err := os.Stat(filepath.Join("plugin", "plugin.json")); err == nil {
			src = "plugin"
		}
	}
	if src != "" {
		if info, err := os.Stat(filepath.Join(src, "plugin.json")); err != nil || info.IsDir() {
			return fmt.Errorf("plugin.json not found in %s", src)
		}
	}

	// Check dstDir symlink before probing inside dstDir (such as staleHooks)
	// so symlinked directories are never traversed or modified through.
	if dstInfo, err := os.Lstat(dstDir); err == nil && dstInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to install plugin into symlink %s", dstDir)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}

	// Migration: plugin <= 1.0.0 shipped a SessionStart hooks.json whose
	// injectSteps payload crashes the Antigravity IDE language server (2.5.x
	// proto scrubber panic). Remove any stale copy so old installs are safe.
	staleHooks := filepath.Join(dstDir, "hooks.json")
	_, hookErr := os.Lstat(staleHooks)
	hadHooks := hookErr == nil
	if hookErr != nil && !os.IsNotExist(hookErr) {
		return hookErr
	}

	if src == "" {
		if err := extractEmbeddedPlugin(dstDir); err != nil {
			return err
		}
	} else {
		absSrc, err := filepath.Abs(src)
		if err != nil {
			return err
		}
		absDst, err := filepath.Abs(dstDir)
		if err != nil {
			return err
		}
		if absSrc != absDst {
			if err := copyDir(src, dstDir); err != nil {
				return err
			}
		}
	}
	if err := os.Remove(staleHooks); err == nil {
		hadHooks = true
	} else if !os.IsNotExist(err) {
		return err
	}
	if hadHooks {
		fmt.Println("✓ Removed legacy SessionStart hook (crashes Antigravity IDE LS 2.5.x); status now lives in the Studio UI + MCP tools")
	}
	patchInstalledPluginBinaryPaths(dstDir)
	return nil
}

// osExecutable is the executable-path seam so tests can exercise the binary
// preference without depending on where the test binary itself lives.
var osExecutable = os.Executable

// resolveInstalledBinaryPath picks the agy-byom binary the plugin's MCP config
// should launch. The running executable wins (that is the version the user just
// installed, wherever they put it), except when it is a throwaway build: `go
// run`, `go test` and Makefile builds live in a temp dir that vanishes, so
// pointing Antigravity at it would break the MCP server on the next reboot.
func resolveInstalledBinaryPath(home string) string {
	var candidates []string
	if exe, err := osExecutable(); err == nil && !isEphemeralBinary(exe) {
		candidates = append(candidates, exe)
	}
	if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
		candidates = append(candidates, filepath.Join(localApp, "agy-byom", "bin", "agy-byom.exe"))
	}
	candidates = append(candidates,
		filepath.Join(home, ".local", "bin", "agy-byom"),
		filepath.Join(home, ".local", "bin", "agy-byom.exe"),
	)
	if exe, err := osExecutable(); err == nil {
		candidates = append(candidates, exe)
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

// isEphemeralBinary reports whether path is a build that will not outlive this
// command: `go run` and `go test` binaries live under a go-build cache dir, and
// a test binary is named *.test. A plain temp-dir build is a real binary the
// user may keep, so only the go-build shape and the .test suffix count.
func isEphemeralBinary(path string) bool {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	if strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe") {
		return true
	}
	sep := string(os.PathSeparator)
	if strings.Contains(dir, sep+"go-build"+sep) || strings.HasSuffix(dir, sep+"go-build") {
		return true
	}
	return strings.HasPrefix(base, "go-build")
}

func patchInstalledPluginBinaryPaths(dstDir string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	binPath := resolveInstalledBinaryPath(home)
	if binPath == "" {
		return
	}

	mcpPath := filepath.Join(dstDir, "mcp_config.json")
	if raw, err := os.ReadFile(mcpPath); err == nil {
		var doc map[string]any
		if json.Unmarshal(raw, &doc) == nil {
			if servers, ok := doc["mcpServers"].(map[string]any); ok {
				if srv, ok := servers["agy-byom-telemetry"].(map[string]any); ok {
					srv["command"] = binPath
					if out, err := json.MarshalIndent(doc, "", "  "); err == nil {
						_ = os.WriteFile(mcpPath, append(out, '\n'), 0o644)
					}
				}
			}
		}
	}

	// hooks.json is intentionally no longer shipped (IDE LS 2.5.x panics on
	// SessionStart injectSteps payloads). Nothing to patch here.
}

func copyDir(src, dst string) error {
	return syncPluginFiles(os.DirFS(src), dst)
}

// extractEmbeddedPlugin writes the plugin copy embedded in this binary
// (internal/plugin/dist) to dstDir, so release-binary users get the full
// BYOM Studio plugin without cloning the repository.
func extractEmbeddedPlugin(dstDir string) error {
	assets, err := fs.Sub(byomplugin.Assets, "dist")
	if err != nil {
		return err
	}
	if info, err := fs.Stat(assets, "plugin.json"); err != nil || info.IsDir() {
		return errors.New("embedded plugin.json not found")
	}
	return syncPluginFiles(assets, dstDir)
}

// syncPluginFiles leaves the existing directory in place: a running Windows
// sidecar can hold it open, making RemoveAll destructive before it fails.
func syncPluginFiles(source fs.FS, dstDir string) error {
	type pluginFile struct {
		name string
		data []byte
	}
	expected := map[string]bool{}
	var dirs []string
	var files []pluginFile
	if err := fs.WalkDir(source, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "hooks.json" || path == "sidecars/byom_studio/src" {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		expected[filepath.FromSlash(path)] = true
		if entry.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		data, err := fs.ReadFile(source, path)
		if err != nil {
			return err
		}
		files = append(files, pluginFile{name: path, data: data})
		return nil
	}); err != nil {
		return err
	}

	// Do not follow pre-existing links from the destination into unrelated files.
	for rel := range expected {
		target := filepath.Join(dstDir, rel)
		info, err := os.Lstat(target)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("plugin destination contains a symbolic link: %s", target)
		}
	}
	for _, path := range dirs {
		if err := os.MkdirAll(filepath.Join(dstDir, filepath.FromSlash(path)), 0o755); err != nil {
			return err
		}
	}
	type priorFile struct {
		path   string
		data   []byte
		mode   fs.FileMode
		exists bool
	}
	prior := make([]priorFile, 0, len(files))
	for _, file := range files {
		path := filepath.Join(dstDir, filepath.FromSlash(file.name))
		previous := priorFile{path: path}
		info, err := os.Lstat(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("plugin destination is not a regular file: %s", path)
			}
			previous.exists = true
			previous.mode = info.Mode().Perm()
			previous.data, err = os.ReadFile(path)
			if err != nil {
				return err
			}
		}
		prior = append(prior, previous)
	}
	for i, file := range files {
		if err := os.WriteFile(prior[i].path, file.data, 0o644); err != nil {
			writeErr := fmt.Errorf("write plugin file %s: %w", prior[i].path, err)
			for j := i; j >= 0; j-- {
				old := prior[j]
				if !old.exists {
					if removeErr := os.Remove(old.path); removeErr != nil && !os.IsNotExist(removeErr) {
						writeErr = errors.Join(writeErr, fmt.Errorf("remove new plugin file %s: %w", old.path, removeErr))
					}
					continue
				}
				current, readErr := os.ReadFile(old.path)
				if readErr == nil && bytes.Equal(current, old.data) {
					continue
				}
				if restoreErr := os.WriteFile(old.path, old.data, old.mode); restoreErr != nil {
					writeErr = errors.Join(writeErr, fmt.Errorf("restore plugin file %s: %w", old.path, restoreErr))
				} else if modeErr := os.Chmod(old.path, old.mode); modeErr != nil {
					writeErr = errors.Join(writeErr, fmt.Errorf("restore plugin file mode %s: %w", old.path, modeErr))
				}
			}
			return writeErr
		}
	}

	// Stale entries are removed only after all replacement files are written.
	var staleFiles, staleDirs []string
	if err := filepath.WalkDir(dstDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dstDir, path)
		if err != nil {
			return err
		}
		if !expected[rel] {
			if entry.IsDir() {
				staleDirs = append(staleDirs, path)
			} else {
				staleFiles = append(staleFiles, path)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, path := range staleFiles {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	for i := len(staleDirs) - 1; i >= 0; i-- {
		if err := os.Remove(staleDirs[i]); err != nil {
			// Windows may still hold an otherwise empty stale directory open.
			if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(32)) {
				if entries, readErr := os.ReadDir(staleDirs[i]); readErr == nil && len(entries) == 0 {
					continue
				}
			}
			return err
		}
	}
	return nil
}

func cmdMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Path to config.json vault")
	_ = fs.Parse(args)

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		return err
	}
	return antigravity.RunMCPServer(antigravity.EndpointBase(store.Get()))
}

func cmdHook(args []string) error {
	if len(args) == 0 {
		fmt.Println("{}")
		return nil
	}
	switch args[0] {
	case "session-start":
		store, err := config.NewStore("")
		if err != nil {
			fmt.Println("{}")
			return nil
		}
		antigravity.RunSessionStartHook(antigravity.EndpointBase(store.Get()))
	case "pre-tool-use":
		antigravity.RunPreToolUseHook()
	default:
		fmt.Println("{}")
	}
	return nil
}

// pushUnlockToRunningGateway applies the unlock flag to a running gateway so it
// takes effect without a service restart (CLI and gateway are separate processes
// sharing the vault). It round-trips the gateway's own config (masked secrets are
// preserved by UpdateFromAPI) with only the flag flipped. Errors are returned so
// callers can distinguish a live update from a setting saved only to the local vault.
func pushUnlockToRunningGateway(cfg config.Config, unlock bool) error {
	return pushAntigravityToRunningGateway(cfg, func(a *config.AntigravityConfig) {
		a.UnlockOrchestrator = unlock
	})
}

// pushAntigravityToRunningGateway round-trips the running gateway's config with
// mutate applied to its antigravity section (see pushUnlockToRunningGateway).
func pushAntigravityToRunningGateway(cfg config.Config, mutate func(*config.AntigravityConfig)) error {
	base := antigravity.EndpointBase(cfg)
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(base + "/api/v1/config")
	if err != nil {
		return fmt.Errorf("read running gateway config: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return gatewayConfigHTTPError("GET", resp)
	}

	var wrap struct {
		Config *config.Config `json:"config"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&wrap); err != nil {
		return fmt.Errorf("decode running gateway config: %w", err)
	}
	if wrap.Config == nil || wrap.Config.SchemaVersion == 0 || wrap.Config.Server.Host == "" || wrap.Config.Server.Port == 0 {
		return fmt.Errorf("GET /api/v1/config returned an incomplete config object")
	}
	mutate(&wrap.Config.Antigravity)
	body, err := json.Marshal(wrap.Config)
	if err != nil {
		return fmt.Errorf("encode updated gateway config: %w", err)
	}
	req, err := http.NewRequest(http.MethodPost, base+"/api/v1/config", strings.NewReader(string(body)))
	if err != nil {
		return fmt.Errorf("create gateway config update: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	r2, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("update running gateway config: %w", err)
	}
	defer r2.Body.Close()
	if r2.StatusCode < http.StatusOK || r2.StatusCode >= http.StatusMultipleChoices {
		return gatewayConfigHTTPError("POST", r2)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(r2.Body, 1<<20))
	return nil
}

func gatewayConfigHTTPError(method string, resp *http.Response) error {
	var payload struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&payload)
	detail := strings.Join(strings.Fields(payload.Error), " ")
	if runes := []rune(detail); len(runes) > 256 {
		detail = string(runes[:256])
	}
	if detail == "" {
		return fmt.Errorf("%s /api/v1/config returned HTTP %d", method, resp.StatusCode)
	}
	return fmt.Errorf("%s /api/v1/config returned HTTP %d: %s", method, resp.StatusCode, detail)
}
