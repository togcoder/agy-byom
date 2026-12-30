package router

import (
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
)

// Only Codex can take a sound-bearing MP4 as audio; other dialects need video.
func TestAudioBearingMP4RequiresDialectSupport(t *testing.T) {
	model := func(id string, in ...string) config.ModelConfig {
		return config.ModelConfig{ID: id, Enabled: true, Inputs: in}
	}
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{
		{ID: "g", Enabled: true, API: "gemini-native", Models: []config.ModelConfig{model("main", "text", "video"), model("hears", "text", "audio"), model("sees", "text", "video")}},
		{ID: "c", Enabled: true, API: "openai-responses", AuthType: "chatgpt-oauth", Models: []config.ModelConfig{model("hears", "text", "audio")}},
	}
	cfg.Routing.FallbackEnabled = true
	cfg.Routing.FallbackOrder = []string{"g/hears", "g/sees", "c/hears"}
	plan, err := Resolve(cfg, "g/main", protocol.RequestSignals{HasAudioMP4: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range plan.Fallbacks {
		got = append(got, f.Ref)
	}
	if len(got) != 2 || got[0] != "g/sees" || got[1] != "c/hears" {
		t.Fatalf("fallbacks = %v, want [g/sees c/hears]", got)
	}
}
