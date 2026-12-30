package router

import (
	"slices"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
)

// Pool members and global fallbacks both try hearing targets first; a sound
// MP4 additionally needs a target that can take it.
func TestFallbackPoolKeepsAudioFilter(t *testing.T) {
	model := func(id string, in ...string) config.ModelConfig {
		return config.ModelConfig{ID: id, Enabled: true, Inputs: in}
	}
	for name, sig := range map[string]protocol.RequestSignals{
		"audio": {HasAudio: true},
		"mp4":   {HasAudioMP4: true},
	} {
		for _, pooled := range []bool{true, false} {
			cfg := config.Config{
				Providers: []config.ProviderConfig{{ID: "p", Enabled: true, API: "openai-responses", AuthType: "chatgpt-oauth", Models: []config.ModelConfig{
					model("main", "text", "audio"), model("mute", "text"), model("hears", "text", "audio"),
				}}},
				Routing: config.RoutingConfig{FallbackEnabled: true},
			}
			if pooled {
				cfg.Routing.FallbackPools = map[string]config.FallbackPoolConfig{"a": {Models: []string{"p/main", "p/mute", "p/hears"}}}
			}
			res, err := Resolve(cfg, "p/main", sig, nil)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"p/main", "p/hears", "p/mute"}
			if name == "mp4" {
				want = []string{"p/main", "p/hears"}
			}
			if got := refs(res); !slices.Equal(got, want) {
				t.Errorf("%s pooled=%v: plan = %v, want %v", name, pooled, got, want)
			}
		}
	}
}
