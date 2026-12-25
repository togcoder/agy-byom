package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// statusGateway serves /api/v1/overview with the given handler.
func statusGateway(t *testing.T, h http.HandlerFunc) (cfgPath string) {
	t.Helper()
	home := cliEnv(t)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	port, err := strconv.Atoi(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	if err != nil {
		t.Fatalf("parse the test server URL %q: %v", srv.URL, err)
	}
	return writeVault(t, home, port, nil)
}

// TestStatusJSONRejectsBadGatewayAnswers makes sure a gateway that answers
// with an error status, with a body that cannot be read or with a payload
// that is not a JSON object is ONE JSON error object under --json, and a
// non-zero exit.
func TestStatusJSONRejectsBadGatewayAnswers(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name: "an error status",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"error":"boom"}`)
			},
		},
		{
			name: "a null payload",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, `null`)
			},
		},
		{
			name: "an array payload",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, `[1,2,3]`)
			},
		},
		{
			name: "a body that cannot be read",
			handler: func(w http.ResponseWriter, r *http.Request) {
				// The announced length is bigger than what is written:
				// the client sees a truncated body.
				w.Header().Set("Content-Length", "64")
				_, _ = io.WriteString(w, `{}`)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfgPath := statusGateway(t, tc.handler)
			stdout, stderr, err := runCLI(t, func() error {
				return cmdStatus([]string{"--config", cfgPath, "--json"})
			})
			if err != errSilent {
				t.Fatalf("a broken answer must fail silently after reporting itself, got %v", err)
			}
			ok, message := jsonErrorObject(t, stdout)
			if ok || message == "" {
				t.Fatalf("the JSON error object must carry the failure: ok=%v message=%q", ok, message)
			}
			if stderr != "" {
				t.Fatalf("no human error line next to the JSON object:\n%s", stderr)
			}
		})
	}
}

// TestStatusFlagErrorIsOneJSONObject makes sure a bad flag under --json is
// one JSON error object, that the human mode keeps its plain message and
// that --help exits 0.
func TestStatusFlagErrorIsOneJSONObject(t *testing.T) {
	home := cliEnv(t)
	cfgPath := filepath.Join(home, "config.json")

	stdout, stderr, err := runCLI(t, func() error {
		return cmdStatus([]string{"--json", "--config", cfgPath, "--bogus-flag"})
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

	// Human mode keeps the plain error.
	stdout, _, err = runCLI(t, func() error { return cmdStatus([]string{"--bogus-flag"}) })
	if err == nil || err == errSilent {
		t.Fatalf("a bad flag must fail in human mode too, got %v", err)
	}
	if strings.Contains(stdout, "{") {
		t.Fatalf("the human mode must not print a JSON object:\n%s", stdout)
	}

	// --help exits successfully.
	if _, _, err := runCLI(t, func() error { return cmdStatus([]string{"--help"}) }); err != nil {
		t.Fatalf("--help must succeed, got %v", err)
	}
}

// TestCheckUpdateFlagErrorIsOneJSONObject makes sure a bad flag under --json
// is one JSON error object for check-update too.
func TestCheckUpdateFlagErrorIsOneJSONObject(t *testing.T) {
	cliEnv(t)
	stdout, stderr, err := runCLI(t, func() error {
		return cmdCheckUpdate([]string{"--json", "--bogus-flag"})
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

	// Human mode keeps the plain error.
	stdout, _, err = runCLI(t, func() error { return cmdCheckUpdate([]string{"--bogus-flag"}) })
	if err == nil || err == errSilent {
		t.Fatalf("a bad flag must fail in human mode too, got %v", err)
	}
	if strings.Contains(stdout, "{") {
		t.Fatalf("the human mode must not print a JSON object:\n%s", stdout)
	}

	// --help exits successfully.
	if _, _, err := runCLI(t, func() error { return cmdCheckUpdate([]string{"--help"}) }); err != nil {
		t.Fatalf("--help must succeed, got %v", err)
	}
}
