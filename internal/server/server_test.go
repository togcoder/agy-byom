package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agy-byom/internal/auth"
	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/telemetry"
)

func isolateServerTestUserEnv(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AGY_BYOM_CONFIG_DIR", filepath.Join(home, ".config", "agy-byom"))
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ZDOTDIR", "")
}

func TestEndToEndGeminiToAnthropicProxyAndUI(t *testing.T) {
	// 1. Spin up mock Anthropic Messages upstream (both unary and SSE)
	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Header.Get("x-api-key") != "sk-secret-unit-test" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req protocol.AnthropicRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_s1\",\"usage\":{\"input_tokens\":50,\"cache_read_input_tokens\":40}}}\n\n")
			_, _ = io.WriteString(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\"}}\n\n")
			_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello from \"}}\n\n")
			_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\""+req.Model+"\"}}\n\n")
			_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":12}}\n\n")
			_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(protocol.AnthropicResponse{
			ID:         "msg_u1",
			Type:       "message",
			Role:       "assistant",
			Model:      req.Model,
			StopReason: "end_turn",
			Content:    []protocol.AnthropicContentBlock{{Type: "text", Text: "Unary reply from " + req.Model}},
			Usage:      protocol.AnthropicUsage{InputTokens: 30, OutputTokens: 10, CacheReadInputTokens: 20},
		})
	}))
	defer mockUpstream.Close()

	// 2. Configure agy-byom server pointing to mock loopback upstream
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{
		{
			ID:       "minimax",
			Name:     "Minimax",
			Enabled:  true,
			API:      "anthropic-messages",
			BaseURL:  mockUpstream.URL,
			AuthType: "apiKey",
			APIKey:   config.NewSecret("sk-secret-unit-test"),
			Models: []config.ModelConfig{{
				ID:            "MiniMax-M3.1-Flash",
				Alias:         "minimax-m3.1-flash",
				Name:          "MiniMax M3.1 Flash",
				Enabled:       true,
				Inputs:        []string{"text"},
				SupportsTools: true,
				ContextWindow: 1000000,
				MaxTokens:     512000,
			}},
		},
		{
			ID:       "qwen",
			Name:     "Qwen",
			Enabled:  true,
			API:      "anthropic-messages",
			BaseURL:  mockUpstream.URL,
			AuthType: "apiKey",
			APIKey:   config.NewSecret("sk-secret-unit-test"),
			Models: []config.ModelConfig{{
				ID:            "qwen4-max",
				Alias:         "qwen4-max",
				Name:          "Qwen 4 Max",
				Enabled:       true,
				Inputs:        []string{"text", "image", "video"},
				SupportsTools: true,
				ContextWindow: 1000000,
				MaxTokens:     393216,
			}},
		},
	}
	config.AutoConfigureSmartRouting(&cfg)
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	tel := telemetry.NewStore(filepath.Join(dir, "data"))
	srv := New(store, tel)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 3. Test SSE streaming request targeting flash -> routes to MiniMax-M3.1-Flash
	reqBody := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
	res, err := http.Post(ts.URL+"/v1beta/models/byom-fast:streamGenerateContent?alt=sse", "application/json", strings.NewReader(reqBody))
	if err != nil {
		t.Fatalf("SSE post: %v", err)
	}
	bodyBytes, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", res.StatusCode, string(bodyBytes))
	}
	if !strings.Contains(string(bodyBytes), "MiniMax-M3.1-Flash") {
		t.Fatalf("expected SSE output to mention MiniMax-M3.1-Flash, got: %s", string(bodyBytes))
	}

	// 4. Test multimodal unary request targeting minimax -> auto-reroutes to qwen4-max
	imgReq := `{"contents":[{"role":"user","parts":[{"text":"describe"},{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}]}]}`
	res2, err := http.Post(ts.URL+"/models/minimax-m3.1-flash:generateContent", "application/json", strings.NewReader(imgReq))
	if err != nil {
		t.Fatalf("unary post: %v", err)
	}
	var gResp protocol.GeminiResponse
	_ = json.NewDecoder(res2.Body).Decode(&gResp)
	res2.Body.Close()
	if res2.Header.Get("X-BYOM-Route") != "multimodal-reroute" || res2.Header.Get("X-BYOM-Model") != "qwen4-max" {
		t.Fatalf("expected multimodal reroute to qwen4-max, got headers route=%s model=%s", res2.Header.Get("X-BYOM-Route"), res2.Header.Get("X-BYOM-Model"))
	}

	// 5. Verify Admin API never leaks raw API keys and blocks cross-origin CSRF
	cfgReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/config", nil)
	cfgRes, err := http.DefaultClient.Do(cfgReq)
	if err != nil {
		t.Fatalf("GET config: %v", err)
	}
	cfgBody, _ := io.ReadAll(cfgRes.Body)
	cfgRes.Body.Close()
	if strings.Contains(string(cfgBody), "sk-secret-unit-test") {
		t.Fatalf("raw API key leaked in /api/v1/config response!")
	}

	evilReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/config", bytes.NewReader([]byte(`{}`)))
	evilReq.Header.Set("Origin", "https://evil.example.com")
	evilRes, err := http.DefaultClient.Do(evilReq)
	if err != nil {
		t.Fatalf("CSRF test: %v", err)
	}
	evilRes.Body.Close()
	if evilRes.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF block, got %d", evilRes.StatusCode)
	}

	// 6. Verify root serves service JSON and the removed web dashboard is gone
	rootRes, err := http.Get(ts.URL + "/")
	if err != nil || rootRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /, got err=%v", err)
	}
	rootBody, _ := io.ReadAll(rootRes.Body)
	rootRes.Body.Close()
	if !strings.Contains(string(rootBody), "agy-byom") {
		t.Fatalf("expected service JSON on /, got %s", rootBody)
	}
	uiRes, err := http.Get(ts.URL + "/ui/")
	if err != nil {
		t.Fatalf("GET /ui/: %v", err)
	}
	uiRes.Body.Close()
	if uiRes.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on removed /ui/, got %d", uiRes.StatusCode)
	}

	// 7. Verify telemetry recorded both requests
	sum := tel.Summary(10)
	if sum.TotalRequests != 2 {
		t.Fatalf("expected 2 recorded requests, got %d", sum.TotalRequests)
	}
}

