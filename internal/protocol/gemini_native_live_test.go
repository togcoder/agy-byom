package protocol

import (
	"encoding/json"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

// Each case mirrors behaviour observed against generativelanguage.googleapis.com.

func nativeWire(t *testing.T, body string, m config.ModelConfig) string {
	t.Helper()
	var req GeminiRequest
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	if err := CaptureNativeFields([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	out, err := GeminiToGeminiNative(&req, TranslateOptions{Model: m})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestGeminiNativeKeepsSnakeCaseRequests(t *testing.T) {
	m := config.ModelConfig{ID: "gemini-3.5-flash", Inputs: []string{"text", "image"}, SupportsTools: true, Reasoning: true}
	got := nativeWire(t, `{
		"system_instruction":{"parts":[{"text":"sys"}]},
		"contents":[{"role":"user","parts":[{"inline_data":{"mime_type":"image/png","data":"AAAA"}},{"file_data":{"file_uri":"files/x","mime_type":"image/png"}}]},
			{"role":"model","parts":[{"function_call":{"name":"f","args":{"a_b":1}},"thought_signature":"c2ln"}]},
			{"role":"user","parts":[{"function_response":{"name":"f","response":{"a_b":2}}}]}],
		"tools":[{"function_declarations":[{"name":"f","parameters_json_schema":{"type":"object"}}]}],
		"tool_config":{"function_calling_config":{"mode":"ANY","allowed_function_names":["f"]}},
		"generation_config":{"max_output_tokens":123,"stop_sequences":["x"],"response_mime_type":"text/plain","thinking_config":{"thinking_budget":0}},
		"safety_settings":[{"category":"HARM_CATEGORY_HARASSMENT","threshold":"BLOCK_NONE"}],
		"cached_content":"cachedContents/1"}`, m)
	for _, want := range []string{
		`"inlineData":{"mimeType":"image/png","data":"AAAA"}`, `"fileUri":"files/x"`, `"functionCall":{"name":"f","args":{"a_b":1}}`,
		`"thoughtSignature":"c2ln"`, `"functionResponse":{"name":"f","response":{"a_b":2}}`, `"functionDeclarations":[{"name":"f","parametersJsonSchema"`,
		`"allowedFunctionNames":["f"]`, `"maxOutputTokens":123`, `"stopSequences":["x"]`, `"responseMimeType":"text/plain"`,
		`"safetySettings":[`, `"cachedContent":"cachedContents/1"`, `"thinkingLevel":`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	for _, bad := range []string{`"inline_data"`, `"generation_config"`, `"function_declarations"`, `"includeThoughts"`} {
		if strings.Contains(got, bad) {
			t.Errorf("unexpected %s in %s", bad, got)
		}
	}
}

func TestGeminiNativeDropsFieldsGoogleRejects(t *testing.T) {
	m := config.ModelConfig{ID: "gemini-3.5-flash", StopSequences: []string{"d", "e", "f", "g"}}
	got := nativeWire(t, `{"requestType":"agent","userAgent":"antigravity","requestId":"r","contents":[{"role":"user","parts":[{"text":"hi"}]}],
		"generationConfig":{"stopSequences":["a","b","c"]}}`, m)
	for _, bad := range []string{"requestType", "userAgent"} {
		if strings.Contains(got, bad) {
			t.Errorf("%s forwarded: %s", bad, got)
		}
	}
	if !strings.Contains(got, `"stopSequences":["a","b","c","d","e"]`) {
		t.Errorf("stop sequences not capped at 5: %s", got)
	}
}

func TestGeminiNativeKeepsPCMRate(t *testing.T) {
	m := config.ModelConfig{ID: "gemini-3.5-flash", Inputs: []string{"text", "audio"}}
	got := nativeWire(t, `{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/pcm;rate=16000","data":"AAAA"}}]}]}`, m)
	if !strings.Contains(got, `"mimeType":"audio/pcm;rate=16000"`) {
		t.Fatalf("rate lost: %s", got)
	}
}

func TestGeminiNativeThinkingLevelStaysWithinDocumentedSet(t *testing.T) {
	declared := []string{"low", "medium", "high"} // what add-provider writes
	for _, tc := range []struct{ model, asked, want string }{
		{"gemma-4-31b-it", "low", "minimal"},
		{"gemma-4-31b-it", "minimal", "minimal"},
		{"gemma-4-31b-it", "medium", "high"},
		{"gemini-3-pro-preview", "medium", "low"},
		{"gemini-3.5-flash", "minimal", "low"}, // undocumented here: the declared ladder rules
	} {
		m := config.ModelConfig{ID: tc.model, Reasoning: true, Thinking: config.ThinkingConfig{Mode: "gemini-level", Efforts: declared}}
		got := nativeWire(t, `{"contents":[],"generationConfig":{"thinkingConfig":{"thinkingLevel":"`+tc.asked+`"}}}`, m)
		if !strings.Contains(got, `"thinkingLevel":"`+tc.want+`"`) {
			t.Errorf("%s asked %s, want %s: %s", tc.model, tc.asked, tc.want, got)
		}
	}
}

func TestGeminiNativeStreamKeepsMetadataOnlyChunk(t *testing.T) {
	sse := `data: {"candidates":[{"content":{"parts":[{"text":"a"}]}}]}

data: {"candidates":[{"index":0,"groundingMetadata":{"webSearchQueries":["q"]}}]}

data: {"candidates":[{"finishReason":"STOP"}]}

`
	var out strings.Builder
	if _, err := StreamGeminiNativeToGemini(strings.NewReader(sse), &out, nil, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "groundingMetadata") {
		t.Fatalf("chunk dropped: %s", out.String())
	}
}
