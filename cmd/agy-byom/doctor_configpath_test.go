package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// gatewayOverviewServer serves the overview payload the doctor reads.
func gatewayOverviewServer(t *testing.T, payload map[string]any) *httptest.Server {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/overview":
			_, _ = w.Write(raw)
		case "/healthz":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// gatewayPort returns the port of a test server.
func gatewayPort(t *testing.T, srv *httptest.Server) int {
	t.Helper()
	port, err := strconv.Atoi(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	if err != nil {
		t.Fatalf("parse the test server URL %q: %v", srv.URL, err)
	}
	return port
}

// doctorWarnings collects the warnings of a doctor JSON payload.
func doctorWarnings(t *testing.T, stdout string) []any {
	t.Helper()
	var out map[string]any
	if jerr := json.Unmarshal([]byte(stdout), &out); jerr != nil {
		t.Fatalf("doctor did not print JSON: %s", stdout)
	}
	warnings, _ := out["warnings"].([]any)
	return warnings
}

// TestDoctorJSONReportsGatewayConfigPath checks that doctor tells the user
// which vault the running gateway uses, so a mismatch with the CLI is
// visible instead of silently showing two different provider lists.
func TestDoctorJSONReportsGatewayConfigPath(t *testing.T) {
	home := cliEnv(t)
	otherVault := filepath.Join(t.TempDir(), "somewhere", "else", "config.json")
	srv := gatewayOverviewServer(t, map[string]any{
		"endpoint":   "http://127.0.0.1:24180",
		"configPath": otherVault,
		"update":     map[string]any{},
	})
	cfgPath := writeVault(t, home, gatewayPort(t, srv), nil)

	stdout, _, err := runCLI(t, func() error {
		return cmdDoctor([]string{"--config", cfgPath, "--json", "--no-picker"})
	})
	if err != nil && err != errSilent {
		t.Fatalf("doctor: %v", err)
	}
	var out map[string]any
	if jerr := json.Unmarshal([]byte(stdout), &out); jerr != nil {
		t.Fatalf("doctor did not print JSON: %s", stdout)
	}
	got, _ := out["gatewayConfigPath"].(string)
	if got != otherVault {
		t.Fatalf("gatewayConfigPath = %q, want %q", got, otherVault)
	}
	if out["configPath"] != cfgPath {
		t.Fatalf("configPath = %v, want the CLI's own vault %q", out["configPath"], cfgPath)
	}
	joined := ""
	for _, w := range doctorWarnings(t, stdout) {
		if s, ok := w.(string); ok {
			joined += " " + s
		} else {
			joined += " " + toString(w)
		}
	}
	if !strings.Contains(strings.ToLower(joined), "config") {
		t.Fatalf("a config-path mismatch must be reported as a warning: %v", joined)
	}
	// The warning must be actionable: it names both paths and says what to
	// do about it. doctor formats paths with %q, which escapes backslashes on Windows.
	for _, want := range []string{strconv.Quote(cfgPath), strconv.Quote(otherVault), "AGY_BYOM_CONFIG_DIR"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("the warning must name %s so the user can act on it: %v", want, joined)
		}
	}
}

// TestDoctorJSONNoWarningWhenPathsMatch makes sure a normal setup does not
// produce a scary warning.
func TestDoctorJSONNoWarningWhenPathsMatch(t *testing.T) {
	home := cliEnv(t)
	// The gateway reports the same vault the CLI uses: the real path of the
	// vault, not a placeholder.
	vault := filepath.Join(home, "config.json")
	srv := gatewayOverviewServer(t, map[string]any{
		"endpoint":   "http://127.0.0.1:24180",
		"configPath": vault,
		"update":     map[string]any{},
	})
	cfgPath := writeVault(t, home, gatewayPort(t, srv), nil)

	stdout, _, err := runCLI(t, func() error {
		return cmdDoctor([]string{"--config", cfgPath, "--json", "--no-picker"})
	})
	if err != nil && err != errSilent {
		t.Fatalf("doctor: %v", err)
	}
	for _, w := range doctorWarnings(t, stdout) {
		if strings.Contains(strings.ToLower(toString(w)), "config") {
			t.Fatalf("matching paths must not warn: %v", w)
		}
	}
}

// TestDoctorJSONIgnoresRelativeGatewayPath makes sure a gateway that reports
// a relative vault path does not produce a false mismatch: the path cannot be
// resolved confidently, so it is reported as unknown instead.
func TestDoctorJSONIgnoresRelativeGatewayPath(t *testing.T) {
	home := cliEnv(t)
	srv := gatewayOverviewServer(t, map[string]any{
		"endpoint":   "http://127.0.0.1:24180",
		"configPath": "config.json",
		"update":     map[string]any{},
	})
	cfgPath := writeVault(t, home, gatewayPort(t, srv), nil)

	stdout, _, err := runCLI(t, func() error {
		return cmdDoctor([]string{"--config", cfgPath, "--json", "--no-picker"})
	})
	if err != nil && err != errSilent {
		t.Fatalf("doctor: %v", err)
	}
	var out map[string]any
	if jerr := json.Unmarshal([]byte(stdout), &out); jerr != nil {
		t.Fatalf("doctor did not print JSON: %s", stdout)
	}
	if got, _ := out["gatewayConfigPath"].(string); got != "" {
		t.Fatalf("gatewayConfigPath = %q, want an unknown path", got)
	}
	for _, w := range doctorWarnings(t, stdout) {
		if strings.Contains(strings.ToLower(toString(w)), "different vaults") {
			t.Fatalf("a relative gateway path must not be reported as a mismatch: %v", w)
		}
	}
}

// TestDoctorTextShowsUnknownGatewayPath makes sure the human output says
// that the gateway's vault is unknown instead of silently omitting it.
func TestDoctorTextShowsUnknownGatewayPath(t *testing.T) {
	home := cliEnv(t)
	srv := gatewayOverviewServer(t, map[string]any{
		"endpoint": "http://127.0.0.1:24180",
		"update":   map[string]any{},
	})
	cfgPath := writeVault(t, home, gatewayPort(t, srv), nil)

	stdout, _, err := runCLI(t, func() error {
		return cmdDoctor([]string{"--config", cfgPath, "--no-picker"})
	})
	if err != nil && err != errSilent {
		t.Fatalf("doctor: %v", err)
	}
	if !strings.Contains(strings.ToLower(stdout), "unknown") {
		t.Fatalf("the unknown gateway vault must be shown:\n%s", stdout)
	}
}

// TestDoctorTextShowsBothConfigPaths makes sure the human output names both
// paths, because that is where the user looks when the model list differs.
func TestDoctorTextShowsBothConfigPaths(t *testing.T) {
	home := cliEnv(t)
	otherVault := filepath.Join(t.TempDir(), "elsewhere", "config.json")
	srv := gatewayOverviewServer(t, map[string]any{
		"endpoint":   "http://127.0.0.1:24180",
		"configPath": otherVault,
		"update":     map[string]any{},
	})
	cfgPath := writeVault(t, home, gatewayPort(t, srv), nil)

	stdout, _, err := runCLI(t, func() error {
		return cmdDoctor([]string{"--config", cfgPath, "--no-picker"})
	})
	if err != nil && err != errSilent {
		t.Fatalf("doctor: %v", err)
	}
	if !strings.Contains(stdout, otherVault) {
		t.Fatalf("the gateway's config path must be shown:\n%s", stdout)
	}
	if !strings.Contains(stdout, cfgPath) {
		t.Fatalf("the CLI's config path must be shown:\n%s", stdout)
	}
}

func toString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
