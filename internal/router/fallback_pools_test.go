package router

import (
	"reflect"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
)

func poolTestConfig() config.Config {
	cfg := config.DefaultConfig()
	cfg.Routing.FallbackEnabled = true
	cfg.Providers = []config.ProviderConfig{
		{
			ID:      "paid-1",
			Name:    "Paid 1",
			Enabled: true,
			API:     "anthropic-messages",
			BaseURL: "https://api.example.com",
			APIKey:  config.NewSecret("sk-1"),
			Models: []config.ModelConfig{
				{ID: "gemini-4-carbon", Alias: "carbon-1", Enabled: true, Inputs: []string{"text", "image"}},
				{ID: "gemini-4-neon", Alias: "neon-1", Enabled: true, Inputs: []string{"text"}},
			},
		},
		{
			ID:      "paid-2",
			Name:    "Paid 2",
			Enabled: true,
			API:     "anthropic-messages",
			BaseURL: "https://api.example.com",
			APIKey:  config.NewSecret("sk-2"),
			Models: []config.ModelConfig{
				{ID: "gemini-4-carbon", Alias: "carbon-2", Enabled: true, Inputs: []string{"text"}},
				{ID: "gemini-4-neon", Alias: "neon-2", Enabled: true, Inputs: []string{"text", "image"}},
			},
		},
		{
			ID:      "free-1",
			Name:    "Free 1",
			Enabled: true,
			API:     "anthropic-messages",
			BaseURL: "https://api.example.com",
			APIKey:  config.NewSecret("sk-3"),
			Models: []config.ModelConfig{
				{ID: "gemini-3.8-flash", Alias: "flash38-1", Enabled: true, Inputs: []string{"text"}},
				{ID: "gemini-3.7-flash", Alias: "flash37-1", Enabled: true, Inputs: []string{"text"}},
			},
		},
		{
			ID:      "deepseek-pool",
			Name:    "DeepSeek",
			Enabled: true,
			API:     "anthropic-messages",
			BaseURL: "https://api.example.com",
			APIKey:  config.NewSecret("sk-4"),
			Models: []config.ModelConfig{
				{ID: "deepseek-v4.1-flash", Alias: "ds-1", Enabled: true, Inputs: []string{"text"}},
			},
		},
	}
	cfg.Routing.FallbackOrder = []string{
		"deepseek-pool/deepseek-v4.1-flash",
		"free-1/gemini-3.8-flash",
		"paid-1/gemini-4-carbon",
	}
	return cfg
}

func fallbackRefs(plan Plan) []string {
	refs := make([]string, 0, len(plan.Fallbacks))
	for _, fb := range plan.Fallbacks {
		refs = append(refs, fb.Ref)
	}
	return refs
}

func TestFallbackPoolIsolatedDefaultKeepsFailoverWithinPool(t *testing.T) {
	cfg := poolTestConfig()
	cfg.Routing.FallbackPools = map[string]config.FallbackPoolConfig{
		"carbon": {
			Models: []string{"paid-1/gemini-4-carbon", "paid-2/gemini-4-carbon"},
		},
		"flash": {
			Models: []string{"free-1/gemini-3.8-flash", "free-1/gemini-3.7-flash"},
		},
	}

	plan, err := Resolve(cfg, "paid-1/gemini-4-carbon", protocol.RequestSignals{}, nil)
	if err != nil {
		t.Fatalf("Resolve carbon: %v", err)
	}
	if plan.Primary.Ref != "paid-1/gemini-4-carbon" {
		t.Fatalf("primary = %q, want paid-1/gemini-4-carbon", plan.Primary.Ref)
	}
	want := []string{"paid-2/gemini-4-carbon"}
	if got := fallbackRefs(plan); !reflect.DeepEqual(got, want) {
		t.Fatalf("isolated carbon fallbacks = %v, want %v", got, want)
	}
}

func TestFallbackPoolNonIsolatedContinuesToGlobalFallbackOrder(t *testing.T) {
	cfg := poolTestConfig()
	f := false
	cfg.Routing.FallbackPools = map[string]config.FallbackPoolConfig{
		"flash": {
			Models:   []string{"free-1/gemini-3.8-flash", "free-1/gemini-3.7-flash"},
			Isolated: &f,
		},
	}

	plan, err := Resolve(cfg, "free-1/gemini-3.8-flash", protocol.RequestSignals{}, nil)
	if err != nil {
		t.Fatalf("Resolve flash: %v", err)
	}
	got := fallbackRefs(plan)
	if len(got) < 2 || got[0] != "free-1/gemini-3.7-flash" || got[1] != "deepseek-pool/deepseek-v4.1-flash" {
		t.Fatalf("non-isolated flash fallbacks = %v, want pool member first then global fallbackOrder", got)
	}
}

