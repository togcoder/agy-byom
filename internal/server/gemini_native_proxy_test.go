package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/telemetry"
)

func newGeminiNativeTestServer(t *testing.T, cfg config.Config) *Server {
	t.Helper()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	return New(store, telemetry.NewStore(filepath.Join(dir, "data")))
}

func TestBuildGeminiNativeURL(t *testing.T) {
	cases := []struct {
		base    string
		model   string
		stream  bool
		want    string
		wantErr bool
	}{
		{
			base:   "https://generativelanguage.googleapis.com/v1beta",
			model:  "gemini-2.5-pro",
			stream: false,
			want:   "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-pro:generateContent",
		},
		{
			base:   "https://host.example/v1beta/",
			model:  "antigravity/gemini-helium-high",
			stream: true,
			want:   "https://host.example/v1beta/models/antigravity/gemini-helium-high:streamGenerateContent?alt=sse",
		},
		{
			base:   "https://host.example",
			model:  "gemini model/v1?x",
			stream: false,
			want:   "https://host.example/v1beta/models/gemini%20model/v1%3Fx:generateContent",
		},
		{
			base:    "https://host.example/v1beta",
			model:   "antigravity/../secret",
			stream:  false,
			wantErr: true,
		},
		{
			base:    "https://host.example/v1beta",
			model:   "",
			stream:  false,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		got, err := buildGeminiNativeURL(tc.base, tc.model, tc.stream)
		if tc.wantErr {
			if err == nil {
				t.Errorf("buildGeminiNativeURL(%q, %q) expected error, got %q", tc.base, tc.model, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("buildGeminiNativeURL(%q, %q) unexpected error: %v", tc.base, tc.model, err)
			continue
		}
		if got != tc.want {
			t.Errorf("buildGeminiNativeURL(%q, %q, %v) = %q, want %q", tc.base, tc.model, tc.stream, got, tc.want)
		}
	}
}

func TestGeminiNativeProxyAuthAndUnary(t *testing.T) {
	realSig := base64.StdEncoding.EncodeToString([]byte("real-gemini-sig"))

	for _, tc := range []struct {
		name       string
		authType   string
		apiKey     string
		wantGoog   string
		wantBearer string
		wantNoAuth bool
		customHdrs map[string]string
	}{
		{
			name:       "apiKey uses x-goog-api-key",
			authType:   "apiKey",
			apiKey:     "gem-secret",
			wantGoog:   "gem-secret",
			customHdrs: map[string]string{"X-Custom-Test": "yes", "x-goog-api-key": "should-not-override-apikey"},
		},
		{
			name:       "bearer uses Authorization",
			authType:   "bearer",
			apiKey:     "tok-secret",
			wantBearer: "Bearer tok-secret",
			customHdrs: map[string]string{"X-Custom-Test": "yes"},
		},
		{
			name:       "none sends no auth header",
			authType:   "none",
			apiKey:     "ignored-secret",
			wantNoAuth: true,
			customHdrs: map[string]string{"X-Custom-Test": "yes"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath, gotGoog, gotAuth, gotCustom, gotAPIKey string
			var gotReq protocol.GeminiRequest
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.RequestURI()
				gotGoog = r.Header.Get("x-goog-api-key")
				gotAuth = r.Header.Get("Authorization")
				gotAPIKey = r.Header.Get("x-api-key")
				gotCustom = r.Header.Get("X-Custom-Test")
				body, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(body, &gotReq)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"responseId":"r1","candidates":[{"index":0,"finishReason":"STOP","content":{"role":"model","parts":[{"text":"ok","thoughtSignature":"`+realSig+`"}]}}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":5,"thoughtsTokenCount":2,"cachedContentTokenCount":4}}`)
			}))
			defer upstream.Close()

			cfg := config.DefaultConfig()
			cfg.Server.AllowInsecureLAN = true
			cfg.Providers = []config.ProviderConfig{{
				ID:            "gn",
				Name:          "Gemini Native",
				Enabled:       true,
				API:           "gemini-native",
				BaseURL:       upstream.URL,
				AuthType:      tc.authType,
				APIKey:        config.NewSecret(tc.apiKey),
				CustomHeaders: tc.customHdrs,
				Models: []config.ModelConfig{{
					ID:            "antigravity/gemini-helium-high",
					Alias:         "gemini-helium-high",
					Name:          "Gemini Helium High",
					Enabled:       true,
					Reasoning:     true,
					SupportsTools: true,
					ContextWindow: 200000,
					MaxTokens:     16384,
					DefaultMaxOut: 8192,
					Thinking: config.ThinkingConfig{
						Mode:         "gemini-level",
						Efforts:      []string{"minimal", "low", "medium", "high", "xhigh"},
						DefaultLevel: "high",
					},
				}},
			}}
			cfg.Routing.DefaultModel = "gn/antigravity/gemini-helium-high"

			srv := newGeminiNativeTestServer(t, cfg)
			payload := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
			req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-helium-high:generateContent", strings.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if gotPath != "/v1beta/models/antigravity/gemini-helium-high:generateContent" {
				t.Fatalf("upstream path = %q", gotPath)
			}
			if tc.wantNoAuth && (gotGoog != "" || gotAuth != "" || gotAPIKey != "") {
				t.Fatalf("expected no auth headers for auth=none, got x-goog-api-key=%q Authorization=%q x-api-key=%q", gotGoog, gotAuth, gotAPIKey)
			}
			if tc.wantGoog != "" && gotGoog != tc.wantGoog {
				t.Fatalf("x-goog-api-key = %q, want %q", gotGoog, tc.wantGoog)
			}
			if tc.wantBearer != "" && gotAuth != tc.wantBearer {
				t.Fatalf("Authorization = %q, want %q", gotAuth, tc.wantBearer)
			}
			if gotAPIKey != "" {
				t.Fatalf("unexpected x-api-key header %q", gotAPIKey)
			}
			if gotCustom != "yes" {
				t.Fatalf("X-Custom-Test = %q, want yes", gotCustom)
			}
			if gotReq.GenerationConfig == nil || gotReq.GenerationConfig.ThinkingConfig == nil || gotReq.GenerationConfig.ThinkingConfig.ThinkingLevel != "high" {
				t.Fatalf("unexpected upstream thinkingConfig: %+v", gotReq.GenerationConfig)
			}
			if !strings.Contains(rec.Body.String(), realSig) {
				t.Fatalf("response missing native thoughtSignature: %s", rec.Body.String())
			}
		})
	}
}

