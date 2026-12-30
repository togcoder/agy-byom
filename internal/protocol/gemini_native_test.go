package protocol

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func TestGeminiToGeminiNativeSanitizesAndDoesNotMutate(t *testing.T) {
	realSig := base64.StdEncoding.EncodeToString([]byte("native-gemini-sig-bytes"))
	syntheticSig := EncodeThoughtSignature("anthropic-sig-abc")
	temp := 0.7
	topP := 0.9
	topK := 40

	req := &GeminiRequest{
		SessionID: "local-session-1",
		SystemInstSnake: &GeminiContent{
			Role:  "system",
			Parts: []GeminiPart{{Text: "IDE system prompt"}},
		},
		Contents: []GeminiContent{
			{
				Role: "model",
				Parts: []GeminiPart{
					{Text: "thinking...", Thought: true, ThoughtSignature: realSig},
					{
						ThoughtSignature: syntheticSig,
						FunctionCall:     &GeminiFunctionCall{ID: "c1", Name: "lookup", Args: map[string]any{"q": "go"}},
					},
					{
						ThoughtSignature: PlaceholderThoughtSignature,
						FunctionCall:     &GeminiFunctionCall{ID: "c2", Name: "other", Args: map[string]any{}},
					},
				},
			},
			{
				Role: "user",
				Parts: []GeminiPart{{
					FunctionResponse: &GeminiFunctionResponse{
						ID:       "c1",
						Name:     "lookup",
						Response: map[string]any{"ok": true},
						Parts: []GeminiPart{
							{Text: "nested", ThoughtSignature: syntheticSig},
							{Text: "keep", ThoughtSignature: realSig},
						},
					},
				}},
			},
		},
		Tools: []GeminiTool{{
			FunctionDeclarations: []GeminiFunctionDeclaration{
				{Name: "", Description: "skip empty"},
				{
					Name:        "lookup",
					Description: "Look up",
					ParametersJsonSchema: map[string]any{
						"$schema":    "https://json-schema.org/draft/2020-12/schema",
						"type":       "OBJECT",
						"properties": map[string]any{"q": map[string]any{"type": "STRING"}},
					},
				},
			},
		}},
		ToolConfig: &GeminiToolConfig{
			FunctionCallingConfig: &GeminiFunctionCallingConfig{
				Mode:                 "ANY",
				AllowedFunctionNames: []string{"lookup"},
			},
		},
		GenerationConfig: &GeminiGenConfig{
			Temperature:     &temp,
			TopP:            &topP,
			TopK:            &topK,
			MaxOutputTokens: 99999,
			StopSequences:   []string{"STOP", "", "\n", "DUP"},
		},
		SafetySettings: []json.RawMessage{json.RawMessage(`{"category":"HARM_CATEGORY_HATE_SPEECH","threshold":"BLOCK_NONE"}`)},
	}

	opts := TranslateOptions{
		Model: config.ModelConfig{
			ID:            "gemini-helium-high",
			SupportsTools: true,
			Reasoning:     true,
			ContextWindow: 100000,
			MaxTokens:     16384,
			DefaultMaxOut: 8192,
			SystemPrompt:  "Trailing model guidance",
			StopSequences: []string{"DUP", "MODEL_STOP", ""},
			Thinking: config.ThinkingConfig{
				Mode:         "gemini-level",
				Efforts:      []string{"minimal", "low", "medium", "high", "xhigh"},
				DefaultLevel: "medium",
			},
		},
		EffortOverride: "xhigh",
	}

	out, err := GeminiToGeminiNative(req, opts)
	if err != nil {
		t.Fatalf("GeminiToGeminiNative failed: %v", err)
	}

	// SessionID stripped for strict Gemini wire compatibility.
	if out.SessionID != "" {
		t.Fatalf("expected empty SessionID, got %q", out.SessionID)
	}
	// system_instruction normalized -> systemInstruction + trailing model prompt.
	if out.SystemInstSnake != nil {
		t.Fatal("expected SystemInstSnake to be cleared")
	}
	if out.SystemInstruction == nil || len(out.SystemInstruction.Parts) != 2 {
		t.Fatalf("unexpected SystemInstruction: %+v", out.SystemInstruction)
	}
	if out.SystemInstruction.Parts[0].Text != "IDE system prompt" || out.SystemInstruction.Parts[1].Text != "Trailing model guidance" {
		t.Fatalf("unexpected system parts: %+v", out.SystemInstruction.Parts)
	}
	// Preserve thought + real native sig; foreign ones are stripped, except that
	// a functionCall gets the placeholder Google requires.
	parts := out.Contents[0].Parts
	if !parts[0].Thought || parts[0].ThoughtSignature != realSig {
		t.Fatalf("thought part corrupted: %+v", parts[0])
	}
	if parts[1].ThoughtSignature != PlaceholderThoughtSignature {
		t.Fatalf("first functionCall needs the placeholder: %q", parts[1].ThoughtSignature)
	}
	if parts[2].ThoughtSignature != "" {
		t.Fatalf("placeholder sig not stripped: %q", parts[2].ThoughtSignature)
	}
	nested := out.Contents[1].Parts[0].FunctionResponse.Parts
	if nested[0].ThoughtSignature != "" || nested[1].ThoughtSignature != realSig {
		t.Fatalf("nested FunctionResponse parts sanitized incorrectly: %+v", nested)
	}
	// JSON Schema stays in parametersJsonSchema, normalized.
	if len(out.Tools) != 1 || len(out.Tools[0].FunctionDeclarations) != 1 {
		t.Fatalf("unexpected tools: %+v", out.Tools)
	}
	decl := out.Tools[0].FunctionDeclarations[0]
	if decl.Parameters != nil {
		t.Fatal("expected no Parameters")
	}
	if decl.ParametersJsonSchema["type"] != "object" {
		t.Fatalf("expected normalized type=object, got %v", decl.ParametersJsonSchema["type"])
	}
	// MaxOutputTokens clamped to model MaxTokens.
	if out.GenerationConfig.MaxOutputTokens != 16384 {
		t.Fatalf("MaxOutputTokens = %d, want 16384", out.GenerationConfig.MaxOutputTokens)
	}
	// StopSequences merged, deduplicated, empty filtered, whitespace preserved.
	wantStops := []string{"STOP", "\n", "DUP", "MODEL_STOP"}
	if got := strings.Join(out.GenerationConfig.StopSequences, "|"); got != strings.Join(wantStops, "|") {
		t.Fatalf("StopSequences = %v, want %v", out.GenerationConfig.StopSequences, wantStops)
	}
	// ThinkingConfig uses thinkingLevel with thinkingBudget cleared.
	tc := out.GenerationConfig.ThinkingConfig
	if tc == nil || !tc.IncludeThoughts || tc.ThinkingLevel != "xhigh" || tc.ThinkingBudget != 0 {
		t.Fatalf("unexpected ThinkingConfig: %+v", tc)
	}

	// Mutating out must not mutate caller req.
	out.Contents[0].Parts[1].FunctionCall.Args["q"] = "mutated"
	out.ToolConfig.FunctionCallingConfig.AllowedFunctionNames[0] = "mutated"
	*out.GenerationConfig.Temperature = 0.1
	if req.Contents[0].Parts[1].FunctionCall.Args["q"] != "go" {
		t.Fatal("caller FunctionCall.Args was mutated")
	}
	if req.ToolConfig.FunctionCallingConfig.AllowedFunctionNames[0] != "lookup" {
		t.Fatal("caller ToolConfig was mutated")
	}
	if *req.GenerationConfig.Temperature != 0.7 {
		t.Fatal("caller Temperature was mutated")
	}
}