func TestAdminSecurityHardeningAndTelemetryRedaction(t *testing.T) {
	echoUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect-meta/v1/messages" {
			http.Redirect(w, r, "https://169.254.169.254/latest/meta-data", http.StatusFound)
			return
		}
		http.Error(w, `invalid request echoing SECRET_PROMPT_CANARY_XYZ`, http.StatusBadRequest)
	}))
	defer echoUpstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID:            "mm",
		Name:          "MM",
		Enabled:       true,
		API:           "anthropic-messages",
		BaseURL:       echoUpstream.URL,
		AuthType:      "apiKey",
		APIKey:        config.NewSecret("sk-mm-secret-9999"),
		CustomHeaders: map[string]string{"X-Gateway-Token": "tok-super-secret-header-123"},
		Models: []config.ModelConfig{{
			ID:      "MiniMax-M3.1-Flash",
			Alias:   "minimax-m3.1-flash",
			Enabled: true,
		}},
	}}
	config.AutoConfigureSmartRouting(&cfg)
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	tel := telemetry.NewStore(filepath.Join(dir, "data"))
	srv := New(store, tel)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. DNS rebinding protection: non-loopback Host header rejected
	hostReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/config", nil)
	hostReq.Host = "evil.example.com:24180"
	hostRes, err := http.DefaultClient.Do(hostReq)
	if err != nil {
		t.Fatalf("host check req: %v", err)
	}
	hostRes.Body.Close()
	if hostRes.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback Host, got %d", hostRes.StatusCode)
	}

	// 2. Sec-Fetch-Site: cross-site rejected even without Origin
	sfsReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/overview", nil)
	sfsReq.Header.Set("Sec-Fetch-Site", "cross-site")
	sfsRes, err := http.DefaultClient.Do(sfsReq)
	if err != nil {
		t.Fatalf("sec-fetch-site req: %v", err)
	}
	sfsRes.Body.Close()
	if sfsRes.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for Sec-Fetch-Site cross-site, got %d", sfsRes.StatusCode)
	}

	// 3. GET on destructive/state-changing endpoints rejected (405)
	for _, path := range []string{"/api/v1/metrics/reset", "/api/v1/breaker/reset", "/api/v1/antigravity/sync"} {
		res, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405 on GET %s, got %d", path, res.StatusCode)
		}
	}

	// 4. Non-JSON Content-Type rejected on mutation (415)
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/config", strings.NewReader(`{}`))
	putReq.Header.Set("Content-Type", "text/plain")
	putRes, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatalf("text/plain PUT: %v", err)
	}
	putRes.Body.Close()
	if putRes.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for text/plain PUT, got %d", putRes.StatusCode)
	}

	// 5. CustomHeaders masked in /api/v1/config
	cfgRes, err := http.Get(ts.URL + "/api/v1/config")
	if err != nil {
		t.Fatalf("GET config: %v", err)
	}
	cfgBody, _ := io.ReadAll(cfgRes.Body)
	cfgRes.Body.Close()
	if strings.Contains(string(cfgBody), "tok-super-secret-header-123") {
		t.Fatalf("raw CustomHeaders value leaked in /api/v1/config: %s", string(cfgBody))
	}

	// 6. Upstream 400 prompt echo never reaches persisted telemetry
	proxyRes, err := http.Post(ts.URL+"/v1beta/models/minimax-m3.1-flash:generateContent", "application/json",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"SECRET_PROMPT_CANARY_XYZ"}]}]}`))
	if err != nil {
		t.Fatalf("proxy post: %v", err)
	}
	proxyRes.Body.Close()
	sum := tel.Summary(10)
	if len(sum.RecentRequests) != 1 || strings.Contains(sum.RecentRequests[0].Error, "SECRET_PROMPT_CANARY_XYZ") {
		t.Fatalf("prompt text leaked into telemetry error: %+v", sum.RecentRequests)
	}

	// 7. Outbound redirect SSRF blocked
	cfg.Providers[0].BaseURL = echoUpstream.URL + "/redirect-meta"
	_ = store.Save(cfg)
	redirRes, err := http.Post(ts.URL+"/v1beta/models/minimax-m3.1-flash:generateContent", "application/json",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	if err != nil {
		t.Fatalf("redirect test: %v", err)
	}
	redirBody, _ := io.ReadAll(redirRes.Body)
	redirRes.Body.Close()
	if !strings.Contains(string(redirBody), "blocked unsafe redirect") {
		t.Fatalf("expected blocked unsafe redirect error, got %s", string(redirBody))
	}
}

func TestDiscoverModelsDraftProbeAndSyncSave(t *testing.T) {
	home := t.TempDir()
	isolateServerTestUserEnv(t, home)

	mockAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-draft-123456" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"gpt-4.1","name":"GPT 4.1"},{"id":"o4-mini"}]}`)
		case "/v1/chat/completions":
			_, _ = io.WriteString(w, `{"id":"chatcmpl-1","choices":[{"message":{"role":"assistant","content":"OK"}}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockAPI.Close()

	store, err := config.NewStore(filepath.Join(home, ".config", "agy-byom", "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	tel := telemetry.NewStore(t.TempDir())
	srv := New(store, tel)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Discover models on unsaved draft provider
	discRes, err := http.Post(ts.URL+"/api/v1/providers/models", "application/json", strings.NewReader(`{
		"providerId":"openai-1",
		"baseUrl":"`+mockAPI.URL+`/v1",
		"api":"openai-compatible",
		"auth":"bearer",
		"apiKey":"sk-draft-123456"
	}`))
	if err != nil {
		t.Fatalf("discover POST: %v", err)
	}
	var discOut struct {
		OK     bool `json:"ok"`
		Models []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	}
	_ = json.NewDecoder(discRes.Body).Decode(&discOut)
	discRes.Body.Close()
	if !discOut.OK || len(discOut.Models) != 2 || discOut.Models[0].ID != "gpt-4.1" {
		t.Fatalf("unexpected discover response: %+v", discOut)
	}

	// 2. Discover rejects SSRF metadata host
	ssrfRes, err := http.Post(ts.URL+"/api/v1/providers/models", "application/json", strings.NewReader(`{
		"baseUrl":"http://169.254.169.254/latest",
		"api":"openai-compatible",
		"auth":"none"
	}`))
	if err != nil {
		t.Fatalf("ssrf discover: %v", err)
	}
	ssrfRes.Body.Close()
	if ssrfRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for SSRF metadata discover, got %d", ssrfRes.StatusCode)
	}

	// 3. Probe unsaved draft model directly
	probeRes, err := http.Post(ts.URL+"/api/v1/providers/test", "application/json", strings.NewReader(`{
		"providerId":"openai-1",
		"modelId":"gpt-4.1",
		"baseUrl":"`+mockAPI.URL+`/v1",
		"api":"openai-compatible",
		"auth":"bearer",
		"apiKey":"sk-draft-123456"
	}`))
	if err != nil {
		t.Fatalf("draft probe: %v", err)
	}
	var probeOut struct {
		OK bool `json:"ok"`
	}
	_ = json.NewDecoder(probeRes.Body).Decode(&probeOut)
	probeRes.Body.Close()
	if !probeOut.OK {
		t.Fatalf("expected draft probe OK")
	}

	// 4. PUT /api/v1/config?sync=1 saves vault AND applies Antigravity sync
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{{
		ID:       "openai-1",
		Name:     "OpenAI 1",
		Enabled:  true,
		API:      "openai-compatible",
		BaseURL:  mockAPI.URL + "/v1",
		AuthType: "bearer",
		Models: []config.ModelConfig{{
			ID: "gpt-4.1", Alias: "gpt-4.1", Name: "GPT 4.1", Enabled: true,
			Inputs: []string{"text"}, ContextWindow: 128000, MaxTokens: 16384, SupportsTools: true,
		}},
	}}
	body, _ := json.Marshal(cfg)
	// Inject raw apiKey into JSON (ProviderConfig.MarshalJSON masks it for API responses)
	var bodyMap map[string]any
	_ = json.Unmarshal(body, &bodyMap)
	bodyMap["providers"].([]any)[0].(map[string]any)["apiKey"] = "sk-draft-123456"
	body, _ = json.Marshal(bodyMap)
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/config?sync=1", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	saveRes, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("sync save PUT: %v", err)
	}
	var saveOut struct {
		OK              bool   `json:"ok"`
		Synced          bool   `json:"synced"`
		SettingsChanged bool   `json:"settingsChanged"`
		Error           string `json:"error"`
		SyncError       string `json:"syncError"`
	}
	_ = json.NewDecoder(saveRes.Body).Decode(&saveOut)
	saveRes.Body.Close()
	if !saveOut.OK || !saveOut.Synced || !saveOut.SettingsChanged {
		t.Fatalf("expected ok=true synced=true settingsChanged=true, got %+v", saveOut)
	}
}

func TestTestToolsAndDetectLocalAndResponsesProxy(t *testing.T) {
	mockAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			_, _ = io.WriteString(w, `{"data":[{"id":"isolated-test-model"}]}`)
			return
		}
		if r.URL.Path == "/v1/responses" {
			_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed","output":[{"type":"function_call","call_id":"call_1","name":"ping_check","arguments":"{\"message\":\"ok\"}"}],"usage":{"input_tokens":12,"output_tokens":6}}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer mockAPI.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID:       "openai-resp",
		Name:     "OpenAI Responses",
		Enabled:  true,
		API:      "openai-responses",
		BaseURL:  mockAPI.URL + "/v1",
		AuthType: "bearer",
		APIKey:   config.NewSecret("sk-resp-test"),
		Models: []config.ModelConfig{{
			ID: "gpt-5.4", Alias: "gpt-5.4", Name: "GPT 5.4", Enabled: true, SupportsTools: true,
		}},
	}}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	previousRuntimes := defaultLocalRuntimes
	defaultLocalRuntimes = []config.LocalRuntime{{ID: "test-runtime", Name: "Test", BaseURL: mockAPI.URL + "/v1", API: "openai-compatible"}}
	t.Cleanup(func() { defaultLocalRuntimes = previousRuntimes })

	// 1. Test tools probe on openai-responses provider
	ttRes, err := http.Post(ts.URL+"/api/v1/providers/test-tools", "application/json", strings.NewReader(`{
		"providerId":"openai-resp",
		"modelId":"gpt-5.4"
	}`))
	if err != nil {
		t.Fatalf("test-tools: %v", err)
	}
	var ttOut struct {
		OK         bool   `json:"ok"`
		ToolCalled bool   `json:"toolCalled"`
		ToolName   string `json:"toolName"`
	}
	_ = json.NewDecoder(ttRes.Body).Decode(&ttOut)
	ttRes.Body.Close()
	if !ttOut.OK || !ttOut.ToolCalled || ttOut.ToolName != "ping_check" {
		t.Fatalf("expected tool probe OK with ping_check, got %+v", ttOut)
	}

	// 2. Detect local returns 200 OK JSON
	dlRes, err := http.Get(ts.URL + "/api/v1/providers/detect-local")
	if err != nil {
		t.Fatalf("detect-local: %v", err)
	}
	var detected struct {
		Runtimes []struct {
			Models []string `json:"models"`
		} `json:"runtimes"`
	}
	if err := json.NewDecoder(dlRes.Body).Decode(&detected); err != nil {
		dlRes.Body.Close()
		t.Fatalf("decode detect-local: %v", err)
	}
	dlRes.Body.Close()
	if dlRes.StatusCode != http.StatusOK || len(detected.Runtimes) != 1 || len(detected.Runtimes[0].Models) != 1 || detected.Runtimes[0].Models[0] != "isolated-test-model" {
		t.Fatalf("expected isolated detected runtime, status=%d result=%+v", dlRes.StatusCode, detected)
	}

	// 3. Gemini unary proxy dispatches openai-responses cleanly
	gRes, err := http.Post(ts.URL+"/v1beta/models/gpt-5.4:generateContent", "application/json", strings.NewReader(`{
		"contents":[{"role":"user","parts":[{"text":"Ping"}]}]
	}`))
	if err != nil {
		t.Fatalf("responses proxy: %v", err)
	}
	defer gRes.Body.Close()
	if gRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from responses proxy, got %d", gRes.StatusCode)
	}
}

func TestURLBuildersAndGeminiPathParsing(t *testing.T) {
	// Fireworks-style model IDs containing "models/" must parse intact
	m, act, ok := parseGeminiActionPath("/v1beta/models/accounts/fireworks/models/deepseek-v3:streamGenerateContent")
	if !ok || m != "accounts/fireworks/models/deepseek-v3" || act != "streamGenerateContent" {
		t.Fatalf("parseGeminiActionPath fireworks = (%q, %q, %v)", m, act, ok)
	}
	m, act, ok = parseGeminiActionPath("/models/prefix/v1beta/models/accounts/fireworks/models/deepseek-v3:generateContent")
	if !ok || m != "accounts/fireworks/models/deepseek-v3" || act != "generateContent" {
		t.Fatalf("parseGeminiActionPath prefixed fireworks = (%q, %q, %v)", m, act, ok)
	}

	// Presets with non-/v1 API paths (Google AI Studio /v1beta/openai, Z.ai /api/paas/v4)
	cases := []struct {
		base       string
		wantChat   string
		wantModels string
	}{
		{"https://generativelanguage.googleapis.com/v1beta/openai", "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions", "https://generativelanguage.googleapis.com/v1beta/openai/models"},
		{"https://api.z.ai/api/paas/v4", "https://api.z.ai/api/paas/v4/chat/completions", "https://api.z.ai/api/paas/v4/models"},
		{"https://api.openai.com/v1", "https://api.openai.com/v1/chat/completions", "https://api.openai.com/v1/models"},
		{"https://custom.example.com", "https://custom.example.com/v1/chat/completions", "https://custom.example.com/v1/models"},
	}
	for _, tc := range cases {
		if got := buildOpenAIChatURL(tc.base); got != tc.wantChat {
			t.Fatalf("buildOpenAIChatURL(%q) = %q, want %q", tc.base, got, tc.wantChat)
		}
		if got := buildModelsListURL(tc.base); got != tc.wantModels {
			t.Fatalf("buildModelsListURL(%q) = %q, want %q", tc.base, got, tc.wantModels)
		}
	}
}

func TestSyncEndpointsExposeSettingsChanged(t *testing.T) {
	home := t.TempDir()
	isolateServerTestUserEnv(t, home)

	cliSettingsPath := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	ideSettingsPath := filepath.Join(home, ".config", "Antigravity IDE", "User", "settings.json")
	if err := os.MkdirAll(filepath.Dir(ideSettingsPath), 0o755); err != nil {
		t.Fatalf("mkdir IDE settings dir: %v", err)
	}
	if err := os.WriteFile(ideSettingsPath, []byte(`{"editor.fontSize":14}`), 0o600); err != nil {
		t.Fatalf("write initial IDE settings: %v", err)
	}

	store, err := config.NewStore(filepath.Join(home, ".config", "agy-byom", "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(home, "telemetry")))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	putConfig := func(cfg config.Config, apiKey string, query string) map[string]any {
		t.Helper()
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatalf("marshal cfg: %v", err)
		}
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		if providers, ok := payload["providers"].([]any); ok && len(providers) > 0 && apiKey != "" {
			providers[0].(map[string]any)["apiKey"] = apiKey
		}
		body, _ := json.Marshal(payload)
		req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/config"+query, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("PUT /api/v1/config%s: %v", query, err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(res.Body)
			t.Fatalf("PUT /api/v1/config%s status %d: %s", query, res.StatusCode, b)
		}
		var out map[string]any
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatalf("decode PUT response: %v", err)
		}
		return out
	}

	postSync := func(action string) map[string]any {
		t.Helper()
		payload := `{}`
		if action != "" {
			payload = `{"action":"` + action + `"}`
		}
		res, err := http.Post(ts.URL+"/api/v1/antigravity/sync", "application/json", strings.NewReader(payload))
		if err != nil {
			t.Fatalf("POST /api/v1/antigravity/sync: %v", err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(res.Body)
			t.Fatalf("POST /api/v1/antigravity/sync status %d: %s", res.StatusCode, b)
		}
		var out map[string]any
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatalf("decode sync response: %v", err)
		}
		return out
	}

	assertBoolField := func(obj map[string]any, key string, want bool) {
		t.Helper()
		v, exists := obj[key]
		if !exists {
			t.Fatalf("expected key %q in %v", key, obj)
		}
		b, ok := v.(bool)
		if !ok || b != want {
			t.Fatalf("key %q = %#v, want %v", key, v, want)
		}
	}

	cfg := config.DefaultConfig()
	cfg.Antigravity.SettingsPath = cliSettingsPath
	cfg.Antigravity.IDESettingsPath = ideSettingsPath
	cfg.Providers = []config.ProviderConfig{{
		ID:       "p1",
		Name:     "Provider 1",
		Enabled:  true,
		API:      "openai-compatible",
		BaseURL:  "https://api.example.com/v1",
		AuthType: "bearer",
		Models: []config.ModelConfig{{
			ID:      "model-a",
			Alias:   "model-a",
			Name:    "Model A",
			Enabled: true,
		}},
	}}

	// 1. First PUT /api/v1/config?sync=1 changes files on disk -> settingsChanged=true.
	r1 := putConfig(cfg, "sk-key-1", "?sync=1")
	assertBoolField(r1, "ok", true)
	assertBoolField(r1, "synced", true)
	assertBoolField(r1, "settingsChanged", true)
	if _, ok := r1["config"].(map[string]any); !ok {
		t.Fatalf("expected config field preserved in %v", r1)
	}
	agy1, ok := r1["antigravity"].(map[string]any)
	if !ok {
		t.Fatalf("expected antigravity field in %v", r1)
	}
	assertBoolField(agy1, "inSync", true)
	assertBoolField(agy1, "settingsChanged", true)

	// 2. Idempotent PUT /api/v1/config?sync=1 -> top-level settingsChanged=false, antigravity omits it.
	r2 := putConfig(cfg, "sk-key-1", "?sync=1")
	assertBoolField(r2, "ok", true)
	assertBoolField(r2, "synced", true)
	assertBoolField(r2, "settingsChanged", false)
	agy2 := r2["antigravity"].(map[string]any)
	assertBoolField(agy2, "inSync", true)
	if _, exists := agy2["settingsChanged"]; exists {
		t.Fatalf("expected antigravity.settingsChanged omitted when false, got %v", agy2["settingsChanged"])
	}

	// 3. Updating non-sync fields (API key + guardrails) stays settingsChanged=false.
	cfg.Guardrails.MaxConcurrent = 9
	r3 := putConfig(cfg, "sk-key-rotated", "?sync=1")
	assertBoolField(r3, "ok", true)
	assertBoolField(r3, "synced", true)
	assertBoolField(r3, "settingsChanged", false)

	// 4. Adding/enabling a model via PUT /api/v1/config?sync=1 -> settingsChanged=true.
	cfg.Providers[0].Models = append(cfg.Providers[0].Models, config.ModelConfig{
		ID:      "model-b",
		Alias:   "model-b",
		Name:    "Model B",
		Enabled: true,
	})
	r4 := putConfig(cfg, "sk-key-rotated", "?sync=1")
	assertBoolField(r4, "ok", true)
	assertBoolField(r4, "synced", true)
	assertBoolField(r4, "settingsChanged", true)
	assertBoolField(r4["antigravity"].(map[string]any), "settingsChanged", true)

	// 5. POST /api/v1/antigravity/sync when already synced -> top-level settingsChanged=false.
	s1 := postSync("apply")
	assertBoolField(s1, "ok", true)
	assertBoolField(s1, "settingsChanged", false)
	s1Agy := s1["antigravity"].(map[string]any)
	assertBoolField(s1Agy, "inSync", true)
	if _, exists := s1Agy["settingsChanged"]; exists {
		t.Fatalf("expected antigravity.settingsChanged omitted on idempotent POST sync, got %v", s1Agy["settingsChanged"])
	}

	// 6. POST /api/v1/antigravity/sync remove -> true on first remove, false on repeat.
	sRem1 := postSync("remove")
	assertBoolField(sRem1, "ok", true)
	assertBoolField(sRem1, "settingsChanged", true)
	assertBoolField(sRem1["antigravity"].(map[string]any), "settingsChanged", true)

	sRem2 := postSync("remove")
	assertBoolField(sRem2, "ok", true)
	assertBoolField(sRem2, "settingsChanged", false)

	// 7. POST /api/v1/antigravity/sync apply after remove -> true again.
	sReapply := postSync("apply")
	assertBoolField(sReapply, "ok", true)
	assertBoolField(sReapply, "settingsChanged", true)
	assertBoolField(sReapply["antigravity"].(map[string]any), "settingsChanged", true)

	// 8. PUT /api/v1/config?sync=1 when sync errors preserves synced=false, syncError, settingsChanged=false.
	if err := os.WriteFile(cliSettingsPath, []byte("{not valid json"), 0o600); err != nil {
		t.Fatalf("corrupt CLI settings: %v", err)
	}
	rErr := putConfig(cfg, "sk-key-rotated", "?sync=1")
	assertBoolField(rErr, "ok", true)
	assertBoolField(rErr, "synced", false)
	assertBoolField(rErr, "settingsChanged", false)
	if msg, _ := rErr["syncError"].(string); msg == "" {
		t.Fatalf("expected non-empty syncError, got %v", rErr)
	}
}

func TestHandleTestProviderUsesLowEffortForReasoningModel(t *testing.T) {
	var seenBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&seenBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","model":"gemini-3.8-flash","choices":[{"message":{"role":"assistant","content":"OK"}}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`))
	}))
	defer upstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Server.AllowInsecureLAN = true
	cfg.Providers = []config.ProviderConfig{{
		ID:      "gemini-api",
		Name:    "Google AI Studio",
		Enabled: true,
		API:     "openai-compatible",
		BaseURL: upstream.URL,
		APIKey:  config.NewSecret("sk-gem"),
		Models: []config.ModelConfig{{
			ID:        "gemini-3.8-flash",
			Alias:     "gemini-3.8-flash",
			Enabled:   true,
			Reasoning: true,
		}},
	}}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/api/v1/providers/test", "application/json", strings.NewReader(`{"providerId":"gemini-api","modelId":"gemini-3.8-flash"}`))
	if err != nil {
		t.Fatalf("POST test: %v", err)
	}
	defer resp.Body.Close()
	if seenBody["reasoning_effort"] != "low" {
		t.Fatalf("expected reasoning_effort=low on reasoning model probe, got %#v", seenBody["reasoning_effort"])
	}
}

