package antigravity

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

type fakeGateway struct {
	envPath string
	baseURL string
	srv     *httptest.Server
}

// installHookWithFakeGateway installs the env hook pointing at a local
// /healthz stub and returns the generated script path plus the gateway URL.
func installHookWithFakeGateway(t *testing.T, shell string) fakeGateway {
	t.Helper()
	return installHookWithFakeGatewayCfg(t, shell, nil)
}

// installHookWithFakeGatewayCfg is installHookWithFakeGateway with an optional
// config mutation applied before the hook is generated.
func installHookWithFakeGatewayCfg(t *testing.T, shell string, mutate func(*config.Config)) fakeGateway {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env hook only")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not available")
	}
	_, cfg := isolateSyncEnv(t)
	t.Setenv("SHELL", shell)
	t.Setenv("ZDOTDIR", "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			_, _ = w.Write([]byte("ok"))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	cfg.Server.Port = srv.Listener.Addr().(*net.TCPAddr).Port
	if mutate != nil {
		mutate(&cfg)
	}

	if _, err := InstallDesktopHook(cfg); err != nil {
		t.Fatalf("InstallDesktopHook: %v", err)
	}
	envPath, err := envScriptPath()
	if err != nil {
		t.Fatal(err)
	}
	return fakeGateway{envPath: envPath, baseURL: srv.URL, srv: srv}
}

const hookProbeVars = "CLOUD_CODE_URL GOOGLE_GEMINI_BASE_URL AICODE_ENDPOINT_URL GEMINI_API_KEY AGY_BYOM_HOOK_ACTIVE"

// runPOSIXHook sources env.sh in /bin/sh with exactly the given variables
// (plus PATH) and returns the probe variables it ends up with.
func runPOSIXHook(t *testing.T, scriptPath string, vars map[string]string) map[string]string {
	t.Helper()
	script := `. "$1"
for v in ` + hookProbeVars + `; do
  eval "val=\${$v:-}"
  printf '%s=%s\n' "$v" "$val"
done
printf '_agy_byom_resolving=%s\n' "${_agy_byom_resolving:-}"`
	cmd := exec.Command("/bin/sh", "-c", script, "sh", scriptPath)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	for k, v := range vars {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sourcing hook: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			got[k] = v
		}
	}
	if got["_agy_byom_resolving"] != "" {
		t.Fatalf("hook leaked its helper variable: %q", got["_agy_byom_resolving"])
	}
	return got
}

const (
	ideLinuxCache = "/home/u/.config/Antigravity IDE/CachedData/0218207"
	ideMacCache   = "/Users/u/Library/Application Support/Antigravity IDE/CachedData/0218207"
)

func TestEnvHookInjectsForAntigravityLaunchers(t *testing.T) {
	gw := installHookWithFakeGateway(t, "/bin/sh")

	cases := []struct {
		name string
		vars map[string]string
	}{
		{"desktop app", map[string]string{"ANTIGRAVITY_RESOLVING_ENVIRONMENT": "1"}},
		{"IDE linux user-data", map[string]string{
			"VSCODE_RESOLVING_ENVIRONMENT": "1",
			"VSCODE_CODE_CACHE_PATH":       ideLinuxCache,
		}},
		{"IDE macOS user-data", map[string]string{
			"VSCODE_RESOLVING_ENVIRONMENT": "1",
			"VSCODE_CODE_CACHE_PATH":       ideMacCache,
		}},
		{"IDE custom user-data-dir, matched by NLS install path", map[string]string{
			"VSCODE_RESOLVING_ENVIRONMENT": "1",
			"VSCODE_CODE_CACHE_PATH":       "/tmp/custom-profile/CachedData/0218207",
			"VSCODE_NLS_CONFIG":            `{"defaultMessagesFile":"/opt/Antigravity IDE/resources/app/out/nls.messages.json"}`,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runPOSIXHook(t, gw.envPath, tc.vars)
			for _, k := range []string{"CLOUD_CODE_URL", "GOOGLE_GEMINI_BASE_URL", "AICODE_ENDPOINT_URL"} {
				if got[k] != gw.baseURL {
					t.Errorf("%s = %q, want %q", k, got[k], gw.baseURL)
				}
			}
			if got["GEMINI_API_KEY"] != "agy-byom-local" || got["AGY_BYOM_HOOK_ACTIVE"] != "1" {
				t.Errorf("vars = %v", got)
			}
		})
	}
}

