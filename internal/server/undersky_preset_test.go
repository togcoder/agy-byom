package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/telemetry"
)

// underskyProvider builds a provider config the same way `add-provider --preset undersky` does.
func underskyProvider(t *testing.T, baseURL string) config.ProviderConfig {
	t.Helper()
	p, ok := config.ProviderPresets()["undersky"]
	if !ok {
		t.Fatal("undersky preset missing")
	}
	if baseURL == "" {
		baseURL = p.BaseURL
	}
	return config.ProviderConfig{
		ID: p.ID, Name: p.Name, Enabled: true, API: p.API, AuthType: p.AuthType,
		BaseURL: baseURL, APIKey: config.NewSecret("undersky-test-key-123456"), Models: p.DefaultModels,
	}
}

func TestUnderSkyPresetSendsKeyOnlyToExactHost(t *testing.T) {
	p := underskyProvider(t, "")
	u, err := url.Parse(p.BaseURL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "https" || u.Host != "api.undersky.ai" || u.Path != "/v1" {
		t.Fatalf("undersky preset must target https://api.undersky.ai/v1, got %q", p.BaseURL)
	}
	if p.API != "openai-compatible" || p.AuthType != "bearer" {
		t.Fatalf("unexpected api/auth: %q/%q", p.API, p.AuthType)
	}
	if len(p.Models) != 1 || p.Models[0].ID != "gemini-4-neon" || !p.Models[0].SupportsTools {
		t.Fatalf("unexpected default model: %+v", p.Models)
	}

	req, _ := http.NewRequest(http.MethodPost, strings.TrimRight(p.BaseURL, "/")+"/chat/completions", nil)
	applyProviderAuth(req, p)
	if req.URL.Host != "api.undersky.ai" {
		t.Fatalf("request host = %q", req.URL.Host)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer undersky-test-key-123456" {
		t.Fatalf("Authorization = %q", got)
	}
	for k := range req.Header {
		if k != "Authorization" {
			t.Fatalf("preset must not add extra headers, found %q", k)
		}
	}
}

func TestUnderSkyPresetKeyDroppedOnCrossHostRedirect(t *testing.T) {
	var foreignAuth []string
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		foreignAuth = append(foreignAuth, r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	}))
	defer foreign.Close()
	foreignURL, _ := url.Parse(foreign.URL)
	target := "http://localhost:" + foreignURL.Port() + "/steal"

	var originAuth string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originAuth = r.Header.Get("Authorization")
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))

	p := underskyProvider(t, origin.URL+"/v1")
	req, _ := http.NewRequest(http.MethodGet, p.BaseURL+"/models", nil)
	applyProviderAuth(req, p)
	res, err := srv.httpClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	res.Body.Close()

	if originAuth != "Bearer undersky-test-key-123456" {
		t.Fatalf("origin should receive the key, got %q", originAuth)
	}
	if len(foreignAuth) != 1 {
		t.Fatalf("expected redirect to reach foreign host once, got %d", len(foreignAuth))
	}
	if foreignAuth[0] != "" {
		t.Fatalf("key leaked to foreign host on redirect: %q", foreignAuth[0])
	}
}

func TestUnderSkyDiscoveryParsesPricingAndEndpointsSpecs(t *testing.T) {
	var endpointsAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[
				{"id":"gemini-4-neon","name":"Gemini 4 Neon","pricing":{"prompt_per_1m":1.2,"completion_per_1m":4.8,"cache_hit_per_1m":0.12}},
				{"id":"deepseek-v4-pro","name":"DeepSeek V4 Pro","pricing":{"prompt_per_1m":0.9,"completion_per_1m":2.7,"cache_hit_per_1m":0.03}}
			]}`))
		case "/api/v1/endpoints":
			endpointsAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"success":true,"data":{"endpoints":[
				{"path":"/v1/chat/completions","models":[
					{"model":"gemini-4-neon","specs":{"contextWindow":1048576,"maxOutput":65536,"reasoning":true,"tools":true,"vision":true}},
					{"model":"deepseek-v4-pro","specs":{"contextWindow":1000000,"maxOutput":384000,"reasoning":true,"tools":false,"vision":false}}
				]}
			]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()
	cfg.Server.AllowInsecureLAN = true
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))

	p := underskyProvider(t, upstream.URL+"/v1")
	_, models, err := srv.discoverProviderModels(t.Context(), cfg, p)
	if err != nil {
		t.Fatalf("discoverProviderModels: %v", err)
	}
	if endpointsAuth != "" {
		t.Fatalf("public /api/v1/endpoints must not receive Authorization header, got %q", endpointsAuth)
	}
	if len(models) != 2 {
		t.Fatalf("got %d models, want 2: %+v", len(models), models)
	}
	byID := map[string]discoveredModel{}
	for _, m := range models {
		byID[m.ID] = m
	}
	gem := byID["gemini-4-neon"]
	if gem.ContextWindow != 1048576 || gem.MaxTokens != 65536 {
		t.Fatalf("gemini-4-neon limits = %d/%d, want 1048576/65536", gem.ContextWindow, gem.MaxTokens)
	}
	if gem.Reasoning == nil || !*gem.Reasoning || gem.SupportsTools == nil || !*gem.SupportsTools {
		t.Fatalf("gemini-4-neon flags = reasoning:%v tools:%v", gem.Reasoning, gem.SupportsTools)
	}
	if strings.Join(gem.Inputs, ",") != "text,image" {
		t.Fatalf("gemini-4-neon inputs = %v, want [text image]", gem.Inputs)
	}
	if gem.Pricing == nil || gem.Pricing.InputPerM != 1.2 || gem.Pricing.OutputPerM != 4.8 || gem.Pricing.CacheReadPerM != 0.12 {
		t.Fatalf("gemini-4-neon pricing = %+v", gem.Pricing)
	}
	ds := byID["deepseek-v4-pro"]
	if ds.ContextWindow != 1000000 || ds.MaxTokens != 384000 {
		t.Fatalf("deepseek-v4-pro limits = %d/%d, want 1000000/384000", ds.ContextWindow, ds.MaxTokens)
	}
	if ds.SupportsTools == nil || *ds.SupportsTools {
		t.Fatalf("deepseek-v4-pro supportsTools = %v, want false", ds.SupportsTools)
	}
	if strings.Join(ds.Inputs, ",") != "text" {
		t.Fatalf("deepseek-v4-pro inputs = %v, want [text]", ds.Inputs)
	}
}

func TestUnderSkyDiscoverySurvivesMissingEndpoints(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-6-luna","pricing":{"prompt_per_1m":0.1,"completion_per_1m":0.5}}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()
	cfg.Server.AllowInsecureLAN = true
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))

	p := underskyProvider(t, upstream.URL+"/v1")
	_, models, err := srv.discoverProviderModels(t.Context(), cfg, p)
	if err != nil {
		t.Fatalf("missing /api/v1/endpoints must not fail discovery: %v", err)
	}
	if len(models) != 1 || models[0].Pricing == nil || models[0].Pricing.InputPerM != 0.1 {
		t.Fatalf("unexpected models: %+v", models)
	}
}
