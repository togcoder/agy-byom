package router

import (
	"slices"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
)

func audioPreferenceConfig(inputs ...[]string) config.Config {
	cfg := config.DefaultConfig()
	cfg.Providers = nil
	for i, in := range inputs {
		id := []string{"a", "b", "c"}[i]
		cfg.Providers = append(cfg.Providers, config.ProviderConfig{ID: id, Enabled: true, API: "openai-compatible",
			Models: []config.ModelConfig{{ID: "m", Enabled: true, Inputs: in}}})
	}
	cfg.Routing.FallbackEnabled, cfg.Routing.MultimodalAutoRoute = true, true
	cfg.Routing.FallbackOrder = []string{"b/m", "c/m"}
	cfg.Routing.MultimodalModel = "b/m"
	return cfg
}

func refs(plan Plan) []string {
	out := []string{plan.Primary.Ref}
	for _, f := range plan.Fallbacks {
		out = append(out, f.Ref)
	}
	return out
}

// Audio degrades to a text note, so it must never remove failover or block an
// image reroute; it only decides who is tried first.
func TestAudioIsAPreferenceNotARequirement(t *testing.T) {
	text, vision, hears := []string{"text"}, []string{"text", "image"}, []string{"text", "audio"}
	for _, tc := range []struct {
		name string
		cfg  config.Config
		sig  protocol.RequestSignals
		want []string
	}{
		{"nobody hears", audioPreferenceConfig(text, vision, text), protocol.RequestSignals{HasAudio: true}, []string{"a/m", "b/m", "c/m"}},
		{"hearing fallback goes first", audioPreferenceConfig(text, text, hears), protocol.RequestSignals{HasAudio: true}, []string{"a/m", "c/m", "b/m"}},
		{"image and audio still reroute to vision", audioPreferenceConfig(text, vision, text), protocol.RequestSignals{HasImage: true, HasAudio: true}, []string{"b/m"}},
	} {
		plan, err := Resolve(tc.cfg, "a/m", tc.sig, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := refs(plan); !slices.Equal(got, tc.want) {
			t.Errorf("%s: plan = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Only Codex forwards audio/mp4, so audio capability counts there alone.
func TestSoundMP4NeedsVideoOrCodexAudio(t *testing.T) {
	hears := []string{"text", "audio"}
	cfg := audioPreferenceConfig([]string{"text", "video"}, hears, hears)
	cfg.Providers[2].API, cfg.Providers[2].AuthType = "openai-responses", "chatgpt-oauth"
	plan, err := Resolve(cfg, "a/m", protocol.RequestSignals{HasAudioMP4: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := refs(plan); !slices.Equal(got, []string{"a/m", "c/m"}) {
		t.Errorf("plan = %v, want [a/m c/m]", got)
	}
}

// Declaring audio is not enough: the dialect has to be able to send it.
func TestAudioNeverReroutesToDialectThatCannotSendIt(t *testing.T) {
	cfg := audioPreferenceConfig([]string{"text", "image"}, []string{"text", "audio"}, []string{"text"})
	cfg.Providers[1].API = "anthropic-messages"
	plan, err := Resolve(cfg, "a/m", protocol.RequestSignals{HasAudio: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := refs(plan); !slices.Equal(got, []string{"a/m", "b/m", "c/m"}) {
		t.Errorf("plan = %v, want the requested model and the configured order", got)
	}
}