func TestEnvHookIgnoresOtherVSCodeForks(t *testing.T) {
	gw := installHookWithFakeGateway(t, "/bin/sh")

	for name, vars := range map[string]map[string]string{
		"vscode": {
			"VSCODE_RESOLVING_ENVIRONMENT": "1",
			"VSCODE_CODE_CACHE_PATH":       "/home/u/.config/Code/CachedData/abc",
			"VSCODE_NLS_CONFIG":            `{"defaultMessagesFile":"/usr/share/code/resources/app/out/nls.messages.json"}`,
		},
		"cursor": {
			"VSCODE_RESOLVING_ENVIRONMENT": "1",
			"VSCODE_CODE_CACHE_PATH":       "/home/u/.config/Cursor/CachedData/abc",
		},
		"plain login shell": {},
		"IDE terminal without resolve flag": {
			"VSCODE_CODE_CACHE_PATH": ideLinuxCache,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := runPOSIXHook(t, gw.envPath, vars)
			for _, k := range strings.Fields(hookProbeVars) {
				if got[k] != "" {
					t.Errorf("%s leaked: %q", k, got[k])
				}
			}
		})
	}
}

func TestEnvHookScrubsChildShellsOfAntigravityIDE(t *testing.T) {
	gw := installHookWithFakeGateway(t, "/bin/sh")

	// An integrated terminal inherits the resolved variables plus the IDE's
	// VSCODE_* variables, but never the resolve flag itself.
	got := runPOSIXHook(t, gw.envPath, map[string]string{
		"VSCODE_CODE_CACHE_PATH":               ideLinuxCache,
		"CLOUD_CODE_URL":                       gw.baseURL,
		"GOOGLE_GEMINI_BASE_URL":               gw.baseURL,
		"AICODE_ENDPOINT_URL":                  gw.baseURL,
		"GEMINI_API_KEY":                       "agy-byom-local",
		"AGY_BYOM_HOOK_ACTIVE":                 "1",
		"AGY_BYOM_ORIG_GOOGLE_GEMINI_BASE_URL": "https://user.example",
	})
	want := map[string]string{
		"CLOUD_CODE_URL":         "",
		"GOOGLE_GEMINI_BASE_URL": "https://user.example",
		"AICODE_ENDPOINT_URL":    "",
		"GEMINI_API_KEY":         "",
		"AGY_BYOM_HOOK_ACTIVE":   "",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestEnvHookSkipsIDEWhenGatewayDown(t *testing.T) {
	gw := installHookWithFakeGateway(t, "/bin/sh")
	gw.srv.Close()
	got := runPOSIXHook(t, gw.envPath, map[string]string{
		"VSCODE_RESOLVING_ENVIRONMENT": "1",
		"VSCODE_CODE_CACHE_PATH":       ideLinuxCache,
	})
	if got["CLOUD_CODE_URL"] != "" || got["AGY_BYOM_HOOK_ACTIVE"] != "" {
		t.Fatalf("hook injected with gateway down: %v", got)
	}
}

func TestFishHookMatchesAntigravityIDE(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env hook only")
	}
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("fish not installed")
	}
	installHookWithFakeGateway(t, fish)
	home := os.Getenv("HOME")
	hook := filepath.Join(home, ".config", "fish", "conf.d", "agy-byom.fish")
	run := func(vars map[string]string) string {
		cmd := exec.Command(fish, "--no-config", "-c", `source $argv[1]; echo "CLOUD_CODE_URL=$CLOUD_CODE_URL"`, hook)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
		for k, v := range vars {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fish: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if out := run(map[string]string{
		"VSCODE_RESOLVING_ENVIRONMENT": "1",
		"VSCODE_CODE_CACHE_PATH":       ideMacCache,
	}); out == "CLOUD_CODE_URL=" {
		t.Errorf("fish hook did not inject for Antigravity IDE")
	}
	if out := run(map[string]string{
		"VSCODE_RESOLVING_ENVIRONMENT": "1",
		"VSCODE_CODE_CACHE_PATH":       "/home/u/.config/Code/CachedData/x",
	}); out != "CLOUD_CODE_URL=" {
		t.Errorf("fish hook injected for VS Code: %s", out)
	}
}

func TestInstallDesktopHookIPv6AndFishSyntax(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env hook only")
	}
	_, cfg := isolateSyncEnv(t)
	home := os.Getenv("HOME")
	t.Setenv("SHELL", "/usr/bin/fish")
	t.Setenv("ZDOTDIR", "")
	cfg.Server.Host = "::1"
	cfg.Server.Port = 24185

	st, err := InstallDesktopHook(cfg)
	if err != nil {
		t.Fatalf("InstallDesktopHook: %v", err)
	}
	if !st.Installed {
		t.Fatalf("expected desktop hook installed, got %+v", st)
	}

	envRaw, err := os.ReadFile(st.EnvFile)
	if err != nil {
		t.Fatalf("read env.sh: %v", err)
	}
	envStr := string(envRaw)
	if !strings.Contains(envStr, "http://[::1]:24185/healthz") || strings.Contains(envStr, "127.0.0.1") {
		t.Fatalf("env.sh did not use EndpointBase IPv6 URL:\n%s", envStr)
	}

	fishPath := filepath.Join(home, ".config", "fish", "conf.d", "agy-byom.fish")
	fishRaw, err := os.ReadFile(fishPath)
	if err != nil {
		t.Fatalf("read fish hook: %v", err)
	}
	fishStr := string(fishRaw)
	if !strings.Contains(fishStr, "http://[::1]:24185/healthz") || strings.Contains(fishStr, "127.0.0.1") {
		t.Fatalf("fish hook did not use EndpointBase IPv6 URL:\n%s", fishStr)
	}
	if strings.Contains(fishStr, " -a ") || strings.Contains(fishStr, " -o ") {
		t.Fatalf("fish hook still uses unsafe test -a/-o operators:\n%s", fishStr)
	}
	for _, want := range []string{
		`set -gx JETSKI_MCP_ENV_RESTORE_PREFIX "$_agy_byom_prefix"`,
		`set -gx JETSKI_MCP_ENV_RESTORE_VARS "$_agy_byom_vars"`,
		`JETSKI_MCP_ENV_RESTORE_PREFIX JETSKI_MCP_ENV_RESTORE_VARS`,
		`not set -q AGY_BYOM_HOOK_ACTIVE`,
	} {
		if !strings.Contains(fishStr, want) {
			t.Fatalf("fish hook missing %q:\n%s", want, fishStr)
		}
	}
}

// TestWindowsLaunchScriptCRLFAndASCII pins #34 part 2: cmd.exe needs CRLF
// line endings and an ASCII REM line; an LF file with a UTF-8 em dash makes
// cmd.exe misparse the REM line.
func TestWindowsLaunchScriptCRLFAndASCII(t *testing.T) {
	script := windowsLaunchScript("http://127.0.0.1:24180")
	if strings.Contains(script, "—") {
		t.Fatalf("launch script contains a non-ASCII dash:\n%q", script)
	}
	if strings.Contains(strings.ReplaceAll(script, "\r\n", ""), "\n") {
		t.Fatalf("launch script has a bare LF line ending:\n%q", script)
	}
	if !strings.HasPrefix(script, "@echo off\r\nREM Generated by agy-byom - launches") {
		t.Fatalf("launch script start changed:\n%q", script)
	}
	if !strings.Contains(script, `set "GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:24180"`) {
		t.Fatalf("launch script missing base URL:\n%q", script)
	}
	if !strings.HasSuffix(script, ")\r\n") {
		t.Fatalf("launch script should end with CRLF:\n%q", script)
	}
	// Antigravity IDE 2.10 installs to Programs\Antigravity IDE; the Desktop
	// App keeps priority when both are installed.
	app := strings.Index(script, `Programs\Antigravity\Antigravity.exe`)
	ide := strings.Index(script, `Programs\Antigravity IDE\Antigravity IDE.exe`)
	if app < 0 || ide < 0 || ide < app {
		t.Fatalf("launch script should look for the Desktop App, then the IDE:\n%q", script)
	}
}

func TestWindowsLaunchScriptWithBundle(t *testing.T) {
	bundle := `C:\Users\me\.config\agy-byom\certs\ca-bundle.pem`
	script := windowsLaunchScriptWithBundle("http://127.0.0.1:24180", bundle)
	if strings.Contains(strings.ReplaceAll(script, "\r\n", ""), "\n") {
		t.Fatalf("launch script has a bare LF line ending:\n%q", script)
	}
	for i := 0; i < len(script); i++ {
		if script[i] > 127 {
			t.Fatalf("launch script contains non-ASCII byte 0x%02x at %d", script[i], i)
		}
	}
	wantLine := `if "%SSL_CERT_FILE%"=="" set "SSL_CERT_FILE=` + bundle + `"`
	if !strings.Contains(script, wantLine) {
		t.Fatalf("launch script missing guarded SSL_CERT_FILE line %q:\n%s", wantLine, script)
	}
}

// --- real-shell coverage: zsh RC delivery, ZDOTDIR, space-in-path ---

// installHookAt installs the hook with env.sh under dir (which may contain
// spaces, like macOS "Application Support") pointing at a /healthz stub.
func installHookAt(t *testing.T, dir, shell, zdotdir string) fakeGateway {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env hook only")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not available")
	}
	_, cfg := isolateSyncEnv(t)
	t.Setenv("SHELL", shell)
	t.Setenv("ZDOTDIR", zdotdir)
	t.Setenv("AGY_BYOM_CONFIG_DIR", dir)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			_, _ = w.Write([]byte("ok"))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	cfg.Server.Port = srv.Listener.Addr().(*net.TCPAddr).Port

	if _, err := InstallDesktopHook(cfg); err != nil {
		t.Fatalf("InstallDesktopHook: %v", err)
	}
	return fakeGateway{envPath: filepath.Join(dir, "env.sh"), baseURL: srv.URL, srv: srv}
}

