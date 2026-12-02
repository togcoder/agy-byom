package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
)

const (
	cloudCodeDailyUpstream = "https://daily-cloudcode-pa.googleapis.com"
	cloudCodeProdUpstream  = "https://cloudcode-pa.googleapis.com"
	aiCodeDefaultUpstream  = "https://aicode.googleapis.com"
)

type cloudCodeClient struct {
	mu             sync.RWMutex
	preferredURL   string
	overrideURL    string // for unit tests
	aiCodeOverride string // for unit tests
}

func newCloudCodeClient() *cloudCodeClient {
	return &cloudCodeClient{
		preferredURL: cloudCodeDailyUpstream,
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
	if c.preferredURL == cloudCodeProdUpstream {
		return []string{cloudCodeProdUpstream, cloudCodeDailyUpstream}
	}
	return []string{cloudCodeDailyUpstream, cloudCodeProdUpstream}
}

func (c *cloudCodeClient) setPreferred(u string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.overrideURL == "" {
		c.preferredURL = u
	}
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

// sanitizeCloudCodeRequestBody strips only signatures that this proxy itself
// encoded. All parse/decompression failures fail open and preserve the input.
func sanitizeCloudCodeRequestBody(raw []byte, contentEncoding string) (out []byte, strippedEncoding bool, modified bool) {
	isGzip := strings.EqualFold(strings.TrimSpace(contentEncoding), "gzip")
	if !isGzip && !bytes.Contains(raw, []byte("thoughtSignature")) && !bytes.Contains(raw, []byte("thought_signature")) {
		return raw, false, false
	}

	decoded := raw
	if isGzip {
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return raw, false, false
		}
		const maxRequestBytes = 32 << 20
		decoded, err = io.ReadAll(io.LimitReader(gz, maxRequestBytes+1))
		closeErr := gz.Close()
		if err != nil || closeErr != nil || len(decoded) > maxRequestBytes {
			return raw, false, false
		}
	}

	var doc any
	if err := json.Unmarshal(decoded, &doc); err != nil {
		return raw, false, false
	}
	if !sanitizeCloudCodeValue(doc) {
		return raw, false, false
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return raw, false, false
	}
	return out, isGzip, true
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
			s.proxyUpstreamAndMutateJSON(w, r, upstreams, true, InjectBYOMModelsIntoCatalog)
			return
		case "/v1internal:listExperiments":
			s.proxyUpstreamAndMutateJSON(w, r, upstreams, true, InjectOrchestratorRolesIntoExperiments)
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
	InjectOrchestratorRolesIntoAICodeConfig(doc, s.store.Get())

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
	InjectOrchestratorRolesIntoAICodeConfig(doc, s.store.Get())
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
	reqBody, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request"})
		return
	}

	forwardRequest := r
	if isCloudCodeGenerationRequest(r) {
		var strippedEncoding bool
		reqBody, strippedEncoding, _ = sanitizeCloudCodeRequestBody(reqBody, r.Header.Get("Content-Encoding"))
		if strippedEncoding {
			forwardRequest = r.Clone(r.Context())
			forwardRequest.Header = r.Header.Clone()
			forwardRequest.Header.Del("Content-Encoding")
		}
	}

	resp, usedUpstream, err := s.doUpstreamRequest(forwardRequest, upstreams, reqBody, true)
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
		// Fallback to secondary host if primary returns auth/not-found/5xx
		shouldRetry := idx < len(upstreams)-1 && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound || resp.StatusCode >= 500)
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

