package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/auth"
	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
)

// protectAdminAPI blocks DNS rebinding (Host check), cross-site browser requests
// (Origin + Sec-Fetch-Site + Content-Type checks), while permitting same-origin
// Web UI calls and non-browser loopback CLI/MCP clients.
func (s *Server) protectAdminAPI(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isAllowedLoopbackHost(r.Host) {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": "non-loopback Host header blocked for security",
			})
			return
		}
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": "cross-site admin API request blocked for security",
			})
			return
		}
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" && !isLoopbackOrigin(origin) {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": "cross-origin admin API request blocked for security",
			})
			return
		}
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		}
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete {
			ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
			if ct != "" && !strings.HasPrefix(ct, "application/json") {
				writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{
					"error": "Content-Type must be application/json",
				})
				return
			}
		}
		next(w, r)
	}
}

func isAllowedLoopbackHost(hostHeader string) bool {
	raw := strings.TrimSpace(hostHeader)
	if raw == "" {
		return false
	}
	host := raw
	if h, _, err := net.SplitHostPort(raw); err == nil {
		host = h
	} else if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(raw, "["), "]")
	}
	return isLoopbackHostname(host)
}

func isLoopbackOrigin(origin string) bool {
	l := strings.ToLower(origin)
	return strings.HasPrefix(l, "http://127.0.0.1:") ||
		strings.HasPrefix(l, "http://localhost:") ||
		strings.HasPrefix(l, "http://[::1]:") ||
		l == "http://127.0.0.1" ||
		l == "http://localhost" ||
		l == "http://[::1]"
}

func (s *Server) handleOverview(w http.ResponseWriter, _ *http.Request) {
	cfg := s.store.Get()
	providerIDs := make([]string, 0, len(cfg.Providers))
	type modelBadge struct {
		Ref           string   `json:"ref"`
		Alias         string   `json:"alias"`
		Name          string   `json:"name"`
		ProviderID    string   `json:"providerId"`
		ProviderName  string   `json:"providerName"`
		Enabled       bool     `json:"enabled"`
		Inputs        []string `json:"inputs"`
		ContextWindow int      `json:"contextWindow"`
		MaxTokens     int      `json:"maxTokens"`
		Tags          []string `json:"tags"`
	}
	models := make([]modelBadge, 0)
	for _, p := range cfg.Providers {
		providerIDs = append(providerIDs, p.ID)
		for _, m := range p.Models {
			models = append(models, modelBadge{
				Ref:           p.ID + "/" + m.ID,
				Alias:         m.Alias,
				Name:          m.Name,
				ProviderID:    p.ID,
				ProviderName:  p.Name,
				Enabled:       p.Enabled && m.Enabled,
				Inputs:        m.Inputs,
				ContextWindow: m.ContextWindow,
				MaxTokens:     m.MaxTokens,
				Tags:          m.Tags,
			})
		}
	}

	chatgptAccounts, _ := s.siwc.List()
	chatgptPool, _ := s.siwc.PoolConfig()

	writeJSON(w, http.StatusOK, map[string]any{
		"version":         "1.3.0",
		"uptimeSec":       int64(time.Since(s.startedAt).Seconds()),
		"endpoint":        antigravity.EndpointBase(cfg),
		"configPath":      s.store.Path(),
		"inFlight":        s.guard.InFlight(),
		"health":          s.guard.Snapshot(providerIDs),
		"models":          models,
		"routing":         cfg.Routing,
		"guardrails":      cfg.Guardrails,
		"antigravity":     antigravity.GetSyncStatus(cfg),
		"chatgptAccounts": chatgptAccounts,
		"chatgptPool":     chatgptPool,
		"summary":         s.telemetry.Summary(60),
	})
}

func (s *Server) handleGetConfig(w http.ResponseWriter, _ *http.Request) {
	// SecretString.MarshalJSON automatically masks all API keys!
	cfg := s.store.Get()
	writeJSON(w, http.StatusOK, map[string]any{
		"config":     cfg,
		"configPath": s.store.Path(),
		"endpoint":   antigravity.EndpointBase(cfg),
	})
}

