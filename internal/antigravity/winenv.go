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
// AGY_BYOM_NO_USER_ENV=1 or `agy-byom uninstall` takes them out.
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
const (
	winEnvOwnerVar        = "AGY_BYOM_USER_ENV"
	winEnvSSLCertVar      = "SSL_CERT_FILE"
	winEnvSSLCertOwnerVar = "AGY_BYOM_USER_SSL_CERT_FILE"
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
	names := append(append([]string{}, winEnvURLVars...), winEnvKeyVars...)
	return append(names, winEnvOwnerVar, winEnvSSLCertVar, winEnvSSLCertOwnerVar)
}

// planWinEnvInstall returns the changes that point the user environment at
// base, and the variables left alone because the user set them to something
// else (in the user or the machine environment).
func planWinEnvInstall(user, machine map[string]string, base string) (changes []winEnvChange, kept []string) {
	return planWinEnvInstallWithBundle(user, machine, base, "")
}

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
		curCert := user[winEnvSSLCertVar]
		ownedCert := user[winEnvSSLCertOwnerVar]
		certOurs := false
		switch {
		case curCert == bundlePath:
			certOurs = true
		case curCert == "" && machine[winEnvSSLCertVar] == "", curCert != "" && curCert == ownedCert:
			changes = append(changes, winEnvChange{winEnvSSLCertVar, bundlePath})
			certOurs = true
		default:
			kept = append(kept, winEnvSSLCertVar)
		}
		if certOurs && ownedCert != bundlePath {
			changes = append(changes, winEnvChange{winEnvSSLCertOwnerVar, bundlePath})
		}
	}
	return changes, kept
}

// planWinEnvRemove returns the changes that take out what agy-byom wrote.
func planWinEnvRemove(user map[string]string, base string) []winEnvChange {
	return planWinEnvRemoveWithBundle(user, base, "")
}

func planWinEnvRemoveWithBundle(user map[string]string, base, bundlePath string) []winEnvChange {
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
	ownedCert := user[winEnvSSLCertOwnerVar]
	if curCert := user[winEnvSSLCertVar]; curCert != "" && ((bundlePath != "" && curCert == bundlePath) || (ownedCert != "" && curCert == ownedCert)) {
		changes = append(changes, winEnvChange{Name: winEnvSSLCertVar})
	}
	if ownedCert != "" {
		changes = append(changes, winEnvChange{Name: winEnvSSLCertOwnerVar})
	}
	return changes
}

// winEnvScript renders the PowerShell that applies changes. SetEnvironmentVariable
// with the User target writes HKCU\Environment and broadcasts WM_SETTINGCHANGE,
// so programs started from Explorer afterwards see the new values.
func winEnvScript(changes []winEnvChange) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	var b strings.Builder
	b.WriteString("$ErrorActionPreference='Stop'")
	for _, c := range changes {
		v := "$null"
		if c.Value != "" {
			v = quote(c.Value)
		}
		fmt.Fprintf(&b, "; [Environment]::SetEnvironmentVariable(%s, %s, 'User')", quote(c.Name), v)
	}
	return b.String()
}

// readWinEnv reads names from the user (machine=false) or machine
// environment; writeWinEnv applies changes to the user environment. Both are
// replaced in tests.
var (
	readWinEnv  = readWinEnvRegistry
	writeWinEnv = writeWinEnvPowerShell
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

func writeWinEnvPowerShell(changes []winEnvChange) error {
	out, err := runHiddenCmd("powershell", "-NoProfile", "-NonInteractive", "-Command", winEnvScript(changes))
	if err != nil {
		if detail := formatServiceCmdOutput(out); detail != "" {
			return fmt.Errorf("%w: %s", err, detail)
		}
		return err
	}
	return nil
}

// syncWindowsUserEnv points the user environment at base (install=true) or
// takes out what agy-byom wrote. It returns the variables kept because the
// user had set them, and writes nothing when no change is needed.
func syncWindowsUserEnv(base, bundlePath string, install bool) (kept []string, err error) {
	if os.Getenv("AGY_BYOM_NO_USER_ENV") == "1" {
		install = false
	}
	user, err := readWinEnv(false, winEnvNames())
	if err != nil {
		return nil, fmt.Errorf("read user environment: %w", err)
	}
	var changes []winEnvChange
	if install {
		machine, _ := readWinEnv(true, winEnvNames())
		changes, kept = planWinEnvInstallWithBundle(user, machine, base, bundlePath)
	} else {
		changes = planWinEnvRemoveWithBundle(user, base, bundlePath)
	}
	if len(changes) == 0 {
		return kept, nil
	}
	if err := writeWinEnv(changes); err != nil {
		return kept, fmt.Errorf("write user environment: %w", err)
	}
	return kept, nil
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
// SSL_CERT_FILE to bundlePath when non-empty so gRPC clients trust local TLS.
func ClaimWindowsUserEnvWithBundle(cfg config.Config, bundlePath string) (release func(), err error) {
	if runtime.GOOS != "windows" {
		return func() {}, nil
	}
	return claimWinEnv(cfg, bundlePath)
}

func claimWinEnv(cfg config.Config, bundlePath string) (func(), error) {
	_, err := syncWindowsUserEnv(EndpointBase(cfg), bundlePath, true)
	return func() { _, _ = syncWindowsUserEnv("", bundlePath, false) }, err
}
