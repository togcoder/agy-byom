package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"path"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/router"
)

const (
	cloudCodeDailyUpstream = "https://daily-cloudcode-pa.googleapis.com"
	cloudCodeProdUpstream  = "https://cloudcode-pa.googleapis.com"
	aiCodeDefaultUpstream  = "https://aicode.googleapis.com"

	byomCatalogSlotStart     = 334
	byomCatalogSlotLowEnd    = 399
	byomCatalogSlotHighStart = 738
	byomCatalogSlotHighEnd   = 1650
	maxBYOMCatalogSlots      = (byomCatalogSlotLowEnd - byomCatalogSlotStart + 1) + (byomCatalogSlotHighEnd - byomCatalogSlotHighStart + 1)
)

type cloudCodeClient struct {
	mu             sync.RWMutex
	preferredURL   string
	dailyURL       string // defaults to cloudCodeDailyUpstream; overridable in tests
	prodURL        string // defaults to cloudCodeProdUpstream; overridable in tests
	overrideURL    string // for unit tests
	aiCodeOverride string // for unit tests

	// Latest ordinary fetchAvailableModels snapshot; role flags use
	// config-only collision planning before the first snapshot is available.
	catalogSnap catalogSnapshot
}

type catalogSnapshot struct {
	occupiedKeys map[string]bool
	usedSlots    map[string]bool
	useGrouped   bool
	injected     int // BYOM catalog entries added to this response
}

func newCloudCodeClient() *cloudCodeClient {
	return &cloudCodeClient{
		preferredURL: cloudCodeDailyUpstream,
		dailyURL:     cloudCodeDailyUpstream,
		prodURL:      cloudCodeProdUpstream,
	}
}

func cloneCatalogKeys(keys map[string]bool) map[string]bool {
	if keys == nil {
		return nil
	}
	clone := make(map[string]bool, len(keys))
	for key, occupied := range keys {
		clone[key] = occupied
	}
	return clone
}

func (c *cloudCodeClient) setCatalogSnapshot(snap catalogSnapshot) {
	c.mu.Lock()
	c.catalogSnap = catalogSnapshot{
		occupiedKeys: cloneCatalogKeys(snap.occupiedKeys),
		usedSlots:    cloneCatalogKeys(snap.usedSlots),
		useGrouped:   snap.useGrouped,
	}
	c.mu.Unlock()
}

func (c *cloudCodeClient) getCatalogSnapshot() catalogSnapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return catalogSnapshot{
		occupiedKeys: cloneCatalogKeys(c.catalogSnap.occupiedKeys),
		usedSlots:    cloneCatalogKeys(c.catalogSnap.usedSlots),
		useGrouped:   c.catalogSnap.useGrouped,
	}
}

func (c *cloudCodeClient) aiCodeUpstreams() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.aiCodeOverride != "" {
		return []string{strings.TrimRight(c.aiCodeOverride, "/")}
	}
	return []string{aiCodeDefaultUpstream}
}

func (c *cloudCodeClient) upstreams() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.overrideURL != "" {
		return []string{strings.TrimRight(c.overrideURL, "/")}
	}
	daily := c.dailyURL
	if daily == "" {
		daily = cloudCodeDailyUpstream
	}
	prod := c.prodURL
	if prod == "" {
		prod = cloudCodeProdUpstream
	}
	return []string{daily, prod}
}

func (c *cloudCodeClient) setPreferred(_ string) {
	// Keep daily Cloud Code primary so a single per-request fallback to prod
	// never pins the catalog to legacy models for the process lifetime.
}

func (c *cloudCodeClient) grpcUpstreams(path string) []string {
	if strings.HasPrefix(path, "/google.gca.aicode.") {
		return c.aiCodeUpstreams()
	}
	return c.upstreams()
}

func isCloudCodePath(path string) bool {
	return strings.HasPrefix(path, "/v1internal:") || strings.HasPrefix(path, "/v1internal/")
}

func isAICodePath(path string) bool {
	return strings.HasPrefix(path, "/v1alpha:") ||
		strings.HasPrefix(path, "/v1alpha/") ||
		strings.HasPrefix(path, "/v1beta:") ||
		strings.HasPrefix(path, "/v1main:") ||
		strings.HasPrefix(path, "/v1main/")
}

func isCloudCodeGenerationRequest(r *http.Request) bool {
	if r.Method != http.MethodPost || (!isCloudCodePath(r.URL.Path) && !isAICodePath(r.URL.Path)) {
		return false
	}
	contentType := strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]))
	if contentType != "application/json" && contentType != "application/json; charset=utf-8" {
		return false
	}
	for _, action := range []string{":generateContent", ":streamGenerateContent", ":countTokens"} {
		if strings.HasSuffix(r.URL.Path, action) {
			return true
		}
	}
	return false
}

var (
	// passthroughBufferLimit caps how much of an upstream passthrough request is
	// buffered in memory for thought-signature sanitization and multi-upstream
	// retry. Larger requests stream to the primary upstream without truncation;
	// generation requests are scrubbed on the way by signatureScrubReader.
	passthroughBufferLimit int64 = 256 << 20
	// sanitizeMaxRequestBytes caps in-memory gzip decompression when checking
	// for proxy-synthetic thought signatures. Larger bodies are streamed.
	sanitizeMaxRequestBytes int64 = 256 << 20
	// sanitizeParseMaxBytes caps the body parsed into a JSON tree, which costs
	// many times its size. Larger ones are scrubbed as a byte stream.
	sanitizeParseMaxBytes = 32 << 20
)

// sanitizeCloudCodeRequestBody strips only signatures that this proxy itself
// encoded. All parse/decompression failures fail open and preserve the input.
// tooLarge reports a gzip body that expands past sanitizeMaxRequestBytes and so
// was not inspected.
func sanitizeCloudCodeRequestBody(raw []byte, contentEncoding string) (out []byte, strippedEncoding, modified, tooLarge bool) {
	isGzip := strings.EqualFold(strings.TrimSpace(contentEncoding), "gzip")
	if !isGzip && !bytes.Contains(raw, []byte("thoughtSignature")) && !bytes.Contains(raw, []byte("thought_signature")) {
		return raw, false, false, false
	}

	decoded := raw
	if isGzip {
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return raw, false, false, false
		}
		decoded, err = io.ReadAll(io.LimitReader(gz, sanitizeMaxRequestBytes+1))
		closeErr := gz.Close()
		if int64(len(decoded)) > sanitizeMaxRequestBytes {
			return raw, false, false, true
		}
		if err != nil || closeErr != nil {
			return raw, false, false, false
		}
	}

	if !bytes.Contains(decoded, []byte("thoughtSignature")) && !bytes.Contains(decoded, []byte("thought_signature")) {
		return raw, false, false, false
	}
	if len(decoded) > sanitizeParseMaxBytes {
		scrubber := newSignatureScrubReader(bytes.NewReader(decoded))
		var scrubbed bytes.Buffer
		scrubbed.Grow(len(decoded) + signatureScrubWindow)
		if _, err := scrubbed.ReadFrom(scrubber); err != nil || !scrubber.modified {
			return raw, false, false, false
		}
		return scrubbed.Bytes(), isGzip, true, false
	}

	var doc any
	if err := json.Unmarshal(decoded, &doc); err != nil {
		return raw, false, false, false
	}
	if !sanitizeCloudCodeValue(doc) {
		return raw, false, false, false
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return raw, false, false, false
	}
	return out, isGzip, true, false
}

func sanitizeCloudCodeValue(value any) bool {
	modified := false
	switch node := value.(type) {
	case map[string]any:
		for _, child := range node {
			if sanitizeCloudCodeValue(child) {
				modified = true
			}
		}
		for _, key := range []string{"thoughtSignature", "thought_signature"} {
			sig, ok := node[key].(string)
			if !ok || !protocol.IsBYOMSyntheticThoughtSignature(sig) {
				continue
			}
			if _, hasCall := node["functionCall"]; hasCall {
				node[key] = protocol.PlaceholderThoughtSignature
			} else if _, hasCall := node["function_call"]; hasCall {
				node[key] = protocol.PlaceholderThoughtSignature
			} else {
				delete(node, key)
			}
			modified = true
		}
	case []any:
		for _, child := range node {
			if sanitizeCloudCodeValue(child) {
				modified = true
			}
		}
	}
	return modified
}

