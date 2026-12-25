package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agy-byom/internal/auth"
	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/router"
	"agy-byom/internal/telemetry"
)

// codexSSE writes a minimal completed Codex SSE stream with the given text.
func codexSSE(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_c1\",\"model\":\"gpt-test\",\"status\":\"in_progress\"}}\n\n")
	fmt.Fprintf(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":%q}\n\n", text)
	fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_c1\",\"model\":\"gpt-test\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":%q}]}],\"usage\":{\"input_tokens\":3,\"output_tokens\":2,\"total_tokens\":5}}}\n\n", text)
	fmt.Fprintf(w, "data: [DONE]\n\n")
}

// newCodexTestServer mirrors newSIWCTestServer but seeds a codex-mode account
// and points the manager's Codex backend at codexBackendURL.
func newCodexTestServer(t *testing.T, issuer *fakeSIWCIssuer, codexBackendURL string) *Server {
	t.Helper()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID: "chatgpt-sub", Name: "ChatGPT Subscription", Enabled: true,
		API: "openai-responses", BaseURL: auth.DefaultCodexBaseURL,
		AuthType: "chatgpt-oauth", AccountID: "chatgpt-codex-t1", Source: "chatgpt",
		Models: []config.ModelConfig{{
			ID: "gpt-test", Alias: "gpt-test", Name: "gpt-test", Enabled: true,
			Inputs: []string{"text"}, SupportsTools: true, Reasoning: true,
			Thinking:      config.ThinkingConfig{DefaultLevel: "medium"},
			ContextWindow: 272000, MaxTokens: 128000,
		}},
	}}
	cfg.Routing.FallbackEnabled = false
	cfg.Guardrails.MaxRetries = 0
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	accountsPath := auth.DefaultChatGPTAccountsPath(filepath.Dir(store.Path()))
	raw, _ := json.MarshalIndent(map[string]any{
		"version": 1,
		"accounts": []map[string]any{{
			"id": "chatgpt-codex-t1", "subject": "codex-user", "clientId": auth.CodexOAuthClientID,
			"authMode": "codex", "chatgptAccountId": "acct_test_1", "planType": "free",
			"status": "connected", "active": true, "sharingEnabled": true,
			"accessToken": "at_cached", "refreshToken": "rt_initial",
			"expiresAt": time.Now().Add(time.Hour).UnixMilli(),
		}},
	}, "", "  ")
	if err := os.WriteFile(accountsPath, raw, 0o600); err != nil {
		t.Fatalf("seed accounts: %v", err)
	}

	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.siwc.SetIssuerForTest(issuer.srv.URL)
	srv.siwc.SetHTTPClientForTest(issuer.srv.Client())
	srv.siwc.SetCodexBaseURLForTest(codexBackendURL)
	srv.siwc.SetCodexCallbackAddrForTest("127.0.0.1:0")
	srv.siwc.SetBrowserOpenerForTestHold()
	return srv
}

func codexTestTarget(srv *Server) router.ResolvedTarget {
	p := srv.store.Get().Providers[0]
	return router.ResolvedTarget{Provider: p, Model: p.Models[0], Ref: p.ID + "/" + p.Models[0].ID, Reason: "direct"}
}

type codexCapture struct {
	mu       sync.Mutex
	payloads []map[string]any
	headers  []http.Header
	paths    []string
}

func (c *codexCapture) record(r *http.Request) map[string]any {
	var payload map[string]any
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	_ = json.Unmarshal(raw, &payload)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.payloads = append(c.payloads, payload)
	c.headers = append(c.headers, r.Header.Clone())
	c.paths = append(c.paths, r.URL.Path)
	return payload
}

