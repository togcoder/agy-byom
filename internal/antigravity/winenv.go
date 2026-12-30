package antigravity

import (
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"agy-byom/internal/config"
)

// Windows has no login shell for Antigravity to read (its login-shell
// environment loader returns nothing there), so the Desktop App's language
// server, the IDE's agent hub (agy --hub) and the agy CLI only reach the
// gateway through the environment they inherit from Explorer. Writing the
// gateway variables to the user environment (HKCU\Environment) makes a normal
// launch from the Start menu, the taskbar or a new terminal use the gateway,
// with no shortcut. Native models keep working: the gateway passes the
// requests it does not serve through to Google with the user's own sign-in.
//
// Like the POSIX hook, which checks /healthz each time Antigravity starts,
// the variables are only there while the gateway runs: `agy-byom serve`
// writes them once it listens (ClaimWindowsUserEnv) and takes them out when it
// stops, and sync only writes them while the gateway answers. So Antigravity
// opened while the gateway is stopped gets its native models from Google as
// if agy-byom were not installed. A gateway that crashes or is killed leaves
// them until it starts again (the Startup launcher starts it at login).
// AGY_BYOM_NO_USER_ENV=1 or `agy-byom uninstall` takes them out. While the
// gateway that wrote them still answers, a second one (another port or config
// folder, opted out or not) leaves them alone.
//
// They are written even before the first BYOM model exists. Antigravity reads
// its environment only when it starts, so an Antigravity opened right after
// install without them never asks the gateway for its catalog, and the models
// then added in BYOM Studio stay hidden until it is quit and reopened. With
// them in place the picker's refresh shows new models at once. All of them
// are needed: the catalog comes through CLOUD_CODE_URL, but a BYOM chat also
// needs the key in Antigravity's environment. The cost is that, while the
// gateway runs, native traffic goes through its passthrough before any BYOM
// model is used, and programs started afterwards see the placeholder key
// unless the user set their own; AGY_BYOM_NO_USER_ENV=1 opts out.

// winEnvOwnerVar records the gateway URL agy-byom wrote, so a later port
// change or uninstall only touches values agy-byom set itself.
const winEnvOwnerVar = "AGY_BYOM_USER_ENV"

const (
	winEnvSSLVar      = "SSL_CERT_FILE"
	winEnvSSLOwnerVar = "AGY_BYOM_USER_SSL_CERT_FILE"
)

var winEnvURLVars = []string{"CLOUD_CODE_URL", "GOOGLE_GEMINI_BASE_URL", "AICODE_ENDPOINT_URL"}

var winEnvKeyVars = []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"}

const winEnvLocalKey = "agy-byom-local"

// winEnvChange sets Name to Value in the user environment; an empty Value
// deletes the variable.
type winEnvChange struct {
	Name  string
	Value string
}

func winEnvNames() []string {
	names := make([]string, 0, len(winEnvURLVars)+len(winEnvKeyVars)+3)
	names = append(names, winEnvURLVars...)
	names = append(names, winEnvKeyVars...)
	names = append(names, winEnvOwnerVar, winEnvSSLVar, winEnvSSLOwnerVar)
	return names
}

// planWinEnvInstall returns the changes that point the user environment at
// base, and the variables left alone because the user set them to something
// else (in the user or the machine environment).
func planWinEnvInstall(user, machine map[string]string, base string) (changes []winEnvChange, kept []string) {
	return planWinEnvInstallWithBundle(user, machine, base, "")
}

