package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

const agyModelsNative = `Fetching available models...
gemini-4-neon-high	Gemini 4 Neon (High)
gemini-pro-orchestrator	Orchestrator (Carbon)
claude-opus-5-5-high	Claude Opus 5.5 (High)
`

const agyModelsWithBYOM = agyModelsNative + `byom/minimax-m3.1-flash-high	MiniMax M3.1 Flash (High)
byom/minimax-m3.1-flash-low	MiniMax M3.1 Flash (Low)
byom/gpt-6.2-sol-medium	GPT-6.2-Sol (Medium)
`

func verifyCfg() config.Config {
	return config.Config{Providers: []config.ProviderConfig{
		{ID: "a", Enabled: true, Models: []config.ModelConfig{
			{ID: "MiniMax-M3.1-Flash", Enabled: true},
			{ID: "hidden-one", Enabled: true, Hidden: true},
			{ID: "off-model", Enabled: false},
		}},
		{ID: "b", Enabled: true, Models: []config.ModelConfig{{ID: "gpt-6.2-sol", Alias: "gpt-6.2-sol", Enabled: true}}},
		{ID: "disabled", Enabled: false, Models: []config.ModelConfig{{ID: "zzz", Enabled: true}}},
	}}
}

func TestParseAgyModels(t *testing.T) {
	rows := parseAgyModels(agyModelsWithBYOM)
	if len(rows) != 6 {
		t.Fatalf("want 6 rows (progress line dropped), got %d: %+v", len(rows), rows)
	}
	if rows[3].ID != "byom/minimax-m3.1-flash-high" || rows[3].Label != "MiniMax M3.1 Flash (High)" {
		t.Fatalf("unexpected row: %+v", rows[3])
	}
}

