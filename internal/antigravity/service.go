package antigravity

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"agy-byom/internal/config"
	"agy-byom/internal/termux"
)

// launchAgentLabel is the LaunchAgent label used by agy-byom.
const launchAgentLabel = "io.agy.byom"

const (
	// windowsRunKeyPath is the per-user Windows autostart registry key.
	windowsRunKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	// windowsRunValueName is the Run registry value name for agy-byom.
	windowsRunValueName = "agy-byom"
)

// ShutdownEventName returns the per-process Named Win32 Event used to request
// a graceful shutdown of an agy-byom serve or supervisor process on Windows.
func ShutdownEventName(pid int) string {
	return fmt.Sprintf(`Local\agy-byom-shutdown-%d`, pid)
}

// WindowsGatewayLogPath returns the log file used by `serve --supervise` when
// running headless on Windows.
func WindowsGatewayLogPath() string {
	appData := strings.TrimSpace(os.Getenv("APPDATA"))
	if appData == "" {
		if cfgDir, err := os.UserConfigDir(); err == nil {
			appData = cfgDir
		}
	}
	if appData == "" {
		return ""
	}
	return filepath.Join(appData, "agy-byom", "logs", "gateway.log")
}

func legacyWindowsStartupVBSPath() string {
	appData := strings.TrimSpace(os.Getenv("APPDATA"))
	if appData == "" {
		return ""
	}
	return filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "agy-byom.vbs")
}

func removeLegacyWindowsStartupVBS() {
	vbsPath := legacyWindowsStartupVBSPath()
	if vbsPath == "" {
		return
	}
	_ = os.Remove(vbsPath)
}

func hasLegacyWindowsStartupVBS() bool {
	vbsPath := legacyWindowsStartupVBSPath()
	if vbsPath == "" {
		return false
	}
	_, err := os.Stat(vbsPath)
	return err == nil
}

// MigrateLegacyAutostart moves a Windows autostart made by v1.5.13 and earlier
// (Startup\agy-byom.vbs) to the HKCU Run key, pointing at binaryPath. It starts
// nothing; RestartService does that. Without the .vbs, or with a Run value
// already present, it changes nothing.
func MigrateLegacyAutostart(binaryPath string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	return migrateLegacyWindowsStartup(binaryPath)
}

func migrateLegacyWindowsStartup(binaryPath string) error {
	if !hasLegacyWindowsStartupVBS() {
		return nil
	}
	current, err := readWindowsRunKey()
	if err != nil || strings.TrimSpace(current) != "" {
		return err
	}
	absBin, err := filepath.Abs(binaryPath)
	if err != nil {
		return err
	}
	cmdLine, _, err := buildWindowsRunCommand(absBin)
	if err != nil {
		return err
	}
	if err := writeWindowsRunKey(cmdLine); err != nil {
		return fmt.Errorf("write HKCU\\%s\\%s: %w", windowsRunKeyPath, windowsRunValueName, err)
	}
	removeLegacyWindowsStartupVBS()
	return nil
}

// Test seams for Windows autostart and process management.
var (
	writeWindowsRunKey        = writeWindowsRunKeyPlatform
	readWindowsRunKey         = readWindowsRunKeyPlatform
	deleteWindowsRunKey       = deleteWindowsRunKeyPlatform
	stopWindowsServeProcesses = stopWindowsServeProcessesPlatform
	startHiddenServiceCmd     = startHiddenServiceCmdPlatform
)

// serviceOS is the OS whose service manager applies. Termux has none, although
// it may run a linux build.
func serviceOS() string {
	if termux.Active() {
		return "termux"
	}
	return runtime.GOOS
}

// InstallService installs agy-byom as a user-level background daemon for the
// current OS (Linux systemd --user, macOS LaunchAgent, Windows HKCU Run key).
func InstallService(binaryPath string) (string, error) {
	if binaryPath == "" {
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		binaryPath = exe
	}
	absBin, err := filepath.Abs(binaryPath)
	if err != nil {
		return "", err
	}

	switch serviceOS() {
	case "termux":
		return "No background service on Termux (it has no systemd): run `agy-byom serve` in its own session", nil
	case "linux":
		return installSystemdUser(absBin)
	case "darwin":
		return installLaunchAgent(absBin)
	case "windows":
		return installWindowsStartup(absBin)
	default:
		return "", fmt.Errorf("unsupported OS %q for automatic service installation", runtime.GOOS)
	}
}

func UninstallService() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch serviceOS() {
	case "termux":
		return "No background service on Termux: stop a running `agy-byom serve` yourself", nil
	case "linux":
		unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
		return uninstallSystemdUser(unitPath)
	case "darwin":
		return uninstallLaunchAgent(filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist"))
	case "windows":
		return uninstallWindowsStartup()
	default:
		return "", fmt.Errorf("unsupported OS %q", runtime.GOOS)
	}
}