func TestHandleGeminiProxyDoesNotFallbackNativeModelWithLocalKey(t *testing.T) {
	var providerCalls int
	var nativeCalls int
	nativeUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nativeCalls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"native passthrough"}]}}]}`))
	}))
	defer nativeUpstream.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		providerCalls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"wrong provider"}}]}`))
	}))
	defer upstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID:      "gemini-api",
		Name:    "Google AI Studio",
		Enabled: true,
		API:     "openai-compatible",
		BaseURL: upstream.URL,
		APIKey:  config.NewSecret("sk-byom-test"),
		Models: []config.ModelConfig{{
			ID:      "gemini-3.8-flash",
			Alias:   "gemini-3.8-flash",
			Enabled: true,
		}},
	}}
	cfg.Routing.DefaultModel = "gemini-api/gemini-3.8-flash"
	cfg.Routing.TierMap["pro"] = "gemini-api/gemini-3.8-flash"
	cfg.Routing.TierMap["flash"] = "gemini-api/gemini-3.8-flash"
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
		"research": {Model: "gemini-api/gemini-3.8-flash", Effort: "max"},
	}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.geminiUpstreamURL = nativeUpstream.URL
	for _, model := range []string{"gemini-4-hydrogen", "gemini-4-neon"} {
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/"+model+":generateContent", strings.NewReader(`{"systemInstruction":{"parts":[{"text":"You are a research subagent."}]},"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", "agy-byom-local")
		resp := httptest.NewRecorder()
		srv.Handler().ServeHTTP(resp, req)

		if resp.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for unmapped native model %q, got %d: %s", model, resp.Code, resp.Body.String())
		}
	}
	if providerCalls != 0 {
		t.Fatalf("unmapped native models were sent to BYOM default provider %d times", providerCalls)
	}

	// Configured BYOM models remain routable with the same local credential.
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-3.8-flash:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", "agy-byom-local")
	resp := httptest.NewRecorder()
	srv.Handler().ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("expected configured BYOM model to route, got %d: %s", resp.Code, resp.Body.String())
	}
	if providerCalls != 1 {
		t.Fatalf("expected configured BYOM model to reach provider once, got %d calls", providerCalls)
	}

	// An explicit Google credential must still pass an unmapped native tier name upstream.
	req = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-neon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", "AIzaSyRealGoogleKey123")
	resp = httptest.NewRecorder()
	srv.Handler().ServeHTTP(resp, req)
	if resp.Code != http.StatusOK || nativeCalls != 1 || providerCalls != 1 {
		t.Fatalf("native Neon should pass through without a BYOM call: status=%d nativeCalls=%d providerCalls=%d body=%s", resp.Code, nativeCalls, providerCalls, resp.Body.String())
	}
}

