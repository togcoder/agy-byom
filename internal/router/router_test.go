package router

import (
	"testing"
	"time"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
)

func testConfig() config.Config {
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{
		{
			ID:      "minimax",
			Name:    "Minimax",
			Enabled: true,
			API:     "anthropic-messages",
			BaseURL: "https://api.minimax.example.com",
			APIKey:  config.NewSecret("sk-mm"),
			Models: []config.ModelConfig{{
				ID:            "MiniMax-M3.1-Flash",
				Alias:         "minimax-m3.1-flash",
				Enabled:       true,
				Inputs:        []string{"text"},
				SupportsTools: true,
			}},
		},
		{
			ID:      "qwen",
			Name:    "Qwen",
			Enabled: true,
			API:     "anthropic-messages",
			BaseURL: "https://api.qwen.example.com",
			APIKey:  config.NewSecret("sk-qw"),
			Models: []config.ModelConfig{{
				ID:            "qwen4-max",
				Alias:         "qwen4-max",
				Enabled:       true,
				Inputs:        []string{"text", "image", "video"},
				SupportsTools: true,
			}},
		},
	}
	config.AutoConfigureSmartRouting(&cfg)
	return cfg
}

func TestIsExplicitlyConfiguredModelDoesNotTreatTierMatchesAsModelAliases(t *testing.T) {
	cfg := testConfig()
	cfg.Routing.TierMap["pro"] = "qwen/qwen4-max"

	if !IsConfiguredModel(cfg, "gemini-4-neon") {
		t.Fatal("expected legacy configured-model predicate to include pro tier matches")
	}
	if IsExplicitlyConfiguredModel(cfg, "gemini-4-neon") {
		t.Fatal("native Gemini tier name must not count as an explicit BYOM model")
	}
	if !IsExplicitlyConfiguredModel(cfg, "qwen4-max") {
		t.Fatal("configured model ID should be explicit")
	}
	if !IsExplicitlyConfiguredModel(cfg, "minimax-m3.1-flash") {
		t.Fatal("configured model alias should be explicit")
	}
}

func TestTierAndMultimodalAndBackgroundRouting(t *testing.T) {
	cfg := testConfig()
	guard := NewGuard(cfg.Guardrails)

	// 1. Flash tier -> MiniMax
	plan, err := Resolve(cfg, "flash", protocol.RequestSignals{}, guard)
	if err != nil {
		t.Fatalf("resolve flash: %v", err)
	}
	if plan.Primary.Ref != "minimax/MiniMax-M3.1-Flash" {
		t.Fatalf("expected minimax for flash, got %s", plan.Primary.Ref)
	}

	// 2. Pro tier -> Qwen
	plan, err = Resolve(cfg, "pro", protocol.RequestSignals{}, guard)
	if err != nil {
		t.Fatalf("resolve pro: %v", err)
	}
	if plan.Primary.Ref != "qwen/qwen4-max" {
		t.Fatalf("expected qwen for pro, got %s", plan.Primary.Ref)
	}

	// 3. Request targeting MiniMax with image -> auto-reroutes to Qwen
	plan, err = Resolve(cfg, "minimax-m3.1-flash", protocol.RequestSignals{HasImage: true}, guard)
	if err != nil {
		t.Fatalf("resolve multimodal: %v", err)
	}
	if plan.Primary.Ref != "qwen/qwen4-max" || plan.Primary.Reason != "multimodal-reroute" {
		t.Fatalf("expected multimodal reroute to qwen, got %s (%s)", plan.Primary.Ref, plan.Primary.Reason)
	}

	// 4. Background title generation targeting Pro -> guarded to MiniMax minimal effort
	plan, err = Resolve(cfg, "qwen4-max", protocol.RequestSignals{
		SystemPreview: "Generate a short title for this conversation",
	}, guard)
	if err != nil {
		t.Fatalf("resolve background: %v", err)
	}
	if plan.Primary.Ref != "minimax/MiniMax-M3.1-Flash" || plan.Primary.Reason != "background-guard" || plan.Primary.EffortOverride != "minimal" {
		t.Fatalf("expected background guard -> minimax minimal, got %+v", plan.Primary)
	}

	// 4b. A normal interactive turn on the user's chosen model must NOT be
	// rerouted by the background guard (keeps model choice + prompt cache).
	plan, err = Resolve(cfg, "qwen4-max", protocol.RequestSignals{
		SystemPreview:   "You are a helpful coding assistant.",
		LastUserPreview: "Please refactor this function and add tests.",
		HasTools:        true,
	}, guard)
	if err != nil {
		t.Fatalf("resolve interactive: %v", err)
	}
	if plan.Primary.Ref != "qwen/qwen4-max" || plan.Primary.Reason != "direct" {
		t.Fatalf("expected direct qwen route for interactive turn, got %s (%s)", plan.Primary.Ref, plan.Primary.Reason)
	}

	// 5. Circuit breaker open on minimax -> immediate failover to qwen
	for i := 0; i < cfg.Guardrails.BreakerFailureLimit; i++ {
		guard.RecordFailure("minimax", "503 upstream")
	}
	plan, err = Resolve(cfg, "minimax-m3.1-flash", protocol.RequestSignals{}, guard)
	if err != nil {
		t.Fatalf("resolve failover: %v", err)
	}
	if plan.Primary.Ref != "qwen/qwen4-max" || plan.Primary.Reason != "breaker-failover" {
		t.Fatalf("expected breaker failover to qwen, got %s (%s)", plan.Primary.Ref, plan.Primary.Reason)
	}
}