var runServiceCmd = func(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

var startServiceCmd = func(name string, args ...string) error {
	return exec.Command(name, args...).Start()
}

// ServiceInstalled reports whether an agy-byom user-level background service
// is configured for the current OS.
func ServiceInstalled() bool {
	return serviceInstalledForOS(serviceOS())
}

func serviceInstalledForOS(goos string) bool {
	switch goos {
	case "linux":
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		_, err = os.Stat(filepath.Join(home, ".config", "systemd", "user", "agy-byom.service"))
		return err == nil
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		_, err = os.Stat(filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist"))
		return err == nil
	case "windows":
		val, err := readWindowsRunKey()
		if err == nil && strings.TrimSpace(val) != "" {
			return true
		}
		return hasLegacyWindowsStartupVBS()
	default:
		return false
	}
}

// RestartService restarts an installed agy-byom user-level background service
// for the current OS. When no service is installed, it returns (false, nil).
func RestartService() (bool, error) {
	return restartServiceForOS(serviceOS())
}

func restartServiceForOS(goos string) (bool, error) {
	switch goos {
	case "linux":
		return restartSystemdUser()
	case "darwin":
		return restartLaunchAgent()
	case "windows":
		return restartWindowsStartup()
	default:
		return false, nil
	}
}

func restartSystemdUser() (bool, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}
	unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
	if _, err := os.Stat(unitPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if out, err := runServiceCmd("systemctl", "--user", "restart", "agy-byom.service"); err != nil {
		if detail := formatServiceCmdOutput(out); detail != "" {
			return false, fmt.Errorf("systemctl --user restart agy-byom.service failed (%w: %s)", err, detail)
		}
		return false, fmt.Errorf("systemctl --user restart agy-byom.service failed: %w", err)
	}
	return true, nil
}

func restartLaunchAgent() (bool, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}
	plistPath := filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist")
	if _, err := os.Stat(plistPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	uid := strconv.Itoa(os.Getuid())
	label := launchAgentLabelFromPlist(plistPath)
	target := "gui/" + uid + "/" + label
	kickOut, kickErr := runServiceCmd("launchctl", "kickstart", "-k", target)
	if kickErr == nil {
		return true, nil
	}

	_, _ = runServiceCmd("launchctl", "bootout", "gui/"+uid, plistPath)
	bootOut, bootErr := runServiceCmd("launchctl", "bootstrap", "gui/"+uid, plistPath)
	if bootErr == nil {
		return true, nil
	}

	_, _ = runServiceCmd("launchctl", "unload", plistPath)
	loadOut, loadErr := runServiceCmd("launchctl", "load", plistPath)
	if loadErr == nil {
		return true, nil
	}

	return false, fmt.Errorf(
		"restart LaunchAgent %s failed (kickstart: %v: %s; bootstrap: %v: %s; load: %w: %s)",
		label,
		kickErr, formatServiceCmdOutput(kickOut),
		bootErr, formatServiceCmdOutput(bootOut),
		loadErr, formatServiceCmdOutput(loadOut),
	)
}

var waitForWindowsGateway = waitForWindowsGatewayReady

func init() {
	if testing.Testing() {
		waitForWindowsGateway = func() {}
	}
}

func waitForWindowsGatewayReady() {
	cfg := config.DefaultConfig()
	if store, err := config.NewStore(""); err == nil {
		cfg = store.Get()
	}
	base := EndpointBase(cfg)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if gatewayAnswers(base) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func restartWindowsStartup() (bool, error) {
	cmdLine, err := readWindowsRunKey()
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(cmdLine) == "" {
		return false, nil
	}
	parts := splitWindowsCommandLine(cmdLine)
	if len(parts) == 0 {
		return false, fmt.Errorf("invalid Windows Run key command line: %q", cmdLine)
	}
	// Gracefully stop any running `serve` / `serve --supervise` gateway (never
	// `agy-byom mcp`) so the new instance can bind the gateway port.
	if err := stopWindowsServeProcesses(os.Getpid()); err != nil {
		return false, fmt.Errorf("stop existing Windows gateway: %w", err)
	}
	if err := startHiddenServiceCmd(parts[0], parts[1:]...); err != nil {
		return false, fmt.Errorf("relaunch Windows gateway (%s): %w", parts[0], err)
	}
	waitForWindowsGateway()
	return true, nil
}

// systemdConfigDirLine renders the Environment= line that pins the gateway's
// configuration directory inside the unit file.
//
// A systemd --user manager does not inherit AGY_BYOM_CONFIG_DIR exported in
// an interactive shell, so without this line the background gateway would
// read a different vault than the CLI the user just configured.
func systemdConfigDirLine() (string, error) {
	dir, err := config.DefaultConfigDir()
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	value, err := systemdEnvValue(abs)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Environment=\"AGY_BYOM_CONFIG_DIR=%s\"\n", value), nil
}

// systemdEnvValue escapes a value for a systemd Environment= assignment:
// backslashes and double quotes are escaped, and a percent sign is doubled
// because systemd expands % specifiers there. A value containing a newline
// or a NUL byte could inject further directives, so it is rejected.
func systemdEnvValue(s string) (string, error) {
	if strings.ContainsAny(s, "\x00\r\n") {
		return "", fmt.Errorf("configuration directory %q contains a character that cannot be written to a systemd unit", s)
	}
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`)
	return replacer.Replace(s), nil
}

// systemdUnitState is the subset of `systemctl show` output that decides
// whether the unit can be deleted safely.
type systemdUnitState struct {
	ActiveState   string
	UnitFileState string
	LoadState     string
}

// readSystemdUnitState asks systemd about the unit.
//
// "LoadState=not-found" is the only answer that survives a non-zero exit
// code: it may come with extra properties, so it is matched on the parsed
// state and not on the raw text. Every other error (no user bus, an
// unreachable systemd) and every answer that is malformed or contradictory
// leaves the state UNKNOWN, and the caller must not act on it.
func readSystemdUnitState() (systemdUnitState, error) {
	out, err := runServiceCmd("systemctl", "--user", "show", "agy-byom.service", "--property=ActiveState,UnitFileState,LoadState")
	if err != nil {
		st, parseErr := parseSystemdUnitState(string(out))
		if parseErr == nil && st.LoadState == "not-found" {
			// "I do not know this unit" is the only answer that survives a
			// non-zero exit code. It may come with extra properties, so it
			// is matched on the parsed state and not on the raw text.
			return st, nil
		}
		return systemdUnitState{}, fmt.Errorf("systemctl --user show agy-byom.service failed (%w: %s)", err, formatServiceCmdOutput(out))
	}
	st, parseErr := parseSystemdUnitState(string(out))
	if parseErr != nil {
		return st, fmt.Errorf("cannot trust the answer of \"systemctl --user show agy-byom.service\": %w", parseErr)
	}
	return st, nil
}

// parseSystemdUnitState extracts the unit properties from `systemctl show`
// output.
//
// An answer that is malformed or contradicts itself is refused: a property
// that appears twice with two different values, or an active unit that
// systemd does not know, cannot be used to decide that the unit file may be
// deleted.
func parseSystemdUnitState(out string) (systemdUnitState, error) {
	var st systemdUnitState
	seen := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		key, value, ok := strings.Cut(trimmed, "=")
		if !ok {
			return st, fmt.Errorf("unexpected line %q in the output of \"systemctl --user show\"", trimmed)
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "ActiveState", "UnitFileState", "LoadState":
		default:
			// A property nobody asked for.
			continue
		}
		if strings.Contains(value, "=") {
			return st, fmt.Errorf("\"systemctl --user show\" reported the malformed property %q", trimmed)
		}
		if previous, repeated := seen[key]; repeated && previous != value {
			return st, fmt.Errorf("\"systemctl --user show\" reported %s=%q and %s=%q", key, previous, key, value)
		}
		seen[key] = value
		switch key {
		case "ActiveState":
			st.ActiveState = value
		case "UnitFileState":
			st.UnitFileState = value
		case "LoadState":
			st.LoadState = value
		}
	}
	switch st.ActiveState {
	case "active", "activating", "reloading", "deactivating":
		if st.LoadState == "not-found" {
			return st, fmt.Errorf("\"systemctl --user show\" reported an active unit that systemd does not know (ActiveState=%q, LoadState=%q)", st.ActiveState, st.LoadState)
		}
	}
	return st, nil
}

// uninstallSystemdUser stops and removes the systemd --user unit.
//
// The unit file is only deleted once systemd CONFIRMS that the unit is
// stopped and no longer enabled. When the state cannot be confirmed (no user
// bus, an unreachable systemd), the unit file is kept and an actionable
// error is returned, because deleting it there would orphan a gateway that
// keeps running.
func uninstallSystemdUser(unitPath string) (string, error) {
	unitPresent, err := systemdUnitFilePresent(unitPath)
	if err != nil {
		return "", err
	}
	kept := unitFileNote(unitPath, unitPresent)

	var disableOut []byte
	var disableErr error
	if unitPresent {
		disableOut, disableErr = runServiceCmd("systemctl", "--user", "disable", "--now", "agy-byom.service")
		if disableErr != nil {
			return "", fmt.Errorf("could not stop the systemd --user unit (disable: %w: %s); %s; run \"systemctl --user disable --now agy-byom.service\" manually, then retry",
				disableErr, formatServiceCmdOutput(disableOut), kept)
		}
	}

	state, showErr := readSystemdUnitState()
	if showErr != nil {
		return "", fmt.Errorf("could not confirm that the systemd --user unit was stopped (%w); %s; run \"systemctl --user disable --now agy-byom.service\" manually, then retry", showErr, kept)
	}
	if state.LoadState == "not-found" {
		if unitPresent {
			return "", fmt.Errorf("systemd does not know the unit %s although its file exists (disable: %s); kept the unit file at %s; run \"systemctl --user daemon-reload\", then retry",
				unitPath, formatServiceCmdOutput(disableOut), unitPath)
		}
		// systemd knows no such unit and its file is gone: nothing can be
		// left running. The answer must still PROVE that the unit is not
		// active - a missing state is no proof - and a unit file state that
		// says "enabled" would contradict the missing file.
		switch state.ActiveState {
		case "inactive", "failed":
		default:
			return "", fmt.Errorf("systemd reports no unit at %s but its state is %q/%q; check \"systemctl --user status agy-byom.service\", then retry",
				unitPath, state.ActiveState, state.UnitFileState)
		}
		switch state.UnitFileState {
		case "", "disabled":
			// An empty unit file state is systemd's way of saying that
			// there is no unit file at all - that matches the missing file
			// on disk.
		default:
			return "", fmt.Errorf("systemd reports no unit at %s but its state is %q/%q; check \"systemctl --user status agy-byom.service\", then retry",
				unitPath, state.ActiveState, state.UnitFileState)
		}
		return "No systemd --user unit was installed (nothing to remove): " + unitPath, nil
	}
	if !unitPresent {
		return "", fmt.Errorf("systemd still has a unit loaded for %s although its file is gone (ActiveState=%q); stop it with \"systemctl --user disable --now agy-byom.service\", then retry",
			unitPath, state.ActiveState)
	}
	if state.LoadState != "loaded" {
		return "", fmt.Errorf("the systemd --user unit is in an unknown state (LoadState=%q, disable: %s); %s; check \"systemctl --user status agy-byom.service\", then retry",
			state.LoadState, formatServiceCmdOutput(disableOut), kept)
	}

	switch state.ActiveState {
	case "inactive", "failed":
	case "active", "activating", "reloading", "deactivating":
		return "", fmt.Errorf("the systemd --user unit is still %s (disable: %s); %s; stop it with \"systemctl --user disable --now agy-byom.service\", then retry",
			state.ActiveState, formatServiceCmdOutput(disableOut), kept)
	default:
		return "", fmt.Errorf("the systemd --user unit is in an unknown state %q (disable: %s); %s; check \"systemctl --user status agy-byom.service\", then retry",
			state.ActiveState, formatServiceCmdOutput(disableOut), kept)
	}
	switch state.UnitFileState {
	case "disabled":
	case "enabled", "enabled-runtime", "static", "linked", "linked-runtime", "alias", "generated", "transient":
		return "", fmt.Errorf("the systemd --user unit is still %s (disable: %s); %s; run \"systemctl --user disable agy-byom.service\", then retry",
			state.UnitFileState, formatServiceCmdOutput(disableOut), kept)
	default:
		return "", fmt.Errorf("could not confirm that the systemd --user unit is disabled (UnitFileState=%q, disable: %s); %s; check \"systemctl --user is-enabled agy-byom.service\", then retry",
			state.UnitFileState, formatServiceCmdOutput(disableOut), kept)
	}

	if unitPresent {
		if err := os.Remove(unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("the systemd --user unit was stopped, but removing %s failed: %w", unitPath, err)
		}
	}
	if out, err := runServiceCmd("systemctl", "--user", "daemon-reload"); err != nil {
		return "", fmt.Errorf("removed %s, but \"systemctl --user daemon-reload\" failed (%w: %s); run it manually so systemd forgets the unit", unitPath, err, formatServiceCmdOutput(out))
	}
	return "Removed systemd --user unit: " + unitPath, nil
}

// systemdUnitFilePresent reports whether the unit file exists. A path that
// cannot be inspected is an error: the caller must not delete what it cannot
// see. Only a regular file is a unit file: a directory, a symbolic link, a
// device or a socket at that path is refused instead of being removed.
func systemdUnitFilePresent(unitPath string) (bool, error) {
	info, err := os.Lstat(unitPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("could not inspect %s: %w", unitPath, err)
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s is %s, not a regular systemd unit file; refusing to remove it", unitPath, describeFileKind(info.Mode()))
	}
	return true, nil
}

// describeFileKind names the kind of a file that is not a regular one, so
// the error tells the user what is in the way.
func describeFileKind(mode os.FileMode) string {
	switch {
	case mode.IsDir():
		return "a directory"
	case mode&os.ModeSymlink != 0:
		return "a symbolic link"
	case mode&os.ModeSocket != 0:
		return "a socket"
	case mode&os.ModeDevice != 0:
		return "a device"
	case mode&os.ModeNamedPipe != 0:
		return "a named pipe"
	case mode&os.ModeIrregular != 0:
		return "an irregular file"
	default:
		return "not a regular file"
	}
}

// unitFileNote describes what happened to the unit file. A file that was
// never there must not be reported as "kept".
func unitFileNote(unitPath string, unitPresent bool) string {
	if unitPresent {
		return "kept the unit file at " + unitPath
	}
	return "there is no unit file at " + unitPath
}

// isWindowsServeCommandLine reports whether cmdLine invokes the `serve`
// subcommand (including `serve --supervise`). Other subcommands such as
// `agy-byom mcp` are never matched.
func isWindowsServeCommandLine(cmdLine string) bool {
	parts := splitWindowsCommandLine(cmdLine)
	return len(parts) >= 2 && parts[1] == "serve"
}

// splitWindowsCommandLine splits a Windows command line into arguments,
// respecting double-quoted tokens (including paths with spaces) without
// treating backslashes as general escape characters except before quotes.
func splitWindowsCommandLine(s string) []string {
	var args []string
	var cur strings.Builder
	inQuote := false
	inToken := false
	n := len(s)
	for i := 0; i < n; i++ {
		c := s[i]
		if c == '\\' {
			backslashes := 0
			for i < n && s[i] == '\\' {
				backslashes++
				i++
			}
			if i < n && s[i] == '"' {
				for j := 0; j < backslashes/2; j++ {
					cur.WriteByte('\\')
				}
				if backslashes%2 == 1 {
					cur.WriteByte('"')
				} else {
					inQuote = !inQuote
				}
				inToken = true
			} else {
				for j := 0; j < backslashes; j++ {
					cur.WriteByte('\\')
				}
				inToken = true
				i--
			}
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			inToken = true
			continue
		}
		if !inQuote && (c == ' ' || c == '\t' || c == '\r' || c == '\n') {
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
			continue
		}
		cur.WriteByte(c)
		inToken = true
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}

// buildWindowsRunCommand constructs the HKCU\...\Run command line and exec
// arguments for `agy-byom serve --supervise`, pinning --config when
// AGY_BYOM_CONFIG_DIR is set.
func buildWindowsRunCommand(absBin string) (cmdLine string, args []string, err error) {
	if strings.ContainsAny(absBin, "\x00\r\n") {
		return "", nil, fmt.Errorf("binary path %q contains invalid control characters", absBin)
	}
	args = []string{"serve", "--supervise"}
	var b strings.Builder
	b.WriteByte('"')
	b.WriteString(strings.ReplaceAll(absBin, `"`, `\"`))
	b.WriteString(`" serve --supervise`)

	if envDir := strings.TrimSpace(os.Getenv("AGY_BYOM_CONFIG_DIR")); envDir != "" {
		absDir, absErr := filepath.Abs(envDir)
		if absErr != nil {
			return "", nil, absErr
		}
		if strings.ContainsAny(absDir, "\x00\r\n") {
			return "", nil, fmt.Errorf("configuration directory %q contains invalid control characters", absDir)
		}
		cfgPath := filepath.Join(absDir, "config.json")
		args = append(args, "--config", cfgPath)
		b.WriteString(` --config "`)
		b.WriteString(strings.ReplaceAll(cfgPath, `"`, `\"`))
		b.WriteByte('"')
	}
	return b.String(), args, nil
}

func uninstallWindowsStartup() (string, error) {
	removeLegacyWindowsStartupVBS()
	if err := deleteWindowsRunKey(); err != nil {
		return "", fmt.Errorf("remove HKCU\\%s\\%s: %w", windowsRunKeyPath, windowsRunValueName, err)
	}
	if err := stopWindowsServeProcesses(os.Getpid()); err != nil {
		return "", fmt.Errorf("removed HKCU\\%s\\%s, but failed to stop running gateway: %w", windowsRunKeyPath, windowsRunValueName, err)
	}
	return fmt.Sprintf("Removed Windows autostart entry HKCU\\%s\\%s and stopped gateway", windowsRunKeyPath, windowsRunValueName), nil
}

func formatServiceCmdOutput(out []byte) string {
	return strings.Join(strings.Fields(strings.TrimSpace(string(out))), " ")
}

func wrapServiceCmdErr(unitKind, path, cmdDesc string, out []byte, err error, hint string) error {
	if detail := formatServiceCmdOutput(out); detail != "" {
		return fmt.Errorf("wrote %s at %s, but %q failed (%w: %s); %s", unitKind, path, cmdDesc, err, detail, hint)
	}
	return fmt.Errorf("wrote %s at %s, but %q failed (%w); %s", unitKind, path, cmdDesc, err, hint)
}

func installSystemdUser(absBin string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		return "", err
	}
	envLine, err := systemdConfigDirLine()
	if err != nil {
		return "", err
	}
	quotedBin, err := quoteSystemdExecStart(absBin)
	if err != nil {
		return "", err
	}
	unitPath := filepath.Join(unitDir, "agy-byom.service")
	content := fmt.Sprintf(`[Unit]
Description=Antigravity BYOM Local Gateway (agy-byom)
After=network-online.target

[Service]
Type=simple
%sExecStart=%s serve
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=default.target
`, envLine, quotedBin)
	if err := os.WriteFile(unitPath, []byte(content), 0o644); err != nil {
		return "", err
	}
	if out, err := runServiceCmd("systemctl", "--user", "daemon-reload"); err != nil {
		return "", wrapServiceCmdErr(
			"systemd user unit",
			unitPath,
			"systemctl --user daemon-reload",
			out,
			err,
			`ensure a systemd --user session is active or start the gateway manually with "agy-byom serve"`,
		)
	}
	if out, err := runServiceCmd("systemctl", "--user", "enable", "agy-byom.service"); err != nil {
		return "", wrapServiceCmdErr(
			"systemd user unit",
			unitPath,
			"systemctl --user enable agy-byom.service",
			out,
			err,
			`check "systemctl --user status agy-byom.service" or start the gateway manually with "agy-byom serve"`,
		)
	}
	if out, err := runServiceCmd("systemctl", "--user", "restart", "agy-byom.service"); err != nil {
		return "", wrapServiceCmdErr(
			"systemd user unit",
			unitPath,
			"systemctl --user restart agy-byom.service",
			out,
			err,
			`check "systemctl --user status agy-byom.service" and "journalctl --user -u agy-byom.service", or start the gateway manually with "agy-byom serve"`,
		)
	}
	return fmt.Sprintf("Installed and enabled systemd user service at %s", unitPath), nil
}

func installLaunchAgent(absBin string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	logDir := filepath.Join(home, "Library", "Logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return "", err
	}
	logPath := filepath.Join(logDir, "agy-byom.log")
	plistPath := filepath.Join(dir, "io.agy.byom.plist")
	content := buildLaunchAgentPlist(absBin, logPath)
	// Atomic replace so a crash mid-write can never leave a truncated plist
	// that launchd silently refuses to load at next login.
	if err := writeFileAtomicPreserveMode(plistPath, []byte(content), 0o644); err != nil {
		return "", err
	}
	uid := strconv.Itoa(os.Getuid())
	// Best-effort teardown of any previously loaded agent before bootstrapping.
	_, _ = runServiceCmd("launchctl", "bootout", "gui/"+uid, plistPath)
	_, _ = runServiceCmd("launchctl", "unload", plistPath)
	if bootOut, bootErr := runServiceCmd("launchctl", "bootstrap", "gui/"+uid, plistPath); bootErr != nil {
		if loadOut, loadErr := runServiceCmd("launchctl", "load", plistPath); loadErr != nil {
			bootDesc := bootErr.Error()
			if d := formatServiceCmdOutput(bootOut); d != "" {
				bootDesc = fmt.Sprintf("%v: %s", bootErr, d)
			}
			if d := formatServiceCmdOutput(loadOut); d != "" {
				return "", fmt.Errorf(
					"wrote LaunchAgent plist at %s (logs: %s), but launchctl failed (bootstrap: %s; load fallback: %w: %s); run \"launchctl bootstrap gui/%s %s\" from a logged-in macOS GUI session or start the gateway manually with \"agy-byom serve\"",
					plistPath, logPath, bootDesc, loadErr, d, uid, plistPath,
				)
			}
			return "", fmt.Errorf(
				"wrote LaunchAgent plist at %s (logs: %s), but launchctl failed (bootstrap: %s; load fallback: %w); run \"launchctl bootstrap gui/%s %s\" from a logged-in macOS GUI session or start the gateway manually with \"agy-byom serve\"",
				plistPath, logPath, bootDesc, loadErr, uid, plistPath,
			)
		}
	}
	return fmt.Sprintf("Installed and loaded LaunchAgent at %s (logs: %s)", plistPath, logPath), nil
}

func buildLaunchAgentPlist(absBin, logPath string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>io.agy.byom</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>serve</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, xmlEscape(absBin), xmlEscape(logPath), xmlEscape(logPath))
}