// Unary callers must still send stream:true upstream and collect the SSE.
func TestResponsesCodexUnaryOverSSE(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	cap := &codexCapture{}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.record(r)
		codexSSE(w, "pong")
	}))
	defer backend.Close()

	srv := newCodexTestServer(t, issuer, backend.URL)
	gReq := &protocol.GeminiRequest{}
	if err := json.Unmarshal([]byte(siwcTestBody), gReq); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	rec := httptest.NewRecorder()
	status, _, usage, _, _, err := srv.executeResponsesTarget(context.Background(), rec, srv.store.Get(), gReq, codexTestTarget(srv), false, false)
	if err != nil || status != http.StatusOK {
		t.Fatalf("unary codex: status=%d err=%v body=%s", status, err, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "pong") {
		t.Fatalf("missing text: %s", rec.Body.String())
	}
	if usage.OutputTokens != 2 {
		t.Fatalf("usage: %+v", usage)
	}

	cap.mu.Lock()
	defer cap.mu.Unlock()
	if len(cap.payloads) != 1 || cap.paths[0] != "/responses" {
		t.Fatalf("calls: paths=%v", cap.paths)
	}
	p := cap.payloads[0]
	if p["stream"] != true || p["store"] != false {
		t.Fatalf("codex payload must force stream and store=false: %v", p)
	}
	if p["instructions"] == "" || p["instructions"] == nil {
		t.Fatalf("codex payload needs instructions: %v", p)
	}
	if _, has := p["max_output_tokens"]; has {
		t.Fatalf("codex payload must omit max_output_tokens: %v", p)
	}
	input, _ := p["input"].([]any)
	if len(input) == 0 {
		t.Fatalf("input: %v", p)
	}
	msg := input[0].(map[string]any)
	if msg["type"] != "message" {
		t.Fatalf("codex input items need type=message: %v", msg)
	}
	h := cap.headers[0]
	if h.Get("originator") != auth.CodexOriginator ||
		h.Get("ChatGPT-Account-ID") != "acct_test_1" ||
		h.Get("version") != auth.CodexCLIVersion ||
		h.Get("session_id") == "" ||
		h.Get("Accept") != "text/event-stream" ||
		!strings.HasPrefix(h.Get("User-Agent"), auth.CodexOriginator+"/") {
		t.Fatalf("codex headers: %v", h)
	}
	if h.Get("Authorization") != "Bearer at_cached" {
		t.Fatalf("auth header: %q", h.Get("Authorization"))
	}
}

func TestResponsesCodexStreaming(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		codexSSE(w, "hi")
	}))
	defer backend.Close()

	srv := newCodexTestServer(t, issuer, backend.URL)
	gReq := &protocol.GeminiRequest{}
	_ = json.Unmarshal([]byte(siwcTestBody), gReq)
	rec := httptest.NewRecorder()
	status, _, _, _, _, err := srv.executeResponsesTarget(context.Background(), rec, srv.store.Get(), gReq, codexTestTarget(srv), true, true)
	if err != nil || status != http.StatusOK {
		t.Fatalf("stream codex: status=%d err=%v", status, err)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "data: ") || !strings.Contains(body, "hi") {
		t.Fatalf("gemini SSE output: %s", body)
	}
}

