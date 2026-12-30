package config

import "testing"

func TestNormalizeAPITypeGeminiNativeAliases(t *testing.T) {
	for _, alias := range []string{"gemini", "gemini-native", "google-genai", "genai", " Gemini-Native "} {
		if got := NormalizeAPIType(alias); got != "gemini-native" {
			t.Errorf("NormalizeAPIType(%q) = %q, want gemini-native", alias, got)
		}
	}
}

func TestValidateConfigGeminiNativeAndGeminiLevel(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = []ProviderConfig{{
		ID:       "gn",
		Name:     "Gemini Native",
		Enabled:  true,
		API:      "gemini-native",
		BaseURL:  "https://generativelanguage.googleapis.com/v1beta",
		AuthType: "apiKey",
		APIKey:   NewSecret("test-key"),
		Models: []ModelConfig{{
			ID:            "gemini-helium-high",
			Alias:         "gemini-helium-high",
			Name:          "Gemini Helium High",
			Enabled:       true,
			Reasoning:     true,
			SupportsTools: true,
			StopSequences: []string{"END"},
			Thinking: ThinkingConfig{
				Mode:         "gemini-level",
				Efforts:      []string{"minimal", "low", "medium", "high", "xhigh"},
				DefaultLevel: "high",
			},
		}},
	}}
	if err := ValidateConfig(&cfg); err != nil {
		t.Fatalf("ValidateConfig failed: %v", err)
	}
	if cfg.Providers[0].API != "gemini-native" {
		t.Fatalf("api = %q, want gemini-native", cfg.Providers[0].API)
	}
	if cfg.Providers[0].Models[0].Thinking.Mode != "gemini-level" {
		t.Fatalf("thinking.mode = %q, want gemini-level", cfg.Providers[0].Models[0].Thinking.Mode)
	}

	// Existing thinking.mode values like "openai" remain accepted (no breaking change).
	legacy := cfg
	legacy.Providers = append([]ProviderConfig(nil), cfg.Providers...)
	legacy.Providers[0].Models = []ModelConfig{cfg.Providers[0].Models[0]}
	legacy.Providers[0].Models[0].Thinking.Mode = "openai"
	if err := ValidateConfig(&legacy); err != nil {
		t.Fatalf("expected legacy thinking.mode=openai to remain valid, got %v", err)
	}
}