func (s *Server) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	var incoming config.Config
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&incoming); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}
	updated, err := s.store.UpdateFromAPI(incoming)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.guard.UpdateConfig(updated.Guardrails)

	syncParam := strings.TrimSpace(r.URL.Query().Get("sync"))
	if syncParam == "1" || strings.EqualFold(syncParam, "true") {
		st, serr := antigravity.ApplySync(updated)
		if serr != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":              true,
				"config":          updated,
				"synced":          false,
				"settingsChanged": false,
				"syncError":       serr.Error(),
				"antigravity":     antigravity.GetSyncStatus(updated),
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"config":          updated,
			"synced":          true,
			"settingsChanged": st.SettingsChanged,
			"antigravity":     st,
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"config":      updated,
		"antigravity": antigravity.GetSyncStatus(updated),
	})
}

type providerActionReq struct {
	ProviderID    string            `json:"providerId"`
	ModelID       string            `json:"modelId"`
	BaseURL       string            `json:"baseUrl"`
	API           string            `json:"api"`
	AuthType      string            `json:"auth"`
	APIKey        string            `json:"apiKey"`
	AccountID     string            `json:"accountId"`
	CustomHeaders map[string]string `json:"customHeaders"`
}

func isMaskedInput(v string) bool {
	return v == "" || strings.Contains(v, "••••") || v == "[REDACTED]"
}

func resolveActionProvider(cfg config.Config, req providerActionReq) (config.ProviderConfig, string, error) {
	var saved *config.ProviderConfig
	for i := range cfg.Providers {
		if cfg.Providers[i].ID == req.ProviderID {
			saved = &cfg.Providers[i]
			break
		}
	}

	// Saved-only lookup (e.g. CLI `doctor` or Overview probe button)
	if strings.TrimSpace(req.BaseURL) == "" && strings.TrimSpace(req.AuthType) != "chatgpt-oauth" {
		if saved == nil {
			return config.ProviderConfig{}, "", errors.New("provider not found")
		}
		modelID := strings.TrimSpace(req.ModelID)
		if modelID == "" && len(saved.Models) > 0 {
			modelID = saved.Models[0].ID
		}
		if err := config.ValidateUpstreamURL(saved.BaseURL, cfg.Server.AllowInsecureLAN); err != nil {
			return config.ProviderConfig{}, "", err
		}
		return *saved, modelID, nil
	}

	api := config.NormalizeAPIType(req.API)
	if api == "" {
		api = "anthropic-messages"
	}
	authType := strings.TrimSpace(req.AuthType)
	if authType == "siwc" {
		authType = "chatgpt-oauth"
	}
	if authType == "" {
		if api == "openai-compatible" || api == "openai-responses" {
			authType = "bearer"
		} else {
			authType = "apiKey"
		}
	}
	baseURL := strings.TrimSpace(req.BaseURL)
	if authType == "chatgpt-oauth" {
		api = "openai-responses"
		if baseURL == "" {
			baseURL = auth.DefaultSIWCResourceURL
		}
	}
	key := req.APIKey
	if isMaskedInput(key) && saved != nil {
		key = saved.APIKey.Expose()
	} else if strings.Contains(key, "••••") || key == "[REDACTED]" {
		return config.ProviderConfig{}, "", errors.New("replace masked API key placeholder with a real key before testing")
	}

	hdrs := make(map[string]string, len(req.CustomHeaders))
	for hk, hv := range req.CustomHeaders {
		if isMaskedInput(hv) && saved != nil {
			if pv, ok := saved.CustomHeaders[hk]; ok {
				hv = pv
			}
		}
		if strings.TrimSpace(hk) != "" {
			hdrs[hk] = hv
		}
	}

	accountID := strings.TrimSpace(req.AccountID)
	if accountID == "" && saved != nil {
		accountID = saved.AccountID
	}

	prov := config.ProviderConfig{
		ID:            req.ProviderID,
		BaseURL:       baseURL,
		API:           api,
		AuthType:      authType,
		APIKey:        config.NewSecret(key),
		AccountID:     accountID,
		CustomHeaders: hdrs,
	}
	if err := config.ValidateUpstreamURL(prov.BaseURL, cfg.Server.AllowInsecureLAN); err != nil {
		return config.ProviderConfig{}, "", err
	}
	modelID := strings.TrimSpace(req.ModelID)
	if modelID == "" && saved != nil && len(saved.Models) > 0 {
		modelID = saved.Models[0].ID
	}
	return prov, modelID, nil
}