func (s *Server) handleCloudCode(w http.ResponseWriter, r *http.Request) {
	upstreams := s.cloudCode.upstreams()
	if r.Method == http.MethodPost {
		switch r.URL.Path {
		case "/v1internal:fetchAvailableModels":
			rec := &statusCapture{ResponseWriter: w}
			injected := 0
			s.proxyUpstreamAndMutateJSON(rec, r, upstreams, true, func(doc map[string]any, cfg config.Config) {
				snap := injectBYOMModelsIntoCatalog(doc, cfg)
				injected = snap.injected
				s.cloudCode.setCatalogSnapshot(snap)
			})
			s.catalogFetches.record(r.UserAgent(), rec.code(), injected, time.Now())
			return
		case "/v1internal:listExperiments":
			s.proxyUpstreamAndMutateJSON(w, r, upstreams, true, func(doc map[string]any, cfg config.Config) {
				injectOrchestratorRolesIntoExperiments(doc, cfg, s.cloudCode.getCatalogSnapshot())
			})
			return
		}
	}
	s.handleUpstreamPassthrough(w, r, upstreams, true)
}

func (s *Server) handleAICode(w http.ResponseWriter, r *http.Request) {
	upstreams := s.cloudCode.aiCodeUpstreams()
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, ":fetchConfig") {
		s.proxyFetchConfig(w, r, upstreams)
		return
	}
	s.handleUpstreamPassthrough(w, r, upstreams, false)
}

// proxyFetchConfig proxies AICode's config endpoint and keeps the last good
// JSON body. Antigravity gives this request a short deadline; when the upstream
// stalls, the language server otherwise falls back to CCPA config without the
// BYOM orchestrator/executor roles. The cached body is re-mutated with the
// current config on every serve, so role changes still take effect.
func (s *Server) proxyFetchConfig(w http.ResponseWriter, r *http.Request, upstreams []string) {
	key := fetchConfigCacheKey(r)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	upReq := r.Clone(ctx)

	resp, _, err := s.doUpstreamRequest(upReq, upstreams, nil, false)
	if err != nil {
		if s.serveCachedFetchConfig(w, key) {
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "upstream error: " + err.Error()})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if s.serveCachedFetchConfig(w, key) {
			return
		}
		copyResponseHeaders(w.Header(), resp.Header, false)
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return
	}

	rawBody, err := readPossiblyGzipped(resp)
	if err != nil {
		if s.serveCachedFetchConfig(w, key) {
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to read upstream response"})
		return
	}

	var doc map[string]any
	if err := json.Unmarshal(rawBody, &doc); err != nil {
		copyResponseHeaders(w.Header(), resp.Header, true)
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rawBody)
		return
	}

	s.storeCachedFetchConfig(key, rawBody, resp.Header.Get("Content-Type"))
	injectOrchestratorRolesIntoAICodeConfig(doc, s.store.Get(), s.cloudCode.getCatalogSnapshot())

	outBytes, err := json.Marshal(doc)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to encode modified upstream response"})
		return
	}
	copyResponseHeaders(w.Header(), resp.Header, true)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(outBytes)
}

func fetchConfigCacheKey(r *http.Request) string {
	auth := r.Header.Get("Authorization") + "\x00" + r.Header.Get("X-Goog-Api-Key")
	sum := sha256.Sum256([]byte(auth))
	return fmt.Sprintf("%s|%x", r.URL.Path, sum[:8])
}

func (s *Server) storeCachedFetchConfig(key string, body []byte, contentType string) {
	cp := append([]byte(nil), body...)
	s.jsonCacheMu.Lock()
	if s.jsonCache == nil {
		s.jsonCache = make(map[string]cachedJSONResponse)
	}
	s.jsonCache[key] = cachedJSONResponse{body: cp, contentType: contentType, storedAt: time.Now()}
	s.jsonCacheMu.Unlock()
}

func (s *Server) serveCachedFetchConfig(w http.ResponseWriter, key string) bool {
	s.jsonCacheMu.Lock()
	entry, ok := s.jsonCache[key]
	s.jsonCacheMu.Unlock()
	if !ok {
		return false
	}

	var doc map[string]any
	if err := json.Unmarshal(entry.body, &doc); err != nil {
		return false
	}
	injectOrchestratorRolesIntoAICodeConfig(doc, s.store.Get(), s.cloudCode.getCatalogSnapshot())
	out, err := json.Marshal(doc)
	if err != nil {
		return false
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Agy-Byom-Cache", "hit")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
	return true
}

func (s *Server) proxyUpstreamAndMutateJSON(
	w http.ResponseWriter,
	r *http.Request,
	upstreams []string,
	trackPreferred bool,
	mutate func(doc map[string]any, cfg config.Config),
) {
	reqBody, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request"})
		return
	}

	resp, usedUpstream, err := s.doUpstreamRequest(r, upstreams, reqBody, false)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "upstream error: " + err.Error()})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		copyResponseHeaders(w.Header(), resp.Header, false)
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return
	}
	if trackPreferred {
		s.cloudCode.setPreferred(usedUpstream)
	}

	rawBody, err := readPossiblyGzipped(resp)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to read upstream response"})
		return
	}

	var doc map[string]any
	if err := json.Unmarshal(rawBody, &doc); err != nil {
		copyResponseHeaders(w.Header(), resp.Header, true)
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rawBody)
		return
	}

	mutate(doc, s.store.Get())

	outBytes, err := json.Marshal(doc)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to encode modified upstream response"})
		return
	}
	copyResponseHeaders(w.Header(), resp.Header, true)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(outBytes)
}

func (s *Server) handleUpstreamPassthrough(w http.ResponseWriter, r *http.Request, upstreams []string, trackPreferred bool) {
	reqBody, err := io.ReadAll(io.LimitReader(r.Body, passthroughBufferLimit+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request"})
		return
	}

	forwardRequest := r
	generation := isCloudCodeGenerationRequest(r)
	stream := int64(len(reqBody)) > passthroughBufferLimit
	if generation && !stream {
		sanitized, strippedEncoding, _, tooLarge := sanitizeCloudCodeRequestBody(reqBody, r.Header.Get("Content-Encoding"))
		reqBody, stream = sanitized, tooLarge
		if strippedEncoding {
			forwardRequest = r.Clone(r.Context())
			forwardRequest.Header.Del("Content-Encoding")
		}
	}

	var resp *http.Response
	var usedUpstream string
	if stream {
		// Stream oversized passthrough payloads straight to the primary upstream
		// so native requests are never silently truncated into invalid JSON.
		var streamBody io.Reader = io.MultiReader(bytes.NewReader(reqBody), r.Body)
		if generation {
			forwardRequest, streamBody, err = scrubbedStreamRequest(r, streamBody)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid gzip request body"})
				return
			}
		}
		resp, usedUpstream, err = s.doUpstreamStreamRequest(forwardRequest, upstreams, streamBody, true)
	} else {
		resp, usedUpstream, err = s.doUpstreamRequest(forwardRequest, upstreams, reqBody, true)
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "upstream error: " + err.Error()})
		return
	}
	defer resp.Body.Close()

	if trackPreferred && resp.StatusCode < 400 {
		s.cloudCode.setPreferred(usedUpstream)
	}

	copyResponseHeaders(w.Header(), resp.Header, false)
	w.WriteHeader(resp.StatusCode)

	flusher, canFlush := w.(http.Flusher)
	buf := make([]byte, 16*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}

// scrubbedStreamRequest wraps an oversized generation body so synthetic thought
// signatures are removed in flight. The rewritten body is sent decompressed with
// an unknown length. Encodings other than gzip and identity pass through as is.
func scrubbedStreamRequest(r *http.Request, body io.Reader) (*http.Request, io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))) {
	case "", "identity":
	case "gzip":
		gz, err := gzip.NewReader(body)
		if err != nil {
			return nil, nil, err
		}
		body = gz
	default:
		return r, body, nil
	}
	forward := r.Clone(r.Context())
	forward.Header.Del("Content-Encoding")
	forward.ContentLength = -1
	return forward, newSignatureScrubReader(body), nil
}