func TestTierStrictMatchAndHalfOpenSingleProbe(t *testing.T) {
	cfg := testConfig()
	guard := NewGuard(cfg.Guardrails)

	// Substring false-positive regression: "prometheus" must NOT match "pro" tier
	plan, err := Resolve(cfg, "prometheus", protocol.RequestSignals{}, guard)
	if err != nil {
		t.Fatalf("resolve prometheus: %v", err)
	}
	if plan.Primary.Reason != "default" {
		t.Fatalf("expected prometheus to fall back to default route, got reason=%s", plan.Primary.Reason)
	}

	// Half-open single-probe gate: after cooldown expires, only 1 concurrent probe is allowed
	b := guard.getOrCreate("minimax")
	b.consecutiveFailures = cfg.Guardrails.BreakerFailureLimit
	b.openUntil = time.Now().Add(-time.Millisecond)
	if !guard.AllowProvider("minimax") {
		t.Fatalf("expected first half-open probe to be allowed")
	}
	if guard.AllowProvider("minimax") {
		t.Fatalf("expected second concurrent half-open probe to be blocked until first completes")
	}
	guard.RecordSuccess("minimax")
	if !guard.AllowProvider("minimax") {
		t.Fatalf("expected provider allowed again after RecordSuccess")
	}
}

func TestResolveOrchestratorPlaceholder(t *testing.T) {
	cfg := testConfig()
	guard := NewGuard(cfg.Guardrails)

	cfg.Antigravity.UnlockOrchestrator = true
	plan, err := Resolve(cfg, "gemini-pro-orchestrator", protocol.RequestSignals{}, guard)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Primary.Reason != "orchestrator-placeholder" {
		t.Fatalf("expected orchestrator-placeholder route, got %q (%s)", plan.Primary.Reason, plan.Primary.Ref)
	}
	if plan.Primary.Ref != "minimax/MiniMax-M3.1-Flash" {
		t.Fatalf("expected first orchestrator-role BYOM model, got %s", plan.Primary.Ref)
	}

	// Disabled: the placeholder name must not take the placeholder route.
	cfg.Antigravity.UnlockOrchestrator = false
	plan, err = Resolve(cfg, "gemini-pro-orchestrator", protocol.RequestSignals{}, guard)
	if err == nil && plan.Primary.Reason == "orchestrator-placeholder" {
		t.Fatalf("placeholder route active while unlock disabled")
	}
}