func TestFallbackPoolOpenBreakerPromotesInsideSamePoolOnly(t *testing.T) {
	cfg := poolTestConfig()
	cfg.Guardrails.BreakerFailureLimit = 2
	cfg.Guardrails.BreakerCooldownSec = 60
	cfg.Routing.FallbackPools = map[string]config.FallbackPoolConfig{
		"neon": {
			Models: []string{"paid-1/gemini-4-neon", "paid-2/gemini-4-neon"},
		},
	}

	guard := NewGuard(cfg.Guardrails)
	guard.RecordFailure("paid-1", "429")
	guard.RecordFailure("paid-1", "429")
	if guard.AllowProvider("paid-1") {
		t.Fatal("expected paid-1 breaker open")
	}

	plan, err := Resolve(cfg, "paid-1/gemini-4-neon", protocol.RequestSignals{}, guard)
	if err != nil {
		t.Fatalf("Resolve neon with open breaker: %v", err)
	}
	if plan.Primary.Ref != "paid-2/gemini-4-neon" || plan.Primary.Reason != "breaker-failover" {
		t.Fatalf("primary = %+v, want paid-2/gemini-4-neon via breaker-failover", plan.Primary)
	}
	want := []string{"paid-1/gemini-4-neon"}
	if got := fallbackRefs(plan); !reflect.DeepEqual(got, want) {
		t.Fatalf("breaker-failover fallbacks = %v, want %v", got, want)
	}
}

func TestFallbackPoolIsolatedRespectsMediaCapabilities(t *testing.T) {
	cfg := poolTestConfig()
	cfg.Routing.FallbackPools = map[string]config.FallbackPoolConfig{
		"neon": {
			Models: []string{"paid-2/gemini-4-neon", "paid-1/gemini-4-neon"},
		},
	}

	// paid-2/gemini-4-neon supports image, paid-1/gemini-4-neon is text-only:
	// image request must not include paid-1/gemini-4-neon nor leak outside pool.
	plan, err := Resolve(cfg, "paid-2/gemini-4-neon", protocol.RequestSignals{HasImage: true}, nil)
	if err != nil {
		t.Fatalf("Resolve image neon: %v", err)
	}
	if got := fallbackRefs(plan); len(got) != 0 {
		t.Fatalf("expected no fallbacks for image request when only text-only peer exists in isolated pool, got %v", got)
	}
}

func TestModelOutsidePoolsPreservesGlobalFallbackOrder(t *testing.T) {
	cfg := poolTestConfig()
	cfg.Routing.FallbackPools = map[string]config.FallbackPoolConfig{
		"carbon": {
			Models: []string{"paid-1/gemini-4-carbon", "paid-2/gemini-4-carbon"},
		},
	}

	plan, err := Resolve(cfg, "deepseek-pool/deepseek-v4.1-flash", protocol.RequestSignals{}, nil)
	if err != nil {
		t.Fatalf("Resolve outside pool: %v", err)
	}
	got := fallbackRefs(plan)
	if len(got) < 2 || got[0] != "free-1/gemini-3.8-flash" || got[1] != "paid-1/gemini-4-carbon" {
		t.Fatalf("outside-pool fallbacks = %v, want global fallbackOrder preserved", got)
	}
}

// A model ID that itself contains "/" must not let a pool entry without its
// provider prefix claim another pool's provider/model target.
func TestFallbackPoolSlashModelIDDoesNotCrossPools(t *testing.T) {
	cfg := poolTestConfig()
	cfg.Providers[0].Models = append(cfg.Providers[0].Models,
		config.ModelConfig{ID: "local/alias", Enabled: true, Inputs: []string{"text"}})
	cfg.Routing.FallbackPools = map[string]config.FallbackPoolConfig{
		"a": {Models: []string{"local/alias", "free-1/gemini-3.8-flash"}},
		"b": {Models: []string{"paid-1/local/alias", "paid-2/gemini-4-carbon"}},
	}
	if err := config.ValidateConfig(&cfg); err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}

	for primary, want := range map[string][]string{
		"paid-1/local/alias":      {"paid-2/gemini-4-carbon"},
		"free-1/gemini-3.8-flash": {},
	} {
		plan, err := Resolve(cfg, primary, protocol.RequestSignals{}, nil)
		if err != nil {
			t.Fatalf("Resolve %s: %v", primary, err)
		}
		if got := fallbackRefs(plan); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s fallbacks = %v, want %v", primary, got, want)
		}
	}
}

// A ref naming a disabled provider must not resolve to another provider's model
// ID of the same spelling.
func TestFallbackPoolDisabledProviderRefDoesNotCrossPools(t *testing.T) {
	cfg := poolTestConfig()
	cfg.Providers = append(cfg.Providers,
		config.ProviderConfig{
			ID: "anthropic", Name: "Anthropic", Enabled: false, API: "anthropic-messages",
			BaseURL: "https://api.example.com", APIKey: config.NewSecret("sk-5"),
			Models: []config.ModelConfig{{ID: "claude", Enabled: true}},
		},
		config.ProviderConfig{
			ID: "openrouter", Name: "OpenRouter", Enabled: true, API: "openai-compatible",
			BaseURL: "https://api.example.com", APIKey: config.NewSecret("sk-6"),
			Models: []config.ModelConfig{{ID: "anthropic/claude", Enabled: true}},
		})
	cfg.Routing.FallbackPools = map[string]config.FallbackPoolConfig{
		"a": {Models: []string{"anthropic/claude", "free-1/gemini-3.8-flash"}},
		"b": {Models: []string{"openrouter/anthropic/claude", "paid-2/gemini-4-carbon"}},
	}
	if err := config.ValidateConfig(&cfg); err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}

	plan, err := Resolve(cfg, "openrouter/anthropic/claude", protocol.RequestSignals{}, nil)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got, want := fallbackRefs(plan), []string{"paid-2/gemini-4-carbon"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("fallbacks = %v, want %v", got, want)
	}
}
