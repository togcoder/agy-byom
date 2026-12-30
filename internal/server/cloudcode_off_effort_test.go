package server

import (
	"slices"
	"testing"

	"agy-byom/internal/config"
)

// Declaring "off" adds an Off choice to the picker but must not turn thinking
// off by default, unless Off is the configured default or the only effort.
func TestCatalogOffEffortDefaultAndReachability(t *testing.T) {
	tests := []struct {
		name         string
		efforts      []string
		defaultLevel string
		wantLevels   []string // nil: single row, no thinking group
		wantDefault  string
	}{
		{"off and low", []string{"off", "low"}, "", []string{"off", "low"}, "low"},
		{"explicit off", []string{"off", "low"}, "off", []string{"off", "low"}, "off"},
		{"off only", []string{"off"}, "", nil, "off"},
		{"unrecognized default", []string{"off", "low", "medium"}, "bogus", []string{"off", "low", "medium"}, "low"},
		{"off low high", []string{"off", "low", "high"}, "", []string{"off", "low", "high"}, "high"},
		{"off and minimal, default minimal", []string{"off", "minimal"}, "minimal", []string{"off", "minimal"}, "minimal"},
		{"off and minimal, no default", []string{"off", "minimal"}, "", []string{"off", "minimal"}, "minimal"},
		{"off and minimal, default off", []string{"off", "minimal"}, "off", []string{"off", "minimal"}, "off"},
		{"off minimal low, no default", []string{"off", "minimal", "low"}, "", []string{"off", "minimal", "low"}, "low"},
		{"off minimal low, default minimal", []string{"off", "minimal", "low"}, "minimal", []string{"off", "minimal", "low"}, "minimal"},
		{"minimal without off is unchanged", []string{"minimal", "low"}, "", nil, "low"},
	}

	for _, tc := range tests {
		cfg := config.DefaultConfig()
		cfg.Antigravity.UnlockOrchestrator = false
		cfg.Providers = []config.ProviderConfig{{ID: "p", Name: "P", Enabled: true, Models: []config.ModelConfig{{
			ID: "m", Alias: "m", Name: "M", Enabled: true, Reasoning: true,
			Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: tc.efforts, DefaultLevel: tc.defaultLevel},
		}}}}

		t.Run(tc.name+"/flat", func(t *testing.T) {
			doc := map[string]any{"models": map[string]any{}}
			InjectBYOMModelsIntoCatalog(doc, cfg)
			entry, ok := doc["models"].(map[string]any)["byom/m"].(map[string]any)
			if !ok {
				t.Fatalf("flat row missing: %+v", doc["models"])
			}
			if got, want := entry["modelUrl"], "gemini-api://m@"+tc.wantDefault; got != want {
				t.Fatalf("modelUrl = %v, want %v", got, want)
			}
		})

		t.Run(tc.name+"/grouped", func(t *testing.T) {
			doc := map[string]any{
				"models":        map[string]any{},
				"groupedModels": map[string]any{"native": map[string]any{"displayName": "Native"}},
			}
			InjectBYOMModelsIntoCatalog(doc, cfg)
			models := doc["models"].(map[string]any)
			group, grouped := doc["groupedModels"].(map[string]any)["byom/m"].(map[string]any)
			if tc.wantLevels == nil {
				if grouped {
					t.Fatalf("unexpected group: %+v", group)
				}
				entry, ok := models["byom/m"].(map[string]any)
				if !ok || entry["modelUrl"] != "gemini-api://m@"+tc.wantDefault {
					t.Fatalf("single row = %v, want effort %q", models["byom/m"], tc.wantDefault)
				}
				return
			}
			if !grouped {
				t.Fatalf("group missing: %+v", models)
			}
			var levels []string
			for _, raw := range group["supportedThinkingLevels"].([]map[string]any) {
				levels = append(levels, raw["thinkingSuffix"].(string))
			}
			if !slices.Equal(levels, tc.wantLevels) {
				t.Fatalf("levels = %v, want %v", levels, tc.wantLevels)
			}
			if got := group["defaultThinkingSuffix"]; got != tc.wantDefault {
				t.Fatalf("defaultThinkingSuffix = %v, want %q", got, tc.wantDefault)
			}
			for _, level := range tc.wantLevels {
				entry, ok := models["byom/m-"+level].(map[string]any)
				if !ok || entry["modelUrl"] != "gemini-api://m@"+level {
					t.Fatalf("variant %q = %v", level, models["byom/m-"+level])
				}
			}
		})
	}
}

func TestCatalogGroupedUnlistedDefaultDoesNotFallBackToOff(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Antigravity.UnlockOrchestrator = false
	cfg.Providers = []config.ProviderConfig{{ID: "p", Name: "P", Enabled: true, Models: []config.ModelConfig{{
		ID: "m", Alias: "m", Name: "M", Enabled: true, Reasoning: true,
		Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: []string{"off", "low"}, DefaultLevel: "medium"},
	}}}}
	doc := map[string]any{
		"models":        map[string]any{},
		"groupedModels": map[string]any{"native": map[string]any{"displayName": "Native"}},
	}
	InjectBYOMModelsIntoCatalog(doc, cfg)

	group := doc["groupedModels"].(map[string]any)["byom/m"].(map[string]any)
	if got := group["defaultThinkingSuffix"]; got != "low" {
		t.Fatalf("defaultThinkingSuffix = %v, want low", got)
	}
}
