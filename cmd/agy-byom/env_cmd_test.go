package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildPlainAgyEnvOmitsGeminiAPIKey(t *testing.T) {
	vars := buildPlainAgyEnv("http://127.0.0.1:24180", "/tmp/ca-bundle.pem")
	got := map[string]string{}
	for _, v := range vars {
		got[v.Key] = v.Value
	}
	for _, key := range []string{"CLOUD_CODE_URL", "GOOGLE_GEMINI_BASE_URL", "AICODE_ENDPOINT_URL"} {
		if got[key] != "http://127.0.0.1:24180" {
			t.Fatalf("%s = %q, want gateway base URL", key, got[key])
		}
	}
	if got["GOOGLE_API_KEY"] != "agy-byom-local" {
		t.Fatalf("GOOGLE_API_KEY = %q, want agy-byom-local", got["GOOGLE_API_KEY"])
	}
	if got["SSL_CERT_FILE"] != "/tmp/ca-bundle.pem" {
		t.Fatalf("SSL_CERT_FILE = %q, want bundle path", got["SSL_CERT_FILE"])
	}
	if _, exists := got["GEMINI_API_KEY"]; exists {
		t.Fatalf("plain agy env helper must omit GEMINI_API_KEY (#62): %+v", got)
	}
}

func TestFormatShellEnvFormats(t *testing.T) {
	vars := buildPlainAgyEnv("http://127.0.0.1:24180", "/tmp/it's-ca.pem")
	shOut, err := formatShellEnv(vars, "zsh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shOut, "export CLOUD_CODE_URL='http://127.0.0.1:24180'") ||
		!strings.Contains(shOut, "export GOOGLE_API_KEY='agy-byom-local'") ||
		!strings.Contains(shOut, `export SSL_CERT_FILE='/tmp/it'\''s-ca.pem'`) {
		t.Fatalf("unexpected sh output:\n%s", shOut)
	}
	fishOut, err := formatShellEnv(vars, "fish")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fishOut, "set -gx GOOGLE_API_KEY 'agy-byom-local'") {
		t.Fatalf("unexpected fish output:\n%s", fishOut)
	}
	psOut, err := formatShellEnv(vars, "powershell")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(psOut, "$env:GOOGLE_API_KEY = 'agy-byom-local'") ||
		!strings.Contains(psOut, "$env:SSL_CERT_FILE = '/tmp/it''s-ca.pem'") {
		t.Fatalf("unexpected powershell output:\n%s", psOut)
	}
	if _, err := formatShellEnv(vars, "cmd-unknown"); err == nil {
		t.Fatal("expected error for unsupported shell")
	}
}

func TestCmdEnvJSONAndHelp(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	var buf bytes.Buffer
	if err := cmdEnvWithWriter([]string{"--config", cfgPath, "--json"}, &buf); err != nil {
		t.Fatalf("cmdEnv --json: %v", err)
	}
	var parsed struct {
		OK  bool              `json:"ok"`
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, buf.String())
	}
	if !parsed.OK || parsed.Env["GOOGLE_API_KEY"] != "agy-byom-local" {
		t.Fatalf("unexpected payload: %+v", parsed)
	}
	if _, hasGemini := parsed.Env["GEMINI_API_KEY"]; hasGemini {
		t.Fatalf("GEMINI_API_KEY must not be set: %+v", parsed.Env)
	}
	if err := cmdEnvWithWriter([]string{"--help"}, &buf); err != nil {
		t.Fatalf("cmdEnv --help: %v", err)
	}
}