func TestHandleGeminiProxyPassthroughRealGoogleKey(t *testing.T) {
	var upstreamAuthHeader string
	var upstreamKeyHeader string
	googleUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamAuthHeader = r.Header.Get("Authorization")
		upstreamKeyHeader = r.Header.Get("x-goog-api-key")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"native-ok"}]}}]}`))
	}))
	defer googleUpstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	// Even with NO enabled BYOM providers, a real Google API key / OAuth request must pass through.
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.geminiUpstreamURL = googleUpstream.URL
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1beta/models/gemini-4-hydrogen:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", "AIzaSyRealUserGoogleKey123")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST generateContent: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200 passthrough, got %d: %s", resp.StatusCode, raw)
	}
	if upstreamKeyHeader != "AIzaSyRealUserGoogleKey123" || upstreamAuthHeader != "" {
		t.Fatalf("unexpected upstream headers key=%q auth=%q", upstreamKeyHeader, upstreamAuthHeader)
	}
}

func TestHandleGeminiProxyRejectsOversizedBodyWith413(t *testing.T) {
	origLimit := geminiMaxRequestBytes
	geminiMaxRequestBytes = 64
	t.Cleanup(func() { geminiMaxRequestBytes = origLimit })

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	oversized := `{"contents":[{"role":"user","parts":[{"text":"` + strings.Repeat("x", 128) + `"}]}]}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1beta/models/gemini-4-hydrogen:generateContent", strings.NewReader(oversized))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", "AIzaSyRealUserGoogleKey123")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST generateContent: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 413 for oversized request, got %d: %s", resp.StatusCode, raw)
	}
	var body struct {
		Error struct {
			Code   int    `json:"code"`
			Status string `json:"status"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if body.Error.Code != http.StatusRequestEntityTooLarge || body.Error.Status != "INVALID_ARGUMENT" {
		t.Fatalf("unexpected 413 error body: %+v", body.Error)
	}
}

func TestSubagentPassthroughDoesNotInterceptGoogleRequests(t *testing.T) {
	var gotMu sync.Mutex
	var gotURI, gotKey, gotAuth string
	var gotBody []byte
	googleUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotMu.Lock()
		gotURI = r.URL.RequestURI()
		gotKey = r.Header.Get("x-goog-api-key")
		gotAuth = r.Header.Get("Authorization")
		gotBody = body
		gotMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}]}`)
	}))
	defer googleUpstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID: "gemini-api", Name: "Google AI Studio", Enabled: true,
		API: "openai-compatible", BaseURL: googleUpstream.URL,
		APIKey: config.NewSecret("sk-byom-test"),
		Models: []config.ModelConfig{{ID: "gemini-3.8-flash", Alias: "gemini-3.8-flash", Enabled: true}},
	}}
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
		"research": {Model: "gemini-api/gemini-3.8-flash", Effort: "max"},
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.geminiUpstreamURL = googleUpstream.URL

	const sourceBody = `{"systemInstruction":{"parts":[{"text":"You are a research subagent."}]},"contents":[{"role":"user","parts":[{"text":"Inspect this request."}]}],"generationConfig":{"temperature":0.25,"thinkingConfig":{"thinkingLevel":"LOW","thinkingBudget":8192,"includeThoughts":true}},"safetySettings":[{"category":"test","threshold":"keep"}]}`
	tests := []struct {
		name, model, action, effort, body, credential string
		routingEnabled                                bool
	}{
		{name: "Gemini 2.5 Flash max remains byte-for-byte", model: "gemini-2.5-flash", action: "generateContent", effort: "max", body: sourceBody, credential: "x-goog-api-key", routingEnabled: true},
		{name: "Gemini 2.5 Pro medium remains byte-for-byte", model: "gemini-2.5-pro", action: "generateContent", effort: "medium", body: sourceBody, credential: "x-goog-api-key", routingEnabled: true},
		{name: "Gemini 2.5 Pro off remains byte-for-byte", model: "gemini-2.5-pro", action: "generateContent", effort: "off", body: sourceBody, credential: "authorization", routingEnabled: true},
		{name: "countTokens API key remains byte-for-byte", model: "gemini-2.5-flash", action: "countTokens", effort: "max", body: sourceBody, credential: "x-goog-api-key", routingEnabled: true},
		{name: "countTokens bearer remains byte-for-byte", model: "gemini-2.5-pro", action: "countTokens", effort: "medium", body: sourceBody, credential: "authorization", routingEnabled: true},
		{name: "disabled routing remains raw", model: "gemini-2.5-flash", action: "generateContent", effort: "max", body: sourceBody, credential: "x-goog-api-key", routingEnabled: false},
		{name: "invalid JSON remains raw", model: "gemini-2.5-flash", action: "generateContent", effort: "max", body: `{"`, credential: "x-goog-api-key", routingEnabled: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			enabled := tc.routingEnabled
			current := store.Get()
			current.Routing.SubagentRoutingEnabled = &enabled
			current.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
				"research": {Model: "gemini-api/gemini-3.8-flash", Effort: tc.effort},
			}
			if err := store.Save(current); err != nil {
				t.Fatalf("Save: %v", err)
			}
			gotMu.Lock()
			gotURI, gotKey, gotAuth, gotBody = "", "", "", nil
			gotMu.Unlock()
			path := "/v1beta/models/" + tc.model + ":" + tc.action + "?alt=sse&keep=yes"
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			if tc.credential == "authorization" {
				req.Header.Set("Authorization", "Bearer test-oauth-token-fixture")
			} else {
				req.Header.Set("x-goog-api-key", "test-google-api-key-fixture")
			}
			resp := httptest.NewRecorder()
			srv.Handler().ServeHTTP(resp, req)
			if resp.Code != http.StatusOK {
				t.Fatalf("Google passthrough status=%d body=%s", resp.Code, resp.Body.String())
			}
			gotMu.Lock()
			observedURI, observedKey, observedAuth := gotURI, gotKey, gotAuth
			observedBody := append([]byte(nil), gotBody...)
			gotMu.Unlock()
			if observedURI != path || observedKey != map[bool]string{true: "", false: "test-google-api-key-fixture"}[tc.credential == "authorization"] || observedAuth != map[bool]string{true: "Bearer test-oauth-token-fixture", false: ""}[tc.credential == "authorization"] {
				t.Fatalf("Google route/auth changed: uri=%q key=%q auth=%q", observedURI, observedKey, observedAuth)
			}
			if !bytes.Equal(observedBody, []byte(tc.body)) {
				t.Fatalf("passthrough body changed unexpectedly: got=%s want=%s", observedBody, tc.body)
			}

		})
	}
}

