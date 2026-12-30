package protocol

import (
	"encoding/json"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func nativeJSON(t *testing.T, body string, m config.ModelConfig, effort string) string {
	t.Helper()
	var req GeminiRequest
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	if err := CaptureNativeFields([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	out, err := GeminiToGeminiNative(&req, TranslateOptions{Model: m, EffortOverride: effort})
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func wantAll(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("missing %s in %s", w, got)
		}
	}
}

func TestGeminiNativeSendsJSONSchemaAsParametersJsonSchema(t *testing.T) {
	got := nativeJSON(t, `{"tools":[{"functionDeclarations":[
		{"name":"a","parametersJsonSchema":{"type":"object","additionalProperties":false,"$defs":{"x":{"const":1}},"properties":{"p":{"$ref":"#/$defs/x"}}}},
		{"name":"b","parameters":{"type":"OBJECT","properties":{"q":{"type":"STRING","nullable":true}}}}]}]}`,
		config.ModelConfig{ID: "m", SupportsTools: true}, "")
	wantAll(t, got, `"parametersJsonSchema":{"$defs":{"x":{"const":1}},"additionalProperties":false`,
		`"name":"b","parameters":{"properties":{"q":{"nullable":true,"type":"STRING"}},"type":"OBJECT"}`)
	if strings.Contains(got, `"name":"a","parameters":`) {
		t.Errorf("JSON Schema sent as parameters: %s", got)
	}
}

func TestGeminiNativePreservesUnknownRequestFields(t *testing.T) {
	got := nativeJSON(t, `{"sessionId":"s","serviceTier":"flex",
		"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"video/mp4","data":"QUJD"},"videoMetadata":{"fps":2}}]},
			{"role":"model","parts":[{"executableCode":{"language":"PYTHON","code":"1"}},{"codeExecutionResult":{"outcome":"OUTCOME_OK"}}]}],
		"tools":[{"googleSearch":{}},{"codeExecution":{}},{"urlContext":{}}],
		"toolConfig":{"retrievalConfig":{"languageCode":"vi"}},
		"generationConfig":{"responseSchema":{"type":"STRING"},"responseJsonSchema":{"type":"string"},"candidateCount":2,"seed":7,"presencePenalty":0.5,"frequencyPenalty":0.25,"responseModalities":["TEXT"]}}`,
		config.ModelConfig{ID: "m", SupportsTools: true, Inputs: []string{"text", "video"}}, "")
	wantAll(t, got, `"serviceTier":"flex"`, `"videoMetadata":{"fps":2}`, `"executableCode":`, `"codeExecutionResult":`,
		`"googleSearch":{}`, `"codeExecution":{}`, `"urlContext":{}`, `"retrievalConfig":`,
		`"responseSchema":`, `"responseJsonSchema":`, `"candidateCount":2`, `"seed":7`, `"presencePenalty":0.5`, `"frequencyPenalty":0.25`, `"responseModalities":["TEXT"]`)
	if strings.Contains(got, "sessionId") {
		t.Errorf("sessionId forwarded: %s", got)
	}
}

func TestGeminiNativePreservesUnknownResponseFields(t *testing.T) {
	resp, _, err := GeminiNativeUnaryToGemini([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"executableCode":{"code":"1"}},{"codeExecutionResult":{"output":"1"}}]},
		"finishReason":"STOP","groundingMetadata":{"webSearchQueries":["q"]},"safetyRatings":[{"category":"c"}]}],
		"usageMetadata":{"promptTokenCount":1,"toolUsePromptTokenCount":3},"modelStatus":{"message":"ok"}}`), "p/m")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(resp)
	wantAll(t, string(b), `"executableCode":`, `"codeExecutionResult":`, `"groundingMetadata":`, `"safetyRatings":`, `"toolUsePromptTokenCount":3`, `"modelStatus":`)
}

func TestGeminiNativeKeepsEmptyTextPart(t *testing.T) {
	got := nativeJSON(t, `{"contents":[{"role":"model","parts":[{"text":"","thoughtSignature":"bmF0aXZl"}]}]}`, config.ModelConfig{ID: "m"}, "")
	wantAll(t, got, `"text":""`, `"thoughtSignature":"bmF0aXZl"`)
}

func TestGeminiNativeClientZeroBudget(t *testing.T) {
	const body = `{"generationConfig":{"thinkingConfig":{"thinkingBudget":0}}}`
	level := config.ModelConfig{ID: "gemini-3.8-flash", Reasoning: true, Thinking: config.ThinkingConfig{Mode: "gemini-level", DefaultLevel: "high"}}
	wantAll(t, nativeJSON(t, body, level, ""), `"thinkingConfig":{"thinkingLevel":"low"}`)
	budget := config.ModelConfig{ID: "gemini-2.5-flash", Reasoning: true, Thinking: config.ThinkingConfig{DefaultLevel: "high"}}
	wantAll(t, nativeJSON(t, body, budget, ""), `"thinkingConfig":{"thinkingBudget":0}`)
}

func TestGeminiNativeCanonicalAudioMIME(t *testing.T) {
	for in, want := range map[string]string{
		"audio/x-wav": "audio/wav", "audio/wav;codecs=1": "audio/wav", "audio/x-m4a": "audio/m4a",
		"audio/mp4": "audio/m4a", "audio/x-flac": "audio/flac", "audio/l16;rate=16000": "audio/l16;rate=16000",
	} {
		got := nativeJSON(t, `{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"`+in+`","data":"QUJD","displayName":"a.wav"}},{"fileData":{"mimeType":"`+in+`","fileUri":"u"}}]}]}`,
			config.ModelConfig{ID: "m", Inputs: []string{"text", "audio"}}, "")
		if strings.Count(got, `"mimeType":"`+want+`"`) != 2 {
			t.Errorf("%s: want %s twice in %s", in, want, got)
		}
		wantAll(t, got, `"displayName":"a.wav"`)
	}
}

func TestGeminiNativeOutputTokensIncludeThoughts(t *testing.T) {
	_, usage, err := GeminiNativeUnaryToGemini([]byte(`{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":10,"thoughtsTokenCount":4}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if usage.OutputTokens != 14 || usage.ThoughtTokens != 4 {
		t.Errorf("output=%d thought=%d, want 14/4", usage.OutputTokens, usage.ThoughtTokens)
	}
}

