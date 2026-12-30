package server

import (
	"agy-byom/internal/config"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// TestAPIKeyGatewayProbes 检查已登录 ChatGPT 时各协议的请求路径、凭据隔离和错误脱敏。
func TestAPIKeyGatewayProbes(t *testing.T) {
	for _, tc := range []struct {
		name, api, auth, base, path string
		status                      int
	}{
		{"chat", "openai-compatible", "bearer", "/team/v1/", "/team/v1/chat/completions", http.StatusOK},
		{"responses", "openai-responses", "bearer", "/team/v1/responses", "/team/v1/responses", http.StatusOK},
		{"messages", "anthropic-messages", "apiKey", "/team", "/team/v1/messages", http.StatusOK},
		{"unauthorized", "openai-responses", "bearer", "/team/v1", "/team/v1/responses", http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				checkGatewayHeaders(t, r.Header, tc.api)
				checkGatewayRequest(t, r, tc.api, tc.path)
				if tc.status == http.StatusUnauthorized {
					http.Error(w, "rejected fixture-gateway-key", tc.status)
					return
				}
				writeJSON(w, tc.status, map[string]string{"id": "gateway-reply"})
			}))
			defer upstream.Close()

			issuer := newFakeSIWCIssuer(t)
			srv := newCodexTestServer(t, issuer, upstream.URL+"/unexpected-codex")
			cfg := srv.store.Get()
			// 两个服务商共用同一地址，必须按 ID 选择凭据。
			cfg.Providers = append(cfg.Providers, config.ProviderConfig{
				ID: "other", Enabled: true, BaseURL: upstream.URL + tc.base,
				API: tc.api, AuthType: tc.auth, APIKey: config.NewSecret("fixture-other-key"),
				CustomHeaders: map[string]string{"X-Other-Secret": "fixture-other-header"},
			}, config.ProviderConfig{
				ID: "gateway", Enabled: true, BaseURL: upstream.URL + tc.base,
				API: tc.api, AuthType: tc.auth, APIKey: config.NewSecret("fixture-gateway-key"),
				Models: []config.ModelConfig{{ID: "gateway-model", Enabled: true}},
			})
			if err := srv.store.Save(cfg); err != nil {
				t.Fatal(err)
			}

			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/providers/test", strings.NewReader(`{"providerId":"gateway"}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || calls.Load() != 1 || issuer.count() != 0 {
				t.Fatalf("HTTP %d, upstream calls %d, OAuth refreshes %d", rec.Code, calls.Load(), issuer.count())
			}
			checkGatewayProbeResult(t, rec, tc.status)
		})
	}
}

// checkGatewayHeaders 校验探测请求只携带所选网关的认证信息。
func checkGatewayHeaders(t *testing.T, h http.Header, api string) {
	t.Helper()
	var bearer, key []string
	if api == "anthropic-messages" {
		key = []string{"fixture-gateway-key"}
		if h.Get("Anthropic-Version") == "" {
			t.Error("missing Anthropic-Version")
		}
	} else {
		bearer = []string{"Bearer fixture-gateway-key"}
	}
	if !slices.Equal(h.Values("Authorization"), bearer) || !slices.Equal(h.Values("X-Api-Key"), key) {
		t.Error("probe sent unexpected credentials")
	}
	for _, header := range []string{"ChatGPT-Account-ID", "Originator", "Session_id", "X-Other-Secret"} {
		if h.Values(header) != nil {
			t.Errorf("unexpected header %s", header)
		}
	}
}

// checkGatewayRequest 检查最终路径和协议对应的探测载荷。
func checkGatewayRequest(t *testing.T, r *http.Request, api, path string) {
	t.Helper()
	if r.Method != http.MethodPost || r.URL.RequestURI() != path {
		t.Errorf("got %s %s, want POST %s", r.Method, r.URL.RequestURI(), path)
	}
	var payload map[string]any
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		t.Error(err)
		return
	}
	if payload["model"] != "gateway-model" {
		t.Error("wrong model for selected provider")
	}
	if api == "openai-responses" {
		if payload["input"] == nil || payload["stream"] != false || payload["store"] != false {
			t.Error("expected a non-streaming Responses probe with storage disabled")
		}
		return
	}
	if payload["messages"] == nil {
		t.Error("missing messages")
	}
}

// checkGatewayProbeResult 检查探测结果是否保留上游状态并隐藏错误中回显的密钥。
func checkGatewayProbeResult(t *testing.T, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	var result struct {
		OK         *bool
		StatusCode int
		ResponseID string
		Error      string
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.StatusCode != status || result.OK == nil || *result.OK != (status == http.StatusOK) {
		t.Fatalf("unexpected probe result for upstream status %d", status)
	}
	if *result.OK && result.ResponseID != "gateway-reply" {
		t.Error("missing gateway response ID")
	}
	if !*result.OK && (!strings.Contains(result.Error, "rejected [REDACTED]") || strings.Contains(rec.Body.String(), "fixture-gateway-key")) {
		t.Error("expected a redacted upstream error")
	}
}