// A revoked codex token: one refresh + one retry, refreshed bearer used.
func TestResponsesCodexRefreshOn401(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	var mu sync.Mutex
	var gotAuth []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		mu.Lock()
		gotAuth = append(gotAuth, tok)
		mu.Unlock()
		if tok == "at_cached" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"token_expired"}`)
			return
		}
		codexSSE(w, "pong")
	}))
	defer backend.Close()

	srv := newCodexTestServer(t, issuer, backend.URL)
	gReq := &protocol.GeminiRequest{}
	_ = json.Unmarshal([]byte(siwcTestBody), gReq)
	rec := httptest.NewRecorder()
	status, _, _, _, _, err := srv.executeResponsesTarget(context.Background(), rec, srv.store.Get(), gReq, codexTestTarget(srv), false, false)
	if err != nil || status != http.StatusOK {
		t.Fatalf("401 refresh: status=%d err=%v", status, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(gotAuth) != 2 || gotAuth[0] != "at_cached" || gotAuth[1] != "at_fresh_1" {
		t.Fatalf("auth sequence: %v", gotAuth)
	}
	if n := issuer.count(); n != 1 {
		t.Fatalf("refresh count: %d", n)
	}
}

// /api/v1/chatgpt/models must use the Codex backend for codex accounts and
// return real metadata + the codex base URL.
func TestChatGPTModelsAPICodex(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	cap := &codexCapture{}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.record(r)
		if !strings.HasPrefix(r.URL.Path, "/models") || r.URL.Query().Get("client_version") == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"models":[{"slug":"gpt-5.3-codex","display_name":"GPT-5.3 Codex","context_window":272000,"default_reasoning_level":"medium","supported_reasoning_efforts":["low","medium","high","xhigh"],"input_modalities":["text","image"]}]}`)
	}))
	defer backend.Close()

	srv := newCodexTestServer(t, issuer, backend.URL)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := ts.Client().Post(ts.URL+"/api/v1/chatgpt/models", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("POST models: %v", err)
	}
	defer resp.Body.Close()
	var out struct {
		OK       bool                    `json:"ok"`
		AuthMode string                  `json:"authMode"`
		BaseURL  string                  `json:"baseUrl"`
		Models   []auth.ChatGPTModelInfo `json:"models"`
		Error    string                  `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if !out.OK || out.AuthMode != "codex" || out.BaseURL != auth.DefaultCodexBaseURL {
		t.Fatalf("models response: %+v", out)
	}
	if len(out.Models) != 1 || out.Models[0].ContextWindow != 272000 || out.Models[0].DefaultEffort != "medium" {
		t.Fatalf("model metadata: %+v", out.Models)
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	if len(cap.headers) == 0 || cap.headers[0].Get("originator") != auth.CodexOriginator || cap.headers[0].Get("ChatGPT-Account-ID") != "acct_test_1" {
		t.Fatalf("models request headers: %+v", cap.headers)
	}
}

// The import endpoint must ignore any body-supplied path (fixed ~/.codex only).
// We cannot create a real ~/.codex in tests, so we assert the failure mode: a
// body path pointing at a valid auth file must NOT be imported.
func TestChatGPTImportCodexAPIFixedPath(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	srv := newCodexTestServer(t, issuer, "https://chatgpt.com/backend-api/codex")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Craft a valid-looking auth file in a temp dir and try to smuggle its path.
	dir := t.TempDir()
	at := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256"}`)) + "." +
		base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"smuggled","exp":9999999999}`)) + ".sig"
	raw, _ := json.Marshal(map[string]any{"access_token": at, "refresh_token": "rt_smuggle"})
	authPath := filepath.Join(dir, "auth.json")
	if err := os.WriteFile(authPath, raw, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	body, _ := json.Marshal(map[string]any{"path": authPath, "file": authPath})
	resp, err := ts.Client().Post(ts.URL+"/api/v1/chatgpt/import-codex", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("POST import: %v", err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	// Either the real ~/.codex/auth.json exists on this machine (then ok:true
	// but never the smuggled subject) or it does not (ok:false). Both prove the
	// body path was ignored.
	if out["ok"] == true {
		accRaw, _ := json.Marshal(out["account"])
		if strings.Contains(string(accRaw), "smuggled") {
			t.Fatalf("import endpoint used body-supplied path: %s", accRaw)
		}
	} else {
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 when no real codex login exists, got %d %v", resp.StatusCode, out)
		}
	}
	accounts, _ := srv.siwc.List()
	for _, a := range accounts {
		if strings.Contains(a.ID, "smuggled") || a.Email == "smuggled" {
			t.Fatalf("smuggled account persisted: %+v", a)
		}
	}
}

// Provider probe against a Codex account: stream:true payload, SSE parse.
func TestProviderTestCodex(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	cap := &codexCapture{}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.record(r)
		codexSSE(w, "OK")
	}))
	defer backend.Close()

	srv := newCodexTestServer(t, issuer, backend.URL)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := ts.Client().Post(ts.URL+"/api/v1/providers/test", "application/json", strings.NewReader(`{"providerId":"chatgpt-sub","modelId":"gpt-test"}`))
	if err != nil {
		t.Fatalf("POST test: %v", err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out["ok"] != true {
		t.Fatalf("provider test: %v", out)
	}
	if out["responseId"] != "resp_c1" || out["outputTokens"] != float64(2) {
		t.Fatalf("SSE usage not parsed: %v", out)
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	p := cap.payloads[0]
	if p["stream"] != true || p["instructions"] == nil {
		t.Fatalf("codex probe payload: %v", p)
	}
	if cap.headers[0].Get("originator") != auth.CodexOriginator || cap.headers[0].Get("Accept") != "text/event-stream" {
		t.Fatalf("codex probe headers: %v", cap.headers[0])
	}
}

// HTTP 200 with an SSE response.failed must surface ok:false, not ok:true.
func TestProviderTestCodexSSEFailure(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"code\":\"server_error\",\"message\":\"codex exploded\"}}}\n\n")
	}))
	defer backend.Close()

	srv := newCodexTestServer(t, issuer, backend.URL)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := ts.Client().Post(ts.URL+"/api/v1/providers/test", "application/json", strings.NewReader(`{"providerId":"chatgpt-sub","modelId":"gpt-test"}`))
	if err != nil {
		t.Fatalf("POST test: %v", err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out["ok"] != false || !strings.Contains(fmt.Sprint(out["error"]), "codex exploded") {
		t.Fatalf("SSE failure must surface: %v", out)
	}
}

// Tool-calling probe against the Codex backend: function_call in the SSE
// completed payload must be detected through CollectResponsesSSE.
func TestProviderTestToolsCodex(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	cap := &codexCapture{}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.record(r)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_t1\",\"model\":\"gpt-test\",\"status\":\"in_progress\"}}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_t1\",\"model\":\"gpt-test\",\"status\":\"completed\",\"output\":[{\"type\":\"function_call\",\"id\":\"fc_1\",\"call_id\":\"call_1\",\"name\":\"ping_check\",\"arguments\":\"{\\\"message\\\":\\\"ok\\\"}\"}],\"usage\":{\"input_tokens\":5,\"output_tokens\":7,\"total_tokens\":12}}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer backend.Close()

	srv := newCodexTestServer(t, issuer, backend.URL)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := ts.Client().Post(ts.URL+"/api/v1/providers/test-tools", "application/json", strings.NewReader(`{"providerId":"chatgpt-sub","modelId":"gpt-test"}`))
	if err != nil {
		t.Fatalf("POST test-tools: %v", err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out["ok"] != true || out["toolCalled"] != true || out["toolName"] != "ping_check" {
		t.Fatalf("tool probe: %v", out)
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	p := cap.payloads[0]
	if p["stream"] != true {
		t.Fatalf("codex tools payload must stream: %v", p)
	}
	if _, has := p["parallel_tool_calls"]; has {
		t.Fatalf("codex tools payload must omit parallel_tool_calls: %v", p)
	}
}

func TestChatGPTFastMode(t *testing.T) {
	cap := &codexCapture{}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { cap.record(r); codexSSE(w, "OK") }))
	defer backend.Close()
	srv := newCodexTestServer(t, newFakeSIWCIssuer(t), backend.URL)
	for _, on := range []bool{false, true, false} {
		cfg := srv.store.Get()
		cfg.Providers[0].FastMode = on
		if _, err := srv.store.UpdateFromAPI(cfg); err != nil {
			t.Fatal(err)
		}
		if err := srv.store.Load(); err != nil {
			t.Fatal(err)
		}
		target := codexTestTarget(srv)
		if target.Provider.FastMode != on {
			t.Fatal("Fast mode not persisted")
		}
		var req protocol.GeminiRequest
		if err := json.Unmarshal([]byte(siwcTestBody), &req); err != nil {
			t.Fatal(err)
		}
		_, _, _, _, _, err := srv.executeResponsesTarget(context.Background(), httptest.NewRecorder(), srv.store.Get(), &req, target, false, false)
		if err != nil {
			t.Fatal(err)
		}
		cap.mu.Lock()
		v, exists := cap.payloads[len(cap.payloads)-1]["service_tier"]
		cap.mu.Unlock()
		if exists != on || (on && v != "priority") {
			t.Fatalf("Fast %v got %v", on, v)
		}
		if chatGPTTier(target.Provider, "other") != "" {
			t.Fatal("non-GPT model affected")
		}
		target.Provider.AuthType = "bearer"
		if chatGPTTier(target.Provider, "gpt-test") != "" {
			t.Fatal("API key affected")
		}
	}
}

func TestResponsesActivityTiers(t *testing.T) {
	for _, tc := range []struct {
		name, action, requested, actual string
		jsonBody                        bool
	}{
		{"live downgrade", "streamGenerateContent", "priority", "default", false},
		{"buffered priority", "generateContent", "priority", "priority", false},
		{"missing final tier", "streamGenerateContent", "priority", "", false},
		{"unary without fast mode", "generateContent", "", "default", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				obj := `{"id":"resp_test","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]`
				if tc.actual != "" {
					obj += fmt.Sprintf(`,"service_tier":%q`, tc.actual)
				}
				obj += "}"
				if tc.jsonBody {
					io.WriteString(w, obj)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_test\",\"service_tier\":\"priority\"}}\n\n")
				fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":%s}\n\ndata: [DONE]\n\n", obj)
			}))
			defer backend.Close()
			srv := newCodexTestServer(t, newFakeSIWCIssuer(t), backend.URL)
			cfg := srv.store.Get()
			cfg.Providers[0].FastMode = tc.requested != ""
			if err := srv.store.Save(cfg); err != nil {
				t.Fatal(err)
			}
			rec := postGenerate(t, srv, "gpt-test", tc.action)
			recent := srv.telemetry.Summary(1).RecentRequests
			if rec.Code != http.StatusOK || len(recent) != 1 {
				t.Fatalf("HTTP %d: %s, activity: %+v", rec.Code, rec.Body, recent)
			}
			raw, err := json.Marshal(recent[0])
			if err != nil {
				t.Fatal(err)
			}
			var event map[string]any
			if err := json.Unmarshal(raw, &event); err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]string{"requestedTier": tc.requested, "actualTier": tc.actual} {
				if got, ok := event[key]; ok != (want != "") || ok && got != want {
					t.Errorf("%s = %v, want %q", key, got, want)
				}
			}
		})
	}
}

func TestResponsesActivityTierDoesNotFollowFallback(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer fallback.Close()
	srv := newCodexTestServer(t, newFakeSIWCIssuer(t), primary.URL)
	cfg := srv.store.Get()
	cfg.Providers[0].FastMode = true
	cfg.Providers = append(cfg.Providers, openAICompatProvider("backup", "m-backup", fallback.URL))
	cfg.Routing.FallbackEnabled = true
	cfg.Routing.FallbackOrder = []string{"backup/m-backup"}
	if err := srv.store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	rec := postGenerate(t, srv, "gpt-test", "generateContent")
	recent := srv.telemetry.Summary(2).RecentRequests
	if rec.Code != http.StatusOK || len(recent) != 2 {
		t.Fatalf("HTTP %d: %s, activity: %+v", rec.Code, rec.Body, recent)
	}
	if recent[1].RequestedTier != "priority" || recent[1].ActualTier != "" || recent[0].RequestedTier != "" || recent[0].ActualTier != "" {
		t.Fatalf("unexpected tiers across attempts: %+v", recent)
	}
}