func buildModelsListURL(baseURL string) string {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	switch {
	case strings.HasSuffix(b, "/chat/completions"):
		return strings.TrimSuffix(b, "/chat/completions") + "/models"
	case strings.HasSuffix(b, "/responses"):
		return strings.TrimSuffix(b, "/responses") + "/models"
	case strings.HasSuffix(b, "/v1/messages"):
		return strings.TrimSuffix(b, "/messages") + "/models"
	case hasVersionedOrOpenAISuffix(b):
		return b + "/models"
	default:
		return b + "/v1/models"
	}
}

func (s *Server) noRedirectClient() http.Client {
	c := *s.httpClient
	c.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return errors.New("redirects are disabled for provider connectivity checks")
	}
	return c
}

func (s *Server) handleDiscoverModels(w http.ResponseWriter, r *http.Request) {
	var req providerActionReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	cfg := s.store.Get()
	prov, _, err := resolveActionProvider(cfg, req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	if prov.AuthType == "chatgpt-oauth" {
		// ChatGPT accounts: mode-aware listing (Codex backend vs SIWC /models)
		// with automatic 401 refresh, via the auth manager.
		models, acc, ferr := s.siwc.FetchModels(ctx, prov.AccountID)
		if ferr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": ferr.Error()})
			return
		}
		endpoint := strings.TrimRight(s.siwc.ResourceURL(), "/") + "/models"
		if acc.AuthMode == auth.AuthModeCodex {
			endpoint = strings.TrimRight(s.siwc.CodexBaseURL(), "/") + "/models"
		}
		out := make([]map[string]string, 0, len(models))
		for _, m := range models {
			out = append(out, map[string]string{"id": m.ID, "name": m.Name})
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "endpoint": endpoint, "models": out})
		return
	}

	endpoint := buildModelsListURL(prov.BaseURL)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if prov.API == "anthropic-messages" {
		httpReq.Header.Set("anthropic-version", anthropicVersion)
	}
	applyProviderAuth(httpReq, prov)

	client := s.noRedirectClient()
	resp, err := client.Do(httpReq)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": redactProviderSecrets(err.Error(), prov)})
		return
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 400 {
		msg := redactProviderSecrets(strings.TrimSpace(string(body)), prov)
		if len(msg) > 260 {
			msg = msg[:260]
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("HTTP %d: %s", resp.StatusCode, msg)})
		return
	}

	type discoveredModel struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	var parsed struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
			Name        string `json:"name"`
		} `json:"data"`
		Models []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "upstream /models did not return JSON"})
		return
	}

	seen := map[string]bool{}
	out := make([]discoveredModel, 0, len(parsed.Data)+len(parsed.Models))
	for _, m := range parsed.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = strings.TrimSpace(m.Name)
		}
		if name == "" {
			name = id
		}
		out = append(out, discoveredModel{ID: id, Name: name})
	}
	for _, m := range parsed.Models {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			id = strings.TrimSpace(m.Name)
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = id
		}
		out = append(out, discoveredModel{ID: id, Name: name})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"endpoint": endpoint,
		"models":   out,
	})
}