func (s *Server) doUpstreamStreamRequest(r *http.Request, upstreams []string, body io.Reader, preserveEncoding bool) (*http.Response, string, error) {
	if len(upstreams) == 0 {
		return nil, "", http.ErrNoLocation
	}
	base := upstreams[0]
	targetURL := base + r.URL.RequestURI()
	req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, body)
	if err != nil {
		return nil, "", err
	}
	if r.ContentLength > 0 {
		req.ContentLength = r.ContentLength
	}
	copyForwardHeaders(req.Header, r.Header, preserveEncoding)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	return resp, base, nil
}

func (s *Server) doUpstreamRequest(r *http.Request, upstreams []string, body []byte, preserveEncoding bool) (*http.Response, string, error) {
	var lastResp *http.Response
	var lastURL string
	var lastErr error

	for idx, base := range upstreams {
		targetURL := base + r.URL.RequestURI()
		var bodyReader io.Reader
		if len(body) > 0 {
			bodyReader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, bodyReader)
		if err != nil {
			return nil, "", err
		}
		copyForwardHeaders(req.Header, r.Header, preserveEncoding)

		resp, err := s.httpClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		// Fallback to secondary host if primary returns auth/not-found/429/5xx.
		// 429 matters: the daily host can be rate-limited for a single caller while
		// the prod host still serves the request, and without this the caller sees
		// RESOURCE_EXHAUSTED for every native model call.
		shouldRetry := idx < len(upstreams)-1 && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500)
		if shouldRetry {
			if lastResp != nil {
				lastResp.Body.Close()
			}
			lastResp = resp
			lastURL = base
			continue
		}
		if lastResp != nil {
			lastResp.Body.Close()
		}
		return resp, base, nil
	}

	if lastResp != nil {
		return lastResp, lastURL, nil
	}
	return nil, "", lastErr
}

type catalogModelPlan struct {
	provider config.ProviderConfig
	model    config.ModelConfig
	baseKey  string
	wireID   string
	levels   []thinkingLevelSpec
	grouped  bool
}

// planBYOMCatalogModels assigns stable config-only catalog keys and wire ID candidates.
func planBYOMCatalogModels(cfg config.Config, useGrouped bool, occupiedKeys map[string]bool) []catalogModelPlan {
	seenCatalogKeys := make(map[string]bool, len(occupiedKeys))
	for key := range occupiedKeys {
		seenCatalogKeys[key] = true
	}
	seenWireIDs := map[string]bool{}
	keyAvailable := func(key string) bool { return !seenCatalogKeys[key] }
	catalogKeyAvailable := func(base string, levels []thinkingLevelSpec, variants bool) bool {
		if !keyAvailable(base) {
			return false
		}
		if variants {
			for _, level := range levels {
				if !keyAvailable(base + "-" + level.suffix) {
					return false
				}
			}
		}
		return true
	}
	reserveCatalogKeys := func(base string, levels []thinkingLevelSpec, variants bool) {
		seenCatalogKeys[base] = true
		if variants {
			for _, level := range levels {
				seenCatalogKeys[base+"-"+level.suffix] = true
			}
		}
	}

	var plans []catalogModelPlan
	for _, p := range cfg.Providers {
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			// Hidden models stay resolvable by the router (fallbackOrder,
			// tierMap, subagentRoutes, explicit refs) but are never emitted
			// into the Antigravity catalog.
			if !m.Enabled || m.Hidden {
				continue
			}
			levels := pickDisplayThinkingLevels(m)
			variants := m.Reasoning && len(levels) > 1
			baseKey := "byom/" + byomModelAlias(m)
			if !catalogKeyAvailable(baseKey, levels, variants) {
				baseKey = "byom/" + p.ID + "/" + strings.ToLower(m.ID)
				for !catalogKeyAvailable(baseKey, levels, variants) {
					baseKey += "-"
				}
				log.Printf("[cloudcode] warning: BYOM model alias %q (provider %q, model %q) collides with an earlier model or effort variant; disambiguating as %q — set a unique model alias", byomModelAlias(m), p.ID, m.ID, baseKey)
			}
			reserveCatalogKeys(baseKey, levels, variants)
			plans = append(plans, catalogModelPlan{
				provider: p,
				model:    m,
				baseKey:  baseKey,
				wireID:   catalogWireID(m, p.ID, seenWireIDs),
				levels:   levels,
				grouped:  useGrouped && variants,
			})
		}
	}
	return plans
}

// allModelsConfig returns an isolated config view that keeps disabled models
// resolvable while stale catalog rows are identified for cleanup.
func allModelsConfig(cfg config.Config) config.Config {
	cfg.Providers = append([]config.ProviderConfig(nil), cfg.Providers...)
	for i := range cfg.Providers {
		provider := &cfg.Providers[i]
		provider.Enabled = true
		provider.Models = append([]config.ModelConfig(nil), provider.Models...)
		for j := range provider.Models {
			provider.Models[j].Enabled = true
		}
	}
	return cfg
}

func isBYOMCatalogSlot(slot string) bool {
	const prefix = "MODEL_PLACEHOLDER_M"
	if !strings.HasPrefix(slot, prefix) {
		return false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(slot, prefix))
	if err != nil || slot != fmt.Sprintf("%s%d", prefix, n) {
		return false
	}
	return n >= byomCatalogSlotStart && n <= byomCatalogSlotLowEnd || n >= byomCatalogSlotHighStart && n <= byomCatalogSlotHighEnd
}

func isOwnedBYOMCatalogEntry(key string, raw any, index *router.ModelIndex) bool {
	if !strings.HasPrefix(key, "byom/") && key != "gemini-pro-orchestrator" {
		return false
	}
	entry, ok := raw.(map[string]any)
	if !ok || entry == nil {
		return false
	}
	apiProvider, _ := entry["apiProvider"].(string)
	modelProvider, _ := entry["modelProvider"].(string)
	toolFormatter, _ := entry["toolFormatterType"].(string)
	if apiProvider != "" || modelProvider != "" || toolFormatter != "" {
		if apiProvider != "API_PROVIDER_GOOGLE_GEMINI" || modelProvider != "MODEL_PROVIDER_GOOGLE" || toolFormatter != "TOOL_FORMATTER_TYPE_NONE" {
			return false
		}
	}
	slot, _ := entry["model"].(string)
	if !isBYOMCatalogSlot(slot) {
		return false
	}
	rawURL, _ := entry["modelUrl"].(string)
	const prefix = "gemini-api://"
	if !strings.HasPrefix(rawURL, prefix) {
		return false
	}
	candidate := strings.TrimPrefix(rawURL, prefix)
	if candidate == "" || strings.Contains(candidate, "://") {
		return false
	}
	modelRef, ok := catalogCandidateModelRef(candidate)
	if !ok {
		return false
	}
	modelRef, _ = splitModelEffortSuffixWithIndex(index, modelRef)
	_, ok = index.ResolveExplicit(modelRef)
	return ok
}

func partitionBYOMCatalogEntries(modelsMap map[string]any, index *router.ModelIndex) (owned, unowned map[string]bool) {
	owned = make(map[string]bool)
	unowned = make(map[string]bool)
	for key, raw := range modelsMap {
		if isOwnedBYOMCatalogEntry(key, raw, index) {
			owned[key] = true
		} else {
			unowned[key] = true
		}
	}
	return owned, unowned
}

func catalogGroupModelKeys(groupKey string, raw any) []string {
	suffixes := map[string]bool{
		"off": true, "minimal": true, "low": true, "medium": true,
		"high": true, "xhigh": true, "max": true, "ultra": true,
	}
	if group, ok := raw.(map[string]any); ok {
		if levels, ok := group["supportedThinkingLevels"].([]any); ok {
			for _, rawLevel := range levels {
				if level, ok := rawLevel.(map[string]any); ok {
					if suffix, ok := level["thinkingSuffix"].(string); ok && suffix != "" {
						suffixes[suffix] = true
					}
				}
			}
		}
	}
	keys := []string{groupKey}
	for suffix := range suffixes {
		keys = append(keys, groupKey+"-"+suffix)
	}
	return keys
}