func installWindowsStartup(absBin string) (string, error) {
	cmdLine, args, err := buildWindowsRunCommand(absBin)
	if err != nil {
		return "", err
	}
	if err := writeWindowsRunKey(cmdLine); err != nil {
		return "", fmt.Errorf("write HKCU\\%s\\%s: %w", windowsRunKeyPath, windowsRunValueName, err)
	}
	removeLegacyWindowsStartupVBS()
	// Stop any existing serve / serve --supervise process before launching the
	// new supervised instance so the port is free.
	if err := stopWindowsServeProcesses(os.Getpid()); err != nil {
		return "", fmt.Errorf("registered autostart at HKCU\\%s\\%s, but failed to stop existing gateway: %w", windowsRunKeyPath, windowsRunValueName, err)
	}
	if err := startHiddenServiceCmd(absBin, args...); err != nil {
		return "", fmt.Errorf("registered autostart at HKCU\\%s\\%s, but failed to start gateway: %w", windowsRunKeyPath, windowsRunValueName, err)
	}
	waitForWindowsGateway()
	return fmt.Sprintf("Installed and started Windows autostart entry HKCU\\%s\\%s (command: %s)", windowsRunKeyPath, windowsRunValueName, cmdLine), nil
}

func quoteSystemdArg(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + replacer.Replace(s) + `"`
}