// hydrateActionAuth fills bearer credentials for probe/discover actions and
// returns ChatGPT token metadata (nil for non-ChatGPT providers) so callers
// can route Codex-backend accounts to the right endpoint and headers.
func (s *Server) hydrateActionAuth(ctx context.Context, prov *config.ProviderConfig) (*auth.TokenInfo, error) {
	if prov.AuthType == "chatgpt-oauth" {
		ti, err := s.siwc.TokenForAccount(ctx, prov.AccountID)
		if err != nil {
			return nil, err
		}
		prov.AuthType = "bearer"
		prov.APIKey = config.NewSecret(ti.AccessToken)
		if strings.TrimSpace(prov.BaseURL) == "" {
			if ti.AuthMode == auth.AuthModeCodex {
				prov.BaseURL = auth.DefaultCodexBaseURL
			} else {
				prov.BaseURL = auth.DefaultSIWCResourceURL
			}
		}
		return &ti, nil
	}
	if (prov.API == "openai-compatible" || prov.API == "openai-responses") && prov.AuthType == "" {
		prov.AuthType = "bearer"
	}
	return nil, nil
}

func (s *Server) doProviderProbe(
	ctx context.Context,
	prov config.ProviderConfig,
	endpoint string,
	payload map[string]any,
	ti *auth.TokenInfo,
) (int, int64, []byte, error) {
	b, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return 0, 0, nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if prov.API == "anthropic-messages" {
		httpReq.Header.Set("anthropic-version", anthropicVersion)
	}
	if ti != nil && ti.AuthMode == auth.AuthModeCodex {
		httpReq.Header.Set("Accept", "text/event-stream")
		auth.ApplyCodexHeaders(httpReq, ti.ChatGPTAccountID, derivePromptCacheKey(prov.ID, fmt.Sprint(payload["model"]), "", 0))
	}
	applyProviderAuth(httpReq, prov)

	start := time.Now()
	testClient := s.noRedirectClient()
	resp, err := testClient.Do(httpReq)
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		return 0, latencyMs, nil, errors.New(redactProviderSecrets(err.Error(), prov))
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	return resp.StatusCode, latencyMs, respBody, nil
}

func (s *Server) handleTestProvider(w http.ResponseWriter, r *http.Request) {
	var req providerActionReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	cfg := s.store.Get()
	prov, modelID, err := resolveActionProvider(cfg, req)
	if err != nil {
		status := http.StatusBadRequest
		if err.Error() == "provider not found" {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	if modelID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "add or select at least one model ID before probing"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	isSIWC := prov.AuthType == "chatgpt-oauth"
	provCopy := prov
	ti, err := s.hydrateActionAuth(ctx, &provCopy)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "providerId": prov.ID, "modelId": modelID, "error": err.Error()})
		return
	}
	isCodex := ti != nil && ti.AuthMode == auth.AuthModeCodex

	var testPayload map[string]any
	var endpoint string
	switch prov.API {
	case "openai-compatible":
		endpoint = buildOpenAIChatURL(provCopy.BaseURL)
		testPayload = map[string]any{
			"model":                 modelID,
			"max_completion_tokens": 32,
			"messages": []map[string]any{{
				"role":    "user",
				"content": "Reply with exactly: OK",
			}},
		}
	case "openai-responses":
		endpoint = buildOpenAIResponsesURL(provCopy.BaseURL)
		testPayload = map[string]any{
			"model":  modelID,
			"store":  false,
			"stream": false,
			"input": []map[string]any{{
				"role":    "user",
				"content": "Reply with exactly: OK",
			}},
		}
		if !isSIWC {
			testPayload["max_output_tokens"] = 32
		}
		if isCodex {
			endpoint = s.siwc.CodexResponsesURL()
			testPayload["stream"] = true
			testPayload["instructions"] = "You are a helpful coding assistant."
			testPayload["input"] = []map[string]any{{
				"type": "message",
				"role": "user",
				"content": []map[string]any{{
					"type": "input_text",
					"text": "Reply with exactly: OK",
				}},
			}}
		}
	default:
		endpoint = buildAnthropicMessagesURL(provCopy.BaseURL)
		testPayload = map[string]any{
			"model":      modelID,
			"max_tokens": 32,
			"messages": []map[string]any{{
				"role":    "user",
				"content": "Reply with exactly: OK",
			}},
		}
	}

	statusCode, latencyMs, respBody, err := s.doProviderProbe(ctx, provCopy, endpoint, testPayload, ti)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"providerId": prov.ID,
			"modelId":    modelID,
			"latencyMs":  latencyMs,
			"error":      err.Error(),
		})
		return
	}

	if statusCode >= 400 {
		msg := redactProviderSecrets(strings.TrimSpace(string(respBody)), provCopy)
		if isSIWC {
			msg = auth.FormatSIWCError(statusCode, respBody).Error()
		} else if len(msg) > 300 {
			msg = msg[:300]
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"providerId": prov.ID,
			"modelId":    modelID,
			"statusCode": statusCode,
			"latencyMs":  latencyMs,
			"error":      fmt.Sprintf("HTTP %d: %s", statusCode, msg),
		})
		return
	}

	var parsed struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage struct {
			InputTokens      int `json:"input_tokens"`
			OutputTokens     int `json:"output_tokens"`
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if isCodex {
		collected, cerr := protocol.CollectResponsesSSE(bytes.NewReader(respBody))
		if cerr != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":         false,
				"providerId": prov.ID,
				"modelId":    modelID,
				"statusCode": statusCode,
				"latencyMs":  latencyMs,
				"error":      cerr.Error(),
			})
			return
		}
		if collected != nil {
			parsed.ID = collected.ID
			parsed.Model = collected.Model
			if collected.Usage != nil {
				parsed.Usage.InputTokens = collected.Usage.InputTokens
				parsed.Usage.OutputTokens = collected.Usage.OutputTokens
			}
		}
	} else {
		_ = json.Unmarshal(respBody, &parsed)
	}
	inTok := parsed.Usage.InputTokens
	if inTok == 0 {
		inTok = parsed.Usage.PromptTokens
	}
	outTok := parsed.Usage.OutputTokens
	if outTok == 0 {
		outTok = parsed.Usage.CompletionTokens
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"providerId":   prov.ID,
		"modelId":      modelID,
		"statusCode":   statusCode,
		"latencyMs":    latencyMs,
		"responseId":   parsed.ID,
		"inputTokens":  inTok,
		"outputTokens": outTok,
	})
}

