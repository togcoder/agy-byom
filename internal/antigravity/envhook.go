package antigravity

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"agy-byom/internal/config"
)

const (
	hookMarkerBegin = "# >>> agy-byom (Antigravity Desktop App integration) >>>"
	hookMarkerEnd   = "# <<< agy-byom <<<"

	// antigravityIDEProductName is the Antigravity IDE product.json nameShort.
	// VS Code derives the user-data dir from it on every OS (~/.config/<name>,
	// ~/Library/Application Support/<name>, %APPDATA%\<name>), and the main
	// process exports VSCODE_CODE_CACHE_PATH=<user-data>/CachedData/<commit>
	// before resolving the login-shell env with VSCODE_RESOLVING_ENVIRONMENT=1.
	antigravityIDEProductName = "Antigravity IDE"

	// vscodeHookTag marks a generated hook that also matches Visual Studio
	// Code (stable + Insiders), so the google.google-antigravity extension's
	// `agy --hub` inherits the gateway env. It is a comment in the script and
	// is what GetDesktopHookStatus reads back.
	vscodeHookTag = "# agy-byom:vscode-extension"

	// vscodePOSIXPatterns are extra `case` patterns matched against
	// "$VSCODE_CODE_CACHE_PATH|$VSCODE_NLS_CONFIG". VS Code derives the
	// user-data dir from its product name ("Code" / "Code - Insiders"), so
	// other forks such as Cursor ("Cursor") never match.
	vscodePOSIXPatterns = `*"/Code/CachedData/"*|*"/Code - Insiders/CachedData/"*|*"Visual Studio Code.app"*|*"Visual Studio Code - Insiders.app"*`

	// vscodeFishRegex is the fish equivalent (used with string match -q -r).
	vscodeFishRegex = `/Code( - Insiders)?/CachedData/|Visual Studio Code( - Insiders)?\.app`
)

type DesktopHookStatus struct {
	Installed bool   `json:"installed"`
	EnvFile   string `json:"envFile"`
	RCFile    string `json:"rcFile"`
	// EnvError reports why the environment script could not be located, for
	// example when the configuration directory cannot be resolved. The hook
	// state is then unknown, not "not installed".
	EnvError string `json:"envError,omitempty"`
	// VSCodeExtension reports whether the generated hook also covers Visual
	// Studio Code (opt-in via antigravity.vscodeExtension).
	VSCodeExtension bool `json:"vscodeExtension"`
	// Windows only: UserEnv reports whether the user environment points
	// CLOUD_CODE_URL at the gateway (see winenv.go), UserEnvKept lists the
	// variables left alone because the user had set them, and UserEnvError
	// says why the user environment could not be written.
	UserEnv      bool     `json:"userEnv,omitempty"`
	UserEnvKept  []string `json:"userEnvKept,omitempty"`
	UserEnvError string   `json:"userEnvError,omitempty"`
}

func envScriptPath() (string, error) {
	dir, err := config.DefaultConfigDir()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(dir, "launch-antigravity.cmd"), nil
	}
	return filepath.Join(dir, "env.sh"), nil
}

func detectShellRCFiles() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	shell := filepath.Base(os.Getenv("SHELL"))
	var targets []string

	switch shell {
	case "zsh":
		zdot := os.Getenv("ZDOTDIR")
		if zdot == "" {
			zdot = home
		}
		targets = append(targets, filepath.Join(zdot, ".zlogin"), filepath.Join(zdot, ".zshrc"))
	case "fish":
		targets = append(targets, filepath.Join(home, ".config", "fish", "conf.d", "agy-byom.fish"))
	default:
		// Login RC (read by Antigravity Desktop App when resolving environment)
		loginRC := filepath.Join(home, ".profile")
		for _, name := range []string{".bash_profile", ".bash_login", ".profile"} {
			p := filepath.Join(home, name)
			if _, err := os.Stat(p); err == nil {
				loginRC = p
				break
			}
		}
		targets = append(targets, loginRC)
		// Interactive RC (scrubs injected env vars inside child terminals spawned by Antigravity)
		bashrc := filepath.Join(home, ".bashrc")
		if _, err := os.Stat(bashrc); err == nil {
			targets = append(targets, bashrc)
		}
	}
	return targets
}

