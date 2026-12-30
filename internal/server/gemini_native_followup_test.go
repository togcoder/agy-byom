package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"agy-byom/internal/config"
)

func TestDiscoverGeminiNativeModelsPagesAndStripsPrefix(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path != "/v1beta/models" || r.Header.Get("x-goog-api-key") != "k":
			http.NotFound(w, r)
		case r.URL.Query().Get("pageToken") == "":
			_, _ = io.WriteString(w, `{"models":[{"name":"models/text-embedding-004"}],"nextPageToken":"p2"}`)
		case r.URL.Query().Get("pageToken") == "p2":
			_, _ = io.WriteString(w, `{"models":[{"name":"models/gemini-2.5-pro","displayName":"Pro"}],"nextPageToken":"p3"}`)
		default:
			_, _ = io.WriteString(w, `{"models":[{"name":"models/gemini-3.8-flash"}]}`)
		}
	}))
	defer upstream.Close()
	cfg := config.DefaultConfig()
	cfg.Server.AllowInsecureLAN = true
	srv := newGeminiNativeTestServer(t, cfg)
	_, models, err := srv.discoverProviderModels(t.Context(), cfg, config.ProviderConfig{ID: "g", API: "gemini-native", AuthType: "apiKey", APIKey: config.NewSecret("k"), BaseURL: upstream.URL})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "gemini-2.5-pro" || models[1].ID != "gemini-3.8-flash" || models[1].Name != "gemini-3.8-flash" {
		t.Fatalf("models = %+v", models)
	}
}

func TestCatalogGeminiNativeAudioTypes(t *testing.T) {
	m := config.ModelConfig{ID: "m", Inputs: []string{"text", "audio"}}
	entry := buildCatalogModelEntry("byom/m", "gemini-api://m", config.ProviderConfig{ID: "g", API: "gemini-native"}, m, config.DefaultConfig(), "M", 2, nil)
	mimes := entry["supportedMimeTypes"].(map[string]bool)
	for _, mime := range []string{"audio/wav", "audio/mp3", "audio/mpeg", "audio/m4a", "audio/mp4", "audio/aac", "audio/flac", "audio/ogg", "audio/webm"} {
		if !mimes[mime] {
			t.Errorf("%s not advertised", mime)
		}
	}
}

func TestGeminiNativeTruncatedStreamDoesNotFallBack(t *testing.T) {
	var fallbackHit atomic.Bool
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"partial\"}]}}]}\n\n")
	}))
	defer cut.Close()
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { fallbackHit.Store(true) }))
	defer other.Close()
	cfg := config.DefaultConfig()
	cfg.Server.AllowInsecureLAN = true
	cfg.Guardrails.MaxRetries = 0
	cfg.Routing.FallbackEnabled = true
	provider := func(id, url string) config.ProviderConfig {
		return config.ProviderConfig{ID: id, Enabled: true, API: "gemini-native", BaseURL: url, AuthType: "none",
			Models: []config.ModelConfig{{ID: "m", Alias: id, Enabled: true, ContextWindow: 100000, MaxTokens: 8192, DefaultMaxOut: 4096}}}
	}
	cfg.Providers = []config.ProviderConfig{provider("p1", cut.URL), provider("p2", other.URL)}
	srv := newGeminiNativeTestServer(t, cfg)
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/p1/m:streamGenerateContent?alt=sse", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "partial") || fallbackHit.Load() {
		t.Fatalf("body=%q fallback=%v", rec.Body.String(), fallbackHit.Load())
	}
	events := srv.telemetry.Summary(5).RecentRequests
	if len(events) != 1 || events[0].ErrorClass == "" {
		t.Fatalf("events = %+v", events)
	}
}

func TestGeminiNativeProxyForwardsUnknownFields(t *testing.T) {
	var sent string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = string(b)
		_, _ = io.WriteString(w, `{"candidates":[{"finishReason":"STOP","groundingMetadata":{"webSearchQueries":["q"]}}]}`)
	}))
	defer upstream.Close()
	cfg := config.DefaultConfig()
	cfg.Server.AllowInsecureLAN = true
	cfg.Providers = []config.ProviderConfig{{ID: "g", Enabled: true, API: "gemini-native", BaseURL: upstream.URL, AuthType: "none",
		Models: []config.ModelConfig{{ID: "m", Alias: "g", Enabled: true, SupportsTools: true, ContextWindow: 100000, MaxTokens: 8192, DefaultMaxOut: 4096}}}}
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/g/m:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"googleSearch":{}}],"generationConfig":{"seed":7}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	newGeminiNativeTestServer(t, cfg).Handler().ServeHTTP(rec, req)
	if !strings.Contains(sent, `"googleSearch":{}`) || !strings.Contains(sent, `"seed":7`) || !strings.Contains(rec.Body.String(), "groundingMetadata") {
		t.Fatalf("sent=%s response=%s", sent, rec.Body.String())
	}
}