// quoteSystemdExecStart quotes the binary path for the ExecStart= line and
// rejects values that could inject another directive into the unit file.
//
// The percent sign is doubled as well: systemd expands % specifiers in the
// command line, so a literal percent has to be written as %%.
func quoteSystemdExecStart(s string) (string, error) {
	if strings.ContainsAny(s, "\x00\r\n") {
		return "", fmt.Errorf("binary path %q contains a character that cannot be written to a systemd unit", s)
	}
	return quoteSystemdArg(strings.ReplaceAll(s, "%", "%%")), nil
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

// uninstallLaunchAgent boots the agent out of the GUI domain, removes the
// plist, and surfaces failures instead of reporting a removal that did not
// happen.
//
// The plist is only deleted once the unload is CONFIRMED: `launchctl print`
// must report the job as gone (exit code 113 / "Could not find service").
// Any other failure (no GUI domain because the command runs over SSH, a
// permission problem, launchd not reachable) leaves the plist in place and
// returns an actionable error, because deleting the plist in that situation
// would silently orphan a gateway that keeps running in the user's GUI
// session.
func uninstallLaunchAgent(plistPath string) (string, error) {
	uid := strconv.Itoa(os.Getuid())
	label := launchAgentLabelFromPlist(plistPath)
	bootOut, bootErr := runServiceCmd("launchctl", "bootout", "gui/"+uid, plistPath)
	loadOut, loadErr := runServiceCmd("launchctl", "unload", plistPath)
	printOut, printErr := runServiceCmd("launchctl", "print", "gui/"+uid+"/"+label)

	switch classifyLaunchctl(printOut, printErr) {
	case launchctlLoaded:
		return "", fmt.Errorf(
			"LaunchAgent %s is still loaded (bootout: %v: %s; unload: %v: %s); kept plist at %s; retry from a logged-in macOS GUI session or run \"launchctl bootout gui/%s/%s\" manually",
			label, bootErr, formatServiceCmdOutput(bootOut), loadErr, formatServiceCmdOutput(loadOut), plistPath, uid, label,
		)
	case launchctlUnknown:
		return "", fmt.Errorf(
			"could not verify that LaunchAgent %s is unloaded (launchctl print: %v: %s); kept plist at %s; run \"launchctl bootout gui/%s/%s\" from a logged-in macOS GUI session (an SSH or non-GUI session has no GUI domain), then retry",
			label, printErr, formatServiceCmdOutput(printOut), plistPath, uid, label,
		)
	}

	// `launchctl print` confirms the job is gone. If the teardown itself hit a
	// domain/permission problem the confirmation is not trustworthy (the GUI
	// domain may be unreachable while the job keeps running in the user's
	// session), so the plist is kept and the user is told how to unload it.
	if launchctlDomainUnreachable(bootOut) {
		return "", fmt.Errorf(
			"could not unload LaunchAgent %s (bootout: %v: %s; unload: %v: %s); kept plist at %s; run \"launchctl bootout gui/%s/%s\" from a logged-in macOS GUI session, then retry",
			label, bootErr, formatServiceCmdOutput(bootOut), loadErr, formatServiceCmdOutput(loadOut), plistPath, uid, label,
		)
	}

	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("LaunchAgent stopped, but removing %s failed: %w", plistPath, err)
	}
	return "Removed LaunchAgent: " + plistPath, nil
}