func GetDesktopHookStatus() DesktopHookStatus {
	envPath, err := envScriptPath()
	if err != nil {
		// The environment script cannot be located, so the state of the hook
		// is unknown: it must not be reported as "not installed".
		return DesktopHookStatus{EnvError: err.Error()}
	}
	if runtime.GOOS == "windows" {
		_, err := os.Stat(envPath)
		return DesktopHookStatus{
			Installed: err == nil,
			EnvFile:   envPath,
			RCFile:    envPath,
			UserEnv:   windowsUserEnvActive(),
		}
	}
	targets := detectShellRCFiles()
	rcFile := ""
	if len(targets) > 0 {
		rcFile = targets[0]
	}

	installed := false
	vscode := false
	if _, err := os.Stat(envPath); err == nil {
		for _, cand := range targets {
			if raw, err := os.ReadFile(cand); err == nil {
				if strings.Contains(string(raw), hookMarkerBegin) {
					installed = true
					rcFile = cand
					// fish inlines the hook in the RC file itself.
					vscode = strings.Contains(string(raw), vscodeHookTag)
					break
				}
			}
		}
		if !vscode {
			if raw, err := os.ReadFile(envPath); err == nil {
				vscode = strings.Contains(string(raw), vscodeHookTag)
			}
		}
	}
	return DesktopHookStatus{
		Installed:       installed,
		EnvFile:         envPath,
		RCFile:          rcFile,
		VSCodeExtension: installed && vscode,
	}
}

// windowsLaunchScript renders launch-antigravity.cmd. cmd.exe needs CRLF
// line endings and ASCII-only REM text: an LF file with a UTF-8 em dash
// makes it misparse the REM line (#34).
func windowsLaunchScript(baseURL string) string {
	return windowsLaunchScriptWithBundle(baseURL, "")
}

func windowsLaunchScriptWithBundle(baseURL, bundlePath string) string {
	sslLine := ""
	if bundlePath != "" {
		sslLine = fmt.Sprintf("if \"%%SSL_CERT_FILE%%\"==\"\" set \"SSL_CERT_FILE=%s\"\n", bundlePath)
	}
	script := fmt.Sprintf(`@echo off
REM Generated by agy-byom - launches Antigravity (Desktop App or IDE) routed via local BYOM gateway
set "CLOUD_CODE_URL=%s"
set "GOOGLE_GEMINI_BASE_URL=%s"
set "AICODE_ENDPOINT_URL=%s"
if "%%GEMINI_API_KEY%%"=="" set "GEMINI_API_KEY=agy-byom-local"
%sset "AGY_EXE="
if exist "%%LOCALAPPDATA%%\Programs\Antigravity\Antigravity.exe" set "AGY_EXE=%%LOCALAPPDATA%%\Programs\Antigravity\Antigravity.exe"
if "%%AGY_EXE%%"=="" if exist "%%LOCALAPPDATA%%\Antigravity\Antigravity.exe" set "AGY_EXE=%%LOCALAPPDATA%%\Antigravity\Antigravity.exe"
if "%%AGY_EXE%%"=="" if exist "%%ProgramFiles%%\Antigravity\Antigravity.exe" set "AGY_EXE=%%ProgramFiles%%\Antigravity\Antigravity.exe"
if "%%AGY_EXE%%"=="" if exist "%%LOCALAPPDATA%%\Programs\Antigravity IDE\Antigravity IDE.exe" set "AGY_EXE=%%LOCALAPPDATA%%\Programs\Antigravity IDE\Antigravity IDE.exe"
if "%%AGY_EXE%%"=="" if exist "%%ProgramFiles%%\Antigravity IDE\Antigravity IDE.exe" set "AGY_EXE=%%ProgramFiles%%\Antigravity IDE\Antigravity IDE.exe"
if not "%%AGY_EXE%%"=="" (
  start "" "%%AGY_EXE%%" %%*
) else (
  echo Neither Antigravity.exe nor Antigravity IDE.exe was found under %%LOCALAPPDATA%%\Programs, %%LOCALAPPDATA%% or %%ProgramFiles%%
  echo Launch Antigravity manually from this shell with CLOUD_CODE_URL=%s
  pause
)
`, baseURL, baseURL, baseURL, sslLine, baseURL)
	return strings.ReplaceAll(script, "\n", "\r\n")
}