// TestEnvHookTargetsNonEmptyZDOTDIR proves detectShellRCFiles writes the marker
// block into $ZDOTDIR (not $HOME) when ZDOTDIR is set — the layout real zsh
// reads — and that GetDesktopHookStatus reports the same file.
func TestEnvHookTargetsNonEmptyZDOTDIR(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env hook only")
	}
	dir, _ := isolateSyncEnv(t)
	zdot := filepath.Join(dir, "zdot dir")
	if err := os.MkdirAll(zdot, 0o755); err != nil {
		t.Fatal(err)
	}
	gw := installHookAt(t, filepath.Join(dir, "config dir"), "/bin/zsh", zdot)

	st := GetDesktopHookStatus()
	if !st.Installed || st.RCFile != filepath.Join(zdot, ".zlogin") {
		t.Fatalf("hook status = %+v, want installed with RCFile under ZDOTDIR", st)
	}
	for _, name := range []string{".zlogin", ".zshrc"} {
		raw, err := os.ReadFile(filepath.Join(zdot, name))
		if err != nil {
			t.Fatalf("%s not written under ZDOTDIR: %v", name, err)
		}
		if !strings.Contains(string(raw), hookMarkerBegin) {
			t.Fatalf("%s missing marker block", name)
		}
		if !strings.Contains(string(raw), `"`+gw.envPath+`"`) {
			t.Fatalf("%s does not quote the space-containing env.sh path: %s", name, raw)
		}
	}
	for _, name := range []string{".zlogin", ".zshrc"} {
		if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), name)); err == nil {
			t.Fatalf("HOME/%s written despite non-empty ZDOTDIR", name)
		}
	}
}