// InjectBYOMModelsIntoCatalog injects enabled agy-byom models (e.g. MiniMax M3.1 Flash
// and Qwen 4 Max) directly into Antigravity Desktop App's FetchAvailableModelsResponse
// so they appear side-by-side with native Gemini models in the model picker.
func InjectBYOMModelsIntoCatalog(doc map[string]any, cfg config.Config) {
	modelsMap, ok := doc["models"].(map[string]any)
	if !ok || modelsMap == nil {
		modelsMap = map[string]any{}
		doc["models"] = modelsMap
	}

	// Find unused MODEL_PLACEHOLDER_M334..M365 enum slots
	usedSlots := map[string]bool{}
	for _, v := range modelsMap {
		if m, ok := v.(map[string]any); ok {
			if slot, _ := m["model"].(string); slot != "" {
				usedSlots[slot] = true
			}
		}
	}
	nextSlot := 334
	allocSlot := func() string {
		for nextSlot <= 365 {
			s := fmt.Sprintf("MODEL_PLACEHOLDER_M%d", nextSlot)
			nextSlot++
			if !usedSlots[s] {
				usedSlots[s] = true
				return s
			}
		}
		return ""
	}

	groupedMap, hasGrouped := doc["groupedModels"].(map[string]any)
	useGrouped := hasGrouped && len(groupedMap) > 0

	var addedKeys []string

	for _, p := range cfg.Providers {
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			if !m.Enabled {
				continue
			}
			alias := byomModelAlias(m)
			displayName := m.Name
			if displayName == "" {
				displayName = m.ID
			}
			baseKey := "byom/" + alias

			levels := pickDisplayThinkingLevels(m)
			if useGrouped && m.Reasoning && len(levels) > 1 {
				var groupLevels []map[string]any
				var highKey string
				var defaultSuffix string
				var otherKeys []string
				for _, lvl := range levels {
					slot := allocSlot()
					if slot == "" {
						break
					}
					variantKey := baseKey + "-" + lvl.suffix
					modelsMap[variantKey] = buildCatalogModelEntry(slot, m, cfg, fmt.Sprintf("%s (%s)", displayName, lvl.display), lvl.suffix, lvl.levelNum)
					if defaultSuffix == "" {
						defaultSuffix = lvl.suffix
					}
					if lvl.suffix == "high" {
						highKey = variantKey
						defaultSuffix = "high"
					} else {
						otherKeys = append(otherKeys, variantKey)
					}
					groupLevels = append(groupLevels, map[string]any{
						"thinkingSuffix":      lvl.suffix,
						"thinkingDisplayName": lvl.display,
					})
				}
				// Place High first in agentModelSorts so High is selected by default
				if highKey != "" {
					addedKeys = append(addedKeys, highKey)
				}
				addedKeys = append(addedKeys, otherKeys...)
				if len(groupLevels) > 0 {
					groupedMap[baseKey] = map[string]any{
						"displayName":             displayName,
						"defaultThinkingSuffix":   defaultSuffix,
						"supportedThinkingLevels": groupLevels,
					}
				}
			} else {
				slot := allocSlot()
				if slot == "" {
					continue
				}
				defSuffix := strings.ToLower(strings.TrimSpace(m.Thinking.DefaultLevel))
				if defSuffix == "" {
					defSuffix = "high"
				}
				modelsMap[baseKey] = buildCatalogModelEntry(slot, m, cfg, displayName, defSuffix, defaultThinkingLevelNum(m))
				addedKeys = append(addedKeys, baseKey)
			}
		}
	}

	if len(addedKeys) == 0 {
		return
	}

	// Opt-in: inject Antigravity's tier-gated "Orchestrator" mode selector so
	// accounts whose catalog lacks it (e.g., free tiers) can use the feature.
	// The UI only enables the mode (and its settings section) when the catalog
	// holds an enabled gemini-pro-orchestrator* entry; planner/executor then
	// default to the BYOM models injected into orchestrator-model-roles.
	if orch := firstOrchestratorModel(cfg); cfg.Antigravity.UnlockOrchestrator && orch != nil {
		const placeholderKey = "gemini-pro-orchestrator"
		if _, exists := modelsMap[placeholderKey]; !exists {
			if slot := allocSlot(); slot != "" {
				defSuffix := strings.ToLower(strings.TrimSpace(orch.Thinking.DefaultLevel))
				if defSuffix == "" {
					defSuffix = "high"
				}
				entry := buildCatalogModelEntry(slot, *orch, cfg, "Orchestrator", defSuffix, defaultThinkingLevelNum(*orch))
				entry["recommended"] = false
				modelsMap[placeholderKey] = entry
				addedKeys = append(addedKeys, placeholderKey)
			}
		}
	}

	// Add injected model IDs to Recommended agentModelSorts so they appear in the dropdown
	appendToAgentModelSorts(doc, addedKeys)
}

