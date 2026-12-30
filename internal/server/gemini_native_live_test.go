package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
)

// Shapes taken from the real v1beta/models listing.
func TestParseDiscoveredGeminiNativeModelUsesListingMetadata(t *testing.T) {
	for _, tc := range []struct {
		entry     string
		listed    bool
		reasoning bool
	}{
		{`{"name":"models/gemini-3.5-flash","supportedGenerationMethods":["generateContent"],"thinking":true}`, true, true},
		{`{"name":"models/gemini-2.5-flash-image","supportedGenerationMethods":["generateContent"]}`, true, false},
		{`{"name":"models/gemini-3.8-live","supportedGenerationMethods":["bidiGenerateContent"]}`, false, false},
		// Interactions-API-only models carry no method list at all.
		{`{"name":"models/gemini-live-1","thinking":true}`, false, false},
	} {
		var raw any
		if err := json.Unmarshal([]byte(tc.entry), &raw); err != nil {
			t.Fatal(err)
		}
		m, ok := parseDiscoveredModel(raw, "gemini", true)
		if ok != tc.listed {
			t.Errorf("%s: listed = %v, want %v", tc.entry, ok, tc.listed)
			continue
		}
		if ok && (m.Reasoning == nil || *m.Reasoning != tc.reasoning) {
			t.Errorf("%s: reasoning = %v, want %v", tc.entry, m.Reasoning, tc.reasoning)
		}
	}
}

// A 2.5 model left on a non-Gemini thinking mode takes a budget in the proxy,
// so the probe must send one too.
func TestGeminiNativeProbeSendsBudgetTo25(t *testing.T) {
	for _, mode := range []string{"", "anthropic-adaptive"} {
		var got protocol.GeminiRequest
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = protocol.GeminiRequest{}
			_ = json.NewDecoder(r.Body).Decode(&got)
			_, _ = io.WriteString(w, `{"candidates":[{"finishReason":"STOP"}]}`)
		}))
		prov := reviewNativeProvider("gn", up.URL, "gemini-2.5-flash")
		prov.Models[0].Reasoning = true
		prov.Models[0].Thinking = config.ThinkingConfig{Mode: mode}
		cfg := config.DefaultConfig()
		cfg.Providers = []config.ProviderConfig{prov}
		reviewPost(newGeminiNativeTestServer(t, cfg), "/api/v1/providers/test", `{"providerId":"gn","modelId":"gemini-2.5-flash"}`)
		up.Close()
		gc := got.GenerationConfig
		if gc == nil || gc.ThinkingConfig == nil || gc.ThinkingConfig.ThinkingLevel != "" || gc.ThinkingConfig.ThinkingBudget <= 0 {
			t.Errorf("mode %q: want a budget, got %+v", mode, gc)
		}
	}
}

// Only Google's own listing is known to omit "thinking" for models without it.
func TestParseDiscoveredGeminiNativeProxyListingWithoutThinking(t *testing.T) {
	raw := map[string]any{"name": "models/gemini-3.5-flash", "supportedGenerationMethods": []any{"generateContent"}}
	m, ok := parseDiscoveredModel(raw, "gemini", false)
	if !ok || m.Reasoning != nil {
		t.Fatalf("listed = %v, reasoning = %v; want listed with reasoning unknown", ok, m.Reasoning)
	}
}

// Routing signals must see media sent in snake_case.
func TestGeminiNativeSnakeCaseImageReroutes(t *testing.T) {
	var textHits, visionBody atomic.Value
	text := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { textHits.Store(true) }))
	defer text.Close()
	vision := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		visionBody.Store(string(b))
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	}))
	defer vision.Close()
	cfg := config.DefaultConfig()
	deaf, sees := reviewNativeProvider("text", text.URL, "t1"), reviewNativeProvider("eyes", vision.URL, "v1")
	deaf.Models[0].Inputs = []string{"text"}
	sees.Models[0].Inputs = []string{"text", "image"}
	cfg.Providers = []config.ProviderConfig{deaf, sees}
	cfg.Routing.MultimodalAutoRoute, cfg.Routing.MultimodalModel = true, "eyes/v1"

	rec := reviewPost(newGeminiNativeTestServer(t, cfg), "/v1beta/models/t1:generateContent",
		`{"contents":[{"role":"user","parts":[{"inline_data":{"mime_type":"image/png","data":"AAAA"}}]}]}`)
	body, _ := visionBody.Load().(string)
	if textHits.Load() != nil || !strings.Contains(body, `"inlineData"`) {
		t.Fatalf("status %d, text model hit = %v, vision body = %q", rec.Code, textHits.Load() != nil, body)
	}
}

// Models added by hand in the Studio have no listing, so the ID decides.
func TestStudioGeminiNativeManualAddReasoning(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');
const element = () => {
  const found = {};
  return { value: '', dataset: {}, matches: () => false, querySelector(s) { return found[s] ??= element(); },
    querySelectorAll: () => [], addEventListener() {} };
};
const card = element();
card.dataset.pi = '0';
const ctx = { console, setInterval: () => {},
  document: { querySelector: () => null, getElementById: () => null, querySelectorAll: (s) => s === '.prov-card' ? [card] : [] } };
vm.runInNewContext(source + '\nrenderProviders = rerenderRoutingFormPreservingDrafts = markDirty = toast = () => {};\nglobalThis.test = { state, bindProviderEvents };', ctx);
const { state, bindProviderEvents } = ctx.test;
state.config = { providers: [{ id: 'g', api: 'gemini-native', enabled: true, models: [] }], routing: {} };
bindProviderEvents();
const want = { 'gemini-3.8-flash': true, 'gemini-2.5-flash': true, 'gemma-4-31b-it': true, 'lyria-4': true,
  'gemini-2.5-flash-image': false, 'gemini-3.8-flash-tts': false, 'gemini-2.0-flash': false, 'gemma-3-27b-it': false };
for (const id of Object.keys(want)) {
  card.querySelector('.m-quick-id').value = id;
  card.querySelector('.m-quick-add').onclick();
}
const got = {};
for (const m of state.config.providers[0].models) {
  got[m.id] = m.reasoning;
  assert.strictEqual(m.thinking.mode === 'off', !m.reasoning, m.id + ' mode ' + m.thinking.mode);
}
assert.deepStrictEqual(got, want);
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio manual add: %v\n%s", err, out)
	}
}
