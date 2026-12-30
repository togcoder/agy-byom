package protocol

import (
	"encoding/json"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func pickerWire(t *testing.T, override string, efforts []string, translate func(*GeminiRequest, config.ModelConfig, string) (any, error)) string {
	t.Helper()
	req := &GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hi"}}}}}
	out, err := translate(req, config.ModelConfig{ID: "m", Reasoning: true, Thinking: config.ThinkingConfig{Efforts: efforts, DefaultLevel: "high"}}, override)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func TestOpenAIDialectsSendNoneForDeclaredOff(t *testing.T) {
	chat := func(req *GeminiRequest, m config.ModelConfig, o string) (any, error) {
		return GeminiToOpenAI(req, TranslateOptions{Model: m, EffortOverride: o})
	}
	responses := func(req *GeminiRequest, m config.ModelConfig, o string) (any, error) {
		return GeminiToResponses(req, ResponsesOptions{TranslateOptions: TranslateOptions{Model: m, EffortOverride: o}})
	}
	if got := pickerWire(t, "off", []string{"off", "high"}, chat); !strings.Contains(got, `"reasoning_effort":"none"`) {
		t.Errorf("chat: %s", got)
	}
	if got := pickerWire(t, "off", []string{"off", "high"}, responses); !strings.Contains(got, `"effort":"none"`) {
		t.Errorf("responses: %s", got)
	}
	// Without a declared "off" the field stays omitted, as before.
	for name, translate := range map[string]func(*GeminiRequest, config.ModelConfig, string) (any, error){"chat": chat, "responses": responses} {
		if got := pickerWire(t, "off", []string{"low", "high"}, translate); strings.Contains(got, `"none"`) {
			t.Errorf("%s undeclared off: %s", name, got)
		}
	}
}

func TestAnthropicAdaptiveNeverSendsMinimal(t *testing.T) {
	got := pickerWire(t, "minimal", []string{"off", "minimal", "low", "high"}, func(req *GeminiRequest, m config.ModelConfig, o string) (any, error) {
		m.Thinking.Mode = "anthropic-adaptive"
		return GeminiToAnthropic(req, TranslateOptions{Model: m, EffortOverride: o})
	})
	if strings.Contains(got, `"effort":"minimal"`) || !strings.Contains(got, `"effort":"low"`) {
		t.Errorf("anthropic: %s", got)
	}
}

func TestAnthropicAdaptiveMinimalStaysWithinDeclaredEfforts(t *testing.T) {
	got := pickerWire(t, "minimal", []string{"off", "high", "max"}, func(req *GeminiRequest, m config.ModelConfig, o string) (any, error) {
		m.Thinking.Mode = "anthropic-adaptive"
		return GeminiToAnthropic(req, TranslateOptions{Model: m, EffortOverride: o})
	})
	if !strings.Contains(got, `"effort":"high"`) {
		t.Errorf("anthropic: %s", got)
	}
}