// handleTestTools verifies whether a provider/model supports Antigravity-style
// function calling end-to-end by requesting a single ping_check tool call.
func (s *Server) handleTestTools(w http.ResponseWriter, r *http.Request) {
	var req providerActionReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	cfg := s.store.Get()
	prov, modelID, err := resolveActionProvider(cfg, req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if modelID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "add or select at least one model ID before testing tools"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	isSIWC := prov.AuthType == "chatgpt-oauth"
	provCopy := prov
	ti, err := s.hydrateActionAuth(ctx, &provCopy)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "providerId": prov.ID, "modelId": modelID, "error": err.Error()})
		return
	}
	isCodex := ti != nil && ti.AuthMode == auth.AuthModeCodex

	gReq := &protocol.GeminiRequest{
		Tools: []protocol.GeminiTool{{
			FunctionDeclarations: []protocol.GeminiFunctionDeclaration{{
				Name:        "ping_check",
				Description: "Echo back a short status check message.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"message": map[string]any{"type": "string"},
					},
					"required": []string{"message"},
				},
			}},
		}},
		ToolConfig: &protocol.GeminiToolConfig{
			FunctionCallingConfig: &protocol.GeminiFunctionCallingConfig{
				Mode:                 "ANY",
				AllowedFunctionNames: []string{"ping_check"},
			},
		},
		Contents: []protocol.GeminiContent{{
			Role:  "user",
			Parts: []protocol.GeminiPart{{Text: "Call the ping_check tool with message \"ok\"."}},
		}},
	}
	tOpts := protocol.TranslateOptions{
		Model: config.ModelConfig{
			ID:            modelID,
			SupportsTools: true,
			MaxTokens:     1024,
			DefaultMaxOut: 1024,
		},
		Stream: false,
	}

	var endpoint string
	var payloadMap map[string]any
	switch prov.API {
	case "openai-compatible":
		endpoint = buildOpenAIChatURL(provCopy.BaseURL)
		oReq, err := protocol.GeminiToOpenAI(gReq, tOpts)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		raw, _ := json.Marshal(oReq)
		_ = json.Unmarshal(raw, &payloadMap)
	case "openai-responses":
		endpoint = buildOpenAIResponsesURL(provCopy.BaseURL)
		if isCodex {
			endpoint = s.siwc.CodexResponsesURL()
		}
		rReq, err := protocol.GeminiToResponses(gReq, protocol.ResponsesOptions{
			TranslateOptions: tOpts,
			OfficialOpenAI:   isSIWC || isOfficialOpenAIBase(provCopy.BaseURL),
			Subscription:     isSIWC && !isCodex,
			CodexBackend:     isCodex,
		})
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		raw, _ := json.Marshal(rReq)
		_ = json.Unmarshal(raw, &payloadMap)
	default:
		endpoint = buildAnthropicMessagesURL(provCopy.BaseURL)
		aReq, err := protocol.GeminiToAnthropic(gReq, tOpts)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		raw, _ := json.Marshal(aReq)
		_ = json.Unmarshal(raw, &payloadMap)
	}

	statusCode, latencyMs, respBody, err := s.doProviderProbe(ctx, provCopy, endpoint, payloadMap, ti)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": false, "providerId": prov.ID, "modelId": modelID, "latencyMs": latencyMs, "error": err.Error(),
		})
		return
	}
	if statusCode >= 400 {
		msg := redactProviderSecrets(strings.TrimSpace(string(respBody)), provCopy)
		if isSIWC {
			msg = auth.FormatSIWCError(statusCode, respBody).Error()
		} else if len(msg) > 300 {
			msg = msg[:300]
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": false, "providerId": prov.ID, "modelId": modelID, "statusCode": statusCode, "latencyMs": latencyMs,
			"error": fmt.Sprintf("HTTP %d: %s", statusCode, msg),
		})
		return
	}

	var gResp *protocol.GeminiResponse
	var parseErr error
	switch prov.API {
	case "openai-compatible":
		var oResp protocol.OpenAIResponse
		if json.Unmarshal(respBody, &oResp) == nil {
			if parseErr = protocol.ValidateOpenAIUnary(&oResp); parseErr == nil {
				gResp, _ = protocol.OpenAIUnaryToGemini(&oResp, modelID)
			}
		}
	case "openai-responses":
		if isCodex {
			var collected *protocol.ResponsesObject
			collected, parseErr = protocol.CollectResponsesSSE(bytes.NewReader(respBody))
			if parseErr == nil {
				gResp, _, parseErr = protocol.ResponsesUnaryToGemini(collected, modelID, true)
			}
		} else {
			var rResp protocol.ResponsesObject
			if json.Unmarshal(respBody, &rResp) == nil {
				gResp, _, parseErr = protocol.ResponsesUnaryToGemini(&rResp, modelID, isSIWC || isOfficialOpenAIBase(provCopy.BaseURL))
			}
		}
	default:
		var aResp protocol.AnthropicResponse
		if json.Unmarshal(respBody, &aResp) == nil {
			gResp, _ = protocol.AnthropicUnaryToGemini(&aResp, modelID)
		}
	}

	toolCalled := false
	toolName := ""
	if gResp != nil {
		for _, c := range gResp.Candidates {
			if c.Content == nil {
				continue
			}
			for _, p := range c.Content.Parts {
				if p.FunctionCall != nil {
					toolCalled = true
					toolName = p.FunctionCall.Name
					break
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         toolCalled,
		"toolCalled": toolCalled,
		"toolName":   toolName,
		"providerId": prov.ID,
		"modelId":    modelID,
		"statusCode": statusCode,
		"latencyMs":  latencyMs,
		"error": func() string {
			if toolCalled {
				return ""
			}
			if parseErr != nil {
				return parseErr.Error()
			}
			return "upstream accepted request but did not emit a tool call"
		}(),
	})
}

type localRuntimeCandidate struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"`
	API     string `json:"api"`
}

