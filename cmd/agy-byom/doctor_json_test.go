package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// countingGateway serves the endpoints the doctor reads and counts every
// request, so a test can prove that the doctor did not talk to the gateway.
func countingGateway(t *testing.T, hits *int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(hits, 1)
		switch r.URL.Path {
		case "/api/v1/overview":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"endpoint": "http://127.0.0.1:24180",
				"update":   map[string]any{},
			})
		case "/healthz":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// jsonErrorObject decodes the one JSON error object a failing diagnostic
// command must print.
func jsonErrorObject(t *testing.T, stdout string) (ok bool, message string) {
	t.Helper()
	var doc struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("expected exactly one JSON error object: %v\n%s", err, stdout)
	}
	return doc.OK, doc.Error
}

// TestDoctorRejectsFixWithJSON makes sure `doctor --fix --json` and
// `doctor --json --fix` are refused before anything is touched: no vault
// read, no network call, no repair.
func TestDoctorRejectsFixWithJSON(t *testing.T) {
	for _, args := range [][]string{
		{"--fix", "--json"},
		{"--json", "--fix"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			home := cliEnv(t)
			var hits int32
			srv := countingGateway(t, &hits)
			cfgPath := writeVault(t, home, gatewayPort(t, srv), nil)

			full := append(append([]string{}, args...), "--config", cfgPath)
			stdout, stderr, err := runCLI(t, func() error { return cmdDoctor(full) })
			if err != errSilent {
				t.Fatalf("a refused combination must fail silently after reporting itself, got %v", err)
			}
			ok, message := jsonErrorObject(t, stdout)
			if ok || message == "" {
				t.Fatalf("the JSON error object must carry the failure: ok=%v message=%q", ok, message)
			}
			if !strings.Contains(message, "agy-byom fix --json") || !strings.Contains(message, "agy-byom doctor --json") {
				t.Fatalf("the error must tell the user what to run: %q", message)
			}
			if stderr != "" {
				t.Fatalf("no human error line next to the JSON object:\n%s", stderr)
			}
			if n := atomic.LoadInt32(&hits); n != 0 {
				t.Fatalf("the combination must be refused before any network call (%d requests)", n)
			}
			// The repair must not have run: it would have written the
			// Antigravity settings files.
			for _, name := range []string{"antigravity-settings.json", "hub-settings.json", "ide-settings.json"} {
				if _, err := os.Stat(filepath.Join(home, name)); err == nil {
					t.Fatalf("the repair must not have run: %s exists", name)
				}
			}
		})
	}
}

// TestDoctorFlagErrorIsOneJSONObject makes sure a bad flag is one JSON error
// object under --json, that the human mode keeps its plain message, and that
// --help still succeeds.
func TestDoctorFlagErrorIsOneJSONObject(t *testing.T) {
	home := cliEnv(t)
	cfgPath := filepath.Join(home, "config.json")

	stdout, stderr, err := runCLI(t, func() error {
		return cmdDoctor([]string{"--json", "--config", cfgPath, "--bogus-flag"})
	})
	if err != errSilent {
		t.Fatalf("a bad flag must fail silently after reporting itself, got %v", err)
	}
	ok, message := jsonErrorObject(t, stdout)
	if ok || message == "" {
		t.Fatalf("the JSON error object must carry the failure: ok=%v message=%q", ok, message)
	}
	if !strings.Contains(message, "bogus-flag") {
		t.Fatalf("the error must name the offending flag: %q", message)
	}
	if stderr != "" {
		t.Fatalf("no human error line next to the JSON object:\n%s", stderr)
	}

	// Human mode keeps the plain error: main prints it, the command does
	// not print a JSON object.
	stdout, _, err = runCLI(t, func() error { return cmdDoctor([]string{"--bogus-flag"}) })
	if err == nil || err == errSilent {
		t.Fatalf("a bad flag must fail in human mode too, got %v", err)
	}
	if strings.Contains(stdout, "{") {
		t.Fatalf("the human mode must not print a JSON object:\n%s", stdout)
	}

	// --help exits successfully.
	if _, _, err := runCLI(t, func() error { return cmdDoctor([]string{"--help"}) }); err != nil {
		t.Fatalf("--help must succeed, got %v", err)
	}
}

// TestDoctorVaultErrorIsOneJSONObject makes sure a vault that cannot be read
// is one JSON error object under --json.
func TestDoctorVaultErrorIsOneJSONObject(t *testing.T) {
	home := cliEnv(t)
	broken := filepath.Join(home, "broken-vault.json")
	if err := os.WriteFile(broken, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err := runCLI(t, func() error {
		return cmdDoctor([]string{"--json", "--config", broken})
	})
	if err != errSilent {
		t.Fatalf("a broken vault must fail silently after reporting itself, got %v", err)
	}
	ok, message := jsonErrorObject(t, stdout)
	if ok || message == "" {
		t.Fatalf("the JSON error object must carry the failure: ok=%v message=%q", ok, message)
	}
	if stderr != "" {
		t.Fatalf("no human error line next to the JSON object:\n%s", stderr)
	}
}