func TestResolvePreservesExactConfiguredModelBeforeModelPrefix(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Antigravity.ModelPrefix = "custom/"
	cfg.Providers = []config.ProviderConfig{
		{ID: "first", Name: "First", Enabled: true, Models: []config.ModelConfig{{ID: "foo", Alias: "foo", Enabled: true}}},
		{ID: "custom", Name: "Custom", Enabled: true, Models: []config.ModelConfig{{ID: "foo", Alias: "foo", Enabled: true}}},
	}

	got, ok := ResolveExplicitModel(cfg, "custom/foo")
	if !ok || got.Ref != "custom/foo" {
		t.Fatalf("ResolveExplicitModel(custom/foo) = %+v, %t; want custom/foo", got, ok)
	}
	plan, err := Resolve(cfg, "custom/foo", protocol.RequestSignals{}, nil)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Primary.Ref != "custom/foo" {
		t.Fatalf("Resolve(custom/foo) = %q, want exact catalog target custom/foo", plan.Primary.Ref)
	}
}

func TestExplicitModelsProviderRefPrecedesModelsPrefix(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Antigravity.ModelPrefix = "models/"
	cfg.Providers = []config.ProviderConfig{
		{ID: "first", Name: "First", Enabled: true, Models: []config.ModelConfig{{ID: "foo", Alias: "first-foo", Enabled: true}}},
		{ID: "models", Name: "Models", Enabled: true, Models: []config.ModelConfig{{ID: "foo", Alias: "models-foo", Enabled: true}}},
		{ID: "google", Name: "Google", Enabled: true, Models: []config.ModelConfig{{ID: "models/gemini-flash", Alias: "gemini-flash", Enabled: true}}},
	}

	target, ok := ResolveExplicitModel(cfg, "models/foo")
	if !ok || target.Ref != "models/foo" {
		t.Fatalf("ResolveExplicitModel(models/foo) = %+v, %t; want provider models", target, ok)
	}
	if !IsExplicitlyConfiguredModel(cfg, "models/foo") {
		t.Fatal("provider-qualified models/foo must be explicitly configured")
	}
	plan, err := Resolve(cfg, "models/foo", protocol.RequestSignals{}, nil)
	if err != nil || plan.Primary.Ref != "models/foo" {
		t.Fatalf("Resolve(models/foo) = %+v, %v; want provider models", plan, err)
	}

	// Google AI Studio stores IDs with a leading models/ and must retain its
	// intentionally supported bare-ID alias after prefix normalization.
	for _, model := range []string{"gemini-flash", "models/gemini-flash"} {
		if got, ok := ResolveExplicitModel(cfg, model); !ok || got.Ref != "google/models/gemini-flash" {
			t.Fatalf("ResolveExplicitModel(%s) = %+v, %t; want Google model", model, got, ok)
		}
		if !IsExplicitlyConfiguredModel(cfg, model) {
			t.Errorf("IsExplicitlyConfiguredModel(%s) = false", model)
		}
		plan, err := Resolve(cfg, model, protocol.RequestSignals{}, nil)
		if err != nil || plan.Primary.Ref != "google/models/gemini-flash" {
			t.Errorf("Resolve(%s) = %+v, %v; want Google model", model, plan, err)
		}
	}
}

func TestBuildCatalogMatchesModelsPrefixID(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{{
		ID:      "gemini-api-1",
		Name:    "Google AI Studio 1",
		Enabled: true,
		API:     "openai-compatible",
		BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai",
		APIKey:  config.NewSecret("sk-gem"),
		Models: []config.ModelConfig{{
			ID:      "models/gemini-3.8-flash",
			Alias:   "models-gemini-3.8-flash",
			Name:    "Gemini 3.8 Flash",
			Enabled: true,
		}},
	}, {
		ID:      "backup",
		Name:    "Backup",
		Enabled: true,
		API:     "openai-compatible",
		BaseURL: "https://api.backup.example.com/v1",
		APIKey:  config.NewSecret("sk-bk"),
		Models: []config.ModelConfig{{
			ID:      "backup-model",
			Alias:   "backup-model",
			Enabled: true,
		}},
	}}
	cfg.Routing.DefaultModel = "backup/backup-model"
	guard := NewGuard(cfg.Guardrails)

	plan, err := Resolve(cfg, "models/gemini-3.8-flash", protocol.RequestSignals{}, guard)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Primary.Ref != "gemini-api-1/models/gemini-3.8-flash" || plan.Primary.Reason != "direct" {
		t.Fatalf("expected direct route to models/gemini-3.8-flash, got %s (%s)", plan.Primary.Ref, plan.Primary.Reason)
	}
}