// TestEnvHookSpaceInEnvPath quotes the env.sh path like the real macOS install
// ("~/Library/Application Support/agy-byom/env.sh") and sources it through
// /bin/sh -c, proving the marker block and SSL_CERT_FILE quoting survive spaces.
func TestEnvHookSpaceInEnvPath(t *testing.T) {
	dir, _ := isolateSyncEnv(t)
	cfgDir := filepath.Join(dir, "Application Support", "agy-byom")
	gw := installHookAt(t, cfgDir, "/bin/sh", "")

	if !strings.Contains(gw.envPath, " ") {
		t.Fatalf("test setup lost the space in %q", gw.envPath)
	}
	block, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".profile"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not available")
	}
	cmd := exec.Command("/bin/sh", "-c", string(block)+`
printf '%s\n' "$CLOUD_CODE_URL" "$AGY_BYOM_HOOK_ACTIVE"`)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "ANTIGRAVITY_RESOLVING_ENVIRONMENT=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sourcing marker block with space path: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 || lines[0] != gw.baseURL || lines[1] != "1" {
		t.Fatalf("space-path hook output = %q", out)
	}
}

// runZshRC starts a REAL zsh that loads the installed RC files (login and/or
// interactive) with a scrubbed environment, and returns the probe variables.
// Unlike runPOSIXHook this exercises the RC delivery path detectShellRCFiles
// targets, not just env.sh in isolation.
func runZshRC(t *testing.T, zsh, home, zdot string, flags []string, vars map[string]string) map[string]string {
	t.Helper()
	script := `for v in ` + hookProbeVars + ` SSL_CERT_FILE; do
  eval "val=\${$v:-}"
  printf '%s=%s\n' "$v" "$val"
done`
	args := append(append([]string{}, flags...), "-c", script)
	cmd := exec.Command(zsh, args...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"ZDOTDIR=" + zdot,
	}
	for k, v := range vars {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("zsh %v: %v\n%s", flags, err, out)
	}
	got := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			got[k] = v
		}
	}
	return got
}

