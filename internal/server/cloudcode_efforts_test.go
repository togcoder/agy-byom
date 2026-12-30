package server

import (
	"strconv"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func TestPickDisplayThinkingLevelsIncludesOff(t *testing.T) {
	model := config.ModelConfig{
		Reasoning: true,
		Thinking: config.ThinkingConfig{
			Mode:    "anthropic-adaptive",
			Efforts: []string{"off", "low", "high", "max"},
		},
	}
	got := pickDisplayThinkingLevels(model)
	want := []thinkingLevelSpec{
		{suffix: "off", display: "Off", levelNum: 0},
		{suffix: "low", display: "Low", levelNum: 1},
		{suffix: "high", display: "High", levelNum: 3},
		{suffix: "max", display: "Max", levelNum: 4},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d levels, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("level %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestPickDisplayThinkingLevelsIncludesMaxAndUltra(t *testing.T) {
	model := config.ModelConfig{
		Reasoning: true,
		Thinking: config.ThinkingConfig{
			Mode:    "anthropic-adaptive",
			Efforts: []string{"low", "medium", "high", "xhigh", "max", "ultra"},
		},
	}
	got := pickDisplayThinkingLevels(model)
	want := []thinkingLevelSpec{
		{suffix: "low", display: "Low", levelNum: 1},
		{suffix: "medium", display: "Medium", levelNum: 2},
		{suffix: "high", display: "High", levelNum: 3},
		{suffix: "xhigh", display: "Extra", levelNum: 4},
		{suffix: "max", display: "Max", levelNum: 4},
		{suffix: "ultra", display: "Ultra", levelNum: 4},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d levels, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("level %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestInjectBYOMModelsAllocatesBeyondThirtyTwoVariants(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Antigravity.UnlockOrchestrator = false
	efforts := []string{"low", "medium", "high", "xhigh", "max", "ultra"}
	models := make([]config.ModelConfig, 12)
	for i := range models {
		id := "model-" + string(rune('a'+i))
		models[i] = config.ModelConfig{
			ID: id, Alias: id, Name: id, Enabled: true, Reasoning: true,
			Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: efforts},
		}
	}
	cfg.Providers = []config.ProviderConfig{{ID: "test", Name: "test", Enabled: true, Models: models}}
	doc := map[string]any{
		"models": map[string]any{},
		"groupedModels": map[string]any{
			"native": map[string]any{"displayName": "Native"},
		},
		"agentModelSorts": []any{},
	}
	InjectBYOMModelsIntoCatalog(doc, cfg)

	modelsMap := doc["models"].(map[string]any)
	if len(modelsMap) != 72 {
		t.Fatalf("got %d model variants, want 72", len(modelsMap))
	}
	for key, value := range modelsMap {
		entry := value.(map[string]any)
		slot, _ := entry["model"].(string)
		n, err := strconv.Atoi(strings.TrimPrefix(slot, "MODEL_PLACEHOLDER_M"))
		if err != nil {
			t.Fatalf("invalid slot %q for %s", slot, key)
		}
		if n >= 400 && n <= 737 {
			t.Fatalf("assigned reserved profile slot %s to %s", slot, key)
		}
	}
	last, ok := modelsMap["byom/model-k-ultra"].(map[string]any)
	if !ok || last["model"] != "MODEL_PLACEHOLDER_M399" {
		t.Fatalf("last variant before reserved band = %v, want MODEL_PLACEHOLDER_M399", last["model"])
	}
	firstAfterReserved, ok := modelsMap["byom/model-l-low"].(map[string]any)
	if !ok || firstAfterReserved["model"] != "MODEL_PLACEHOLDER_M738" {
		t.Fatalf("first variant after reserved band = %v, want MODEL_PLACEHOLDER_M738", firstAfterReserved["model"])
	}
}

func TestUnlockOrchestratorAllocatesBeyondThirtyTwoVariants(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Antigravity.UnlockOrchestrator = true
	efforts := []string{"low", "medium", "high", "xhigh", "max", "ultra"}
	models := make([]config.ModelConfig, 7)
	for i := range models {
		id := "model-" + string(rune('a'+i))
		models[i] = config.ModelConfig{
			ID: id, Alias: id, Name: id, Enabled: true, Reasoning: true,
			Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: efforts},
		}
	}
	cfg.Providers = []config.ProviderConfig{{ID: "test", Name: "test", Enabled: true, Models: models}}
	doc := map[string]any{
		"models":        map[string]any{},
		"groupedModels": map[string]any{"native": map[string]any{"displayName": "Native"}},
	}
	InjectBYOMModelsIntoCatalog(doc, cfg)

	modelsMap := doc["models"].(map[string]any)
	// 7 models * 6 efforts = 42 variants + 1 gemini-pro-orchestrator placeholder = 43 entries.
	if len(modelsMap) != 43 {
		t.Fatalf("got %d entries, want 43 (42 variants + orchestrator placeholder)", len(modelsMap))
	}
	if _, ok := modelsMap["gemini-pro-orchestrator"]; !ok {
		t.Fatal("gemini-pro-orchestrator placeholder missing")
	}
}

func TestFlatReasoningFallbackEffortNeverDropsModel(t *testing.T) {
	tests := []struct {
		name      string
		model     config.ModelConfig
		wantURL   string
		wantLevel int
	}{
		{
			name: "single ultra effort with empty default",
			model: config.ModelConfig{
				ID: "ultra-only", Alias: "ultra-only", Name: "Ultra Only", Enabled: true, Reasoning: true,
				Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: []string{"ultra"}, DefaultLevel: ""},
			},
			wantURL:   "gemini-api://ultra-only@ultra",
			wantLevel: 4,
		},
		{
			name: "single minimal effort with empty default",
			model: config.ModelConfig{
				ID: "min-only", Alias: "min-only", Name: "Min Only", Enabled: true, Reasoning: true,
				Thinking: config.ThinkingConfig{Mode: "openai", Efforts: []string{"minimal"}, DefaultLevel: ""},
			},
			wantURL:   "gemini-api://min-only@minimal",
			wantLevel: 1,
		},
		{
			name: "unrecognized default with low/medium efforts falls back to first valid effort",
			model: config.ModelConfig{
				ID: "low-med", Alias: "low-med", Name: "Low Med", Enabled: true, Reasoning: true,
				Thinking: config.ThinkingConfig{Mode: "openai", Efforts: []string{"low", "medium"}, DefaultLevel: "unsupported-tier"},
			},
			wantURL:   "gemini-api://low-med@low",
			wantLevel: 1,
		},
		{
			name: "unrecognized default with low/high efforts falls back to high",
			model: config.ModelConfig{
				ID: "low-high", Alias: "low-high", Name: "Low High", Enabled: true, Reasoning: true,
				Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: []string{"low", "high"}, DefaultLevel: "bogus"},
			},
			wantURL:   "gemini-api://low-high@high",
			wantLevel: 3,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.Providers = []config.ProviderConfig{{
				ID: "p", Name: "P", Enabled: true, Models: []config.ModelConfig{tc.model},
			}}
			// Flat catalog (no groupedModels).
			doc := map[string]any{"models": map[string]any{}}
			InjectBYOMModelsIntoCatalog(doc, cfg)

			modelsMap := doc["models"].(map[string]any)
			entry, ok := modelsMap["byom/"+tc.model.Alias].(map[string]any)
			if !ok {
				t.Fatalf("flat reasoning model %q disappeared from picker: %+v", tc.model.Alias, modelsMap)
			}
			if entry["modelUrl"] != tc.wantURL {
				t.Fatalf("modelUrl = %v, want %v", entry["modelUrl"], tc.wantURL)
			}
			if entry["thinkingLevel"] != tc.wantLevel {
				t.Fatalf("thinkingLevel = %v, want %d", entry["thinkingLevel"], tc.wantLevel)
			}
			if gotNum := byomDefaultThinkingLevelNum(tc.model); gotNum != tc.wantLevel {
				t.Fatalf("byomDefaultThinkingLevelNum = %d, want %d", gotNum, tc.wantLevel)
			}
		})
	}
}