func TestSubagentRoutingDisabledIgnoresSubagentRoutes(t *testing.T) {
	cfg := testConfig()
	disabled := false
	cfg.Routing.SubagentRoutingEnabled = &disabled
	cfg.Routing.SubagentRoutes["research"] = config.SubagentRouteConfig{Model: "qwen/qwen4-max", Effort: "max"}
	sig := protocol.RequestSignals{SubagentMode: "research", SystemPreview: "Research subagent", LastUserPreview: "Investigate this"}

	plan, err := Resolve(cfg, "minimax-m3.1-flash", sig, NewGuard(cfg.Guardrails))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Primary.Ref != "minimax/MiniMax-M3.1-Flash" || plan.Primary.Reason != "direct" || plan.Primary.EffortOverride != "" {
		t.Fatalf("disabled subagent routing overrode direct model: %+v", plan.Primary)
	}
}

func TestNativeGeminiRefIsNotSpecialSubagentRoute(t *testing.T) {
	cfg := testConfig()
	cfg.Routing.SubagentRoutes["browser"] = config.SubagentRouteConfig{Model: "native/gemini", Effort: "medium"}
	cfg.Providers = append(cfg.Providers, config.ProviderConfig{
		ID: "google", Name: "Google provider", Enabled: true, API: "openai-compatible",
		BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai",
		Models:  []config.ModelConfig{{ID: "gemini-2.5-flash", Alias: "gemini-2.5-flash", Enabled: true}},
	})
	sig := protocol.RequestSignals{SubagentMode: "browser"}
	plan, err := Resolve(cfg, "minimax-m3.1-flash", sig, NewGuard(cfg.Guardrails))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Primary.Ref != "minimax/MiniMax-M3.1-Flash" || plan.Primary.Reason != "direct" {
		t.Fatalf("legacy native/gemini route unexpectedly intercepted the request: %+v", plan.Primary)
	}
}

func TestSubagentRouteOverridesRequestedParentModel(t *testing.T) {
	cfg := testConfig()
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
		"browser": {Model: "qwen/qwen4-max", Effort: "max"},
	}
	guard := NewGuard(cfg.Guardrails)

	plan, err := Resolve(cfg, "gemini-3-flash", protocol.RequestSignals{SubagentMode: "browser"}, guard)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Primary.Ref != "qwen/qwen4-max" || plan.Primary.Reason != "subagent:browser" || plan.Primary.EffortOverride != "max" {
		t.Fatalf("browser route did not override requested tier model: %+v", plan.Primary)
	}
}

func TestSubagentEffortSurvivesMultimodalReroute(t *testing.T) {
	cfg := testConfig()
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
		"browser": {Model: "minimax/MiniMax-M3.1-Flash", Effort: "max"},
	}
	plan, err := Resolve(cfg, "minimax-m3.1-flash", protocol.RequestSignals{
		SubagentMode: "browser",
		HasImage:     true,
	}, NewGuard(cfg.Guardrails))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Primary.Reason != "multimodal-reroute" || plan.Primary.Ref != "qwen/qwen4-max" || plan.Primary.EffortOverride != "max" {
		t.Fatalf("multimodal target lost the configured subagent effort: %+v", plan.Primary)
	}
}

func TestMultimodalAutoRouteFindsCapableFallbackWhenMultimodalModelUnset(t *testing.T) {
	cfg := testConfig()
	cfg.Routing.MultimodalModel = ""
	cfg.Routing.MultimodalAutoRoute = true
	cfg.Routing.FallbackEnabled = true
	cfg.Routing.FallbackOrder = []string{"qwen/qwen4-max"}
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
		"browser": {Model: "minimax/MiniMax-M3.1-Flash", Effort: "high"},
	}

	plan, err := Resolve(cfg, "minimax-m3.1-flash", protocol.RequestSignals{
		SubagentMode: "browser",
		HasImage:     true,
	}, NewGuard(cfg.Guardrails))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Primary.Reason != "multimodal-reroute" || plan.Primary.Ref != "qwen/qwen4-max" {
		t.Fatalf("expected image-capable fallback reroute to qwen/qwen4-max, got %+v", plan.Primary)
	}
	if plan.Primary.EffortOverride != "high" || plan.Primary.SubagentMode != "browser" {
		t.Fatalf("multimodal reroute lost subagent effort or mode: %+v", plan.Primary)
	}
}