var defaultLocalRuntimes = []localRuntimeCandidate{
	{ID: "ollama", Name: "Ollama (Local)", BaseURL: "http://127.0.0.1:11434/v1", API: "openai-compatible"},
	{ID: "lmstudio", Name: "LM Studio (Local)", BaseURL: "http://127.0.0.1:1234/v1", API: "openai-compatible"},
	{ID: "vllm", Name: "vLLM (Local)", BaseURL: "http://127.0.0.1:8000/v1", API: "openai-compatible"},
	{ID: "llamacpp", Name: "llama.cpp (Local)", BaseURL: "http://127.0.0.1:8080/v1", API: "openai-compatible"},
}

func (s *Server) handleDetectLocal(w http.ResponseWriter, r *http.Request) {
	type detectedRuntime struct {
		ID      string   `json:"id"`
		Name    string   `json:"name"`
		BaseURL string   `json:"baseUrl"`
		API     string   `json:"api"`
		Models  []string `json:"models"`
	}
	client := &http.Client{Timeout: 450 * time.Millisecond}
	found := make([]detectedRuntime, 0)
	for _, cand := range defaultLocalRuntimes {
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, cand.BaseURL+"/models", nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		resp.Body.Close()
		if resp.StatusCode >= 400 {
			continue
		}
		var parsed struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &parsed) != nil {
			continue
		}
		models := make([]string, 0, len(parsed.Data))
		for _, m := range parsed.Data {
			if id := strings.TrimSpace(m.ID); id != "" {
				models = append(models, id)
			}
		}
		found = append(found, detectedRuntime{
			ID:      cand.ID,
			Name:    cand.Name,
			BaseURL: cand.BaseURL,
			API:     cand.API,
			Models:  models,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"runtimes": found,
	})
}

