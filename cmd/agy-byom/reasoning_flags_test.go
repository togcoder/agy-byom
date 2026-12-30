package main

import (
	"path/filepath"
	"reflect"
	"testing"

	"agy-byom/internal/config"
)

func loadSavedConfig(t *testing.T, path string) config.Config {
	t.Helper()
	store, err := config.NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	return store.Get()
}

func TestAddProviderReasoningFlags(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	_, _, err := runCLI(t, func() error {
		return cmdAddProvider([]string{
			"--config", cfgPath, "--json",
			"--id", "demo", "--name", "Demo",
			"--api", "openai-compatible",
			"--base-url", "https://api.example.test/v1",
			"--auth", "bearer", "--api-key", "test-key",
			"--model", "m1",
			"--reasoning", "on",
			"--efforts", "low, high,low",
			"--default-effort", "high",
			"--thinking-mode", "enabled",
		})
	})
	if err != nil {
		t.Fatal(err)
	}

	cfg := loadSavedConfig(t, cfgPath)
	if len(cfg.Providers) != 1 {
		t.Fatalf("providers = %d, want 1", len(cfg.Providers))
	}
	m := cfg.Providers[0].Models[0]
	if !m.Reasoning {
		t.Fatal("Reasoning should be true when --reasoning on")
	}
	if m.Thinking.Mode != "enabled" {
		t.Errorf("Thinking.Mode = %q, want enabled", m.Thinking.Mode)
	}
	if want := []string{"low", "high"}; !reflect.DeepEqual(m.Thinking.Efforts, want) {
		t.Errorf("Thinking.Efforts = %v, want %v", m.Thinking.Efforts, want)
	}
	if m.Thinking.DefaultLevel != "high" {
		t.Errorf("Thinking.DefaultLevel = %q, want high", m.Thinking.DefaultLevel)
	}
}

func TestAddProviderReasoningOff(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if _, _, err := runCLI(t, func() error {
		return cmdAddProvider([]string{
			"--config", cfgPath, "--json",
			"--id", "demo", "--name", "Demo",
			"--api", "openai-compatible",
			"--base-url", "https://api.example.test/v1",
			"--auth", "bearer", "--api-key", "test-key",
			"--model", "m1", "--reasoning", "off",
		})
	}); err != nil {
		t.Fatal(err)
	}
	m := loadSavedConfig(t, cfgPath).Providers[0].Models[0]
	if m.Reasoning {
		t.Fatal("Reasoning should be false with --reasoning off")
	}
}

func TestAddProviderReasoningFlagValidation(t *testing.T) {
	base := []string{
		"--id", "demo", "--name", "Demo",
		"--api", "openai-compatible",
		"--base-url", "https://api.example.test/v1",
		"--auth", "bearer", "--api-key", "test-key",
		"--model", "m1",
	}
	cases := map[string][]string{
		"unknown reasoning":                {"--reasoning", "maybe"},
		"unknown effort":                   {"--reasoning", "on", "--efforts", "huge"},
		"effort not listed":                {"--reasoning", "on", "--efforts", "low", "--default-effort", "high"},
		"default outside implicit efforts": {"--reasoning", "on", "--default-effort", "ultra"},
		"efforts on off":                   {"--reasoning", "off", "--efforts", "low"},
		"bad mode":                         {"--reasoning", "on", "--thinking-mode", "sometimes"},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			cfgPath := filepath.Join(t.TempDir(), "config.json")
			args := append(append([]string{"--config", cfgPath}, base...), extra...)
			if _, _, err := runCLI(t, func() error { return cmdAddProvider(args) }); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestAddProviderGeminiNativeDefaults(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if _, _, err := runCLI(t, func() error {
		return cmdAddProvider([]string{
			"--config", cfgPath, "--json",
			"--id", "gn", "--name", "Gemini Native",
			"--api", "gemini-native",
			"--base-url", "https://generativelanguage.googleapis.com/v1beta",
			"--api-key", "test-key",
			"--model", "gemini-helium-high",
		})
	}); err != nil {
		t.Fatal(err)
	}
	p := loadSavedConfig(t, cfgPath).Providers[0]
	if p.AuthType != "apiKey" {
		t.Fatalf("AuthType = %q, want apiKey", p.AuthType)
	}
	m := p.Models[0]
	if !m.Reasoning {
		t.Fatal("Reasoning should default true for gemini-native")
	}
	if m.Thinking.Mode != "gemini-level" {
		t.Fatalf("Thinking.Mode = %q, want gemini-level", m.Thinking.Mode)
	}

	// Explicit --thinking-mode gemini-level is accepted.
	cfgPath2 := filepath.Join(t.TempDir(), "config.json")
	if _, _, err := runCLI(t, func() error {
		return cmdAddProvider([]string{
			"--config", cfgPath2, "--json",
			"--id", "gn2", "--name", "Gemini Native 2",
			"--api", "gemini-native",
			"--base-url", "https://generativelanguage.googleapis.com/v1beta",
			"--auth", "bearer", "--api-key", "test-key",
			"--model", "gemini-helium-high",
			"--efforts", "minimal,low,medium,high,xhigh",
			"--default-effort", "xhigh",
			"--thinking-mode", "gemini-level",
		})
	}); err != nil {
		t.Fatal(err)
	}
	m2 := loadSavedConfig(t, cfgPath2).Providers[0].Models[0]
	if m2.Thinking.Mode != "gemini-level" || m2.Thinking.DefaultLevel != "xhigh" {
		t.Fatalf("unexpected Thinking config: %+v", m2.Thinking)
	}
}