// launchAgentLabelFromPlist derives the launchd label from the plist file
// name ("io.agy.byom.plist" -> "io.agy.byom") so the teardown never talks
// about a different job than the plist it is removing.
func launchAgentLabelFromPlist(plistPath string) string {
	base := filepath.Base(plistPath)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// launchctlOutcome classifies the result of a launchctl invocation.
type launchctlOutcome int

const (
	// launchctlLoaded: the command succeeded and the job exists.
	launchctlLoaded launchctlOutcome = iota
	// launchctlGone: the job is confirmed absent (exit code 113 /
	// "Could not find service").
	launchctlGone
	// launchctlUnknown: the command failed for another reason (no GUI domain
	// over SSH, permission denied, launchd unreachable). The state of the
	// job is UNKNOWN and must not be reported as "gone".
	launchctlUnknown
)

// launchctlDomainErrors are markers of failures that leave the job state
// UNKNOWN: a missing GUI domain (SSH / non-GUI session), a permission
// problem, or launchd being unreachable. None of them prove that the job is
// gone, so they must never be treated as a successful unload.
var launchctlDomainErrors = []string{
	"operation not permitted",
	"not permitted",
	"permission denied",
	"bad request",
	"domain does not exist",
	"could not find domain",
	"could not bootstrap",
	"unable to bootstrap",
	"domain does not support",
	"failed to connect",
	"no such domain",
	"connection refused",
	"could not be contacted",
	"unable to contact",
}

// launchctlDomainUnreachable reports whether the launchctl output carries a
// domain/permission failure marker, i.e. the command could not talk to the
// user's GUI domain at all (typical over SSH) or was refused (permission /
// SIP). In that situation even a "job is gone" answer from `launchctl print`
// is not trustworthy, so the caller must not delete the plist.
func launchctlDomainUnreachable(out []byte) bool {
	text := strings.ToLower(formatServiceCmdOutput(out))
	for _, marker := range launchctlDomainErrors {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// classifyLaunchctl classifies a launchctl result as loaded, gone or unknown.
// Only exit code 113 and the "Could not find service" wording are treated as
// proof that the job does not exist; every other failure is "unknown" so
// callers never mistake an unreachable domain for an unloaded job.
func classifyLaunchctl(out []byte, err error) launchctlOutcome {
	if err == nil {
		return launchctlLoaded
	}
	text := strings.ToLower(formatServiceCmdOutput(out))
	for _, marker := range launchctlDomainErrors {
		if strings.Contains(text, marker) {
			return launchctlUnknown
		}
	}
	if launchctlExitCode(err) == 113 {
		return launchctlGone
	}
	if strings.Contains(text, "could not find service") ||
		strings.Contains(text, "could not find specified service") ||
		strings.Contains(text, "service not found") {
		return launchctlGone
	}
	return launchctlUnknown
}

// launchctlExitCode extracts the process exit code from an exec error.
// It returns -1 when the code cannot be determined.
func launchctlExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	// Fall back to the textual form ("exit status 113") used by test doubles
	// and by wrapped errors that lost the concrete type.
	msg := err.Error()
	idx := strings.LastIndex(msg, "exit status ")
	if idx < 0 {
		return -1
	}
	rest := strings.TrimSpace(msg[idx+len("exit status "):])
	if i := strings.IndexByte(rest, ' '); i >= 0 {
		rest = rest[:i]
	}
	code, convErr := strconv.Atoi(rest)
	if convErr != nil {
		return -1
	}
	return code
}

// LaunchAgentStatus is a read-only snapshot of the io.agy.byom LaunchAgent
// for `doctor`. It never loads, unloads, or otherwise mutates launchd state.
type LaunchAgentStatus struct {
	PlistPath    string `json:"plistPath"`
	PlistExists  bool   `json:"plistExists"`
	PlistValid   bool   `json:"plistValid"`
	PlistError   string `json:"plistError,omitempty"`
	Loaded       bool   `json:"loaded"`
	State        string `json:"state,omitempty"`
	PID          int    `json:"pid,omitempty"`
	Runs         int    `json:"runs,omitempty"`
	LastExitCode int    `json:"lastExitCode"`
	// HasLastExit is false when the job has never exited (launchctl prints
	// "last exit code = (never exited)"). LastExitCode is then meaningless
	// and must not be reported as 0.
	HasLastExit  bool   `json:"hasLastExit"`
	KeepAlive    bool   `json:"keepAlive"`
	RunAtLoad    bool   `json:"runAtLoad"`
	LogPath      string `json:"logPath,omitempty"`
	LogSizeBytes int64  `json:"logSizeBytes,omitempty"`
	PrintError   string `json:"printError,omitempty"`
	Note         string `json:"note,omitempty"`
}

// GetLaunchAgentStatus inspects the on-disk plist and `launchctl print`
// output. plutil is used for linting when available; otherwise the check is
// skipped (PlistValid stays false with an explanatory PlistError) so the
// function also behaves sanely on non-macOS hosts and minimal systems.
func GetLaunchAgentStatus() LaunchAgentStatus {
	home, err := os.UserHomeDir()
	if err != nil {
		return LaunchAgentStatus{Note: err.Error()}
	}
	return launchAgentStatus(filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist"))
}

func launchAgentStatus(plistPath string) LaunchAgentStatus {
	st := LaunchAgentStatus{PlistPath: plistPath}
	if _, err := os.Stat(plistPath); err == nil {
		st.PlistExists = true
		if _, lookErr := exec.LookPath("plutil"); lookErr != nil {
			st.PlistError = "plutil not available; lint skipped"
		} else if out, lintErr := runServiceCmd("plutil", "-lint", plistPath); lintErr != nil {
			st.PlistError = formatServiceCmdOutput(out)
		} else {
			st.PlistValid = true
		}
	}
	uid := strconv.Itoa(os.Getuid())
	out, err := runServiceCmd("launchctl", "print", "gui/"+uid+"/"+launchAgentLabelFromPlist(plistPath))
	if err != nil {
		st.PrintError = formatServiceCmdOutput(out)
		return st
	}
	st.Loaded = true
	parseLaunchctlPrint(string(out), &st)
	if st.LogPath != "" {
		if info, statErr := os.Stat(st.LogPath); statErr == nil {
			st.LogSizeBytes = info.Size()
		}
	}
	return st
}

// parseLaunchctlPrint extracts the fields doctor reports from
// `launchctl print gui/<uid>/io.agy.byom` output.
//
// Only the job's TOP-LEVEL keys are honoured: launchctl nests subsections
// (for example "endpoints = { ... }") whose keys would otherwise overwrite
// the real job-level state/pid. Nested lines are therefore skipped.
func parseLaunchctlPrint(out string, st *LaunchAgentStatus) {
	lines := strings.Split(out, "\n")
	// The first non-empty line of a real print dump is the job header
	// ("gui/<uid>/<label> = {"); the job's own keys are its direct children
	// (depth 1). A bare fragment without a header has its keys at depth 0.
	targetDepth := 0
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasSuffix(line, "{") {
			targetDepth = 1
		}
		break
	}

	depth := 0
	headerConsumed := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		delta := strings.Count(line, "{") - strings.Count(line, "}")
		key, val, ok := strings.Cut(line, "=")
		if targetDepth == 1 && !headerConsumed {
			headerConsumed = true
			depth += delta
			continue
		}
		if ok && depth == targetDepth {
			applyLaunchctlKey(strings.TrimSpace(key), strings.TrimSpace(val), st)
		}
		depth += delta
	}
}

// applyLaunchctlKey applies one parsed key/value pair to the status.
func applyLaunchctlKey(key, val string, st *LaunchAgentStatus) {
	switch key {
	case "state":
		st.State = val
	case "pid":
		if n, err := strconv.Atoi(val); err == nil {
			st.PID = n
		}
	case "runs":
		if n, err := strconv.Atoi(val); err == nil {
			st.Runs = n
		}
	case "last exit code":
		// launchctl prints "last exit code = (never exited)" for a job that
		// has never exited; that must not be reported as exit code 0.
		if n, err := strconv.Atoi(val); err == nil {
			st.LastExitCode = n
			st.HasLastExit = true
		} else {
			st.LastExitCode = 0
			st.HasLastExit = false
		}
	case "stdout path":
		st.LogPath = val
	case "properties":
		for _, p := range strings.Split(val, "|") {
			switch strings.TrimSpace(p) {
			case "keepalive":
				st.KeepAlive = true
			case "runatload":
				st.RunAtLoad = true
			}
		}
	}
}