// InstallDesktopHook writes ~/.config/agy-byom/env.sh (or launch-antigravity.cmd on Windows)
// and hooks login + interactive shell RCs:
//   - Injects CLOUD_CODE_URL / GOOGLE_GEMINI_BASE_URL / GEMINI_API_KEY ONLY when
//     the local gateway responds to /healthz and the shell is resolving the
//     launch env of either the Desktop App (ANTIGRAVITY_RESOLVING_ENVIRONMENT=1)
//     or Antigravity IDE 2.9+ (VSCODE_RESOLVING_ENVIRONMENT=1 with an
//     "Antigravity IDE" VSCODE_CODE_CACHE_PATH / VSCODE_NLS_CONFIG). The IDE's
//     extension spawns `agy --hub`, which inherits that env.
//   - With cfg.Antigravity.VSCodeExtension (opt-in) the same branch also matches
//     Visual Studio Code and Code - Insiders, so the google.google-antigravity
//     extension's `agy --hub` is routed too. VS Code shares the resolved env
//     with its whole Extension Host, so every extension sees these variables;
//     integrated terminals are still scrubbed. Other forks (Cursor...) never match.
//   - Scrubs those variables back out in normal child terminals so user scripts/SDKs
//     running inside Antigravity's terminal never hit the local proxy by accident.
func InstallDesktopHook(cfg config.Config) (DesktopHookStatus, error) {
	envPath, err := envScriptPath()
	if err != nil {
		return DesktopHookStatus{}, err
	}
	if err := os.MkdirAll(filepath.Dir(envPath), 0o700); err != nil {
		return DesktopHookStatus{}, err
	}

	baseURL := EndpointBase(cfg)

	if runtime.GOOS == "windows" {
		certPaths, _ := EnsureLocalCerts(DefaultCertsDir(filepath.Dir(envPath)))
		if err := os.WriteFile(envPath, []byte(windowsLaunchScriptWithBundle(baseURL, certPaths.BundlePath)), 0o644); err != nil {
			return DesktopHookStatus{}, err
		}
		// Not fatal: the launcher still works when the user environment
		// cannot be written. Only while the gateway answers: the running
		// gateway writes it at start and takes it out when it stops.
		kept, uerr := syncWindowsUserEnvWithBundle(baseURL, certPaths.BundlePath, gatewayAnswers(baseURL))
		st := GetDesktopHookStatus()
		st.UserEnvKept = kept
		if uerr != nil {
			st.UserEnvError = uerr.Error()
		}
		return st, nil
	}

	certPaths, _ := EnsureLocalCerts(DefaultCertsDir(filepath.Dir(envPath)))
	sslExport := ""
	sslScrub := ""
	if certPaths.BundlePath != "" {
		sslExport = fmt.Sprintf(`
    if [ -n "${SSL_CERT_FILE:-}" ] && [ "${SSL_CERT_FILE:-}" != "%s" ]; then
      export AGY_BYOM_ORIG_SSL_CERT_FILE="$SSL_CERT_FILE"
    fi
    export SSL_CERT_FILE="%s"
    _agy_byom_vars="${_agy_byom_vars},SSL_CERT_FILE"`, certPaths.BundlePath, certPaths.BundlePath)
		sslScrub = fmt.Sprintf(`
  if [ -n "${AGY_BYOM_ORIG_SSL_CERT_FILE:-}" ]; then
    export SSL_CERT_FILE="$AGY_BYOM_ORIG_SSL_CERT_FILE"
  elif [ "${SSL_CERT_FILE:-}" = "%s" ]; then
    unset SSL_CERT_FILE
  fi
  unset AGY_BYOM_ORIG_SSL_CERT_FILE`, certPaths.BundlePath)
	}

	idePattern := fmt.Sprintf(`*"%s"*`, antigravityIDEProductName)
	vscodeTagLine := ""
	if cfg.Antigravity.VSCodeExtension {
		idePattern += "|" + vscodePOSIXPatterns
		vscodeTagLine = vscodeHookTag + "\n"
	}

	script := fmt.Sprintf(`# Generated by agy-byom — injects ONLY during Antigravity launch and scrubs child shells
%s_agy_byom_resolving=""
if [ "${ANTIGRAVITY_RESOLVING_ENVIRONMENT:-}" = "1" ]; then
  _agy_byom_resolving="1"
elif [ "${VSCODE_RESOLVING_ENVIRONMENT:-}" = "1" ]; then
  # Antigravity IDE 2.9+ (VS Code based) resolves the login-shell env with
  # VS Code's flag. Its main process exports a code-cache path under the
  # "Antigravity IDE" user-data dir and an NLS config pointing into the
  # "Antigravity IDE" install, so other VS Code forks are left untouched.
  case "${VSCODE_CODE_CACHE_PATH:-}|${VSCODE_NLS_CONFIG:-}" in
    %s) _agy_byom_resolving="1" ;;
  esac
fi
if [ "$_agy_byom_resolving" = "1" ] && [ "${AGY_BYOM_HOOK_ACTIVE:-}" != "1" ]; then
  if command -v curl >/dev/null 2>&1 && curl -fsS --max-time 1 "%s/healthz" >/dev/null 2>&1; then
    _agy_byom_prefix="AGY_BYOM_ORIG_"
    if [ -n "${CLOUD_CODE_URL:-}" ]; then
      export AGY_BYOM_ORIG_CLOUD_CODE_URL="$CLOUD_CODE_URL"
    fi
    if [ -n "${GOOGLE_GEMINI_BASE_URL:-}" ]; then
      export AGY_BYOM_ORIG_GOOGLE_GEMINI_BASE_URL="$GOOGLE_GEMINI_BASE_URL"
    fi
    if [ -n "${AICODE_ENDPOINT_URL:-}" ]; then
      export AGY_BYOM_ORIG_AICODE_ENDPOINT_URL="$AICODE_ENDPOINT_URL"
    fi
    _agy_byom_vars="CLOUD_CODE_URL,GOOGLE_GEMINI_BASE_URL,AICODE_ENDPOINT_URL"
    if [ -z "${GEMINI_API_KEY:-}" ] || [ "${GEMINI_API_KEY:-}" = "agy-byom-local" ]; then
      export GEMINI_API_KEY="agy-byom-local"
      _agy_byom_vars="${_agy_byom_vars},GEMINI_API_KEY"
    fi%s
    export CLOUD_CODE_URL="%s"
    export GOOGLE_GEMINI_BASE_URL="%s"
    export AICODE_ENDPOINT_URL="%s"
    export AGY_BYOM_HOOK_ACTIVE="1"
    export JETSKI_MCP_ENV_RESTORE_PREFIX="$_agy_byom_prefix"
    export JETSKI_MCP_ENV_RESTORE_VARS="$_agy_byom_vars"
  fi
elif [ "$_agy_byom_resolving" != "1" ] && [ "${AGY_BYOM_HOOK_ACTIVE:-}" = "1" ]; then
  # Scrub injected proxy env vars inside child terminals so normal scripts stay clean
  if [ -n "${AGY_BYOM_ORIG_CLOUD_CODE_URL:-}" ]; then
    export CLOUD_CODE_URL="$AGY_BYOM_ORIG_CLOUD_CODE_URL"
  else
    unset CLOUD_CODE_URL
  fi
  if [ -n "${AGY_BYOM_ORIG_GOOGLE_GEMINI_BASE_URL:-}" ]; then
    export GOOGLE_GEMINI_BASE_URL="$AGY_BYOM_ORIG_GOOGLE_GEMINI_BASE_URL"
  else
    unset GOOGLE_GEMINI_BASE_URL
  fi
  if [ -n "${AGY_BYOM_ORIG_AICODE_ENDPOINT_URL:-}" ]; then
    export AICODE_ENDPOINT_URL="$AGY_BYOM_ORIG_AICODE_ENDPOINT_URL"
  else
    unset AICODE_ENDPOINT_URL
  fi
  if [ "${GEMINI_API_KEY:-}" = "agy-byom-local" ]; then
    unset GEMINI_API_KEY
  fi%s
  unset AGY_BYOM_HOOK_ACTIVE AGY_BYOM_ORIG_CLOUD_CODE_URL AGY_BYOM_ORIG_GOOGLE_GEMINI_BASE_URL AGY_BYOM_ORIG_AICODE_ENDPOINT_URL JETSKI_MCP_ENV_RESTORE_PREFIX JETSKI_MCP_ENV_RESTORE_VARS
fi
unset _agy_byom_resolving
`, vscodeTagLine, idePattern, baseURL, sslExport, baseURL, baseURL, baseURL, sslScrub)

	if err := os.WriteFile(envPath, []byte(script), 0o600); err != nil {
		return DesktopHookStatus{}, err
	}

	targets := detectShellRCFiles()
	for _, rc := range targets {
		if strings.HasSuffix(rc, ".fish") {
			if err := installFishHook(rc, baseURL, certPaths.BundlePath, cfg.Antigravity.VSCodeExtension); err != nil {
				return DesktopHookStatus{}, err
			}
			continue
		}
		block := fmt.Sprintf("%s\n[ -f \"%s\" ] && . \"%s\"\n%s\n", hookMarkerBegin, envPath, envPath, hookMarkerEnd)
		if err := upsertMarkerBlock(rc, block); err != nil {
			return DesktopHookStatus{}, err
		}
	}
	return GetDesktopHookStatus(), nil
}