func ownedBYOMGroupKeys(groupedMap map[string]any, ownedModelKeys, unownedModelKeys map[string]bool) map[string]bool {
	owned := make(map[string]bool)
	for groupKey, raw := range groupedMap {
		related := false
		conflict := false
		for _, modelKey := range catalogGroupModelKeys(groupKey, raw) {
			if unownedModelKeys[modelKey] {
				conflict = true
			}
			if ownedModelKeys[modelKey] {
				related = true
			}
		}
		if related && !conflict {
			owned[groupKey] = true
		}
	}
	return owned
}

func unionCatalogKeys(first, second map[string]bool) map[string]bool {
	out := make(map[string]bool, len(first)+len(second))
	for key := range first {
		out[key] = true
	}
	for key := range second {
		out[key] = true
	}
	return out
}

func remainingCatalogKeys(modelsMap, groupedMap map[string]any) map[string]bool {
	keys := make(map[string]bool, len(modelsMap)+len(groupedMap))
	for key := range modelsMap {
		keys[key] = true
	}
	for key := range groupedMap {
		keys[key] = true
	}
	return keys
}

// InjectBYOMModelsIntoCatalog injects enabled agy-byom models (e.g. MiniMax M3.1 Flash
// and Qwen 4 Max) directly into Antigravity Desktop App's FetchAvailableModelsResponse
// so they appear side-by-side with native Gemini models in the model picker.
func InjectBYOMModelsIntoCatalog(doc map[string]any, cfg config.Config) {
	_ = injectBYOMModelsIntoCatalog(doc, cfg)
}

func injectBYOMModelsIntoCatalog(doc map[string]any, cfg config.Config) catalogSnapshot {
	return injectOrdinaryBYOMCatalog(doc, cfg)
}

type catalogEmitResult struct {
	addedKeys    []string
	emittedPlans []catalogModelPlan
	index        *router.ModelIndex
}

func populateBYOMCatalog(
	cfg config.Config,
	useGrouped bool,
	occupiedKeys map[string]bool,
	allocSlot func() string,
	modelsMap map[string]any,
	groupedMap map[string]any,
	checkpointerTemplate map[string]any,
) catalogEmitResult {
	plans := planBYOMCatalogModels(cfg, useGrouped, occupiedKeys)
	index := router.NewModelIndex(cfg)

	res := catalogEmitResult{index: index}
	for _, planned := range plans {
		p, m := planned.provider, planned.model
		baseKey, wireID, levels := planned.baseKey, planned.wireID, planned.levels
		displayName := m.Name
		if displayName == "" {
			displayName = m.ID
		}
		if planned.grouped {
			wantDefault := strings.ToLower(strings.TrimSpace(m.Thinking.DefaultLevel))
			if wantDefault == "" {
				wantDefault = "high"
			}
			var groupLevels []map[string]any
			var variantKeys []string
			var variantSuffixes []string
			defaultIdx := -1
			for _, lvl := range levels {
				modelURL, safe := catalogModelURL(index, cfg, p.ID, wireID, m, lvl.suffix)
				if !safe {
					continue
				}
				slot := allocSlot()
				if slot == "" {
					break
				}
				variantKey := baseKey + "-" + lvl.suffix
				if modelsMap != nil {
					modelsMap[variantKey] = buildCatalogModelEntry(slot, modelURL, p, m, cfg, fmt.Sprintf("%s (%s)", displayName, lvl.display), lvl.levelNum, checkpointerTemplate)
				}
				idx := len(variantKeys)
				variantKeys = append(variantKeys, variantKey)
				variantSuffixes = append(variantSuffixes, lvl.suffix)
				if lvl.suffix == wantDefault {
					defaultIdx = idx
				}
				groupLevels = append(groupLevels, map[string]any{
					"thinkingSuffix":      lvl.suffix,
					"thinkingDisplayName": lvl.display,
				})
			}
			if defaultIdx < 0 {
				defaultIdx = slices.Index(variantSuffixes, fallbackThinkingSuffix(variantSuffixes))
			}
			defaultSuffix := ""
			if defaultIdx >= 0 {
				defaultSuffix = variantSuffixes[defaultIdx]
				// Place the configured default effort first in agentModelSorts so it is selected by default
				res.addedKeys = append(res.addedKeys, variantKeys[defaultIdx])
				for i, k := range variantKeys {
					if i != defaultIdx {
						res.addedKeys = append(res.addedKeys, k)
					}
				}
			}
			if len(groupLevels) > 0 {
				if groupedMap != nil {
					groupedMap[baseKey] = map[string]any{
						"displayName":             displayName,
						"defaultThinkingSuffix":   defaultSuffix,
						"supportedThinkingLevels": groupLevels,
					}
				}
				res.emittedPlans = append(res.emittedPlans, planned)
			}
		} else {
			defSuffix := resolveFlatThinkingSuffix(m, levels)
			modelURL, safe := catalogModelURL(index, cfg, p.ID, wireID, m, defSuffix)
			if !safe {
				continue
			}
			slot := allocSlot()
			if slot == "" {
				continue
			}
			if modelsMap != nil {
				modelsMap[baseKey] = buildCatalogModelEntry(slot, modelURL, p, m, cfg, displayName, thinkingLevelNumForSuffix(defSuffix), checkpointerTemplate)
			}
			res.addedKeys = append(res.addedKeys, baseKey)
			res.emittedPlans = append(res.emittedPlans, planned)
		}
	}
	return res
}

func injectOrdinaryBYOMCatalog(doc map[string]any, cfg config.Config) catalogSnapshot {
	modelsMap, ok := doc["models"].(map[string]any)
	if !ok || modelsMap == nil {
		modelsMap = map[string]any{}
		doc["models"] = modelsMap
	}

	groupedMap, hasGrouped := doc["groupedModels"].(map[string]any)
	useGrouped := hasGrouped && len(groupedMap) > 0
	allModelsIndex := router.NewModelIndex(allModelsConfig(cfg))
	ownedModelKeys, unownedModelKeys := partitionBYOMCatalogEntries(modelsMap, allModelsIndex)
	ownedGroupKeys := ownedBYOMGroupKeys(groupedMap, ownedModelKeys, unownedModelKeys)
	ownedKeys := unionCatalogKeys(ownedModelKeys, ownedGroupKeys)
	clearPlannedBYOMEntries(modelsMap, groupedMap, ownedModelKeys, ownedGroupKeys)
	removeFromAgentModelSorts(doc, ownedKeys)
	occupiedKeys := remainingCatalogKeys(modelsMap, groupedMap)
	usedSlots := collectUsedCatalogSlots(modelsMap)
	checkpointerTemplate := extractUpstreamCheckpointerTemplate(doc, modelsMap)

	allocSlot := newCatalogSlotAllocatorFromUsed(usedSlots)
	res := populateBYOMCatalog(cfg, useGrouped, occupiedKeys, allocSlot, modelsMap, groupedMap, checkpointerTemplate)

	// Opt-in: inject Antigravity's tier-gated "Orchestrator" mode selector so
	// accounts whose catalog lacks it (e.g., free tiers) can use the feature.
	// The UI only enables the mode (and its settings section) when the catalog
	// holds an enabled gemini-pro-orchestrator* entry; planner/executor then
	// default to the BYOM models injected into orchestrator-model-roles.
	if len(res.addedKeys) > 0 && cfg.Antigravity.UnlockOrchestrator {
		const placeholderKey = "gemini-pro-orchestrator"
		if _, exists := modelsMap[placeholderKey]; !exists {
			if orch, ok := firstEmittedOrchestratorPlan(res.emittedPlans); ok {
				defSuffix := resolveFlatThinkingSuffix(orch.model, orch.levels)
				if modelURL, safe := catalogModelURL(res.index, cfg, orch.provider.ID, orch.wireID, orch.model, defSuffix); safe {
					if slot := allocSlot(); slot != "" {
						entry := buildCatalogModelEntry(slot, modelURL, orch.provider, orch.model, cfg, "Orchestrator", thinkingLevelNumForSuffix(defSuffix), checkpointerTemplate)
						entry["recommended"] = false
						modelsMap[placeholderKey] = entry
						res.addedKeys = append(res.addedKeys, placeholderKey)
					}
				}
			}
		}
	}

	if len(res.addedKeys) > 0 {
		// Add injected model IDs to Recommended agentModelSorts so they appear in the dropdown
		appendToAgentModelSorts(doc, res.addedKeys)
	}
	return catalogSnapshot{
		occupiedKeys: occupiedKeys,
		usedSlots:    usedSlots,
		useGrouped:   useGrouped,
		injected:     len(res.addedKeys),
	}
}