func TestGeminiNativeThinkingModeByModelID(t *testing.T) {
	model := func(id, mode string) config.ModelConfig {
		return config.ModelConfig{ID: id, Reasoning: true, Thinking: config.ThinkingConfig{Mode: mode, DefaultLevel: "high"}}
	}
	for _, mode := range []string{"", "anthropic-adaptive"} {
		wantAll(t, nativeJSON(t, `{}`, model("gemini-2.5-flash", mode), ""), `"thinkingBudget":12288`)
		wantAll(t, nativeJSON(t, `{}`, model("gemini-3.8-flash", mode), ""), `"thinkingLevel":"high"`)
	}
	wantAll(t, nativeJSON(t, `{}`, model("gemini-2.5-flash", "gemini-level"), ""), `"thinkingLevel":"high"`)
	wantAll(t, nativeJSON(t, `{"generationConfig":{"maxOutputTokens":65536}}`, model("models/gemini-2.5-flash", ""), "xhigh"), `"thinkingBudget":24576`)
	wantAll(t, nativeJSON(t, `{"generationConfig":{"thinkingConfig":{"thinkingBudget":-1}}}`, model("gemini-2.5-pro", ""), ""), `"thinkingBudget":-1`)
	off := model("gemini-2.5-pro", "")
	off.Thinking.Efforts = []string{"off", "low"}
	wantAll(t, nativeJSON(t, `{}`, off, "off"), `"thinkingBudget":128`)
}

func TestGeminiNativeClampsUnsupportedLevels(t *testing.T) {
	for _, tc := range []struct{ id, effort, want string }{
		{"gemini-3.8-flash", "max", "high"},
		{"gemini-3.8-flash", "minimal", "low"},
		{"gemini-helium", "max", "xhigh"},
		{"gemini-helium", "minimal", "minimal"},
		{"gemini-3-pro-preview", "medium", "low"},
		{"some-unknown-model", "max", "high"},
	} {
		m := config.ModelConfig{ID: tc.id, Reasoning: true, Thinking: config.ThinkingConfig{Mode: "gemini-level"}}
		wantAll(t, nativeJSON(t, `{}`, m, tc.effort), `"thinkingLevel":"`+tc.want+`"`)
	}
}

func TestGeminiNativeStreamWithoutFinishReasonFails(t *testing.T) {
	err := drainNative(`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}]}` + "\n\n")
	if err == nil || !strings.Contains(err.Error(), "finishReason") {
		t.Errorf("err = %v, want missing finishReason", err)
	}
}

func TestGeminiNativeStreamAcceptsLargeLine(t *testing.T) {
	err := drainNative(`data: {"candidates":[{"finishReason":"STOP","content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"` + strings.Repeat("A", 5<<20) + `"}}]}}]}` + "\n\n")
	if err != nil {
		t.Errorf("err = %v", err)
	}
}

func TestGeminiNativePlaceholderOnFirstUnsignedCall(t *testing.T) {
	var out GeminiRequest
	got := nativeJSON(t, `{"contents":[{"role":"model","parts":[{"text":"t"},{"functionCall":{"name":"a","args":{}}},{"functionCall":{"name":"b","args":{}},"thoughtSignature":"c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I="}]}]}`, config.ModelConfig{ID: "m"}, "")
	if err := json.Unmarshal([]byte(got), &out); err != nil {
		t.Fatal(err)
	}
	p := out.Contents[0].Parts
	if p[0].ThoughtSignature != "" || p[1].ThoughtSignature != PlaceholderThoughtSignature || p[2].ThoughtSignature != "" {
		t.Errorf("signatures = %q %q %q", p[0].ThoughtSignature, p[1].ThoughtSignature, p[2].ThoughtSignature)
	}
}