// planWinEnvInstallWithBundle returns the changes that point the user
// environment at base and, when bundlePath is non-empty, SSL_CERT_FILE at the
// combined CA bundle (unless the user or machine already sets SSL_CERT_FILE).
func planWinEnvInstallWithBundle(user, machine map[string]string, base, bundlePath string) (changes []winEnvChange, kept []string) {
	owned := user[winEnvOwnerVar]
	ours := false
	for _, n := range winEnvURLVars {
		cur := user[n]
		switch {
		case cur == base:
			ours = true
		case cur == "" && machine[n] == "", cur != "" && cur == owned:
			changes = append(changes, winEnvChange{n, base})
			ours = true
		default:
			kept = append(kept, n)
		}
	}
	// The language server needs some API key to talk to the gateway. A key the
	// user set wins: the gateway passes real keys through to Google.
	hasKey := false
	for _, n := range winEnvKeyVars {
		if user[n] != "" || machine[n] != "" {
			hasKey = true
		}
	}
	if !hasKey {
		changes = append(changes, winEnvChange{"GEMINI_API_KEY", winEnvLocalKey})
	}
	if ours && owned != base {
		changes = append(changes, winEnvChange{winEnvOwnerVar, base})
	}
	if bundlePath != "" {
		cur := user[winEnvSSLVar]
		ownedSSL := user[winEnvSSLOwnerVar]
		switch {
		case cur == bundlePath:
			if ownedSSL != bundlePath {
				changes = append(changes, winEnvChange{winEnvSSLOwnerVar, bundlePath})
			}
		case cur == "" && machine[winEnvSSLVar] == "", cur != "" && ownedSSL != "" && cur == ownedSSL:
			changes = append(changes, winEnvChange{winEnvSSLVar, bundlePath})
			if ownedSSL != bundlePath {
				changes = append(changes, winEnvChange{winEnvSSLOwnerVar, bundlePath})
			}
		default:
			kept = append(kept, winEnvSSLVar)
		}
	}
	return changes, kept
}

// planWinEnvRemove returns the changes that take out what agy-byom wrote.
func planWinEnvRemove(user map[string]string, base string) []winEnvChange {
	owned := user[winEnvOwnerVar]
	var changes []winEnvChange
	for _, n := range winEnvURLVars {
		if cur := user[n]; cur != "" && (cur == base || cur == owned) {
			changes = append(changes, winEnvChange{Name: n})
		}
	}
	if user["GEMINI_API_KEY"] == winEnvLocalKey {
		changes = append(changes, winEnvChange{Name: "GEMINI_API_KEY"})
	}
	if owned != "" {
		changes = append(changes, winEnvChange{Name: winEnvOwnerVar})
	}
	ownedSSL := user[winEnvSSLOwnerVar]
	if cur := user[winEnvSSLVar]; cur != "" && ownedSSL != "" && cur == ownedSSL {
		changes = append(changes, winEnvChange{Name: winEnvSSLVar})
	}
	if ownedSSL != "" {
		changes = append(changes, winEnvChange{Name: winEnvSSLOwnerVar})
	}
	return changes
}

// readWinEnv reads names from the user (machine=false) or machine
// environment; writeWinEnv applies changes to the user environment. Both are
// replaced in tests.
var (
	readWinEnv  = readWinEnvRegistry
	writeWinEnv = writeWinEnvRegistry
)

// A test binary never reaches the real HKCU\Environment: it reads an empty
// environment and its writes go nowhere. Sync tests run on developer machines
// where agy-byom may be installed, and would otherwise remove or repoint the
// real gateway variables. Tests that need state use fakeWinEnv.
func init() {
	if testing.Testing() {
		readWinEnv = func(bool, []string) (map[string]string, error) { return map[string]string{}, nil }
		writeWinEnv = func([]winEnvChange) error { return nil }
	}
}

// syncWindowsUserEnv points the user environment at base (install=true) or
// takes out what agy-byom wrote. It returns the variables kept because the
// user had set them, and writes nothing when no change is needed.
func syncWindowsUserEnv(base string, install bool) (kept []string, err error) {
	return syncWindowsUserEnvWithBundle(base, "", install)
}