func TestExpectedPickerModelsSkipsHiddenDisabled(t *testing.T) {
	got := expectedPickerModels(verifyCfg())
	want := []string{"minimax-m3.1-flash", "gpt-6.2-sol"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i].AliasKey != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

// TestPickerMatchingIsStrict makes sure a model is only counted as listed
// when agy really shows that model. A model whose name merely starts or ends
// with the expected name is a different model.
func TestPickerMatchingIsStrict(t *testing.T) {
	cases := []struct {
		name        string
		cfg         config.Config
		row         string
		wantStatus  pickerStatus
		wantMissing []string
	}{
		{
			name: "a longer model name is not the expected one",
			cfg: config.Config{Providers: []config.ProviderConfig{{ID: "p", Enabled: true,
				Models: []config.ModelConfig{{ID: "model-a", Enabled: true}}}}},
			row:         "byom/model-a-pro\tModel A Pro\n",
			wantStatus:  pickerPartial,
			wantMissing: []string{"model-a"},
		},
		{
			name: "a shorter model name is not the expected one",
			cfg: config.Config{Providers: []config.ProviderConfig{{ID: "p", Enabled: true,
				Models: []config.ModelConfig{{ID: "model-a", Enabled: true}}}}},
			row:         "byom/model\tModel\n",
			wantStatus:  pickerPartial,
			wantMissing: []string{"model-a"},
		},
		{
			name: "another provider's model does not count",
			cfg: config.Config{Providers: []config.ProviderConfig{{ID: "anthropic", Enabled: true,
				Models: []config.ModelConfig{{ID: "claude-3", Enabled: true}}}}},
			row:         "byom/openai-claude-3\tClaude 3\n",
			wantStatus:  pickerPartial,
			wantMissing: []string{"claude-3"},
		},
		{
			name: "the effort variant of the model counts",
			cfg: config.Config{Providers: []config.ProviderConfig{{ID: "p", Enabled: true,
				Models: []config.ModelConfig{{ID: "model-a", Enabled: true}}}}},
			row:        "byom/model-a-xhigh\tModel A\n",
			wantStatus: pickerOK,
		},
		{
			name: "the provider-qualified form of a colliding alias counts",
			cfg: config.Config{Providers: []config.ProviderConfig{
				{ID: "a", Enabled: true, Models: []config.ModelConfig{{ID: "claude-3", Enabled: true}}},
				{ID: "b", Enabled: true, Models: []config.ModelConfig{{ID: "claude-3", Enabled: true}}},
			}},
			row:        "byom/claude-3\tClaude 3\nbyom/b/claude-3\tClaude 3\n",
			wantStatus: pickerOK,
		},
		{
			name: "a colliding alias is not satisfied by the other model's row",
			cfg: config.Config{Providers: []config.ProviderConfig{
				{ID: "a", Enabled: true, Models: []config.ModelConfig{{ID: "claude-3", Enabled: true}}},
				{ID: "b", Enabled: true, Models: []config.ModelConfig{{ID: "claude-3", Enabled: true}}},
			}},
			row:         "byom/claude-3\tClaude 3\n",
			wantStatus:  pickerPartial,
			wantMissing: []string{"b-claude-3"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := evaluatePicker(c.cfg, parseAgyModels(c.row))
			if r.Status != c.wantStatus {
				t.Fatalf("status %v want %v (missing %v)", r.Status, c.wantStatus, r.Missing)
			}
			if strings.Join(r.Missing, ",") != strings.Join(c.wantMissing, ",") {
				t.Fatalf("missing %v want %v", r.Missing, c.wantMissing)
			}
		})
	}
}

func TestEvaluatePickerStates(t *testing.T) {
	cfg := verifyCfg()
	cases := []struct {
		name        string
		out         string
		cfg         config.Config
		wantStatus  pickerStatus
		wantMissing []string
	}{
		{"all present", agyModelsWithBYOM, cfg, pickerOK, nil},
		{"native only is empty", agyModelsNative, cfg, pickerEmpty, nil},
		{"partial lists missing", agyModelsNative + "byom/minimax-m3.1-flash-high\tx\n", cfg, pickerPartial, []string{"gpt-6.2-sol"}},
		{"nothing enabled is idle", agyModelsNative, config.Config{}, pickerIdle, nil},
	}
	for _, c := range cases {
		r := evaluatePicker(c.cfg, parseAgyModels(c.out))
		if r.Status != c.wantStatus {
			t.Errorf("%s: status %v want %v", c.name, r.Status, c.wantStatus)
		}
		if strings.Join(r.Missing, ",") != strings.Join(c.wantMissing, ",") {
			t.Errorf("%s: missing %v want %v", c.name, r.Missing, c.wantMissing)
		}
	}
}

func TestPickerMatchTolerant(t *testing.T) {
	// Slashes and mixed case in a model ID must not cause a false "missing".
	cfg := config.Config{Providers: []config.ProviderConfig{{ID: "or", Enabled: true,
		Models: []config.ModelConfig{{ID: "Anthropic/Claude-Sonnet-4.5", Enabled: true}}}}}
	rows := parseAgyModels("byom/anthropic-claude-sonnet-4.5-high\tClaude Sonnet 4.5 (High)\n")
	if r := evaluatePicker(cfg, rows); r.Status != pickerOK {
		t.Fatalf("want ok, got %v missing %v", r.Status, r.Missing)
	}
}

// TestPickerMatchingKeepsTheEffortSuffixOwner makes sure a model that owns
// an effort suffix ("model-low") is not satisfied by the effort variant of
// the base model ("model"), whatever order agy lists the rows in.
func TestPickerMatchingKeepsTheEffortSuffixOwner(t *testing.T) {
	cfg := config.Config{Providers: []config.ProviderConfig{{ID: "p", Enabled: true,
		Models: []config.ModelConfig{
			{ID: "model", Enabled: true},
			{ID: "model-low", Enabled: true},
		}}}}
	rows := []string{
		"byom/model\tModel\nbyom/model-low\tModel Low\n",
		"byom/model-low\tModel Low\nbyom/model\tModel\n",
	}
	for _, row := range rows {
		r := evaluatePicker(cfg, parseAgyModels(row))
		if r.Status != pickerOK {
			t.Fatalf("rows %q: status %v want ok (missing %v)", row, r.Status, r.Missing)
		}
	}
}

// TestPickerMatchingUsesTheQualifiedKeyAfterAnEffortCollision mirrors the
// catalog rules: a reasoning model reserves the catalog keys of its effort
// variants, so a later model whose alias is one of them is published under
// its provider-qualified id and the effort variant row does not satisfy it.
func TestPickerMatchingUsesTheQualifiedKeyAfterAnEffortCollision(t *testing.T) {
	cfg := config.Config{Providers: []config.ProviderConfig{{ID: "p", Enabled: true,
		Models: []config.ModelConfig{
			{ID: "reasoner", Reasoning: true, Enabled: true},
			{ID: "reasoner-high", Enabled: true},
		}}}}

	expected := expectedPickerModels(cfg)
	if len(expected) != 2 {
		t.Fatalf("expected 2 models, got %+v", expected)
	}
	if expected[1].Key != "p-reasoner-high" {
		t.Fatalf("the second model must be expected under its qualified key, got %q", expected[1].Key)
	}

	// The effort variant of the first model must not satisfy the second one.
	variants := parseAgyModels("byom/reasoner\tReasoner\nbyom/reasoner-low\tReasoner Low\nbyom/reasoner-high\tReasoner High\n")
	r := evaluatePicker(cfg, variants)
	if r.Status != pickerPartial {
		t.Fatalf("status %v want partial (missing %v)", r.Status, r.Missing)
	}
	if strings.Join(r.Missing, ",") != "p-reasoner-high" {
		t.Fatalf("missing %v want the qualified key", r.Missing)
	}

	// With the catalog's own key the model is listed.
	published := parseAgyModels("byom/reasoner\tReasoner\nbyom/p/reasoner-high\tReasoner High\n")
	if r := evaluatePicker(cfg, published); r.Status != pickerOK {
		t.Fatalf("status %v want ok (missing %v)", r.Status, r.Missing)
	}
}

// TestPickerMatchingDoesNotQualifyDistinctAliases makes sure two aliases
// that only differ in punctuation are not mistaken for a collision: the
// catalog publishes both under their own alias.
func TestPickerMatchingDoesNotQualifyDistinctAliases(t *testing.T) {
	cfg := config.Config{Providers: []config.ProviderConfig{{ID: "p", Enabled: true,
		Models: []config.ModelConfig{
			{ID: "claude-3", Enabled: true},
			{ID: "claude_3", Enabled: true},
		}}}}
	expected := expectedPickerModels(cfg)
	if len(expected) != 2 {
		t.Fatalf("expected 2 models, got %+v", expected)
	}
	if expected[1].Key != "claude-3" {
		t.Fatalf("the second model must keep its own alias, got %q", expected[1].Key)
	}
	rows := parseAgyModels("byom/claude-3\tClaude 3\nbyom/claude_3\tClaude 3\n")
	if r := evaluatePicker(cfg, rows); r.Status != pickerOK {
		t.Fatalf("status %v want ok (missing %v)", r.Status, r.Missing)
	}
}

type fakeRun struct {
	out string
	err error
}

func TestProbeAgyPickerDiagnosis(t *testing.T) {
	cfg := verifyCfg()
	base := "http://127.0.0.1:24180"
	run := func(gateway, typed fakeRun) pickerReport {
		return probeAgyPicker(context.Background(), cfg, base, "", pickerDeps{
			lookPath: func(string) (string, error) { return "/usr/bin/agy", nil },
			run: func(_ context.Context, _ string, args []string, env []string) (string, error) {
				if len(args) == 1 && args[0] == "--version" {
					return "agy 1.5.30\n", nil
				}
				for _, e := range env {
					if e == "AGY_BYOM_ACTIVE=1" {
						return gateway.out, gateway.err
					}
				}
				return typed.out, typed.err
			},
			environ: func() []string { return []string{"HOME=/h"} },
		})
	}

	ok := run(fakeRun{out: agyModelsWithBYOM}, fakeRun{out: agyModelsWithBYOM})
	if ok.Gateway.Status != pickerOK || ok.AsTyped.Status != pickerOK || ok.Failed() {
		t.Fatalf("expected healthy report: %+v", ok)
	}
	if ok.AgyVersion != "agy 1.5.30" {
		t.Fatalf("version %q", ok.AgyVersion)
	}

	envGap := run(fakeRun{out: agyModelsWithBYOM}, fakeRun{out: agyModelsNative})
	if envGap.Failed() {
		t.Fatalf("gateway path works, so verify must not fail: %+v", envGap)
	}
	if !envGap.PlainAgyGap() || ok.PlainAgyGap() {
		t.Fatalf("PlainAgyGap should flag only the env-gap report")
	}
	if !strings.Contains(envGap.Hint(), "agy-byom agy") {
		t.Fatalf("hint should point plain-agy users at `agy-byom agy`: %q", envGap.Hint())
	}
	if !strings.Contains(envGap.Hint(), `GOOGLE_API_KEY="agy-byom-local"`) {
		t.Fatalf("hint should include GOOGLE_API_KEY placeholder for BYOM Executor: %q", envGap.Hint())
	}

	broken := run(fakeRun{out: agyModelsNative}, fakeRun{out: agyModelsNative})
	if !broken.Failed() {
		t.Fatalf("empty picker through the gateway env must fail: %+v", broken)
	}
	if !strings.Contains(broken.Hint(), "sync-antigravity") {
		t.Fatalf("hint should suggest sync-antigravity: %q", broken.Hint())
	}

	errRun := run(fakeRun{err: errors.New("boom")}, fakeRun{err: errors.New("boom")})
	if errRun.Gateway.Status != pickerError || !errRun.Failed() {
		t.Fatalf("agy failure must be reported as an error: %+v", errRun)
	}
}

func TestProbeAgyPickerNoAgy(t *testing.T) {
	r := probeAgyPicker(context.Background(), verifyCfg(), "http://127.0.0.1:24180", "", pickerDeps{
		lookPath: func(string) (string, error) { return "", errors.New("not found") },
	})
	if !r.Skipped || r.Failed() {
		t.Fatalf("missing agy must be skipped, not failed: %+v", r)
	}
}

// TestCmdVerifyFlagErrorsAreOneJSONObject makes sure a bad flag under --json
// produces exactly one JSON error object and a non-zero exit, that the raw
// parser dump stays away, and that --help still succeeds.
func TestCmdVerifyFlagErrorsAreOneJSONObject(t *testing.T) {
	home := cliEnv(t)
	port := closedGatewayPort(t)
	cfgPath := writeVault(t, home, port, nil)

	stdout, stderr, err := runCLI(t, func() error {
		return cmdVerify([]string{"--json", "--config", cfgPath, "--bogus-flag"})
	})
	if err != errSilent {
		t.Fatalf("a bad flag must fail silently after reporting itself, got %v", err)
	}
	var doc struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("verify --json must print exactly one JSON error object: %v\n%s", err, stdout)
	}
	if doc.OK || doc.Error == "" {
		t.Fatalf("the JSON error object must carry the failure: %+v", doc)
	}
	if !strings.Contains(doc.Error, "bogus-flag") {
		t.Fatalf("the error must name the offending flag: %q", doc.Error)
	}
	if stderr != "" {
		t.Fatalf("the parser output must stay away from stderr:\n%s", stderr)
	}

	// --help still works and exits successfully.
	_, _, err = runCLI(t, func() error { return cmdVerify([]string{"--help"}) })
	if err != nil {
		t.Fatalf("--help must succeed, got %v", err)
	}
}