func TestOrdinaryMultimodalRequestsDoNotScanProvidersWithoutFallback(t *testing.T) {
	for _, disabledSubagentRouting := range []bool{false, true} {
		cfg := testConfig()
		cfg.Routing.MultimodalModel = ""
		cfg.Routing.MultimodalAutoRoute = true
		cfg.Routing.FallbackEnabled = false
		if disabledSubagentRouting {
			disabled := false
			cfg.Routing.SubagentRoutingEnabled = &disabled
			cfg.Routing.SubagentRoutes["research"] = config.SubagentRouteConfig{Model: "qwen/qwen4-max", Effort: "max"}
		}
		sig := protocol.RequestSignals{HasImage: true}
		if disabledSubagentRouting {
			sig.SubagentMode = "research"
		}
		plan, err := Resolve(cfg, "minimax-m3.1-flash", sig, NewGuard(cfg.Guardrails))
		if err != nil {
			t.Fatalf("Resolve(disabled=%t): %v", disabledSubagentRouting, err)
		}
		if plan.Primary.Ref != "minimax/MiniMax-M3.1-Flash" || plan.Primary.Reason != "direct" {
			t.Fatalf("ordinary request was broadly rerouted (disabled=%t): %+v", disabledSubagentRouting, plan.Primary)
		}
	}
}

func TestSubagentMultimodalRouteDoesNotScanFallbacksWhenDisabled(t *testing.T) {
	cfg := testConfig()
	cfg.Routing.MultimodalModel = ""
	cfg.Routing.MultimodalAutoRoute = true
	cfg.Routing.FallbackEnabled = false
	cfg.Routing.FallbackOrder = []string{"qwen/qwen4-max"}
	cfg.Routing.SubagentRoutes["browser"] = config.SubagentRouteConfig{Model: "minimax/MiniMax-M3.1-Flash", Effort: "high"}
	plan, err := Resolve(cfg, "minimax-m3.1-flash", protocol.RequestSignals{SubagentMode: "browser", HasImage: true}, NewGuard(cfg.Guardrails))
	if err != nil {
		t.Fatalf("Resolve browser: %v", err)
	}
	if plan.Primary.Ref != "minimax/MiniMax-M3.1-Flash" || plan.Primary.Reason != "subagent:browser" || plan.Primary.EffortOverride != "high" {
		t.Fatalf("disabled multimodal fallback scan changed subagent target: %+v", plan.Primary)
	}
}

func TestSubagentEffortSurvivesFallback(t *testing.T) {
	cfg := testConfig()
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
		"research": {Model: "minimax/MiniMax-M3.1-Flash", Effort: "high"},
	}
	cfg.Routing.FallbackEnabled = true
	cfg.Routing.FallbackOrder = []string{"qwen/qwen4-max"}

	plan, err := Resolve(cfg, "minimax-m3.1-flash", protocol.RequestSignals{SubagentMode: "research"}, NewGuard(cfg.Guardrails))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(plan.Fallbacks) == 0 || plan.Fallbacks[0].EffortOverride != "high" {
		t.Fatalf("fallback target lost the configured subagent effort: %+v", plan.Fallbacks)
	}
}

func TestSubagentEffortSurvivesBreakerFailover(t *testing.T) {
	cfg := testConfig()
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
		"research": {Model: "minimax/MiniMax-M3.1-Flash", Effort: "high"},
	}
	cfg.Routing.FallbackEnabled = true
	cfg.Routing.FallbackOrder = []string{"qwen/qwen4-max"}
	guard := NewGuard(cfg.Guardrails)
	for i := 0; i < cfg.Guardrails.BreakerFailureLimit; i++ {
		guard.RecordFailure("minimax", "503 upstream")
	}

	plan, err := Resolve(cfg, "minimax-m3.1-flash", protocol.RequestSignals{SubagentMode: "research"}, guard)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Primary.Reason != "breaker-failover" || plan.Primary.Ref != "qwen/qwen4-max" || plan.Primary.EffortOverride != "high" {
		t.Fatalf("breaker failover lost the configured subagent effort: %+v", plan.Primary)
	}
}