func collectUsedCatalogSlots(modelsMap map[string]any) map[string]bool {
	usedSlots := map[string]bool{}
	for _, raw := range modelsMap {
		if entry, ok := raw.(map[string]any); ok {
			if slot, _ := entry["model"].(string); slot != "" {
				usedSlots[slot] = true
			}
		}
	}
	return usedSlots
}

func newCatalogSlotAllocatorFromUsed(used map[string]bool) func() string {
	usedSlots := cloneCatalogKeys(used)
	if usedSlots == nil {
		usedSlots = map[string]bool{}
	}
	last, capacity := byomCatalogSlotHighEnd, maxBYOMCatalogSlots
	ranges := fmt.Sprintf("MODEL_PLACEHOLDER_M%d..M%d and MODEL_PLACEHOLDER_M%d..M%d", byomCatalogSlotStart, byomCatalogSlotLowEnd, byomCatalogSlotHighStart, byomCatalogSlotHighEnd)
	nextSlot := byomCatalogSlotStart
	warned := false
	return func() string {
		for nextSlot <= last {
			if nextSlot == byomCatalogSlotLowEnd+1 {
				nextSlot = byomCatalogSlotHighStart
			}
			slot := fmt.Sprintf("MODEL_PLACEHOLDER_M%d", nextSlot)
			nextSlot++
			if !usedSlots[slot] {
				usedSlots[slot] = true
				return slot
			}
		}
		if !warned {
			warned = true
			log.Printf("[cloudcode] warning: BYOM catalog placeholder slots exhausted (%s, %d slots); remaining models are hidden from the Antigravity picker — disable models or effort variants (grouped reasoning models use one slot per effort level)", ranges, capacity)
		}
		return ""
	}
}

// catalogWireID picks the model ID embedded in a catalog entry's modelUrl.
// Unique IDs keep the plain ID (existing picker/settings compatibility); a
// duplicate across enabled providers is disambiguated as "provider/model",
// which the router resolves to that exact provider.
func catalogWireID(m config.ModelConfig, providerID string, seen map[string]bool) string {
	wireID := m.ID
	if seen[strings.ToLower(m.ID)] {
		wireID = providerID + "/" + m.ID
		log.Printf("[cloudcode] warning: duplicate BYOM model ID %q (provider %q); trying provider-qualified and alias candidates", m.ID, providerID)
	}
	seen[strings.ToLower(wireID)] = true
	return wireID
}

func catalogModelURL(index *router.ModelIndex, cfg config.Config, providerID, wireID string, m config.ModelConfig, effortSuffix string) (string, bool) {
	refs := uniqueCatalogRefs(wireID, providerID+"/"+m.ID, m.ID, m.Alias)
	if m.Reasoning && effortSuffix != "" {
		for _, candidate := range catalogURLCandidates(refs, "", effortSuffix) {
			if catalogURLResolvesToTarget(index, candidate, providerID, m, effortSuffix) {
				return "gemini-api://" + candidate, true
			}
		}
		markerLimit := 2*configuredModelCount(cfg) + 4
		for i := 0; i < markerLimit; i++ {
			marker := "@~byom"
			if i > 0 {
				marker += fmt.Sprintf("-%d", i)
			}
			for _, candidate := range catalogURLCandidates(refs, marker, effortSuffix) {
				if catalogURLResolvesToTarget(index, candidate, providerID, m, effortSuffix) {
					return "gemini-api://" + candidate, true
				}
			}
		}
	} else {
		for _, candidate := range catalogURLCandidates(refs, "", "") {
			if catalogURLResolvesToTarget(index, candidate, providerID, m, "") {
				return "gemini-api://" + candidate, true
			}
		}
	}
	log.Printf("[cloudcode] error: no collision-free catalog URL for effort variant %q of configured model %q/%q", effortSuffix, providerID, m.ID)
	return "", false
}

func catalogURLCandidates(refs []string, marker, effort string) []string {
	var out []string
	appendCandidate := func(ref string) {
		candidate := ref + marker
		if effort != "" {
			candidate += "@" + effort
		}
		out = append(out, candidate)
	}
	for _, ref := range refs {
		candidate := ref + marker
		if effort != "" {
			candidate += "@" + effort
		}
		if isSafeRawCatalogCandidate(candidate) {
			out = append(out, candidate)
		}
	}
	for _, ref := range refs {
		escaped, ok := escapeCatalogPathRef(ref)
		if ok {
			appendCandidate(escaped)
		}
	}
	return uniqueCatalogRefs(out...)
}

func isSafeRawCatalogCandidate(candidate string) bool {
	if candidate == "" || strings.HasPrefix(candidate, "/") || strings.HasSuffix(candidate, "/") ||
		strings.Contains(candidate, "//") || strings.Contains(candidate, "://") {
		return false
	}
	for _, r := range candidate {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '#' || r == '?' {
			return false
		}
	}
	for i := 0; i < len(candidate); i++ {
		if candidate[i] != '%' {
			continue
		}
		if i+2 >= len(candidate) || !isHexByte(candidate[i+1]) || !isHexByte(candidate[i+2]) {
			return false
		}
		i += 2
	}
	return true
}

func isHexByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}

func escapeCatalogPathRef(ref string) (string, bool) {
	if ref == "" || strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") || strings.Contains(ref, "//") {
		return "", false
	}
	segments := strings.Split(ref, "/")
	for i, segment := range segments {
		if segment == "" {
			return "", false
		}
		for _, r := range segment {
			if unicode.IsControl(r) {
				return "", false
			}
		}
		segments[i] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/"), true
}

func catalogCandidateModelRef(candidate string) (string, bool) {
	if !isSafeRawCatalogCandidate(candidate) {
		return "", false
	}
	u, err := url.Parse("/v1beta/models/" + candidate + ":generateContent")
	if err != nil || u.RawQuery != "" || u.Fragment != "" || path.Clean(u.Path) != u.Path {
		return "", false
	}
	for _, r := range u.Path {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	modelRef, action, ok := parseGeminiActionPath(u.Path)
	if !ok || action != "generateContent" {
		return "", false
	}
	return modelRef, true
}

func uniqueCatalogRefs(refs ...string) []string {
	seen := make(map[string]bool, len(refs))
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		if ref != "" && !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}
	return out
}

func catalogURLResolvesToTarget(index *router.ModelIndex, candidate, providerID string, model config.ModelConfig, effort string) bool {
	modelRef, ok := catalogCandidateModelRef(candidate)
	if !ok {
		return false
	}
	modelRef, gotEffort := splitModelEffortSuffixWithIndex(index, modelRef)
	if !strings.EqualFold(gotEffort, effort) {
		return false
	}
	target, ok := index.ResolveExplicit(modelRef)
	return ok && target.Provider.ID == providerID && reflect.DeepEqual(target.Model, model)
}

func configuredModelCount(cfg config.Config) int {
	count := 0
	for _, provider := range cfg.Providers {
		count += len(provider.Models)
	}
	return count
}

// firstEmittedOrchestratorPlan returns the first emitted BYOM plan allowed in
// the orchestrator role, used to back the injected Orchestrator mode selector.
func firstEmittedOrchestratorPlan(plans []catalogModelPlan) (catalogModelPlan, bool) {
	for _, p := range plans {
		if p.model.AllowsRole("orchestrator") {
			return p, true
		}
	}
	return catalogModelPlan{}, false
}

