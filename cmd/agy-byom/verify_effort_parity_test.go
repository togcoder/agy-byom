package main

import (
	"slices"
	"sort"
	"strings"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/server"
)

// verify must expect exactly the effort variants the gateway publishes.
func TestPickerThinkingLevelsMatchCatalog(t *testing.T) {
	for _, efforts := range [][]string{
		nil,
		{"off"},
		{"off", "low"},
		{"off", "minimal"},
		{"off", "minimal", "low"},
		{"minimal"},
		{"minimal", "low"},
		{"low", "high", "xhigh", "max", "ultra"},
	} {
		t.Run(strings.Join(efforts, ","), func(t *testing.T) {
			model := config.ModelConfig{
				ID: "m", Alias: "m", Enabled: true, Reasoning: true,
				Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: efforts},
			}
			cfg := config.DefaultConfig()
			cfg.Antigravity.UnlockOrchestrator = false
			cfg.Providers = []config.ProviderConfig{{ID: "p", Name: "P", Enabled: true, Models: []config.ModelConfig{model}}}
			doc := map[string]any{
				"models":        map[string]any{},
				"groupedModels": map[string]any{"native": map[string]any{"displayName": "Native"}},
			}
			server.InjectBYOMModelsIntoCatalog(doc, cfg)

			var got []string
			for key := range doc["models"].(map[string]any) {
				if suffix, ok := strings.CutPrefix(key, "byom/m-"); ok {
					got = append(got, suffix)
					if stripPickerEffort(pickerRowKey(key)) != pickerKey("m") {
						t.Errorf("stripPickerEffort did not strip %q", key)
					}
				}
			}
			var want []string
			if levels := pickerThinkingLevels(model); len(levels) > 1 {
				want = slices.Clone(levels)
			}
			sort.Strings(got)
			sort.Strings(want)
			if !slices.Equal(got, want) {
				t.Fatalf("catalog variants = %v, verify expects %v", got, want)
			}
		})
	}
}