// RemoveDesktopHook removes the marker block from shell RC files and env.sh / Windows launcher.
//
// A removal that fails is reported: the caller must know that a stale hook
// is still in place instead of being told the cleanup succeeded.
func RemoveDesktopHook() (DesktopHookStatus, error) {
	envPath, err := envScriptPath()
	if err != nil {
		return DesktopHookStatus{}, fmt.Errorf("locate the environment script: %w", err)
	}
	if runtime.GOOS == "windows" {
		if err := removeEnvScript(envPath); err != nil {
			return DesktopHookStatus{}, err
		}
		st := GetDesktopHookStatus()
		if _, err := syncWindowsUserEnv("", false); err != nil {
			st.UserEnvError = err.Error()
			return st, err
		}
		st.UserEnv = false
		return st, nil
	}

	// The shell RC files live in the home directory, so it has to resolve: a
	// silently skipped home would leave the hook in place while the caller
	// is told that everything is clean.
	home, err := os.UserHomeDir()
	if err != nil {
		return DesktopHookStatus{}, fmt.Errorf("resolve the home directory: %w", err)
	}
	if err := removeEnvScript(envPath); err != nil {
		return DesktopHookStatus{}, err
	}

	var candidates []string
	seen := map[string]bool{}
	addCand := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			candidates = append(candidates, p)
		}
	}
	for _, rc := range detectShellRCFiles() {
		addCand(rc)
	}
	for _, rc := range []string{
		filepath.Join(home, ".profile"),
		filepath.Join(home, ".bash_profile"),
		filepath.Join(home, ".bash_login"),
		filepath.Join(home, ".bashrc"),
		filepath.Join(home, ".zlogin"),
		filepath.Join(home, ".zshrc"),
		filepath.Join(home, ".config", "fish", "conf.d", "agy-byom.fish"),
	} {
		addCand(rc)
	}
	for _, rc := range candidates {
		if strings.HasSuffix(rc, "agy-byom.fish") {
			if err := os.Remove(rc); err != nil && !errors.Is(err, os.ErrNotExist) {
				return DesktopHookStatus{}, fmt.Errorf("remove %s: %w", rc, err)
			}
			continue
		}
		if err := removeMarkerBlock(rc); err != nil {
			return DesktopHookStatus{}, fmt.Errorf("clean %s: %w", rc, err)
		}
	}
	return GetDesktopHookStatus(), nil
}