// firstOrchestratorModel returns the first enabled BYOM model allowed in the
// orchestrator role, used to back the injected Orchestrator mode selector.
func firstOrchestratorModel(cfg config.Config) *config.ModelConfig {
	for i := range cfg.Providers {
		p := &cfg.Providers[i]
		if !p.Enabled {
			continue
		}
		for j := range p.Models {
			m := &p.Models[j]
			if m.Enabled && m.AllowsRole("orchestrator") {
				return m
			}
		}
	}
	return nil
}

func byomModelAlias(m config.ModelConfig) string {
	if m.Alias != "" {
		return m.Alias
	}
	return strings.ToLower(m.ID)
}

func enabledBYOMKeysForRole(cfg config.Config, role string) []string {
	var keys []string
	seen := map[string]bool{}
	for _, p := range cfg.Providers {
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			if !m.Enabled || !m.AllowsRole(role) {
				continue
			}
			k := "byom/" + byomModelAlias(m)
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	return keys
}

// InjectOrchestratorRolesIntoExperiments adds enabled BYOM model base IDs to the
// `orchestrator-model-roles` Mendel flag returned by `/v1internal:listExperiments`
// so they pass Antigravity UI's Orchestrator (Planner) & Executor allowlists
// alongside native models without patching app binaries.
func InjectOrchestratorRolesIntoExperiments(doc map[string]any, cfg config.Config) {
	flags, _ := doc["flags"].([]any)
	doc["flags"] = injectOrchestratorRolesFlagList(flags, cfg)
}

// InjectOrchestratorRolesIntoAICodeConfig updates `experimentConfig.experimentFlags`
// on AICode `/v1alpha:fetchConfig` responses (used when CCPA accounts route Mendel
// flag polling through AICode instead of `/v1internal:listExperiments`).
func InjectOrchestratorRolesIntoAICodeConfig(doc map[string]any, cfg config.Config) {
	expCfg, ok := doc["experimentConfig"].(map[string]any)
	if !ok || expCfg == nil {
		expCfg = map[string]any{}
		doc["experimentConfig"] = expCfg
	}
	flags, _ := expCfg["experimentFlags"].([]any)
	expCfg["experimentFlags"] = injectOrchestratorRolesFlagList(flags, cfg)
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
	orchKeys := enabledBYOMKeysForRole(cfg, "orchestrator")
	execKeys := enabledBYOMKeysForRole(cfg, "executor")
	if len(orchKeys) == 0 && len(execKeys) == 0 {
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
		{suffix: "low", display: "Low", levelNum: 1},
		{suffix: "medium", display: "Medium", levelNum: 2},
		{suffix: "high", display: "High", levelNum: 3},
		{suffix: "xhigh", display: "Extra", levelNum: 4},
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
		if supported[spec.suffix] {
			out = append(out, spec)
		}
	}
	if len(out) == 0 {
		return []thinkingLevelSpec{{suffix: "high", display: "High", levelNum: 3}}
	}
	return out
}

func defaultThinkingLevelNum(m config.ModelConfig) int {
	switch strings.ToLower(m.Thinking.DefaultLevel) {
	case "minimal", "low":
		return 1
	case "medium":
		return 2
	case "xhigh", "max":
		return 4
	default:
		return 3
	}
}

func buildCatalogModelEntry(slot string, m config.ModelConfig, cfg config.Config, displayName string, effortSuffix string, thinkingLevel int) map[string]any {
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

	modelURL := "gemini-api://" + m.ID
	if m.Reasoning && effortSuffix != "" {
		modelURL += "@" + effortSuffix
	}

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
	if m.Reasoning {
		entry["thinkingLevel"] = thinkingLevel
	}
	return entry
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
		if lk == "host" || lk == "connection" || lk == "content-length" || lk == "transfer-encoding" {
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