// syncWindowsUserEnvWithBundle points the user environment at base and
// bundlePath (install=true) or takes out what agy-byom wrote. It returns the
// variables kept because the user had set them, and writes nothing when no
// change is needed. base is the caller's gateway; "" is an explicit removal
// (uninstall, --remove).
func syncWindowsUserEnvWithBundle(base, bundlePath string, install bool) (kept []string, err error) {
	if os.Getenv("AGY_BYOM_NO_USER_ENV") == "1" {
		install = false
	}
	user, err := readWinEnv(false, winEnvNames())
	if err != nil {
		return nil, fmt.Errorf("read user environment: %w", err)
	}
	if owned := user[winEnvOwnerVar]; base != "" && owned != "" && owned != base && gatewayAnswers(owned) {
		return nil, nil // another running gateway's variables
	}
	var changes []winEnvChange
	if install {
		machine, _ := readWinEnv(true, winEnvNames())
		changes, kept = planWinEnvInstallWithBundle(user, machine, base, bundlePath)
	} else {
		changes = planWinEnvRemove(user, base)
	}
	if len(changes) == 0 {
		return kept, nil
	}
	if err := writeWinEnv(changes); err != nil {
		return kept, fmt.Errorf("write user environment: %w", err)
	}
	return kept, nil
}

// normalizeWinPathEntry trims whitespace and trailing path separators (except
// drive roots like "C:\") so case-insensitive PATH membership checks work.
func normalizeWinPathEntry(p string) string {
	p = strings.TrimSpace(p)
	for len(p) > 3 && (strings.HasSuffix(p, `\`) || strings.HasSuffix(p, "/")) {
		p = p[:len(p)-1]
	}
	return p
}

// appendPathEntry appends binDir to a semicolon-delimited Windows PATH string
// if not already present (case-insensitive). Empty segments are dropped so
// leading or duplicate semicolons are never produced.
func appendPathEntry(cur, binDir string) (next string, added bool) {
	dir := strings.TrimSpace(binDir)
	if dir == "" {
		return cur, false
	}
	normDir := normalizeWinPathEntry(dir)
	var parts []string
	for _, seg := range strings.Split(cur, ";") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if strings.EqualFold(normalizeWinPathEntry(seg), normDir) {
			return cur, false
		}
		parts = append(parts, seg)
	}
	parts = append(parts, dir)
	return strings.Join(parts, ";"), true
}

// EnsureWindowsUserPath adds binDir to HKCU\Environment Path on Windows if it
// is not already present (case-insensitive) and broadcasts WM_SETTINGCHANGE.
// On non-Windows platforms it is a no-op.
func EnsureWindowsUserPath(binDir string) (added bool, err error) {
	return ensureWindowsUserPath(binDir)
}

// windowsUserEnvActive reports whether the user environment's CLOUD_CODE_URL
// is the gateway URL agy-byom wrote.
func windowsUserEnvActive() bool {
	user, err := readWinEnv(false, []string{"CLOUD_CODE_URL", winEnvOwnerVar})
	return err == nil && user["CLOUD_CODE_URL"] != "" && user["CLOUD_CODE_URL"] == user[winEnvOwnerVar]
}

// gatewayAnswers reports whether the gateway at base answers /healthz.
var gatewayAnswers = func(base string) bool {
	c := &http.Client{Timeout: time.Second}
	resp, err := c.Get(base + "/healthz")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// ClaimWindowsUserEnv is called by `agy-byom serve` once it listens: on
// Windows it points the user environment at the gateway, with or without BYOM
// models (see the top of this file), and returns a release func for a clean
// shutdown that takes it out again, so Antigravity started while the gateway
// is stopped uses Google directly. Elsewhere it does nothing.
func ClaimWindowsUserEnv(cfg config.Config) (release func(), err error) {
	return ClaimWindowsUserEnvWithBundle(cfg, "")
}

// ClaimWindowsUserEnvWithBundle is like ClaimWindowsUserEnv and also sets
// SSL_CERT_FILE to bundlePath when non-empty (preserving user/machine overrides).
func ClaimWindowsUserEnvWithBundle(cfg config.Config, bundlePath string) (release func(), err error) {
	if runtime.GOOS != "windows" {
		return func() {}, nil
	}
	return claimWinEnvWithBundle(cfg, bundlePath)
}

func claimWinEnv(cfg config.Config) (func(), error) {
	return claimWinEnvWithBundle(cfg, "")
}

func claimWinEnvWithBundle(cfg config.Config, bundlePath string) (func(), error) {
	base := EndpointBase(cfg)
	_, err := syncWindowsUserEnvWithBundle(base, bundlePath, true)
	return func() { _, _ = syncWindowsUserEnv(base, false) }, err
}
