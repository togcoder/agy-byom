package main

import (
	"path/filepath"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func TestAddProviderGeminiPresetAsNative(t *testing.T) {
	for _, tc := range []struct{ model, mode, baseURL string }{
		{"", "gemini-level", ""}, {"gemini-2.5-flash", "enabled", ""},
		{"", "gemini-level", "https://generativelanguage.googleapis.com/v1beta"},
	} {
		cfgPath := filepath.Join(cliEnv(t), "config.json")
		args := []string{"--config", cfgPath, "--preset", "gemini", "--api", "gemini-native", "--api-key", "k", "--json"}
		if tc.model != "" {
			args = append(args, "--model", tc.model)
		}
		if tc.baseURL != "" {
			args = append(args, "--base-url", tc.baseURL)
		}
		if _, _, err := runCLI(t, func() error { return cmdAddProvider(args) }); err != nil {
			t.Fatal(err)
		}
		store, err := config.NewStore(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		p := store.Get().Providers
		got := p[len(p)-1]
		if got.BaseURL != "https://generativelanguage.googleapis.com/v1beta" || got.AuthType != "apiKey" || got.Models[0].Thinking.Mode != tc.mode {
			t.Errorf("provider = %s %s mode=%s, want mode %s", got.BaseURL, got.AuthType, got.Models[0].Thinking.Mode, tc.mode)
		}
	}
}

// Without a model listing, reasoning follows what Google's listing says about
// the model ID.
func TestAddProviderGeminiNativeReasoningFollowsModel(t *testing.T) {
	cfgPath := filepath.Join(cliEnv(t), "config.json")
	want := map[string]bool{
		"gemini-3.8-flash": true, "gemini-2.5-flash": true, "gemma-4-31b-it": true, "gemini-flash-latest": true, "lyria-4": true,
		"gemini-2.5-flash-image": false, "gemini-3.8-flash-tts": false, "gemini-3.5-transcribe": false, "lyria-3.5": false,
		"antigravity-preview-latest": false, "gemini-2.0-flash": false, "gemma-3-27b-it": false,
	}
	ids := make([]string, 0, len(want))
	for id := range want {
		ids = append(ids, id)
	}
	args := []string{"--config", cfgPath, "--preset", "gemini", "--api", "gemini-native", "--api-key", "k", "--model", strings.Join(ids, ","), "--json"}
	if _, _, err := runCLI(t, func() error { return cmdAddProvider(args) }); err != nil {
		t.Fatal(err)
	}
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	p := store.Get().Providers
	for _, m := range p[len(p)-1].Models {
		if m.Reasoning != want[m.ID] {
			t.Errorf("%s reasoning = %v, want %v", m.ID, m.Reasoning, want[m.ID])
		}
	}
}