// TestEnvHookRealZshLoginAndInteractive runs the installed hook through real
// zsh startup files: login injection, interactive scrub, login+interactive
// idempotence, and ZDOTDIR precedence over HOME.
func TestEnvHookRealZshLoginAndInteractive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env hook only")
	}
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh not installed")
	}
	dir, _ := isolateSyncEnv(t)
	home := os.Getenv("HOME")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	zdot := filepath.Join(dir, "zdot dir")
	if err := os.MkdirAll(zdot, 0o755); err != nil {
		t.Fatal(err)
	}
	// Decoy RC files in HOME: with ZDOTDIR set, zsh must never read them.
	for _, name := range []string{".zlogin", ".zshrc"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("echo HOME-RC-READ >&2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gw := installHookAt(t, filepath.Join(dir, "Application Support", "agy-byom"), zsh, zdot)
	injected := map[string]string{
		"CLOUD_CODE_URL":         gw.baseURL,
		"GOOGLE_GEMINI_BASE_URL": gw.baseURL,
		"AICODE_ENDPOINT_URL":    gw.baseURL,
		"GEMINI_API_KEY":         "agy-byom-local",
		"AGY_BYOM_HOOK_ACTIVE":   "1",
	}

	t.Run("login injects", func(t *testing.T) {
		got := runZshRC(t, zsh, home, zdot, []string{"-l"}, map[string]string{
			"ANTIGRAVITY_RESOLVING_ENVIRONMENT": "1",
		})
		for k, want := range injected {
			if got[k] != want {
				t.Errorf("%s = %q, want %q", k, got[k], want)
			}
		}
	})

	t.Run("login+interactive sources both RCs without double-inject", func(t *testing.T) {
		got := runZshRC(t, zsh, home, zdot, []string{"-l", "-i"}, map[string]string{
			"ANTIGRAVITY_RESOLVING_ENVIRONMENT": "1",
			"CLOUD_CODE_URL":                    "https://user.example",
		})
		if got["CLOUD_CODE_URL"] != gw.baseURL || got["AGY_BYOM_HOOK_ACTIVE"] != "1" {
			t.Errorf("vars = %v", got)
		}
	})

	t.Run("interactive child scrubs", func(t *testing.T) {
		vars := map[string]string{}
		for k, v := range injected {
			vars[k] = v
		}
		vars["AGY_BYOM_ORIG_GOOGLE_GEMINI_BASE_URL"] = "https://user.example"
		got := runZshRC(t, zsh, home, zdot, []string{"-i"}, vars)
		if got["CLOUD_CODE_URL"] != "" || got["GEMINI_API_KEY"] != "" || got["AGY_BYOM_HOOK_ACTIVE"] != "" {
			t.Errorf("scrub left vars behind: %v", got)
		}
		if got["GOOGLE_GEMINI_BASE_URL"] != "https://user.example" {
			t.Errorf("original not restored: %v", got)
		}
	})

	t.Run("IDE resolve flag routes only Antigravity", func(t *testing.T) {
		got := runZshRC(t, zsh, home, zdot, []string{"-l"}, map[string]string{
			"VSCODE_RESOLVING_ENVIRONMENT": "1",
			"VSCODE_CODE_CACHE_PATH":       ideMacCache,
		})
		if got["CLOUD_CODE_URL"] != gw.baseURL || got["AGY_BYOM_HOOK_ACTIVE"] != "1" {
			t.Errorf("IDE launch not routed: %v", got)
		}
		got = runZshRC(t, zsh, home, zdot, []string{"-l"}, map[string]string{
			"VSCODE_RESOLVING_ENVIRONMENT": "1",
			"VSCODE_CODE_CACHE_PATH":       "/Users/u/Library/Application Support/Code/CachedData/abc",
		})
		if got["CLOUD_CODE_URL"] != "" || got["AGY_BYOM_HOOK_ACTIVE"] != "" {
			t.Errorf("plain VS Code was routed: %v", got)
		}
	})
}