func TestSubagentRouteAcceptsUnderscoreModeAlias(t *testing.T) {
	cfg := testConfig()
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
		"run-workflow": {Model: "qwen/qwen4-max", Effort: "max"},
	}
	plan, err := Resolve(cfg, "minimax-m3.1-flash", protocol.RequestSignals{SubagentMode: "run_workflow"}, NewGuard(cfg.Guardrails))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Primary.Ref != "qwen/qwen4-max" || plan.Primary.EffortOverride != "max" {
		t.Fatalf("underscore mode alias was not routed: %+v", plan.Primary)
	}
}

func TestSubagentRouteSelfFallbackAndEffortOnly(t *testing.T) {
	cfg := testConfig()
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
		"self":     {Model: "qwen/qwen4-max", Effort: "high"},
		"research": {Effort: "max"},
		"browser":  {},
	}
	guard := NewGuard(cfg.Guardrails)

	for _, mode := range []string{"self", "custom"} {
		plan, err := Resolve(cfg, "minimax-m3.1-flash", protocol.RequestSignals{SubagentMode: mode}, guard)
		if err != nil {
			t.Fatalf("Resolve(%s): %v", mode, err)
		}
		if plan.Primary.Ref != "qwen/qwen4-max" || plan.Primary.EffortOverride != "high" {
			t.Fatalf("%s did not use self route: %+v", mode, plan.Primary)
		}
	}

	plan, err := Resolve(cfg, "minimax-m3.1-flash", protocol.RequestSignals{SubagentMode: "research"}, guard)
	if err != nil {
		t.Fatalf("Resolve research: %v", err)
	}
	if plan.Primary.Ref != "minimax/MiniMax-M3.1-Flash" || plan.Primary.EffortOverride != "max" {
		t.Fatalf("effort-only route changed parent model or omitted effort: %+v", plan.Primary)
	}

	plan, err = Resolve(cfg, "gemini-3-flash", protocol.RequestSignals{SubagentMode: "browser"}, guard)
	if err != nil {
		t.Fatalf("Resolve empty browser route: %v", err)
	}
	if plan.Primary.Ref != "minimax/MiniMax-M3.1-Flash" || plan.Primary.Reason != "tier:flash" || plan.Primary.EffortOverride != "" {
		t.Fatalf("empty route changed normal tier routing: %+v", plan.Primary)
	}
}

func TestBackgroundGuardTakesPrecedenceOverSubagentModelRoute(t *testing.T) {
	cfg := testConfig()
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
		"browser": {Model: "qwen/qwen4-max", Effort: "max"},
	}

	plan, err := Resolve(cfg, "qwen4-max", protocol.RequestSignals{
		SubagentMode:  "browser",
		SystemPreview: "Generate a short title for this conversation",
	}, NewGuard(cfg.Guardrails))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Primary.Ref != "minimax/MiniMax-M3.1-Flash" || plan.Primary.Reason != "background-guard" || plan.Primary.EffortOverride != "minimal" {
		t.Fatalf("subagent route overrode background guard: %+v", plan.Primary)
	}
}

func TestSubagentEffortSurvivesMissingOrDisabledRouteModel(t *testing.T) {
	for _, tc := range []struct {
		name        string
		model       string
		disableQwen bool
	}{
		{name: "missing", model: "missing/model"},
		{name: "disabled", model: "qwen/qwen4-max", disableQwen: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			if tc.disableQwen {
				cfg.Providers[1].Models[0].Enabled = false
			}
			cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
				"research": {Model: tc.model, Effort: "max"},
			}
			plan, err := Resolve(cfg, "minimax-m3.1-flash", protocol.RequestSignals{SubagentMode: "research"}, NewGuard(cfg.Guardrails))
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if plan.Primary.Ref != "minimax/MiniMax-M3.1-Flash" || plan.Primary.EffortOverride != "max" {
				t.Fatalf("parent target did not retain route effort: %+v", plan.Primary)
			}
		})
	}
}