func TestGeminiNativeProxyStreamSSEAndFallback(t *testing.T) {
	realSig := base64.StdEncoding.EncodeToString([]byte("stream-sig"))
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// Empty SSE stream before first chunk should trigger fallback.
		w.WriteHeader(http.StatusOK)
	}))
	defer failing.Close()

	okUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("alt") != "sse" {
			http.Error(w, "missing alt=sse", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"responseId\":\"s1\",\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"think\",\"thought\":true,\"thoughtSignature\":\""+realSig+"\"}]}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"responseId\":\"s1\",\"candidates\":[{\"index\":0,\"finishReason\":\"STOP\",\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"answer\"}]}}],\"usageMetadata\":{\"promptTokenCount\":30,\"candidatesTokenCount\":7,\"thoughtsTokenCount\":3,\"cachedContentTokenCount\":5}}\n\n")
	}))
	defer okUpstream.Close()

	cfg := config.DefaultConfig()
	cfg.Server.AllowInsecureLAN = true
	cfg.Guardrails.MaxRetries = 0
	cfg.Routing.FallbackEnabled = true
	cfg.Routing.FallbackOrder = []string{"p1/m1", "p2/m2"}
	cfg.Providers = []config.ProviderConfig{
		{
			ID: "p1", Name: "P1", Enabled: true, API: "gemini-native", BaseURL: failing.URL, AuthType: "none",
			Models: []config.ModelConfig{{ID: "m1", Alias: "m1", Name: "M1", Enabled: true, ContextWindow: 100000, MaxTokens: 8192, DefaultMaxOut: 4096}},
		},
		{
			ID: "p2", Name: "P2", Enabled: true, API: "gemini-native", BaseURL: okUpstream.URL, AuthType: "none",
			Models: []config.ModelConfig{{ID: "m2", Alias: "m2", Name: "M2", Enabled: true, ContextWindow: 100000, MaxTokens: 8192, DefaultMaxOut: 4096}},
		},
	}

	srv := newGeminiNativeTestServer(t, cfg)
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/m1:streamGenerateContent?alt=sse", bytes.NewBufferString(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-BYOM-Provider") != "p2" {
		t.Fatalf("expected fallback provider p2, got %q", rec.Header().Get("X-BYOM-Provider"))
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"thought":true`) || !strings.Contains(body, realSig) || !strings.Contains(body, `"answer"`) || !strings.Contains(body, `"finishReason":"STOP"`) {
		t.Fatalf("unexpected SSE body: %s", body)
	}

	// Non-SSE streaming client receives a JSON array.
	reqArr := httptest.NewRequest(http.MethodPost, "/v1beta/models/m2:streamGenerateContent", bytes.NewBufferString(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	reqArr.Header.Set("Content-Type", "application/json")
	recArr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recArr, reqArr)
	if recArr.Code != http.StatusOK {
		t.Fatalf("array stream status = %d, body = %s", recArr.Code, recArr.Body.String())
	}
	var chunks []protocol.GeminiResponse
	if err := json.Unmarshal(recArr.Body.Bytes(), &chunks); err != nil {
		t.Fatalf("expected valid JSON array response, got err=%v body=%s", err, recArr.Body.String())
	}
	if len(chunks) != 2 {
		t.Fatalf("expected 2 chunks, got %d", len(chunks))
	}
}

func TestGeminiNativeProxyRecordsBreakerAndTelemetry(t *testing.T) {
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"code":500,"status":"INTERNAL","message":"boom"}}`)
	}))
	defer failSrv.Close()

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"responseId":"ok1","candidates":[{"index":0,"finishReason":"STOP","content":{"role":"model","parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":3,"thoughtsTokenCount":1,"cachedContentTokenCount":2}}`)
	}))
	defer okSrv.Close()

	cfg := config.DefaultConfig()
	cfg.Guardrails.MaxRetries = 0
	cfg.Routing.FallbackEnabled = true
	cfg.Routing.FallbackOrder = []string{"p1/m1", "p2/m2"}
	cfg.Providers = []config.ProviderConfig{
		{
			ID: "p1", Name: "P1", Enabled: true, API: "gemini-native", BaseURL: failSrv.URL, AuthType: "none",
			Models: []config.ModelConfig{{ID: "m1", Alias: "m1", Name: "M1", Enabled: true, ContextWindow: 100000, MaxTokens: 8192, DefaultMaxOut: 4096}},
		},
		{
			ID: "p2", Name: "P2", Enabled: true, API: "gemini-native", BaseURL: okSrv.URL, AuthType: "none",
			Models: []config.ModelConfig{{ID: "m2", Alias: "m2", Name: "M2", Enabled: true, ContextWindow: 100000, MaxTokens: 8192, DefaultMaxOut: 4096}},
		},
	}

	srv := newGeminiNativeTestServer(t, cfg)
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/m1:generateContent", bytes.NewBufferString(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || rec.Header().Get("X-BYOM-Provider") != "p2" {
		t.Fatalf("status=%d provider=%q body=%s", rec.Code, rec.Header().Get("X-BYOM-Provider"), rec.Body.String())
	}
	snaps := srv.guard.Snapshot([]string{"p1", "p2"})
	if len(snaps) != 2 || snaps[0].ConsecutiveFailures < 1 || snaps[1].ConsecutiveFailures != 0 {
		t.Fatalf("unexpected breaker snapshots: %+v", snaps)
	}
	summary := srv.telemetry.Summary(10)
	if summary.TotalRequests < 2 {
		t.Fatalf("expected telemetry for both failed and fallback requests, got %+v", summary)
	}
}

func TestGeminiNativeTestProviderAndTestTools(t *testing.T) {
	var gotPaths []string
	var gotGoog []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		gotGoog = append(gotGoog, r.Header.Get("x-goog-api-key"))
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(body), "ping_check") {
			_, _ = io.WriteString(w, `{"responseId":"tool1","candidates":[{"index":0,"finishReason":"STOP","content":{"role":"model","parts":[{"functionCall":{"id":"fc1","name":"ping_check","args":{"status":"ok"}}}]}}],"usageMetadata":{"promptTokenCount":15,"candidatesTokenCount":6}}`)
			return
		}
		_, _ = io.WriteString(w, `{"responseId":"probe1","candidates":[{"index":0,"finishReason":"STOP","content":{"role":"model","parts":[{"text":"OK"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"cachedContentTokenCount":3}}`)
	}))
	defer upstream.Close()

	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{{
		ID:       "gn",
		Name:     "Gemini Native",
		Enabled:  true,
		API:      "gemini-native",
		BaseURL:  upstream.URL,
		AuthType: "apiKey",
		APIKey:   config.NewSecret("gem-probe-key"),
		Models: []config.ModelConfig{{
			ID:            "gemini-helium-high",
			Alias:         "gemini-helium-high",
			Name:          "Gemini Helium High",
			Enabled:       true,
			Reasoning:     true,
			SupportsTools: true,
			ContextWindow: 200000,
			MaxTokens:     16384,
			DefaultMaxOut: 8192,
			Thinking:      config.ThinkingConfig{Mode: "gemini-level", DefaultLevel: "low"},
		}},
	}}

	srv := newGeminiNativeTestServer(t, cfg)

	// 1. TestProvider
	probeReq := httptest.NewRequest(http.MethodPost, "/api/v1/providers/test", strings.NewReader(`{"providerId":"gn","modelId":"gemini-helium-high"}`))
	probeReq.Header.Set("Content-Type", "application/json")
	probeReq.Host = "127.0.0.1:24180"
	probeRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(probeRec, probeReq)
	if probeRec.Code != http.StatusOK {
		t.Fatalf("probe status = %d body = %s", probeRec.Code, probeRec.Body.String())
	}
	var probeOut map[string]any
	if err := json.Unmarshal(probeRec.Body.Bytes(), &probeOut); err != nil {
		t.Fatalf("decode probe: %v", err)
	}
	if ok, _ := probeOut["ok"].(bool); !ok {
		t.Fatalf("probe failed: %+v", probeOut)
	}
	if probeOut["responseId"] != "probe1" || probeOut["inputTokens"] != float64(10) || probeOut["outputTokens"] != float64(2) {
		t.Fatalf("unexpected probe response: %+v", probeOut)
	}

	// 2. TestTools
	toolReq := httptest.NewRequest(http.MethodPost, "/api/v1/providers/test-tools", strings.NewReader(`{"providerId":"gn","modelId":"gemini-helium-high"}`))
	toolReq.Header.Set("Content-Type", "application/json")
	toolReq.Host = "127.0.0.1:24180"
	toolRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(toolRec, toolReq)
	if toolRec.Code != http.StatusOK {
		t.Fatalf("tool test status = %d body = %s", toolRec.Code, toolRec.Body.String())
	}
	var toolOut map[string]any
	if err := json.Unmarshal(toolRec.Body.Bytes(), &toolOut); err != nil {
		t.Fatalf("decode tool test: %v", err)
	}
	if ok, _ := toolOut["ok"].(bool); !ok || toolOut["toolName"] != "ping_check" {
		t.Fatalf("unexpected tool test response: %+v", toolOut)
	}

	if len(gotPaths) != 2 || gotPaths[0] != "/v1beta/models/gemini-helium-high:generateContent" || gotPaths[1] != "/v1beta/models/gemini-helium-high:generateContent" {
		t.Fatalf("unexpected upstream paths: %v", gotPaths)
	}
	if gotGoog[0] != "gem-probe-key" || gotGoog[1] != "gem-probe-key" {
		t.Fatalf("unexpected x-goog-api-key headers: %v", gotGoog)
	}
}