// removeEnvScript deletes the generated env script. A file that is already
// gone is not an error, but a file that cannot be removed is reported.
func removeEnvScript(envPath string) error {
	if envPath == "" {
		return nil
	}
	if err := os.Remove(envPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", envPath, err)
	}
	return nil
}

func installFishHook(path, baseURL, bundlePath string, vscode bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	sslExport := ""
	sslScrub := ""
	if bundlePath != "" {
		sslExport = fmt.Sprintf(`
    if set -q SSL_CERT_FILE; and test "$SSL_CERT_FILE" != "%s"
      set -gx AGY_BYOM_ORIG_SSL_CERT_FILE "$SSL_CERT_FILE"
    end
    set -gx SSL_CERT_FILE "%s"
    set _agy_byom_vars "$_agy_byom_vars,SSL_CERT_FILE"`, bundlePath, bundlePath)
		sslScrub = fmt.Sprintf(`
  if set -q AGY_BYOM_ORIG_SSL_CERT_FILE
    set -gx SSL_CERT_FILE "$AGY_BYOM_ORIG_SSL_CERT_FILE"
  else if set -q SSL_CERT_FILE; and test "$SSL_CERT_FILE" = "%s"
    set -e SSL_CERT_FILE
  end
  set -e AGY_BYOM_ORIG_SSL_CERT_FILE`, bundlePath)
	}
	vscodeTagLine := ""
	vscodeBranch := ""
	if vscode {
		vscodeTagLine = vscodeHookTag + "\n"
		vscodeBranch = fmt.Sprintf(`
else if set -q VSCODE_RESOLVING_ENVIRONMENT; and test "$VSCODE_RESOLVING_ENVIRONMENT" = "1"; and string match -q -r -- '%s' "$VSCODE_CODE_CACHE_PATH|$VSCODE_NLS_CONFIG"
  set _agy_byom_resolving 1`, vscodeFishRegex)
	}
	content := fmt.Sprintf(`%s
%sset -l _agy_byom_resolving 0
if set -q ANTIGRAVITY_RESOLVING_ENVIRONMENT; and test "$ANTIGRAVITY_RESOLVING_ENVIRONMENT" = "1"
  set _agy_byom_resolving 1
else if set -q VSCODE_RESOLVING_ENVIRONMENT; and test "$VSCODE_RESOLVING_ENVIRONMENT" = "1"; and string match -q -- "*%s*" "$VSCODE_CODE_CACHE_PATH|$VSCODE_NLS_CONFIG"
  set _agy_byom_resolving 1%s
end
if test "$_agy_byom_resolving" = "1"; and begin; not set -q AGY_BYOM_HOOK_ACTIVE; or test "$AGY_BYOM_HOOK_ACTIVE" != "1"; end
  if curl -fsS --max-time 1 "%s/healthz" >/dev/null 2>&1
    set -l _agy_byom_prefix "AGY_BYOM_ORIG_"
    if set -q CLOUD_CODE_URL; and test -n "$CLOUD_CODE_URL"
      set -gx AGY_BYOM_ORIG_CLOUD_CODE_URL "$CLOUD_CODE_URL"
    end
    if set -q GOOGLE_GEMINI_BASE_URL; and test -n "$GOOGLE_GEMINI_BASE_URL"
      set -gx AGY_BYOM_ORIG_GOOGLE_GEMINI_BASE_URL "$GOOGLE_GEMINI_BASE_URL"
    end
    if set -q AICODE_ENDPOINT_URL; and test -n "$AICODE_ENDPOINT_URL"
      set -gx AGY_BYOM_ORIG_AICODE_ENDPOINT_URL "$AICODE_ENDPOINT_URL"
    end
    set -l _agy_byom_vars "CLOUD_CODE_URL,GOOGLE_GEMINI_BASE_URL,AICODE_ENDPOINT_URL"
    if not set -q GEMINI_API_KEY; or test -z "$GEMINI_API_KEY"; or test "$GEMINI_API_KEY" = "agy-byom-local"
      set -gx GEMINI_API_KEY "agy-byom-local"
      set _agy_byom_vars "$_agy_byom_vars,GEMINI_API_KEY"
    end%s
    set -gx CLOUD_CODE_URL "%s"
    set -gx GOOGLE_GEMINI_BASE_URL "%s"
    set -gx AICODE_ENDPOINT_URL "%s"
    set -gx AGY_BYOM_HOOK_ACTIVE "1"
    set -gx JETSKI_MCP_ENV_RESTORE_PREFIX "$_agy_byom_prefix"
    set -gx JETSKI_MCP_ENV_RESTORE_VARS "$_agy_byom_vars"
  end
else if test "$_agy_byom_resolving" != "1"; and set -q AGY_BYOM_HOOK_ACTIVE; and test "$AGY_BYOM_HOOK_ACTIVE" = "1"
  if set -q AGY_BYOM_ORIG_CLOUD_CODE_URL
    set -gx CLOUD_CODE_URL "$AGY_BYOM_ORIG_CLOUD_CODE_URL"
  else
    set -e CLOUD_CODE_URL
  end
  if set -q AGY_BYOM_ORIG_GOOGLE_GEMINI_BASE_URL
    set -gx GOOGLE_GEMINI_BASE_URL "$AGY_BYOM_ORIG_GOOGLE_GEMINI_BASE_URL"
  else
    set -e GOOGLE_GEMINI_BASE_URL
  end
  if set -q AGY_BYOM_ORIG_AICODE_ENDPOINT_URL
    set -gx AICODE_ENDPOINT_URL "$AGY_BYOM_ORIG_AICODE_ENDPOINT_URL"
  else
    set -e AICODE_ENDPOINT_URL
  end
  if set -q GEMINI_API_KEY; and test "$GEMINI_API_KEY" = "agy-byom-local"
    set -e GEMINI_API_KEY
  end%s
  set -e AGY_BYOM_HOOK_ACTIVE AGY_BYOM_ORIG_CLOUD_CODE_URL AGY_BYOM_ORIG_GOOGLE_GEMINI_BASE_URL AGY_BYOM_ORIG_AICODE_ENDPOINT_URL JETSKI_MCP_ENV_RESTORE_PREFIX JETSKI_MCP_ENV_RESTORE_VARS
end
%s
`, hookMarkerBegin, vscodeTagLine, antigravityIDEProductName, vscodeBranch, baseURL, sslExport, baseURL, baseURL, baseURL, sslScrub, hookMarkerEnd)
	return writeFileAtomicPreserveMode(path, []byte(content), 0o600)
}