func TestSubagentRoutingIgnoresUnsupportedLegacyEffort(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
		"research": {Model: "p/m", Effort: "turbo"},
		"browser":  {Model: "p/m", Effort: "ultra"},
	}
	got, ok := ResolveSubagentRoute(cfg, "research")
	if !ok || got.Model != "p/m" || got.Effort != "" {
		t.Fatalf("legacy effort should not apply, got %+v (ok=%t)", got, ok)
	}
	gotUltra, ok := ResolveSubagentRoute(cfg, "browser")
	if !ok || gotUltra.Model != "p/m" || gotUltra.Effort != "ultra" {
		t.Fatalf("ultra effort should be supported, got %+v (ok=%t)", gotUltra, ok)
	}
}

func TestSubagentEffortOnlyOverridesOrchestratorPlaceholder(t *testing.T) {
	cfg := testConfig()
	cfg.Antigravity.UnlockOrchestrator = true
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
		"research": {Effort: "max"},
	}
	guard := NewGuard(cfg.Guardrails)

	plan, err := Resolve(cfg, "gemini-pro-orchestrator", protocol.RequestSignals{SubagentMode: "research"}, guard)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Primary.Reason != "orchestrator-placeholder" || plan.Primary.Ref != "minimax/MiniMax-M3.1-Flash" {
		t.Fatalf("unexpected orchestrator placeholder target: %+v", plan.Primary)
	}
	if plan.Primary.EffortOverride != "max" {
		t.Fatalf("effort-only subagent route did not override orchestrator placeholder default: got %q, want %q", plan.Primary.EffortOverride, "max")
	}
}

func TestCompactionFallbackDoesNotInheritPrimaryModelOverride(t *testing.T) {
	cfg := testConfig()
	cfg.Routing.BackgroundGuard = true
	cfg.Routing.BackgroundModel = "minimax/MiniMax-M3.1-Flash"
	cfg.Routing.CompactionEffort = "medium"
	cfg.Routing.FallbackEnabled = true
	cfg.Routing.FallbackOrder = []string{"qwen/qwen4-max"}
	cfg.Providers[0].Models[0].CompactionEffort = "none"
	cfg.Providers[1].Models[0].CompactionEffort = ""
	plan, err := Resolve(cfg, "minimax-m3.1-flash", protocol.RequestSignals{IsCompaction: true, ApproxInputTokens: 20000}, NewGuard(cfg.Guardrails))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Primary.Ref != "minimax/MiniMax-M3.1-Flash" || plan.Primary.EffortOverride != "none" || len(plan.Fallbacks) == 0 || plan.Fallbacks[0].Ref != "qwen/qwen4-max" || plan.Fallbacks[0].EffortOverride != "medium" {
		t.Fatalf("primary=%+v fallbacks=%+v", plan.Primary, plan.Fallbacks)
	}
}

func TestCompactionRoutingAndEffortPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name, modelEffort, routeEffort, backgroundEffort, want string
		guard                                                  bool
		backgroundModel                                        string
	}{
		{"model effort", "none", "low", "medium", "none", true, "minimax/MiniMax-M3.1-Flash"},
		{"routing effort", "", "low", "medium", "low", true, "minimax/MiniMax-M3.1-Flash"},
		{"background effort", "", "", "medium", "medium", true, "minimax/MiniMax-M3.1-Flash"},
		{"default effort", "", "", "", "minimal", true, "minimax/MiniMax-M3.1-Flash"},
		{"guard disabled", "", "", "high", "minimal", false, "minimax/MiniMax-M3.1-Flash"},
		{"background missing", "", "low", "medium", "low", true, "missing/model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			cfg.Routing.BackgroundGuard = tc.guard
			cfg.Routing.BackgroundModel = tc.backgroundModel
			cfg.Routing.BackgroundEffort = tc.backgroundEffort
			cfg.Routing.CompactionEffort = tc.routeEffort
			cfg.Routing.FallbackEnabled = true
			cfg.Routing.FallbackOrder = []string{"minimax/MiniMax-M3.1-Flash"}
			cfg.Providers[0].Models[0].CompactionEffort = "high"
			cfg.Providers[1].Models[0].CompactionEffort = tc.modelEffort
			plan, err := Resolve(cfg, "qwen4-max", protocol.RequestSignals{IsCompaction: true, ApproxInputTokens: 20000}, NewGuard(cfg.Guardrails))
			if err != nil {
				t.Fatal(err)
			}
			if plan.Primary.Ref != "qwen/qwen4-max" || plan.Primary.EffortOverride != tc.want || !plan.Primary.SkipCache {
				t.Fatalf("primary=%+v, want qwen/qwen4-max effort %q and cache skipped", plan.Primary, tc.want)
			}
			if len(plan.Fallbacks) == 0 || plan.Fallbacks[0].Ref != "minimax/MiniMax-M3.1-Flash" || plan.Fallbacks[0].EffortOverride != "high" || !plan.Fallbacks[0].SkipCache {
				t.Fatalf("model-specific fallback effort or cache skip lost: %+v", plan.Fallbacks)
			}
		})
	}
}

