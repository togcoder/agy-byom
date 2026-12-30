package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
)

func reviewNativeProvider(id, url, model string) config.ProviderConfig {
	return config.ProviderConfig{
		ID: id, Name: id, Enabled: true, API: "gemini-native", BaseURL: url, AuthType: "none",
		Models: []config.ModelConfig{{ID: model, Alias: model, Name: model, Enabled: true, ContextWindow: 100000, MaxTokens: 8192, DefaultMaxOut: 4096}},
	}
}

func reviewPost(srv *Server, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Host = "127.0.0.1:24180"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestGeminiNativeTruncatedStreamAfterCommitDoesNotFallback(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"partial\"}]}}]}\n\ndata: {\"cand")
	}))
	defer bad.Close()
	var calls atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer other.Close()

	cfg := config.DefaultConfig()
	cfg.Routing.FallbackEnabled = true
	cfg.Routing.FallbackOrder = []string{"p1/m1", "p2/m2"}
	cfg.Providers = []config.ProviderConfig{reviewNativeProvider("p1", bad.URL, "m1"), reviewNativeProvider("p2", other.URL, "m2")}
	srv := newGeminiNativeTestServer(t, cfg)

	rec := reviewPost(srv, "/v1beta/models/m1:streamGenerateContent", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	if calls.Load() != 0 {
		t.Fatalf("fallback ran after commit: %d", calls.Load())
	}
	if json.Valid(rec.Body.Bytes()) {
		t.Fatalf("truncated stream was reported as a complete response: %s", rec.Body.String())
	}
}

func TestGeminiNativeEmbedded400HonorsPayloadCap(t *testing.T) {
	const errBody = `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad parameter"}}`
	for _, stream := range []bool{false, true} {
		var calls atomic.Int32
		cfg := config.DefaultConfig()
		cfg.Guardrails.MaxRetries = 0
		cfg.Routing.FallbackEnabled = true
		cfg.Routing.FallbackOnStatuses = []string{"any"}
		cfg.Providers = nil
		for _, id := range []string{"p1", "p2", "p3"} {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if stream {
					_, _ = io.WriteString(w, "data: "+errBody+"\n\n")
					return
				}
				_, _ = io.WriteString(w, errBody)
			}))
			defer up.Close()
			cfg.Providers = append(cfg.Providers, reviewNativeProvider(id, up.URL, "m-"+id))
			cfg.Routing.FallbackOrder = append(cfg.Routing.FallbackOrder, id+"/m-"+id)
		}
		srv := newGeminiNativeTestServer(t, cfg)
		path := "/v1beta/models/m-p1:generateContent"
		if stream {
			path = "/v1beta/models/m-p1:streamGenerateContent?alt=sse"
		}
		rec := reviewPost(srv, path, `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
		if rec.Code != http.StatusBadRequest || calls.Load() != 2 {
			t.Errorf("stream=%v: status=%d calls=%d body=%s", stream, rec.Code, calls.Load(), rec.Body.String())
		}
	}
}

func TestGeminiNativeProbesRedactEmbeddedError(t *testing.T) {
	const secret = "gem-super-secret-key-123456"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"error":{"code":400,"message":"rejected key `+secret+`"}}`)
	}))
	defer up.Close()
	prov := reviewNativeProvider("gn", up.URL, "m1")
	prov.AuthType = ""
	prov.APIKey = config.NewSecret(secret)
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{prov}
	srv := newGeminiNativeTestServer(t, cfg)

	for _, path := range []string{"/api/v1/providers/test", "/api/v1/providers/test-tools"} {
		body := reviewPost(srv, path, `{"providerId":"gn","modelId":"m1"}`).Body.String()
		if !strings.Contains(body, "rejected key") || strings.Contains(body, secret) {
			t.Errorf("%s: %s", path, body)
		}
	}
}

func TestGeminiNativeProbeKeepsEnabledThinkingMode(t *testing.T) {
	var got protocol.GeminiRequest
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = protocol.GeminiRequest{}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"candidates":[{"finishReason":"STOP"}]}`)
	}))
	defer up.Close()
	prov := reviewNativeProvider("gn", up.URL, "m1")
	prov.Models[0].Reasoning = true
	prov.Models[0].Thinking = config.ThinkingConfig{Mode: "enabled", BudgetTokens: 16000}
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{prov}
	srv := newGeminiNativeTestServer(t, cfg)

	reviewPost(srv, "/api/v1/providers/test", `{"providerId":"gn","modelId":"m1"}`)
	gc := got.GenerationConfig
	if gc == nil || gc.ThinkingConfig == nil || gc.ThinkingConfig.ThinkingLevel != "" {
		t.Fatalf("enabled mode must send a budget, not a level: %+v", gc)
	}
	if b := gc.ThinkingConfig.ThinkingBudget; b <= 0 || b >= gc.MaxOutputTokens {
		t.Fatalf("budget %d must be positive and below maxOutputTokens %d", b, gc.MaxOutputTokens)
	}
}
