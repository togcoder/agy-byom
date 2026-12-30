package protocol

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func TestGeminiNativeAudioNeedsAudioInput(t *testing.T) {
	req := &GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{InlineData: &GeminiInlineData{MimeType: "audio/wav", Data: "QUJD"}}}}}}
	for _, tc := range []struct {
		inputs []string
		keep   bool
	}{{[]string{"text", "image"}, false}, {[]string{"text", "audio"}, true}} {
		out, err := GeminiToGeminiNative(req, TranslateOptions{Model: config.ModelConfig{ID: "m", Inputs: tc.inputs}})
		if err != nil {
			t.Fatal(err)
		}
		if got := out.Contents[0].Parts[0].InlineData != nil; got != tc.keep {
			t.Errorf("inputs %v: audio kept = %v, want %v", tc.inputs, got, tc.keep)
		}
	}
	types := AudioInputMIMETypes("gemini-native", "apiKey")
	if !slices.Contains(types, "audio/wav") || !slices.Contains(types, "audio/m4a") {
		t.Errorf("gemini-native audio types = %v", types)
	}
}

func TestGeminiNativeThinkingOff(t *testing.T) {
	req := &GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hi"}}}}}
	for _, tc := range []struct {
		name, mode string
		efforts    []string
		want       string
	}{
		{"level picks lowest declared", "gemini-level", []string{"off", "low", "high"}, `{"thinkingLevel":"low"}`},
		{"level keeps minimal", "gemini-level", []string{"off", "minimal", "high"}, `{"thinkingLevel":"minimal"}`},
		{"level without efforts", "gemini-level", nil, `{"thinkingLevel":"low"}`},
		{"budget model declaring off", "enabled", []string{"off", "high"}, `{"thinkingBudget":0}`},
		{"budget model without off", "enabled", []string{"high"}, `null`},
	} {
		override := "off"
		if tc.efforts == nil {
			override = "none"
		}
		out, err := GeminiToGeminiNative(req, TranslateOptions{EffortOverride: override, Model: config.ModelConfig{
			ID: "m", Reasoning: true, Thinking: config.ThinkingConfig{Mode: tc.mode, Efforts: tc.efforts},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := json.Marshal(out.GenerationConfig.ThinkingConfig); string(got) != tc.want {
			t.Errorf("%s: thinkingConfig = %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestGeminiNativeForeignFunctionCallGetsPlaceholder(t *testing.T) {
	foreign := "c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I=" // placeholder from a previous turn
	req := &GeminiRequest{Contents: []GeminiContent{{Role: "model", Parts: []GeminiPart{
		{FunctionCall: &GeminiFunctionCall{Name: "f"}, ThoughtSignature: foreign},
		{Text: "t", ThoughtSignature: foreign},
		{FunctionCall: &GeminiFunctionCall{Name: "g"}},
		{FunctionCall: &GeminiFunctionCall{Name: "h"}, ThoughtSignature: "bmF0aXZl"},
	}}}}
	out, err := GeminiToGeminiNative(req, TranslateOptions{Model: config.ModelConfig{ID: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range out.Contents[0].Parts {
		got = append(got, p.ThoughtSignature)
	}
	want := []string{PlaceholderThoughtSignature, "", "", "bmF0aXZl"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("signatures = %q, want %q", got, want)
	}
}