func TestAudioMultimodalAutoRoute(t *testing.T) {
	cfg := testConfig()
	cfg.Providers[1].API = "openai-compatible" // a dialect that can send audio
	cfg.Providers[1].Models[0].Inputs = []string{"text", "image", "audio", "video"}
	cfg.Routing.MultimodalAutoRoute = true
	cfg.Routing.MultimodalModel = "qwen/qwen4-max"
	plan, err := Resolve(cfg, "minimax-m3.1-flash", protocol.RequestSignals{HasAudio: true}, NewGuard(cfg.Guardrails))
	if err != nil {
		t.Fatalf("resolve audio: %v", err)
	}
	if plan.Primary.Ref != "qwen/qwen4-max" || plan.Primary.Reason != "multimodal-reroute" {
		t.Fatalf("expected audio multimodal reroute to qwen, got %s (%s)", plan.Primary.Ref, plan.Primary.Reason)
	}
}

func TestAudioBearingMP4AcceptsEitherCapability(t *testing.T) {
	cfg := testConfig()
	// Only Codex forwards audio/mp4, so audio capability counts there alone.
	cfg.Providers[1].API, cfg.Providers[1].AuthType = "openai-responses", "chatgpt-oauth"
	cfg.Providers[1].Models[0].Inputs = []string{"text", "audio"}
	cfg.Providers[1].Models = append(cfg.Providers[1].Models,
		config.ModelConfig{ID: "video-only", Enabled: true, Inputs: []string{"text", "video"}},
		config.ModelConfig{ID: "text-only", Enabled: true, Inputs: []string{"text"}})
	cfg.Routing.MultimodalAutoRoute = true
	cfg.Routing.MultimodalModel = "qwen/qwen4-max"
	cfg.Routing.FallbackEnabled = true
	cfg.Routing.FallbackOrder = []string{"qwen/qwen4-max", "qwen/text-only", "qwen/video-only"}
	sig := protocol.RequestSignals{HasAudioMP4: true}

	plan, err := Resolve(cfg, "minimax-m3.1-flash", sig, NewGuard(cfg.Guardrails))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if plan.Primary.Ref != "qwen/qwen4-max" || plan.Primary.Reason != "multimodal-reroute" {
		t.Fatalf("expected reroute to audio-only target, got %s (%s)", plan.Primary.Ref, plan.Primary.Reason)
	}
	if len(plan.Fallbacks) != 1 || plan.Fallbacks[0].Ref != "qwen/video-only" {
		t.Fatalf("expected only the video target as fallback, got %+v", plan.Fallbacks)
	}

	for _, ref := range []string{"qwen/qwen4-max", "qwen/video-only"} {
		plan, err = Resolve(cfg, ref, sig, NewGuard(cfg.Guardrails))
		if err != nil || plan.Primary.Ref != ref {
			t.Fatalf("%s is capable and must be kept, got %s (%v)", ref, plan.Primary.Ref, err)
		}
	}

	// A real video requirement is not satisfied by audio capability.
	plan, err = Resolve(cfg, "qwen/qwen4-max", protocol.RequestSignals{HasVideo: true, HasAudioMP4: true}, NewGuard(cfg.Guardrails))
	if err != nil {
		t.Fatalf("resolve video: %v", err)
	}
	for _, fb := range plan.Fallbacks {
		if fb.Ref != "qwen/video-only" {
			t.Fatalf("non-video fallback for a silent clip: %s", fb.Ref)
		}
	}
}