// TestCmdVerifyJSONVaultErrorIsOneObject makes sure a vault that cannot be
// read is reported as exactly one JSON error object under --json, with no
// human error line next to it.
func TestCmdVerifyJSONVaultErrorIsOneObject(t *testing.T) {
	home := cliEnv(t)
	broken := filepath.Join(home, "broken-vault.json")
	if err := os.WriteFile(broken, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := runCLI(t, func() error {
		return cmdVerify([]string{"--json", "--config", broken})
	})
	if err != errSilent {
		t.Fatalf("a broken vault must fail silently after reporting itself, got %v", err)
	}
	var doc struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("verify --json must print exactly one JSON error object: %v\n%s", err, stdout)
	}
	if doc.OK || doc.Error == "" {
		t.Fatalf("the JSON error object must carry the failure: %+v", doc)
	}
	if stderr != "" {
		t.Fatalf("no human error line next to the JSON object:\n%s", stderr)
	}
}

// TestCmdVerifyJSONAndTextShareTheVerdict runs the command end to end and
// makes sure the machine-readable output and the human output carry the same
// verdict, and that a confirmed failure exits non-zero.
func TestCmdVerifyJSONAndTextShareTheVerdict(t *testing.T) {
	home := cliEnv(t)
	port := closedGatewayPort(t)
	cfgPath := writeVault(t, home, port, nil)

	jsonOut, _, err := runCLI(t, func() error { return cmdVerify([]string{"--json", "--config", cfgPath}) })
	if err != errSilent {
		t.Fatalf("an offline gateway is a confirmed failure: want errSilent, got %v", err)
	}
	var doc struct {
		OK         bool `json:"ok"`
		Components []struct {
			Name  string `json:"name"`
			Level string `json:"level"`
		} `json:"components"`
		App struct {
			Status string `json:"status"`
		} `json:"app"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &doc); err != nil {
		t.Fatalf("verify --json must print exactly one JSON object: %v\n%s", err, jsonOut)
	}
	if doc.OK {
		t.Fatal("the JSON must not report success while the gateway is offline")
	}
	if doc.App.Status == "ok" {
		t.Fatalf("the App must not be reported as a pass while the gateway is offline: %+v", doc.App)
	}
	gatewaySeen := false
	for _, c := range doc.Components {
		if c.Name == "gateway" {
			gatewaySeen = true
			if c.Level != "FAIL" {
				t.Fatalf("the gateway component = %q, want FAIL", c.Level)
			}
		}
	}
	if !gatewaySeen {
		t.Fatalf("the JSON has no gateway component: %+v", doc.Components)
	}

	textOut, _, err := runCLI(t, func() error { return cmdVerify([]string{"--config", cfgPath}) })
	if err != errSilent {
		t.Fatalf("want errSilent, got %v", err)
	}
	for _, c := range doc.Components {
		if !strings.Contains(textOut, c.Name) {
			t.Fatalf("the text output misses the component %q:\n%s", c.Name, textOut)
		}
	}
	if !strings.Contains(textOut, "check(s) failed") {
		t.Fatalf("the text output must name the failed check:\n%s", textOut)
	}
	if strings.Contains(textOut, "All checks passed") {
		t.Fatalf("the text output must not claim success:\n%s", textOut)
	}
}