func TestGeminiToGeminiNativeToolsDisabledAndNone(t *testing.T) {
	req := &GeminiRequest{
		Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hi"}}}},
		Tools:    []GeminiTool{{FunctionDeclarations: []GeminiFunctionDeclaration{{Name: "fn"}}}},
		ToolConfig: &GeminiToolConfig{
			FunctionCallingConfig: &GeminiFunctionCallingConfig{Mode: "NONE"},
		},
	}
	out, err := GeminiToGeminiNative(req, TranslateOptions{Model: config.ModelConfig{ID: "m", SupportsTools: true}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out.Tools) != 0 || out.ToolConfig != nil {
		t.Fatalf("expected tools and toolConfig dropped for NONE, got tools=%+v config=%+v", out.Tools, out.ToolConfig)
	}
	req.ToolConfig.FunctionCallingConfig.Mode = "AUTO"
	out, err = GeminiToGeminiNative(req, TranslateOptions{Model: config.ModelConfig{ID: "m", SupportsTools: false}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out.Tools) != 0 || out.ToolConfig != nil {
		t.Fatalf("expected tools and toolConfig dropped when SupportsTools=false, got tools=%+v config=%+v", out.Tools, out.ToolConfig)
	}
}

func TestGeminiToGeminiNativeThinkingModes(t *testing.T) {
	baseReq := &GeminiRequest{
		Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hi"}}}},
		GenerationConfig: &GeminiGenConfig{
			ThinkingConfig: &GeminiThinkingConfig{ThinkingLevel: "medium", ThinkingBudget: 4096},
		},
	}
	cases := []struct {
		name       string
		model      config.ModelConfig
		override   string
		wantNil    bool
		wantLevel  string
		wantBudget int
	}{
		{
			name:    "reasoning false omits",
			model:   config.ModelConfig{ID: "m", Reasoning: false, Thinking: config.ThinkingConfig{Mode: "gemini-level", DefaultLevel: "high"}},
			wantNil: true,
		},
		{
			name:    "mode off omits",
			model:   config.ModelConfig{ID: "m", Reasoning: true, Thinking: config.ThinkingConfig{Mode: "off", DefaultLevel: "high"}},
			wantNil: true,
		},
		{
			name:      "gemini-level uses incoming level and clears budget",
			model:     config.ModelConfig{ID: "m", Reasoning: true, Thinking: config.ThinkingConfig{Mode: "gemini-level", DefaultLevel: "high"}},
			wantLevel: "medium",
		},
		{
			name:      "anthropic-adaptive on gemini-native maps to thinkingLevel",
			model:     config.ModelConfig{ID: "gemini-helium", Reasoning: true, Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "low"}},
			override:  "minimal",
			wantLevel: "minimal",
		},
		{
			name:      "xhigh clamps when not supported",
			model:     config.ModelConfig{ID: "m", Reasoning: true, Thinking: config.ThinkingConfig{Mode: "gemini-level", Efforts: []string{"low", "medium", "high"}, DefaultLevel: "medium"}},
			override:  "xhigh",
			wantLevel: "high",
		},
		{
			name:       "enabled uses incoming budget and clears level",
			model:      config.ModelConfig{ID: "m", Reasoning: true, Thinking: config.ThinkingConfig{Mode: "enabled", BudgetTokens: 8192}},
			wantBudget: 4096,
		},
		{
			name:       "enabled with EffortOverride ignores incoming budget and uses override",
			model:      config.ModelConfig{ID: "m", Reasoning: true, Thinking: config.ThinkingConfig{Mode: "enabled"}},
			override:   "low",
			wantBudget: 2048,
		},
		{
			name:     "enabled with off override omits",
			model:    config.ModelConfig{ID: "m", Reasoning: true, Thinking: config.ThinkingConfig{Mode: "enabled", BudgetTokens: 8192}},
			override: "off",
			wantNil:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := GeminiToGeminiNative(baseReq, TranslateOptions{Model: tc.model, EffortOverride: tc.override})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			got := out.GenerationConfig.ThinkingConfig
			if tc.wantNil {
				if got != nil {
					t.Fatalf("expected nil ThinkingConfig, got %+v", got)
				}
				return
			}
			if got == nil {
				t.Fatal("expected non-nil ThinkingConfig")
			}
			if !got.IncludeThoughts {
				t.Fatal("expected IncludeThoughts=true")
			}
			if got.ThinkingLevel != tc.wantLevel || got.ThinkingBudget != tc.wantBudget {
				t.Fatalf("ThinkingConfig = %+v, want level=%q budget=%d", got, tc.wantLevel, tc.wantBudget)
			}
			if got.ThinkingLevel != "" && got.ThinkingBudget != 0 {
				t.Fatalf("must not set both thinkingLevel and thinkingBudget: %+v", got)
			}
		})
	}

	// enabled with only DefaultLevel (and no incoming budget) falls back to effortToBudget.
	noBudgetReq := &GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hi"}}}}}
	outFallback, err := GeminiToGeminiNative(noBudgetReq, TranslateOptions{
		Model: config.ModelConfig{ID: "m", Reasoning: true, Thinking: config.ThinkingConfig{Mode: "enabled", DefaultLevel: "medium"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tc := outFallback.GenerationConfig.ThinkingConfig; tc == nil || !tc.IncludeThoughts || tc.ThinkingBudget != 8192 || tc.ThinkingLevel != "" {
		t.Fatalf("expected budget=8192 from DefaultLevel=medium, got %+v", tc)
	}
}

func TestGeminiLevelDegradesOnSiblingTranslatorsAndStopSequencesParity(t *testing.T) {
	req := &GeminiRequest{
		Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hi"}}}},
		GenerationConfig: &GeminiGenConfig{
			StopSequences: []string{"END", ""},
		},
	}
	model := config.ModelConfig{
		ID:            "test-model",
		Reasoning:     true,
		MaxTokens:     4096,
		DefaultMaxOut: 4096,
		StopSequences: []string{"END", "HALT", ""},
		Thinking: config.ThinkingConfig{
			Mode:         "gemini-level",
			Efforts:      []string{"low", "medium", "high"},
			DefaultLevel: "medium",
		},
	}
	opts := TranslateOptions{Model: model}

	aReq, err := GeminiToAnthropic(req, opts)
	if err != nil {
		t.Fatalf("GeminiToAnthropic err: %v", err)
	}
	if aReq.Thinking == nil || aReq.Thinking.Type != "adaptive" || aReq.OutputConfig == nil || aReq.OutputConfig.Effort != "medium" {
		t.Fatalf("Anthropic gemini-level thinking=%+v outputConfig=%+v", aReq.Thinking, aReq.OutputConfig)
	}
	if got := strings.Join(aReq.StopSequences, ","); got != "END,HALT" {
		t.Fatalf("Anthropic StopSequences = %v, want [END HALT]", aReq.StopSequences)
	}

	oReq, err := GeminiToOpenAI(req, opts)
	if err != nil {
		t.Fatalf("GeminiToOpenAI err: %v", err)
	}
	if oReq.ReasoningEffort != "medium" {
		t.Fatalf("OpenAI ReasoningEffort = %q, want medium", oReq.ReasoningEffort)
	}
	if got := strings.Join(oReq.Stop, ","); got != "END,HALT" {
		t.Fatalf("OpenAI Stop = %v, want [END HALT]", oReq.Stop)
	}

	rReq, err := GeminiToResponses(req, ResponsesOptions{TranslateOptions: opts, OfficialOpenAI: true})
	if err != nil {
		t.Fatalf("GeminiToResponses err: %v", err)
	}
	if rReq.Reasoning == nil || rReq.Reasoning.Effort != "medium" {
		t.Fatalf("Responses Reasoning = %+v, want medium", rReq.Reasoning)
	}
	rawResp, _ := json.Marshal(rReq)
	if strings.Contains(string(rawResp), `"stop"`) || strings.Contains(string(rawResp), `"stop_sequences"`) {
		t.Fatalf("Responses payload must not contain stop sequences: %s", rawResp)
	}
}

func TestGeminiNativeUnaryToGemini(t *testing.T) {
	sig := base64.StdEncoding.EncodeToString([]byte("native-sig"))
	raw := []byte(`{
		"responseId": "resp_123",
		"candidates": [{
			"index": 0,
			"finishReason": "STOP",
			"content": {
				"role": "model",
				"parts": [
					{"text": "plan", "thought": true, "thoughtSignature": "` + sig + `"},
					{"text": "done"}
				]
			}
		}],
		"usageMetadata": {
			"promptTokenCount": 120,
			"candidatesTokenCount": 45,
			"thoughtsTokenCount": 15,
			"cachedContentTokenCount": 20,
			"totalTokenCount": 165
		}
	}`)
	resp, usage, err := GeminiNativeUnaryToGemini(raw, "gn/gemini-helium-high")
	if err != nil {
		t.Fatalf("GeminiNativeUnaryToGemini failed: %v", err)
	}
	if resp.ModelVersion != "gn/gemini-helium-high" {
		t.Fatalf("ModelVersion = %q", resp.ModelVersion)
	}
	if resp.Candidates[0].Content.Parts[0].ThoughtSignature != sig || !resp.Candidates[0].Content.Parts[0].Thought {
		t.Fatalf("thought/signature not preserved: %+v", resp.Candidates[0].Content.Parts[0])
	}
	if usage.InputTokens != 100 || usage.CacheReadTokens != 20 || usage.OutputTokens != 60 || usage.ThoughtTokens != 15 || usage.StopReason != "STOP" || usage.ResponseID != "resp_123" {
		t.Fatalf("unexpected usage: %+v", usage)
	}

	// Upstream error JSON (single object and array)
	if _, _, err := GeminiNativeUnaryToGemini([]byte(`{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad"}}`), "m"); err == nil || !strings.Contains(err.Error(), "INVALID_ARGUMENT") {
		t.Fatalf("expected INVALID_ARGUMENT error, got %v", err)
	}
	if _, _, err := GeminiNativeUnaryToGemini([]byte(`[{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota"}}]`), "m"); err == nil || !strings.Contains(err.Error(), "RESOURCE_EXHAUSTED") {
		t.Fatalf("expected RESOURCE_EXHAUSTED error, got %v", err)
	}
	if _, _, err := GeminiNativeUnaryToGemini(nil, "m"); err == nil {
		t.Fatal("expected error for empty unary response")
	}
}

func TestStreamGeminiNativeToGemini(t *testing.T) {
	sig := base64.StdEncoding.EncodeToString([]byte("stream-native-sig"))
	sse := strings.Join([]string{
		`data: {"responseId":"r1","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hmm","thought":true,"thoughtSignature":"` + sig + `"}]}}]}`,
		``,
		`data: {"responseId":"r1","candidates":[{"index":0,"finishReason":"STOP","content":{"role":"model","parts":[{"text":"hello"}]}}],"usageMetadata":{"promptTokenCount":50,"candidatesTokenCount":10,"thoughtsTokenCount":4,"cachedContentTokenCount":10}}`,
		``,
	}, "\n")

	var out bytes.Buffer
	usage, err := StreamGeminiNativeToGemini(strings.NewReader(sse), &out, nil, "gn/gemini")
	if err != nil {
		t.Fatalf("StreamGeminiNativeToGemini failed: %v", err)
	}
	if usage.InputTokens != 40 || usage.CacheReadTokens != 10 || usage.OutputTokens != 14 || usage.ThoughtTokens != 4 || usage.StopReason != "STOP" {
		t.Fatalf("unexpected usage: %+v", usage)
	}
	if !strings.Contains(out.String(), `"thought":true`) || !strings.Contains(out.String(), sig) || !strings.Contains(out.String(), `"finishReason":"STOP"`) {
		t.Fatalf("stream output missing expected fields: %s", out.String())
	}

	// Mid-stream error JSON
	errSSE := `data: {"error":{"code":500,"status":"INTERNAL","message":"boom"}}` + "\n"
	if _, err := StreamGeminiNativeToGemini(strings.NewReader(errSSE), &bytes.Buffer{}, nil, "gn/gemini"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected error for mid-stream error JSON, got %v", err)
	}
	// Empty stream error
	if _, err := StreamGeminiNativeToGemini(strings.NewReader(""), &bytes.Buffer{}, nil, "gn/gemini"); err == nil {
		t.Fatal("expected error for empty SSE stream")
	}
	// Malformed stream error
	if _, err := StreamGeminiNativeToGemini(strings.NewReader("data: {not-json}\n"), &bytes.Buffer{}, nil, "gn/gemini"); err == nil {
		t.Fatal("expected error for malformed SSE stream")
	}
	// Empty JSON object and null chunks must not be treated as valid events
	if _, err := StreamGeminiNativeToGemini(strings.NewReader("data: {}\n"), &bytes.Buffer{}, nil, "gn/gemini"); err == nil || !strings.Contains(err.Error(), "malformed") {
		t.Fatalf("expected malformed error for {} SSE chunk, got %v", err)
	}
	if _, err := StreamGeminiNativeToGemini(strings.NewReader("data: null\n"), &bytes.Buffer{}, nil, "gn/gemini"); err == nil || !strings.Contains(err.Error(), "malformed") {
		t.Fatalf("expected malformed error for null SSE chunk, got %v", err)
	}
	// Non-SSE HTTP 200 JSON error body should surface the upstream error message
	nonSSEErr := `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota exceeded"}}`
	if _, err := StreamGeminiNativeToGemini(strings.NewReader(nonSSEErr), &bytes.Buffer{}, nil, "gn/gemini"); err == nil || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("expected upstream error message for non-SSE JSON error body, got %v", err)
	}
}