func byomModelAlias(m config.ModelConfig) string {
	if m.Alias != "" {
		return m.Alias
	}
	return strings.ToLower(m.ID)
}

func enabledBYOMKeysForRole(cfg config.Config, role string) []string {
	return enabledBYOMKeysForRoleWithSnapshot(cfg, role, catalogSnapshot{})
}

func enabledBYOMKeysForRoleWithSnapshot(cfg config.Config, role string, snap catalogSnapshot) []string {
	allocSlot := newCatalogSlotAllocatorFromUsed(snap.usedSlots)
	res := populateBYOMCatalog(cfg, snap.useGrouped, snap.occupiedKeys, allocSlot, nil, nil, nil)
	return roleKeysFromPlans(res.emittedPlans, role)
}

func roleKeysFromPlans(plans []catalogModelPlan, role string) []string {
	var keys []string
	for _, planned := range plans {
		if planned.model.AllowsRole(role) {
			keys = append(keys, planned.baseKey)
		}
	}
	return keys
}

// InjectOrchestratorRolesIntoExperiments adds enabled BYOM model base IDs to the
// `orchestrator-model-roles` Mendel flag returned by `/v1internal:listExperiments`
// so they pass Antigravity UI's Orchestrator (Planner) & Executor allowlists
// alongside native models without patching app binaries.
func InjectOrchestratorRolesIntoExperiments(doc map[string]any, cfg config.Config) {
	injectOrchestratorRolesIntoExperiments(doc, cfg, catalogSnapshot{})
}

func injectOrchestratorRolesIntoExperiments(doc map[string]any, cfg config.Config, snap catalogSnapshot) {
	flags, _ := doc["flags"].([]any)
	doc["flags"] = injectOrchestratorRolesFlagListWithSnapshot(flags, cfg, snap)
}

// InjectOrchestratorRolesIntoAICodeConfig updates `experimentConfig.experimentFlags`
// on AICode `/v1alpha:fetchConfig` responses (used when CCPA accounts route Mendel
// flag polling through AICode instead of `/v1internal:listExperiments`).
func InjectOrchestratorRolesIntoAICodeConfig(doc map[string]any, cfg config.Config) {
	injectOrchestratorRolesIntoAICodeConfig(doc, cfg, catalogSnapshot{})
}

func injectOrchestratorRolesIntoAICodeConfig(doc map[string]any, cfg config.Config, snap catalogSnapshot) {
	expCfg, ok := doc["experimentConfig"].(map[string]any)
	if !ok || expCfg == nil {
		expCfg = map[string]any{}
		doc["experimentConfig"] = expCfg
	}
	flags, _ := expCfg["experimentFlags"].([]any)
	expCfg["experimentFlags"] = injectOrchestratorRolesFlagListWithSnapshot(flags, cfg, snap)
}

func appendUniqueStrings(dst []string, add []string) []string {
	seen := make(map[string]bool, len(dst))
	for _, s := range dst {
		seen[s] = true
	}
	for _, s := range add {
		if !seen[s] {
			seen[s] = true
			dst = append(dst, s)
		}
	}
	return dst
}

func injectOrchestratorRolesFlagList(flags []any, cfg config.Config) []any {
	return injectOrchestratorRolesFlagListWithSnapshot(flags, cfg, catalogSnapshot{})
}

func injectOrchestratorRolesFlagListWithSnapshot(flags []any, cfg config.Config, snap catalogSnapshot) []any {
	allocSlot := newCatalogSlotAllocatorFromUsed(snap.usedSlots)
	emitted := populateBYOMCatalog(cfg, snap.useGrouped, snap.occupiedKeys, allocSlot, nil, nil, nil)
	orchKeys := roleKeysFromPlans(emitted.emittedPlans, "orchestrator")
	execKeys := roleKeysFromPlans(emitted.emittedPlans, "executor")
	var extraOrch []string
	for _, id := range cfg.Antigravity.ExtraOrchestrators {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			extraOrch = append(extraOrch, trimmed)
		}
	}
	if len(orchKeys) == 0 && len(execKeys) == 0 && len(extraOrch) == 0 {
		return flags
	}

	type rolesPayload struct {
		Orchestrators []string `json:"orchestrators"`
		Executors     []string `json:"executors"`
	}

	var targetFlag map[string]any
	for _, item := range flags {
		if f, ok := item.(map[string]any); ok && f["name"] == "orchestrator-model-roles" {
			targetFlag = f
			break
		}
	}

	roles := rolesPayload{
		Orchestrators: []string{"gemini-4-neon", "gemini-4-carbon", "gemini-4-argon", "claude-opus-5-5"},
		Executors:     []string{"gemini-4-hydrogen", "claude-sonnet-5-5"},
	}
	if targetFlag != nil {
		if raw, ok := targetFlag["stringValue"].(string); ok && strings.TrimSpace(raw) != "" {
			var parsed rolesPayload
			if err := json.Unmarshal([]byte(raw), &parsed); err == nil {
				roles = parsed
			}
		}
	}

	if len(extraOrch) > 0 {
		roles.Orchestrators = appendUniqueStrings(roles.Orchestrators, extraOrch)
	}
	if cfg.Antigravity.UnlockOrchestrator {
		// BYOM keys first so they become the silent default planner/executor
		// (the UI picks the first enabled model in each role list); native
		// models remain available for explicit pinning in Orchestrator Settings.
		roles.Orchestrators = appendUniqueStrings(orchKeys, roles.Orchestrators)
		roles.Executors = appendUniqueStrings(execKeys, roles.Executors)
	} else {
		roles.Orchestrators = appendUniqueStrings(roles.Orchestrators, orchKeys)
		roles.Executors = appendUniqueStrings(roles.Executors, execKeys)
	}

	encoded, err := json.Marshal(roles)
	if err != nil {
		return flags
	}
	if targetFlag != nil {
		targetFlag["stringValue"] = string(encoded)
		return flags
	}
	return append(flags, map[string]any{
		"name":        "orchestrator-model-roles",
		"stringValue": string(encoded),
	})
}

type thinkingLevelSpec struct {
	suffix   string
	display  string
	levelNum int
}

func pickDisplayThinkingLevels(m config.ModelConfig) []thinkingLevelSpec {
	if !m.Reasoning || strings.EqualFold(m.Thinking.Mode, "off") {
		return nil
	}
	want := []thinkingLevelSpec{
		{suffix: "off", display: "Off", levelNum: 0},
		{suffix: "minimal", display: "Minimal", levelNum: 1},
		{suffix: "low", display: "Low", levelNum: 1},
		{suffix: "medium", display: "Medium", levelNum: 2},
		{suffix: "high", display: "High", levelNum: 3},
		{suffix: "xhigh", display: "Extra", levelNum: 4},
		{suffix: "max", display: "Max", levelNum: 4},
		{suffix: "ultra", display: "Ultra", levelNum: 4},
	}
	if len(m.Thinking.Efforts) == 0 {
		return []thinkingLevelSpec{
			{suffix: "low", display: "Low", levelNum: 1},
			{suffix: "high", display: "High", levelNum: 3},
		}
	}
	supported := map[string]bool{}
	for _, e := range m.Thinking.Efforts {
		supported[strings.ToLower(strings.TrimSpace(e))] = true
	}
	var out []thinkingLevelSpec
	for _, spec := range want {
		// "minimal" is listed only next to "off", so that Off has an
		// alternative to be picked against.
		if spec.suffix == "minimal" && !supported["off"] {
			continue
		}
		if supported[spec.suffix] {
			out = append(out, spec)
		}
	}
	if len(out) == 0 {
		return []thinkingLevelSpec{{suffix: "high", display: "High", levelNum: 3}}
	}
	return out
}

func isValidCatalogEffortSuffix(suffix string) bool {
	switch suffix {
	case "off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
		return true
	default:
		return false
	}
}