func (s *Server) handleChatGPTAccounts(w http.ResponseWriter, _ *http.Request) {
	accounts, err := s.siwc.List()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	pool, _ := s.siwc.PoolConfig()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"accounts": accounts,
		"pool":     pool,
		"signIn":   s.siwc.SignInStatus(),
	})
}

// handleChatGPTPool updates the account-pool strategy / sticky limit.
func (s *Server) handleChatGPTPool(w http.ResponseWriter, r *http.Request) {
	var body auth.PoolConfig
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	pool, err := s.siwc.SetPoolConfig(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pool": pool})
}

// handleChatGPTToggle enables/disables one account for pool selection.
func (s *Server) handleChatGPTToggle(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID string `json:"accountId"`
		Enabled   bool   `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil || strings.TrimSpace(body.AccountID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "accountId is required"})
		return
	}
	accounts, err := s.siwc.SetAccountEnabled(strings.TrimSpace(body.AccountID), body.Enabled)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accounts": accounts})
}

// handleChatGPTReorder assigns pool priority following the given ID order.
func (s *Server) handleChatGPTReorder(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Order      []string `json:"order"`
		AccountIDs []string `json:"accountIds"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	order := body.Order
	if len(order) == 0 {
		order = body.AccountIDs
	}
	if len(order) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "order (array of account IDs) is required"})
		return
	}
	accounts, err := s.siwc.ReorderAccounts(order)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accounts": accounts})
}

// handleChatGPTResetCooldown clears cooldowns for one account (empty = all).
func (s *Server) handleChatGPTResetCooldown(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID string `json:"accountId"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
	accounts, err := s.siwc.ResetCooldown(strings.TrimSpace(body.AccountID))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accounts": accounts})
}

// handleChatGPTSignIn starts the OAuth flow in the background and returns
// immediately; clients poll /api/v1/chatgpt/signin/status for progress. Holding
// the HTTP request open for the full browser wait broke behind the sidecar
// proxy's 180s timeout while the flow itself allows 10 minutes.
func (s *Server) handleChatGPTSignIn(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID string `json:"accountId"`
		Reconsent bool   `json:"reconsent"`
		Mode      string `json:"mode"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
	mode := strings.ToLower(strings.TrimSpace(body.Mode))
	if mode == "" {
		mode = auth.AuthModeCodex
	}
	st, err := s.siwc.BeginSignInWithMode(strings.TrimSpace(body.AccountID), body.Reconsent, mode, nil)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "conflict": true, "error": err.Error(), "status": s.siwc.SignInStatus()})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "status": st})
}

