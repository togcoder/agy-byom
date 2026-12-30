package config

import "testing"

// Switching the Google preset to gemini-native leaves its OpenAI-compatible URL
// and bearer auth behind; neither works on the native endpoint.
func TestGeminiNativeNormalizesGoogleOpenAICompatLeftovers(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = []ProviderConfig{
		{ID: "g", Enabled: true, API: "gemini-native", AuthType: "bearer", APIKey: NewSecret("k"), BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai/"},
		{ID: "gw", Enabled: true, API: "gemini-native", AuthType: "bearer", APIKey: NewSecret("k"), BaseURL: "https://gw.example/v1beta"},
		{ID: "fixed-url", Enabled: true, API: "gemini-native", AuthType: "bearer", APIKey: NewSecret("k"), BaseURL: "https://generativelanguage.googleapis.com/v1beta"},
		{ID: "oauth", Enabled: true, API: "gemini-native", AuthType: "bearer", APIKey: NewSecret("ya29.token"), BaseURL: "https://generativelanguage.googleapis.com/v1beta"},
	}
	if err := ValidateConfig(&cfg); err != nil {
		t.Fatal(err)
	}
	if p := cfg.Providers[0]; p.BaseURL != "https://generativelanguage.googleapis.com/v1beta" || p.AuthType != "apiKey" {
		t.Errorf("google = %s %s", p.BaseURL, p.AuthType)
	}
	if p := cfg.Providers[1]; p.BaseURL != "https://gw.example/v1beta" || p.AuthType != "bearer" {
		t.Errorf("gateway = %s %s", p.BaseURL, p.AuthType)
	}
	if p := cfg.Providers[2]; p.AuthType != "apiKey" {
		t.Errorf("hand-fixed URL keeps auth %s", p.AuthType)
	}
	if p := cfg.Providers[3]; p.AuthType != "bearer" {
		t.Errorf("OAuth token auth rewritten to %s", p.AuthType)
	}
}