func resolveFlatThinkingSuffix(m config.ModelConfig, levels []thinkingLevelSpec) string {
	if !m.Reasoning {
		return ""
	}
	defSuffix := strings.ToLower(strings.TrimSpace(m.Thinking.DefaultLevel))
	if isValidCatalogEffortSuffix(defSuffix) {
		return defSuffix
	}
	if len(m.Thinking.Efforts) == 1 {
		if single := strings.ToLower(strings.TrimSpace(m.Thinking.Efforts[0])); isValidCatalogEffortSuffix(single) {
			return single
		}
	}
	if len(levels) == 1 {
		return levels[0].suffix
	}
	suffixes := make([]string, len(levels))
	for i, lvl := range levels {
		suffixes[i] = lvl.suffix
	}
	if suffix := fallbackThinkingSuffix(suffixes); suffix != "" {
		return suffix
	}
	return "high"
}

// fallbackThinkingSuffix picks the default level when the configured one is not
// usable: "high", else the first level that keeps thinking above "minimal",
// else "minimal". "off" wins only when nothing else is listed, so declaring it
// never turns thinking off by itself.
func fallbackThinkingSuffix(suffixes []string) string {
	if slices.Contains(suffixes, "high") {
		return "high"
	}
	for _, skip := range [][]string{{"off", "minimal"}, {"off"}, nil} {
		for _, suffix := range suffixes {
			if !slices.Contains(skip, suffix) {
				return suffix
			}
		}
	}
	return ""
}

func thinkingLevelNumForSuffix(suffix string) int {
	switch strings.ToLower(strings.TrimSpace(suffix)) {
	case "off":
		return 0
	case "minimal", "low":
		return 1
	case "medium":
		return 2
	case "xhigh", "max", "ultra":
		return 4
	default:
		return 3
	}
}

func byomDefaultThinkingLevelNum(m config.ModelConfig) int {
	return thinkingLevelNumForSuffix(resolveFlatThinkingSuffix(m, pickDisplayThinkingLevels(m)))
}

// catalogAudioMIMETypes lists the audio types that reach upstream for an entry:
// through its own provider dialect, or else through the multimodal reroute target's.
func catalogAudioMIMETypes(p config.ProviderConfig, m config.ModelConfig, cfg config.Config) []string {
	if !m.SupportsMedia("audio") {
		if !cfg.Routing.MultimodalAutoRoute {
			return nil
		}
		target, ok := router.NewModelIndex(cfg).ResolveExplicit(cfg.Routing.MultimodalModel)
		if !ok || !target.Model.SupportsMedia("audio") {
			return nil
		}
		p = target.Provider
	}
	return protocol.AudioInputMIMETypes(p.API, p.AuthType)
}

func buildCatalogModelEntry(slot string, modelURL string, p config.ProviderConfig, m config.ModelConfig, cfg config.Config, displayName string, thinkingLevel int, checkpointerTemplate map[string]any) map[string]any {
	supportsImg := m.SupportsMedia("image") || cfg.Routing.MultimodalAutoRoute
	supportsVid := m.SupportsMedia("video") || cfg.Routing.MultimodalAutoRoute

	mimeTypes := map[string]bool{
		"text/plain": true,
	}
	if supportsImg {
		mimeTypes["image/png"] = true
		mimeTypes["image/jpeg"] = true
		mimeTypes["image/webp"] = true
		mimeTypes["image/gif"] = true
	}
	for _, mime := range catalogAudioMIMETypes(p, m, cfg) {
		mimeTypes[mime] = true
	}
	if supportsVid {
		mimeTypes["video/mp4"] = true
	}

	const hostOutputReserve = 40000
	maxTok := m.ContextWindow
	if maxTok <= 0 {
		maxTok = 200000
	}
	maxOut := m.MaxTokens
	if maxOut <= 0 {
		maxOut = 65536
	}
	// Antigravity compacts at maxTokens - max(maxOutputTokens, 40000), so pad
	// catalog maxTokens by that reserve to avoid premature compaction.
	catalogMaxTok := maxTok + max(maxOut, hostOutputReserve)

	entry := map[string]any{
		"model":                      slot,
		"displayName":                displayName,
		"modelUrl":                   modelURL,
		"maxTokens":                  catalogMaxTok,
		"maxOutputTokens":            maxOut,
		"recommended":                true,
		"supportsThinking":           m.Reasoning,
		"supportsThoughtCirculation": m.Reasoning,
		"supportsImages":             supportsImg,
		"supportsVideo":              supportsVid,
		"supportsPdf":                false,
		"supportedMimeTypes":         mimeTypes,
		"apiProvider":                "API_PROVIDER_GOOGLE_GEMINI",
		"modelProvider":              "MODEL_PROVIDER_GOOGLE",
		"toolFormatterType":          "TOOL_FORMATTER_TYPE_NONE",
		"quotaInfo": map[string]any{
			"remainingFraction": 1.0,
		},
	}
	if icon := modelIconDetails(p, m); icon != nil {
		entry["iconDetails"] = icon
	}
	if m.Reasoning {
		entry["thinkingLevel"] = thinkingLevel
	}
	if exps := buildCatalogModelExperiments(slot, maxTok, maxOut, checkpointerTemplate); exps != nil {
		entry["modelExperiments"] = exps
	}
	return entry
}

const (
	cascadeCheckpointerExperimentKey = "CASCADE_USE_EXPERIMENT_CHECKPOINTER"
	cascadeCheckpointerSameModel     = "CHECKPOINT_STRATEGY_SAME_MODEL"
)

func extractUpstreamCheckpointerTemplate(doc, modelsMap map[string]any) map[string]any {
	modelKeys := make([]string, 0, len(modelsMap))
	for key := range modelsMap {
		modelKeys = append(modelKeys, key)
	}
	sort.Strings(modelKeys)
	for _, key := range modelKeys {
		entry, ok := modelsMap[key].(map[string]any)
		if !ok {
			continue
		}
		me, ok := entry["modelExperiments"].(map[string]any)
		if !ok {
			continue
		}
		if tpl := parseUpstreamCheckpointerExperiment(me); tpl != nil {
			return tpl
		}
	}

	shared, ok := doc["sharedModelExperiments"].(map[string]any)
	if !ok || len(shared) == 0 {
		return nil
	}
	sharedKeys := make([]string, 0, len(shared))
	for key := range shared {
		sharedKeys = append(sharedKeys, key)
	}
	sort.Strings(sharedKeys)
	for _, key := range sharedKeys {
		me, ok := shared[key].(map[string]any)
		if !ok {
			continue
		}
		if tpl := parseUpstreamCheckpointerExperiment(me); tpl != nil {
			return tpl
		}
	}
	return nil
}

func parseUpstreamCheckpointerExperiment(modelExperiments map[string]any) map[string]any {
	exps, ok := modelExperiments["experiments"].(map[string]any)
	if !ok {
		return nil
	}
	cp, ok := exps[cascadeCheckpointerExperimentKey].(map[string]any)
	if !ok {
		return nil
	}
	raw, ok := cp["stringValue"].(string)
	if !ok || strings.TrimSpace(raw) == "" {
		return nil
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || len(parsed) == 0 {
		return nil
	}
	enabled, _ := parsed["enabled"].(bool)
	if !enabled {
		return nil
	}
	if strategy, _ := parsed["strategy"].(string); strategy != cascadeCheckpointerSameModel {
		return nil
	}
	return parsed
}

func defaultCatalogCheckpointerTemplate() map[string]any {
	return map[string]any{
		"strategy":                       cascadeCheckpointerSameModel,
		"max_token_limit":                "200000",
		"token_threshold":                "50000",
		"max_overhead_ratio":             "0.15",
		"enabled":                        true,
		"max_output_tokens":              "32768",
		"use_last_planner_model":         true,
		"is_sync":                        true,
		"max_user_requests":              10,
		"include_last_user_message":      true,
		"include_conversation_log":       false,
		"include_running_task_snapshots": true,
		"include_subagent_snapshots":     true,
		"include_artifact_snapshots":     true,
		"retry_config": map[string]any{
			"max_retries":               4,
			"initial_sleep_duration_ms": 1000,
			"exponential_multiplier":    2,
			"include_error_feedback":    false,
		},
		"session_summary_prompt_override": "",
		"use_model_reported_token_count":  true,
	}
}

func cloneJSONMap(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = cloneJSONValue(v)
	}
	return dst
}

func cloneJSONValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return cloneJSONMap(val)
	case []any:
		cp := make([]any, len(val))
		for i, item := range val {
			cp[i] = cloneJSONValue(item)
		}
		return cp
	default:
		return v
	}
}

func buildCatalogModelExperiments(slot string, maxTok, maxOut int, template map[string]any) map[string]any {
	var cfgMap map[string]any
	if template != nil {
		cfgMap = cloneJSONMap(template)
	} else {
		cfgMap = defaultCatalogCheckpointerTemplate()
	}

	tokenThreshold := min(50000, max(4096, maxTok/4))
	if tokenThreshold >= maxTok {
		tokenThreshold = max(1, maxTok/2)
	}
	cpMaxOut := min(32768, maxOut)
	if cpMaxOut >= maxTok {
		cpMaxOut = max(1, maxTok/2)
	}

	for _, dropKey := range []string{
		"maxTokenLimit",
		"tokenThreshold",
		"maxOutputTokens",
		"checkpointModel",
		"useLastPlannerModel",
		"useModelReportedTokenCount",
		"sessionSummaryPromptOverride",
		"context_window",
		"contextWindow",
	} {
		delete(cfgMap, dropKey)
	}

	cfgMap["enabled"] = true
	cfgMap["strategy"] = cascadeCheckpointerSameModel
	cfgMap["max_token_limit"] = strconv.Itoa(maxTok)
	cfgMap["token_threshold"] = strconv.Itoa(tokenThreshold)
	cfgMap["max_output_tokens"] = strconv.Itoa(cpMaxOut)
	cfgMap["checkpoint_model"] = slot
	cfgMap["use_last_planner_model"] = true
	cfgMap["use_model_reported_token_count"] = true
	cfgMap["session_summary_prompt_override"] = ""

	raw, err := json.Marshal(cfgMap)
	if err != nil {
		return nil
	}
	return map[string]any{
		"experiments": map[string]any{
			cascadeCheckpointerExperimentKey: map[string]any{
				"stringValue": string(raw),
			},
		},
	}
}

func clearPlannedBYOMEntries(modelsMap, groupedMap map[string]any, ownedModelKeys, ownedGroupKeys map[string]bool) {
	for key := range ownedModelKeys {
		delete(modelsMap, key)
	}
	for key := range ownedGroupKeys {
		delete(groupedMap, key)
	}
}

func removeFromAgentModelSorts(doc map[string]any, ownedKeys map[string]bool) {
	sorts, _ := doc["agentModelSorts"].([]any)
	for _, rawSort := range sorts {
		sort, _ := rawSort.(map[string]any)
		groups, _ := sort["groups"].([]any)
		for _, rawGroup := range groups {
			group, _ := rawGroup.(map[string]any)
			ids, _ := group["modelIds"].([]any)
			if len(ids) == 0 {
				continue
			}
			kept := make([]any, 0, len(ids))
			for _, id := range ids {
				if key, ok := id.(string); ok && ownedKeys[key] {
					continue
				}
				kept = append(kept, id)
			}
			group["modelIds"] = kept
		}
	}
}

func appendToAgentModelSorts(doc map[string]any, keys []string) {
	sorts, ok := doc["agentModelSorts"].([]any)
	if !ok || len(sorts) == 0 {
		doc["agentModelSorts"] = []any{
			map[string]any{
				"displayName": "Recommended",
				"groups": []any{
					map[string]any{
						"displayName": "Models",
						"modelIds":    toAnySlice(keys),
					},
				},
			},
		}
		return
	}

	targetIdx := 0
	for i, item := range sorts {
		if m, ok := item.(map[string]any); ok {
			if dn, _ := m["displayName"].(string); strings.EqualFold(dn, "recommended") {
				targetIdx = i
				break
			}
		}
	}

	sortObj, ok := sorts[targetIdx].(map[string]any)
	if !ok {
		return
	}
	groups, ok := sortObj["groups"].([]any)
	if !ok || len(groups) == 0 {
		sortObj["groups"] = []any{
			map[string]any{
				"displayName": "Models",
				"modelIds":    toAnySlice(keys),
			},
		}
		return
	}
	g0, ok := groups[0].(map[string]any)
	if !ok {
		return
	}
	existing, _ := g0["modelIds"].([]any)
	seen := map[string]bool{}
	for _, x := range existing {
		if s, ok := x.(string); ok {
			seen[s] = true
		}
	}
	for _, k := range keys {
		if !seen[k] {
			existing = append(existing, k)
			seen[k] = true
		}
	}
	g0["modelIds"] = existing
}

func toAnySlice(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

func copyForwardHeaders(dst, src http.Header, preserveEncoding bool) {
	for k, vals := range src {
		lk := strings.ToLower(k)
		if lk == "host" || lk == "connection" || lk == "keep-alive" || lk == "proxy-connection" || lk == "content-length" || lk == "transfer-encoding" || lk == "upgrade" || lk == "te" {
			continue
		}
		if !preserveEncoding && lk == "accept-encoding" {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func isGRPCRequest(r *http.Request) bool {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	return strings.HasPrefix(ct, "application/grpc")
}

// handleGRPCUpstreamPassthrough proxies bidirectional streaming gRPC calls
// (e.g. Antigravity's voice-rap StreamVoice channel) over HTTP/2 to Google
// Cloud Code without buffering request bodies, preserving live flush and
// HTTP/2 gRPC trailers (Grpc-Status / Grpc-Message).
func (s *Server) handleGRPCUpstreamPassthrough(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	upstreams := s.cloudCode.grpcUpstreams(r.URL.Path)
	if len(upstreams) == 0 {
		http.Error(w, "no upstream configured", http.StatusBadGateway)
		return
	}
	targetURL := upstreams[0] + r.URL.RequestURI()
	upstreamHost := upstreams[0]
	if parsed, err := url.Parse(upstreams[0]); err == nil {
		upstreamHost = parsed.Host
	}
	log.Printf("[grpc-proxy] start method=%s path=%s upstream=%s inbound_proto=%s", r.Method, r.URL.Path, upstreamHost, r.Proto)
	req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, r.Body)
	if err != nil {
		http.Error(w, "grpc upstream request error: "+err.Error(), http.StatusBadGateway)
		return
	}
	req.ContentLength = -1
	copyForwardHeaders(req.Header, r.Header, true)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		http.Error(w, "grpc upstream error: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	log.Printf("[grpc-proxy] response path=%s upstream=%s status=%d proto=%s", r.URL.Path, upstreamHost, resp.StatusCode, resp.Proto)

	copyResponseHeaders(w.Header(), resp.Header, false)
	w.WriteHeader(resp.StatusCode)
	flusher, canFlush := w.(http.Flusher)
	if canFlush {
		flusher.Flush()
	}

	buf := make([]byte, 16*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if rerr != nil {
			break
		}
	}

	for k, vals := range resp.Trailer {
		for _, v := range vals {
			w.Header().Add(http.TrailerPrefix+k, v)
		}
	}
	log.Printf("[grpc-proxy] complete path=%s upstream=%s grpc_status=%s", r.URL.Path, upstreamHost, resp.Trailer.Get("Grpc-Status"))
}

func copyResponseHeaders(dst, src http.Header, stripEncoding bool) {
	for k, vals := range src {
		lk := strings.ToLower(k)
		if lk == "connection" || lk == "content-length" || lk == "transfer-encoding" {
			continue
		}
		if stripEncoding && lk == "content-encoding" {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func readPossiblyGzipped(resp *http.Response) ([]byte, error) {
	var r io.Reader = resp.Body
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		gz, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		r = gz
	}
	const maxBytes = 16 << 20
	b, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxBytes {
		return nil, fmt.Errorf("upstream response exceeded %d bytes", maxBytes)
	}
	return b, nil
}