// handleChatGPTImportCodex imports an existing Codex CLI login. The path is
// fixed (~/.codex/auth.json) — never taken from the request body.
func (s *Server) handleChatGPTImportCodex(w http.ResponseWriter, _ *http.Request) {
	acc, err := s.siwc.ImportCodexAuthFile("")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	accounts, _ := s.siwc.List()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "account": acc, "accounts": accounts})
}

func (s *Server) handleChatGPTSignInStatus(w http.ResponseWriter, _ *http.Request) {
	st := s.siwc.SignInStatus()
	resp := map[string]any{"ok": true, "status": st}
	if st.Status == "success" {
		accounts, _ := s.siwc.List()
		resp["account"] = st.Account
		resp["accounts"] = accounts
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleChatGPTCancel(w http.ResponseWriter, _ *http.Request) {
	cancelled := s.siwc.CancelSignIn()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cancelled": cancelled})
}

func (s *Server) handleChatGPTActivate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID string `json:"accountId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil || strings.TrimSpace(body.AccountID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "accountId is required"})
		return
	}
	accounts, err := s.siwc.Activate(strings.TrimSpace(body.AccountID))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accounts": accounts})
}

func (s *Server) handleChatGPTRemove(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID string `json:"accountId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil || strings.TrimSpace(body.AccountID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "accountId is required"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	accounts, err := s.siwc.Remove(ctx, strings.TrimSpace(body.AccountID))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accounts": accounts})
}

func (s *Server) handleChatGPTModels(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID string `json:"accountId"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	models, acc, err := s.siwc.FetchModels(ctx, strings.TrimSpace(body.AccountID))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	baseURL := auth.DefaultSIWCResourceURL
	if acc.AuthMode == auth.AuthModeCodex {
		baseURL = auth.DefaultCodexBaseURL
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"account":  acc,
		"authMode": acc.AuthMode,
		"baseUrl":  baseURL,
		"models":   models,
	})
}

func (s *Server) handleChatGPTUsage(w http.ResponseWriter, r *http.Request) {
	force := r.URL.Query().Get("force") == "1" || strings.EqualFold(r.URL.Query().Get("force"), "true")
	accountID := strings.TrimSpace(r.URL.Query().Get("accountId"))
	if r.Method == http.MethodPost && r.Body != nil {
		var body struct {
			Force     bool   `json:"force"`
			AccountID string `json:"accountId"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err == nil {
			if body.Force {
				force = true
			}
			if strings.TrimSpace(body.AccountID) != "" {
				accountID = strings.TrimSpace(body.AccountID)
			}
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	if accountID != "" {
		u, err := s.siwc.FetchAccountUsage(ctx, accountID, force)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"accounts": []auth.ChatGPTAccountUsage{u},
		})
		return
	}

	accounts, err := s.siwc.FetchAllChatGPTUsage(ctx, force)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"accounts": accounts,
	})
}

func (s *Server) handleAntigravitySync(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action string `json:"action"` // "apply" or "remove"
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&body)

	cfg := s.store.Get()
	var st antigravity.SyncStatus
	var err error
	if body.Action == "remove" {
		st, err = antigravity.RemoveSync(cfg)
	} else {
		st, err = antigravity.ApplySync(cfg)
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"settingsChanged": st.SettingsChanged,
		"antigravity":     st,
	})
}

func (s *Server) handleLiveEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsub := s.telemetry.Subscribe()
	defer unsub()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "event: request\ndata: %s\n\n", b)
			flusher.Flush()
		case <-ticker.C:
			_, _ = io.WriteString(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) handleResetMetrics(w http.ResponseWriter, _ *http.Request) {
	s.telemetry.Reset()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleResetBreaker(w http.ResponseWriter, _ *http.Request) {
	s.guard.ResetAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
