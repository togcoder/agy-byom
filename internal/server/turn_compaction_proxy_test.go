package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/telemetry"
)

func TestResponsesInputBudgetCompactsBeforeFirstCall(t *testing.T) {
	t.Setenv("AGY_BYOM_INPUT_TOKEN_BUDGET", "70000")

	var mu sync.Mutex
	gotInput, gotTools := 0, 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		_ = json.Unmarshal(raw, &payload)

		input, _ := payload["input"].([]any)
		tools, _ := payload["tools"].([]any)
		mu.Lock()
		gotInput, gotTools = len(input), len(tools)
		mu.Unlock()

		if len(input) == 0 {
			t.Error("compacted upstream call had no input")
		} else {
			first, _ := input[0].(map[string]any)
			if !strings.Contains(fmt.Sprint(first["content"]), "agy-byom compacted history") {
				t.Errorf("first upstream item lacks the compaction marker: %#v", first)
			}
		}
		if len(tools) == 0 {
			t.Error("proactive compaction dropped tool declarations")
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_budget_1","model":"gpt-6.1-sol","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`)
	}))
	defer upstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID:       "xingchi-budget-test",
		Name:     "Xingchi Budget Test",
		Enabled:  true,
		API:      "openai-responses",
		BaseURL:  upstream.URL + "/v1",
		AuthType: "bearer",
		APIKey:   config.NewSecret("sk-budget-test"),
		Models: []config.ModelConfig{{
			ID: "gpt-6.1-sol", Alias: "gpt-6.1-sol", Name: "GPT-6.1 Sol",
			Enabled: true, Inputs: []string{"text"}, SupportsTools: true,
			ContextWindow: 400000, MaxTokens: 16384, DefaultMaxOut: 16384,
		}},
	}}
	cfg.Routing.FallbackEnabled = false
	cfg.Routing.BackgroundGuard = false
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	bulk := strings.Repeat("x", 8000)
	contents := make([]map[string]any, 0, 41)
	for i := 0; i < 20; i++ {
		contents = append(contents,
			map[string]any{"role": "user", "parts": []map[string]any{{"text": bulk + " question"}}},
			map[string]any{"role": "model", "parts": []map[string]any{{"text": bulk + " answer"}}},
		)
	}
	contents = append(contents, map[string]any{"role": "user", "parts": []map[string]any{{"text": "latest question"}}})

	body, _ := json.Marshal(map[string]any{
		"sessionId": "input-budget-integration",
		"contents":  contents,
		"tools": []map[string]any{{
			"functionDeclarations": []map[string]any{{
				"name":        "run_command",
				"description": "Run a command",
				"parameters":  map[string]any{"type": "OBJECT", "properties": map[string]any{"CommandLine": map[string]any{"type": "STRING"}}},
			}},
		}},
		"toolConfig": map[string]any{"functionCallingConfig": map[string]any{"mode": "AUTO"}},
	})
	res, err := http.Post(ts.URL+"/v1beta/models/gpt-6.1-sol:generateContent", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("proxy post: %v", err)
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after proactive compaction, got %d: %s", res.StatusCode, string(resBody))
	}

	mu.Lock()
	inputLen, toolLen := gotInput, gotTools
	mu.Unlock()
	if inputLen >= len(contents) {
		t.Fatalf("upstream input was not compacted: %d items for %d contents", inputLen, len(contents))
	}
	if toolLen == 0 {
		t.Fatal("upstream request carried no tools")
	}
}

func TestResponsesTurnLimitTriggersTransparentCompaction(t *testing.T) {
	var mu sync.Mutex
	calls := 0

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		_ = json.Unmarshal(raw, &payload)

		input, _ := payload["input"].([]any)
		assistants := 0
		for _, item := range input {
			m, _ := item.(map[string]any)
			if m["role"] == "assistant" {
				assistants++
			}
		}

		mu.Lock()
		calls++
		call := calls
		mu.Unlock()

		if call == 1 {
			if assistants != 120 {
				t.Errorf("first upstream call carried %d assistant messages, want 120", assistants)
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"session_turn_limit_exceeded","message":"This conversation has reached 100 model turns. Run /compact to continue with a summarized context, or /new to start a new session."}}`)
			return
		}

		if assistants > 95 {
			t.Errorf("compacted upstream call still carried %d assistant messages", assistants)
		}
		if len(input) == 0 {
			t.Error("compacted upstream call had no input")
		} else {
			first, _ := input[0].(map[string]any)
			if !strings.Contains(fmt.Sprint(first["content"]), "agy-byom compacted history") {
				t.Errorf("first compacted input item does not contain the history marker: %#v", first)
			}
			last, _ := input[len(input)-1].(map[string]any)
			if !strings.Contains(fmt.Sprint(last["content"]), "latest question") {
				t.Errorf("latest turn was not preserved: %#v", last)
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_compact_1","model":"gpt-6.1-sol","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`)
	}))
	defer upstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID:       "xingchi-test",
		Name:     "Xingchi Test",
		Enabled:  true,
		API:      "openai-responses",
		BaseURL:  upstream.URL + "/v1",
		AuthType: "bearer",
		APIKey:   config.NewSecret("sk-turn-test"),
		Models: []config.ModelConfig{{
			ID: "gpt-6.1-sol", Alias: "gpt-6.1-sol", Name: "GPT-6.1 Sol",
			Enabled: true, Inputs: []string{"text"}, SupportsTools: true,
			ContextWindow: 400000, MaxTokens: 16384, DefaultMaxOut: 16384,
		}},
	}}
	cfg.Routing.FallbackEnabled = false
	cfg.Routing.BackgroundGuard = false
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	contents := make([]map[string]any, 0, 241)
	for i := 1; i <= 120; i++ {
		contents = append(contents,
			map[string]any{"role": "user", "parts": []map[string]any{{"text": "question"}}},
			map[string]any{"role": "model", "parts": []map[string]any{{"text": "answer"}}},
		)
	}
	contents = append(contents, map[string]any{"role": "user", "parts": []map[string]any{{"text": "latest question"}}})

	body, _ := json.Marshal(map[string]any{
		"sessionId": "turn-limit-integration",
		"contents":  contents,
	})
	res, err := http.Post(ts.URL+"/v1beta/models/gpt-6.1-sol:generateContent", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("proxy post: %v", err)
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after transparent compaction, got %d: %s", res.StatusCode, string(resBody))
	}

	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 2 {
		t.Fatalf("upstream calls = %d, want 2 (original + compacted retry)", gotCalls)
	}
}
