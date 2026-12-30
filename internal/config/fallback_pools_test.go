package config

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func testPoolBaseConfig() Config {
	cfg := DefaultConfig()
	cfg.Providers = []ProviderConfig{
		{
			ID:      "p1",
			Name:    "Provider 1",
			Enabled: true,
			API:     "anthropic-messages",
			BaseURL: "https://api.example.com",
			APIKey:  NewSecret("sk-1"),
			Models: []ModelConfig{
				{ID: "m1", Alias: "m1", Enabled: true},
				{ID: "m2", Alias: "m2", Enabled: true},
			},
		},
		{
			ID:      "p2",
			Name:    "Provider 2",
			Enabled: true,
			API:     "anthropic-messages",
			BaseURL: "https://api.example.com",
			APIKey:  NewSecret("sk-2"),
			Models: []ModelConfig{
				{ID: "m1", Alias: "p2-m1", Enabled: true},
			},
		},
	}
	return cfg
}

func TestValidateFallbackPools(t *testing.T) {
	cfg := testPoolBaseConfig()
	f := false
	cfg.Routing.FallbackPools = map[string]FallbackPoolConfig{
		" main ": {
			Models:   []string{" p1/m1 ", "p1/m1", "p2/m1"},
			Isolated: &f,
		},
	}
	if err := ValidateConfig(&cfg); err != nil {
		t.Fatalf("ValidateConfig valid pool: %v", err)
	}
	got, ok := cfg.Routing.FallbackPools["main"]
	if !ok {
		t.Fatalf("expected trimmed pool key 'main', got %+v", cfg.Routing.FallbackPools)
	}
	if want := []string{"p1/m1", "p2/m1"}; !reflect.DeepEqual(got.Models, want) {
		t.Fatalf("normalized Models = %v, want %v", got.Models, want)
	}
	if got.IsIsolated() {
		t.Fatal("expected Isolated=false preserved")
	}

	// Empty pool name rejected.
	badName := testPoolBaseConfig()
	badName.Routing.FallbackPools = map[string]FallbackPoolConfig{
		"   ": {Models: []string{"p1/m1"}},
	}
	if err := ValidateConfig(&badName); err == nil || !strings.Contains(err.Error(), "name is required") {
		t.Fatalf("expected empty pool name error, got %v", err)
	}

	// Empty model list rejected.
	emptyPool := testPoolBaseConfig()
	emptyPool.Routing.FallbackPools = map[string]FallbackPoolConfig{
		"empty": {Models: []string{}},
	}
	if err := ValidateConfig(&emptyPool); err == nil || !strings.Contains(err.Error(), "at least one model") {
		t.Fatalf("expected empty pool models error, got %v", err)
	}

	// Overlapping model across two pools rejected.
	overlap := testPoolBaseConfig()
	overlap.Routing.FallbackPools = map[string]FallbackPoolConfig{
		"a": {Models: []string{"p1/m1"}},
		"b": {Models: []string{"P1/m1"}},
	}
	if err := ValidateConfig(&overlap); err == nil || !strings.Contains(err.Error(), "belongs to both") {
		t.Fatalf("expected overlapping pool error, got %v", err)
	}
}

func TestCloneConfigDeepCopiesFallbackPools(t *testing.T) {
	cfg := testPoolBaseConfig()
	isolated := true
	cfg.Routing.FallbackPools = map[string]FallbackPoolConfig{
		"alpha": {
			Models:   []string{"p1/m1", "p2/m1"},
			Isolated: &isolated,
		},
	}
	cloned := cloneConfig(cfg)
	cloned.Routing.FallbackPools["alpha"].Models[0] = "tampered/model"
	*cloned.Routing.FallbackPools["alpha"].Isolated = false
	cloned.Routing.FallbackPools["extra"] = FallbackPoolConfig{Models: []string{"p1/m2"}}

	orig := cfg.Routing.FallbackPools["alpha"]
	if orig.Models[0] != "p1/m1" || orig.Isolated == nil || !*orig.Isolated {
		t.Fatalf("clone mutation leaked to original pool: %+v", orig)
	}
	if _, exists := cfg.Routing.FallbackPools["extra"]; exists {
		t.Fatal("map insertion on clone leaked to original")
	}
}

func TestExportImportPreservesAndMergesFallbackPools(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := testPoolBaseConfig()
	cfg.Routing.FallbackPools = map[string]FallbackPoolConfig{
		"alpha": {Models: []string{"p1/m1"}},
	}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	exported, err := store.ExportRedactedConfig("json")
	if err != nil {
		t.Fatalf("ExportRedactedConfig: %v", err)
	}
	if !strings.Contains(string(exported), "fallbackPools") {
		t.Fatalf("ExportRedactedConfig omitted fallbackPools: %s", exported)
	}

	// Replace round-trip preserves pool.
	replaced, err := store.ImportConfig(exported, "replace")
	if err != nil {
		t.Fatalf("ImportConfig replace: %v", err)
	}
	if want := []string{"p1/m1"}; !reflect.DeepEqual(replaced.Routing.FallbackPools["alpha"].Models, want) {
		t.Fatalf("replace pool = %+v, want %v", replaced.Routing.FallbackPools, want)
	}

	// Merge appends new pool members and adds new pools without dropping existing ones.
	incoming := Config{
		Routing: RoutingConfig{
			FallbackPools: map[string]FallbackPoolConfig{
				"alpha": {Models: []string{"p1/m1", "p2/m1"}},
				"beta":  {Models: []string{"p1/m2"}},
			},
		},
	}
	payload, err := json.Marshal(incoming)
	if err != nil {
		t.Fatalf("Marshal incoming: %v", err)
	}
	merged, err := store.ImportConfig(payload, "merge")
	if err != nil {
		t.Fatalf("ImportConfig merge: %v", err)
	}
	if want := []string{"p1/m1", "p2/m1"}; !reflect.DeepEqual(merged.Routing.FallbackPools["alpha"].Models, want) {
		t.Fatalf("merged alpha = %v, want %v", merged.Routing.FallbackPools["alpha"].Models, want)
	}
	if want := []string{"p1/m2"}; !reflect.DeepEqual(merged.Routing.FallbackPools["beta"].Models, want) {
		t.Fatalf("merged beta = %v, want %v", merged.Routing.FallbackPools["beta"].Models, want)
	}
}