func TestSubagentRoutingTelemetryTracksActualChatWireEffort(t *testing.T) {
	var gotMu sync.Mutex
	var gotModels, gotEfforts []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotMu.Lock()
		gotModels = append(gotModels, payload["model"].(string))
		gotEfforts = append(gotEfforts, payload["reasoning_effort"].(string))
		gotMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer upstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	newModel := func(id string) config.ModelConfig {
		return config.ModelConfig{ID: id, Alias: id, Name: id, Enabled: true, Reasoning: true, Inputs: []string{"text"},
			Thinking: config.ThinkingConfig{Mode: "openai", Efforts: []string{"minimal", "low", "medium", "high", "xhigh", "max"}, DefaultLevel: "medium"}}
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID: "mock", Name: "Mock Chat", Enabled: true, API: "openai-compatible", BaseURL: upstream.URL, AuthType: "none",
		Models: []config.ModelConfig{newModel("direct-model"), newModel("routed-model")},
	}}
	cfg.Routing.DefaultModel = "mock/direct-model"
	cfg.Routing.FallbackEnabled = false
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
		"research": {Model: "mock/routed-model", Effort: "max"},
	}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	tel := telemetry.NewStore(filepath.Join(dir, "data"))
	srv := New(store, tel)

	for _, tc := range []struct {
		name            string
		routingEnabled  bool
		backgroundGuard bool
		model           string
		userText        string
		wantModel       string
		wantEffort      string
	}{
		{name: "routed research", routingEnabled: true, model: "direct-model", userText: "Investigate this topic", wantModel: "routed-model", wantEffort: "max"},
		{name: "disabled keeps direct model but tags mode", routingEnabled: false, model: "direct-model", userText: "Investigate this topic", wantModel: "direct-model", wantEffort: "medium"},
		{name: "background guard beats route and suffix", routingEnabled: true, backgroundGuard: true, model: "direct-model@high", userText: "Generate a short title for this conversation", wantModel: "direct-model", wantEffort: "low"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enabled := tc.routingEnabled
			current := store.Get()
			current.Routing.SubagentRoutingEnabled = &enabled
			current.Routing.BackgroundGuard = tc.backgroundGuard
			current.Routing.BackgroundModel = "mock/direct-model"
			current.Routing.BackgroundEffort = "low"
			if err := store.Save(current); err != nil {
				t.Fatalf("Save: %v", err)
			}
			body := `{"systemInstruction":{"parts":[{"text":"You are a research subagent investigating evidence."}]},"contents":[{"role":"user","parts":[{"text":"` + tc.userText + `"}]}]}`
			req := httptest.NewRequest(http.MethodPost, "/v1beta/models/"+tc.model+":generateContent", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("x-goog-api-key", "agy-byom-local")
			resp := httptest.NewRecorder()
			srv.Handler().ServeHTTP(resp, req)
			if resp.Code != http.StatusOK {
				t.Fatalf("proxy status=%d body=%s", resp.Code, resp.Body.String())
			}
			gotMu.Lock()
			idx := len(gotModels) - 1
			gotModel, gotEffort := "", ""
			if idx >= 0 {
				gotModel, gotEffort = gotModels[idx], gotEfforts[idx]
			}
			gotMu.Unlock()
			if idx < 0 || gotModel != tc.wantModel || gotEffort != tc.wantEffort {
				t.Fatalf("wire model/effort = %s/%s, want %s/%s", gotModel, gotEffort, tc.wantModel, tc.wantEffort)
			}
			recent := tel.Summary(10).RecentRequests
			if len(recent) == 0 || recent[0].SubagentMode != "research" || recent[0].Effort != tc.wantEffort {
				t.Fatalf("telemetry does not reflect mode/wire effort: %+v", recent)
			}
			if tc.backgroundGuard && recent[0].RouteReason != "background-guard" {
				t.Fatalf("expected background-guard route reason in recent requests, got %+v", recent[0])
			}
		})
	}
	sum := tel.Summary(10)
	if len(sum.BySubagent) != 1 || sum.BySubagent[0].Mode != "research" || sum.BySubagent[0].Requests != 2 || sum.BySubagent[0].LastModelRef != "mock/direct-model" || sum.BySubagent[0].LastEffort != "medium" {
		t.Fatalf("background-guard polluted BySubagent stats: %+v", sum.BySubagent)
	}
}