func upsertMarkerBlock(path, block string) error {
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil && len(raw) > 0 {
		bak := path + ".agy-byom.bak"
		if _, berr := os.Stat(bak); os.IsNotExist(berr) {
			if werr := os.WriteFile(bak, raw, 0o600); werr != nil {
				return fmt.Errorf("write backup %s: %w", bak, werr)
			}
		}
	}
	content := stripMarkerBlock(string(raw))
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += "\n" + block
	return writeFileAtomicPreserveMode(path, []byte(content), 0o644)
}

func removeMarkerBlock(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	cleaned := stripMarkerBlock(string(raw))
	if cleaned == string(raw) {
		return nil
	}
	return writeFileAtomicPreserveMode(path, []byte(cleaned), 0o644)
}

func writeFileAtomicPreserveMode(path string, data []byte, defaultMode os.FileMode) error {
	mode := defaultMode
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".agy-byom-rc-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if runtime.GOOS != "windows" {
		_ = tmp.Chmod(mode)
	}
	_, werr := tmp.Write(data)
	var serr error
	if werr == nil {
		serr = tmp.Sync()
	}
	cerr := tmp.Close()
	if werr != nil || serr != nil || cerr != nil {
		_ = os.Remove(tmpName)
		if werr != nil {
			return werr
		}
		if serr != nil {
			return serr
		}
		return cerr
	}
	return os.Rename(tmpName, path)
}

func stripMarkerBlock(text string) string {
	start := strings.Index(text, hookMarkerBegin)
	if start < 0 {
		return text
	}
	end := strings.Index(text[start:], hookMarkerEnd)
	if end < 0 {
		return text
	}
	endPos := start + end + len(hookMarkerEnd)
	if endPos < len(text) && text[endPos] == '\n' {
		endPos++
	}
	before := strings.TrimRight(text[:start], "\n")
	after := strings.TrimLeft(text[endPos:], "\n")
	if before == "" {
		return after
	}
	if after == "" {
		return before + "\n"
	}
	return before + "\n\n" + after
}