func TestSubagentPromptCacheKeysPartitionCanonicalModes(t *testing.T) {
	base := derivePromptCacheKey("p", "m", "")
	research := derivePromptCacheKey("p", "m", "research")
	browser := derivePromptCacheKey("p", "m", "browser")
	if base == research || research == browser {
		t.Fatalf("prompt cache keys should partition by mode: base=%q research=%q browser=%q", base, research, browser)
	}
	if derivePromptCacheKey("p", "m", "self") != derivePromptCacheKey("p", "m", "custom") ||
		derivePromptCacheKey("p", "m", "find_skills") != derivePromptCacheKey("p", "m", "find-skills") {
		t.Fatal("canonical mode aliases should share prompt cache keys")
	}

	gReq := &protocol.GeminiRequest{Contents: []protocol.GeminiContent{{Role: "user", Parts: []protocol.GeminiPart{{Text: "hello"}}}}}
	respReq, err := protocol.GeminiToResponses(gReq, protocol.ResponsesOptions{
		TranslateOptions: protocol.TranslateOptions{Model: config.ModelConfig{ID: "m"}, PromptCache: true, PromptCacheKey: research},
		OfficialOpenAI:   true,
	})
	if err != nil || respReq.PromptCacheKey != research {
		t.Fatalf("Responses payload cache key = %q err=%v, want %q", respReq.PromptCacheKey, err, research)
	}
	codexA := httptest.NewRequest(http.MethodPost, "https://example.test", nil)
	codexB := httptest.NewRequest(http.MethodPost, "https://example.test", nil)
	auth.ApplyCodexHeaders(codexA, "account", research)
	auth.ApplyCodexHeaders(codexB, "account", browser)
	if codexA.Header.Get("session_id") != research || codexB.Header.Get("session_id") != browser || codexA.Header.Get("session_id") == codexB.Header.Get("session_id") {
		t.Fatalf("Codex session IDs do not follow mode-partitioned keys: %q %q", codexA.Header.Get("session_id"), codexB.Header.Get("session_id"))
	}
}
