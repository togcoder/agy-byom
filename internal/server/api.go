package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/auth"
	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/version"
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
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if ok, reason := browserRequestAllowed(r); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": reason})
			return
		}
		// Echo ACAO only for the same-origin Origin; non-browser and
		// vscode-file/webview Origins get no CORS headers.
		if isSameOrigin(origin, r) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		}
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete {
			hasBody := r.ContentLength != 0 || len(r.TransferEncoding) > 0
			ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
			if (hasBody || ct != "") && !strings.HasPrefix(ct, "application/json") {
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
		Hidden        bool     `json:"hidden,omitempty"`
		Inputs        []string `json:"inputs"`
		Reasoning     bool     `json:"reasoning"`
		SupportsTools bool     `json:"supportsTools"`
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
				Hidden:        m.Hidden,
				Inputs:        m.Inputs,
				Reasoning:     m.Reasoning,
				SupportsTools: m.SupportsTools,
				ContextWindow: m.ContextWindow,
				MaxTokens:     m.MaxTokens,
				Tags:          m.Tags,
			})
		}
	}

	chatgptAccounts, _ := s.siwc.List()
	chatgptPool, _ := s.siwc.PoolConfig()

	writeJSON(w, http.StatusOK, map[string]any{
		"version":         version.Version,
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
		"update":          s.updateInfo(),
	})
}

// updateInfo returns the cached update information without any network I/O.
func (s *Server) updateInfo() version.UpdateInfo {
	if s.updateChecker == nil {
		return version.UpdateInfo{CurrentVersion: version.Version}
	}
	return s.updateChecker.Cached()
}

// handleUpdateCheck triggers an on-demand update check and returns the result.
// The request never blocks the gateway for long: the checker has its own
// timeout and fails open when GitHub is unreachable.
func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.CheckForUpdate(ctx))
}

func (s *Server) recordUpdateOutcome(at time.Time, errMsg string, res *version.ApplyResult) {
	s.updateStateMu.Lock()
	s.lastUpdateAttemptAt = at
	s.lastUpdateError = errMsg
	if res != nil {
		cp := *res
		s.lastUpdateResult = &cp
	} else {
		s.lastUpdateResult = nil
	}
	s.updateStateMu.Unlock()
}

// handleUpdateStatus reports current version, build metadata, cached update
// status, update configuration, and last apply state without network I/O.
func (s *Server) handleUpdateStatus(w http.ResponseWriter, _ *http.Request) {
	cfg := s.store.Get()

	s.updateStateMu.Lock()
	attemptAt := s.lastUpdateAttemptAt
	lastErr := s.lastUpdateError
	var lastRes *version.ApplyResult
	if s.lastUpdateResult != nil {
		cp := *s.lastUpdateResult
		lastRes = &cp
	}
	s.updateStateMu.Unlock()

	payload := map[string]any{
		"ok":             true,
		"currentVersion": version.Version,
		"build":          version.CurrentBuildInfo(),
		"update":         s.updateInfo(),
		"config":         cfg.Update,
		"officialRepo":   version.DefaultUpdateRepo,
		"inProgress":     s.updateInFlight.Load(),
		"lastError":      lastErr,
		"lastResult":     lastRes,
	}
	if !attemptAt.IsZero() {
		payload["lastAttemptAt"] = attemptAt.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, payload)
}

// handleUpdateApply stages a verified release from the compiled official repo
// and spawns the detached _finish-update helper to complete installation.
func (s *Server) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	const maxUpdateApplyBodyBytes = 64 << 10
	body, err := io.ReadAll(io.LimitReader(r.Body, maxUpdateApplyBodyBytes+1))
	if err != nil || len(body) > maxUpdateApplyBodyBytes {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid or oversized update request"})
		return
	}

	var req struct {
		Force bool `json:"force"`
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 {
		var rawMap map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &rawMap); err != nil || rawMap == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "request body must be a JSON object"})
			return
		}
		for k := range rawMap {
			if strings.EqualFold(k, "repository") || strings.EqualFold(k, "repo") {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"ok":    false,
					"error": "repository override is not permitted over HTTP; use CLI --repo",
				})
				return
			}
		}
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid request body: " + err.Error()})
			return
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid request body: trailing data"})
			return
		}
	}

	if !s.updateInFlight.CompareAndSwap(false, true) {
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": "an update is already in progress"})
		return
	}
	defer s.updateInFlight.Store(false)

	targetExe, exeErr := os.Executable()
	if exeErr == nil {
		if abs, absErr := filepath.Abs(targetExe); absErr == nil {
			targetExe = abs
		}
		if resolved, symErr := filepath.EvalSymlinks(targetExe); symErr == nil {
			targetExe = resolved
		}
	}

	s.updateStateMu.Lock()
	stageFn := s.stageUpdateFn
	launchFn := s.launchFinishUpdateFn
	serviceInstalledFn := s.serviceInstalledFn
	shutdownFn := s.shutdownFn
	s.updateStateMu.Unlock()

	if stageFn == nil {
		stageFn = version.StageRelease
	}
	if launchFn == nil {
		launchFn = version.StartDetached
	}
	if serviceInstalledFn == nil {
		serviceInstalledFn = antigravity.ServiceInstalled
	}

	stageCtx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()

	result, err := stageFn(stageCtx, version.ApplyOptions{
		Repo:           version.DefaultUpdateRepo,
		CurrentVersion: version.Version,
		TargetBinary:   targetExe,
		Force:          req.Force,
	})
	attemptAt := time.Now().UTC()
	if err != nil {
		s.recordUpdateOutcome(attemptAt, err.Error(), nil)
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	if result.UpToDate && !req.Force {
		s.recordUpdateOutcome(attemptAt, "", &result)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"upToDate": true,
			"result":   result,
		})
		return
	}

	targetBinary := strings.TrimSpace(result.BinaryPath)
	if targetBinary == "" {
		targetBinary = targetExe
	}
	if strings.TrimSpace(result.StagedPath) == "" || targetBinary == "" {
		errMsg := "staged binary path or target binary path is empty"
		s.recordUpdateOutcome(attemptAt, errMsg, &result)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": errMsg})
		return
	}

	cfg := s.store.Get()
	serviceInstalled := serviceInstalledFn()
	helperArgs := []string{
		"_finish-update",
		"--staged", result.StagedPath,
		"--target", targetBinary,
		"--pid", strconv.Itoa(os.Getpid()),
	}
	if cfgPath := strings.TrimSpace(s.store.Path()); cfgPath != "" {
		helperArgs = append(helperArgs, "--config", cfgPath)
	}
	if runtime.GOOS != "windows" {
		// Give the gateway a brief window to flush its 200 OK response before
		// systemd/launchctl restarts the service process.
		helperArgs = append(helperArgs, "--delay-ms", "350")
	}
	if antigravity.GetSyncStatus(cfg).Active() {
		helperArgs = append(helperArgs, "--sync")
	}
	if serviceInstalled {
		helperArgs = append(helperArgs, "--restart")
	}

	helperExe := targetExe
	if runtime.GOOS == "windows" {
		// On Windows, run the staged binary itself so the running target
		// executable unlocks once this gateway process exits.
		helperExe = result.StagedPath
	}
	if helperExe == "" {
		helperExe = result.StagedPath
	}
	if err := launchFn(helperExe, helperArgs); err != nil {
		s.recordUpdateOutcome(attemptAt, err.Error(), &result)
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok":    false,
			"error": "failed to launch update helper: " + err.Error(),
		})
		return
	}

	result.NeedsRestart = true
	s.recordUpdateOutcome(attemptAt, "", &result)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"applying":         true,
		"currentVersion":   result.CurrentVersion,
		"targetVersion":    result.TargetVersion,
		"releaseUrl":       result.ReleaseURL,
		"restartScheduled": serviceInstalled,
	})
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	if runtime.GOOS == "windows" && shutdownFn != nil {
		go shutdownFn()
	}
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

func (s *Server) handleExportConfig(w http.ResponseWriter, r *http.Request) {
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	data, err := s.store.ExportRedactedConfig(format)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	var payload any = json.RawMessage(data)
	if format == "base64" {
		payload = string(data)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": payload})
}

func (s *Server) handleImportConfig(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, (2<<20)+1))
	if err != nil || len(data) > 2<<20 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid or oversized config import"})
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "config import must be a JSON object"})
		return
	}
	mode := r.URL.Query().Get("mode")
	syncParam := strings.TrimSpace(r.URL.Query().Get("sync"))
	syncRequested := syncParam == "1" || strings.EqualFold(syncParam, "true")
	if raw, wrapped := fields["data"]; wrapped {
		if value, ok := fields["mode"]; ok && json.Unmarshal(value, &mode) != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid import mode"})
			return
		}
		if value, ok := fields["sync"]; ok && json.Unmarshal(value, &syncRequested) != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid sync flag"})
			return
		}
		data = raw
	}
	updated, err := s.store.ImportConfig(data, mode)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	s.guard.UpdateConfig(updated.Guardrails)
	result := map[string]any{"ok": true, "config": updated}
	if syncRequested {
		status, syncErr := antigravity.ApplySync(updated)
		result["synced"] = syncErr == nil
		if syncErr != nil {
			result["syncError"] = syncErr.Error()
		} else {
			result["antigravity"] = status
		}
	}
	writeJSON(w, http.StatusOK, result)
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

// handleReloadConfig re-reads config.json from disk into the running store and
// guard so external writers (CLI config mutators, hand edits) take effect
// without a restart and without the next Studio Save clobbering them.
func (s *Server) handleReloadConfig(w http.ResponseWriter, _ *http.Request) {
	updated, err := s.store.Reload()
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	s.guard.UpdateConfig(updated.Guardrails)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"configPath": s.store.Path(),
		"config":     updated,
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
		out := *saved
		expandedURL, err := config.ExpandProviderURL(out.BaseURL, out.AccountID)
		if err != nil {
			return config.ProviderConfig{}, "", err
		}
		out.BaseURL = expandedURL
		if err := config.ValidateUpstreamURL(out.BaseURL, cfg.Server.AllowInsecureLAN); err != nil {
			return config.ProviderConfig{}, "", err
		}
		return out, modelID, nil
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
	if api == "kiro" && baseURL == "" {
		baseURL = "https://kiro.dev"
	}
	hdrs := make(map[string]string, len(req.CustomHeaders))
	for hk, hv := range req.CustomHeaders {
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
		APIKey:        config.NewSecret(req.APIKey),
		AccountID:     accountID,
		CustomHeaders: hdrs,
	}
	if err := config.ResolveProviderCredentials(&prov, saved, true); err != nil {
		return config.ProviderConfig{}, "", err
	}
	expandedURL, err := config.ExpandProviderURL(prov.BaseURL, prov.AccountID)
	if err != nil {
		return config.ProviderConfig{}, "", err
	}
	prov.BaseURL = expandedURL
	// Probe/test actions carry no Models field; keep the saved models so
	// reasoning probes (probeReasoning) also work for unsaved UI edits.
	if saved != nil {
		prov.FastMode = saved.FastMode
		prov.Models = append([]config.ModelConfig(nil), saved.Models...)
	}
	config.NormalizeGeminiNative(&prov)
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

	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()

	if prov.API == "kiro" {
		a, aerr := auth.KiroAuthFor(ctx, prov.APIKey.Expose(), false)
		if aerr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": aerr.Error()})
			return
		}
		models, merr := auth.KiroModels(ctx, a)
		if merr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": merr.Error()})
			return
		}
		out := make([]map[string]any, 0, len(models))
		for _, m := range models {
			inputs := []string{"text"}
			for _, in := range m.Inputs {
				if strings.EqualFold(in, "IMAGE") {
					inputs = append(inputs, "image")
				}
			}
			reasoning := strings.Contains(strings.ToLower(m.ID), "claude") || m.ID == "auto"
			maxOut := m.Output
			if maxOut <= 0 {
				maxOut = 64000
			}
			out = append(out, map[string]any{
				"id": m.ID, "name": m.Name, "inputs": inputs, "reasoning": reasoning,
				"contextWindow": m.Context, "maxTokens": maxOut,
			})
		}
		resp := map[string]any{"ok": true, "endpoint": "Kiro (" + a.Region + ")", "models": out}
		if a.SaveError != "" {
			resp["warning"] = a.SaveError
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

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
		out := make([]map[string]any, 0, len(models))
		for _, m := range models {
			entry := map[string]any{"id": m.ID, "name": m.Name, "reasoning": m.Reasoning}
			if m.ContextWindow > 0 {
				entry["contextWindow"] = m.ContextWindow
			}
			if m.MaxTokens > 0 {
				entry["maxTokens"] = m.MaxTokens
			}
			if len(m.ReasoningEfforts) > 0 {
				entry["reasoningEfforts"] = m.ReasoningEfforts
			}
			if m.DefaultEffort != "" {
				entry["defaultEffort"] = m.DefaultEffort
			}
			if len(m.Inputs) > 0 {
				entry["inputs"] = m.Inputs
			}
			out = append(out, entry)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "endpoint": endpoint, "models": out})
		return
	}

	endpoint, models, err := s.discoverProviderModels(ctx, cfg, prov)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": redactProviderSecrets(err.Error(), prov)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "endpoint": endpoint, "models": models})
}

type discoveredModel struct {
	ID            string                     `json:"id"`
	Name          string                     `json:"name"`
	Reasoning     *bool                      `json:"reasoning,omitempty"`
	SupportsTools *bool                      `json:"supportsTools,omitempty"`
	ContextWindow int                        `json:"contextWindow,omitempty"`
	MaxTokens     int                        `json:"maxTokens,omitempty"`
	Inputs        []string                   `json:"inputs,omitempty"`
	Pricing       *config.ModelPricingConfig `json:"pricing,omitempty"`
}

func discoveryKind(prov config.ProviderConfig, u *url.URL) string {
	identity := strings.ToLower(prov.ID + " " + u.Hostname())
	switch {
	case prov.API == "gemini-native":
		return "gemini"
	case strings.Contains(identity, "workers-ai") || strings.Contains(identity, "cloudflare") && strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/ai/v1"):
		return "workers-ai"
	case strings.Contains(identity, "dashscope"):
		return "dashscope"
	case strings.Contains(identity, "fireworks"):
		return "fireworks"
	case strings.Contains(identity, "siliconflow"):
		return "siliconflow"
	case strings.Contains(identity, "openrouter"):
		return "openrouter"
	case strings.Contains(identity, "undersky"):
		return "undersky"
	default:
		return "generic"
	}
}

func discoveryURL(prov config.ProviderConfig) (*url.URL, string, error) {
	u, err := url.Parse(prov.BaseURL)
	if err != nil {
		return nil, "", errors.New("invalid provider URL")
	}
	kind := discoveryKind(prov, u)
	query := u.Query()
	u.RawQuery, u.Fragment = "", ""
	if kind == "workers-ai" && strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/ai/v1") {
		u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/v1") + "/models/search"
	} else {
		if base := strings.TrimRight(u.Path, "/"); kind == "gemini" && !strings.HasSuffix(base, "/v1beta") && !strings.HasSuffix(base, "/v1") {
			u.Path = base + "/v1beta"
		}
		u, err = url.Parse(buildModelsListURL(u.String()))
		if err != nil {
			return nil, "", errors.New("invalid model discovery URL")
		}
	}
	switch kind {
	case "gemini":
		query.Set("pageSize", "1000")
	case "workers-ai":
		query.Set("page", "1")
		query.Set("per_page", "100")
	case "dashscope":
		query.Set("page_no", "1")
		query.Set("page_size", "100")
	case "siliconflow":
		query.Set("sub_type", "chat")
	}
	u.RawQuery = query.Encode()
	return u, kind, nil
}

func validateDiscoveryURL(raw, origin string, allowLAN bool) error {
	if !config.SameBaseURLOrigin(raw, origin) {
		return errors.New("model discovery pagination must remain on the provider origin")
	}
	if err := config.ValidateUpstreamURL(raw, allowLAN); err != nil {
		return errors.New("unsafe model discovery URL")
	}
	return nil
}

// discoverProviderModels bounds each response and never follows redirects or
// pagination links outside the configured provider origin.
func (s *Server) discoverProviderModels(ctx context.Context, cfg config.Config, prov config.ProviderConfig) (string, []discoveredModel, error) {
	if expandedURL, err := config.ExpandProviderURL(prov.BaseURL, prov.AccountID); err != nil {
		return "", nil, err
	} else {
		prov.BaseURL = expandedURL
	}
	isGoogleAI := strings.Contains(strings.ToLower(prov.BaseURL), "generativelanguage.googleapis.com")
	u, kind, err := discoveryURL(prov)
	if err != nil {
		return "", nil, err
	}
	endpoint := u.String()
	seenModels, visited, seenTokens := map[string]bool{}, map[string]bool{}, map[string]bool{}
	models := make([]discoveredModel, 0)
	client := s.noRedirectClient()
	for page := 1; page <= 10; page++ {
		current := u.String()
		if err := validateDiscoveryURL(current, prov.BaseURL, cfg.Server.AllowInsecureLAN); err != nil {
			return endpoint, nil, err
		}
		if visited[current] {
			break
		}
		visited[current] = true
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, current, nil)
		if err != nil {
			return endpoint, nil, errors.New("invalid model discovery request")
		}
		if prov.API == "anthropic-messages" {
			req.Header.Set("anthropic-version", anthropicVersion)
		}
		applyProviderAuth(req, prov)
		resp, err := client.Do(req)
		if err != nil {
			return endpoint, nil, fmt.Errorf("upstream model discovery failed: %s", redactProviderSecrets(err.Error(), prov))
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
		resp.Body.Close()
		if readErr != nil {
			return endpoint, nil, errors.New("failed to read upstream model listing")
		}
		if len(body) > 2<<20 {
			return endpoint, nil, errors.New("upstream model listing exceeded the 2 MiB response limit")
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return endpoint, nil, fmt.Errorf("upstream HTTP %d: provider model listing was not accessible", resp.StatusCode)
		}
		var payload any
		if err := json.Unmarshal(body, &payload); err != nil {
			return endpoint, nil, errors.New("upstream model listing was not valid JSON (provider access or HTML response)")
		}
		var obj map[string]any
		var entries []any
		switch value := payload.(type) {
		case []any:
			entries = value
		case map[string]any:
			obj = value
			if success, ok := obj["success"].(bool); ok && !success {
				return endpoint, nil, errors.New("upstream reported that model discovery was unsuccessful")
			}
			for _, key := range []string{"data", "models", "result"} {
				if list, ok := obj[key].([]any); ok {
					entries = list
					break
				}
			}
		default:
			return endpoint, nil, errors.New("upstream model listing had an unsupported format")
		}
		newModels := 0
		for _, raw := range entries {
			m, ok := parseDiscoveredModel(raw, kind, isGoogleAI)
			if kind == "gemini" {
				m.ID, m.Name = strings.TrimPrefix(m.ID, "models/"), strings.TrimPrefix(m.Name, "models/")
			}
			if !ok || seenModels[m.ID] {
				continue
			}
			seenModels[m.ID] = true
			models = append(models, m)
			newModels++
		}
		// Validate advertised next links before deciding whether to stop, even
		// when the page was empty or contained only duplicate models.
		if next := discoveryString(obj, "next"); next != "" {
			ref, err := url.Parse(next)
			if err != nil {
				return endpoint, nil, errors.New("invalid model discovery pagination URL")
			}
			nextURL := u.ResolveReference(ref)
			if err := validateDiscoveryURL(nextURL.String(), prov.BaseURL, cfg.Server.AllowInsecureLAN); err != nil {
				return endpoint, nil, err
			}
			if newModels == 0 {
				break
			}
			u = nextURL
			continue
		}
		// A Gemini page can hold only filtered-out models and still have a next one.
		if newModels == 0 && kind != "gemini" {
			break
		}
		query := u.Query()
		switch kind {
		case "workers-ai":
			if info, ok := obj["result_info"].(map[string]any); ok {
				if total := discoveryInt(info, "total_pages", "totalPages"); total > 0 && page >= total {
					return endpoint, models, nil
				}
			}
			query.Set("page", strconv.Itoa(page+1))
		case "dashscope":
			query.Set("page_no", strconv.Itoa(page+1))
		case "fireworks", "gemini":
			token := discoveryString(obj, "nextPageToken", "next_page_token")
			if token == "" || seenTokens[token] {
				return endpoint, models, nil
			}
			seenTokens[token] = true
			query.Set("pageToken", token)
		default:
			if kind == "undersky" {
				s.enrichUnderSkySpecs(ctx, cfg, prov, models)
			}
			return endpoint, models, nil
		}
		u.RawQuery = query.Encode()
	}
	return endpoint, models, nil
}

// enrichUnderSkySpecs fetches same-origin /api/v1/endpoints metadata (public,
// no auth header sent) to fill contextWindow, maxOutput, reasoning, tools, and
// vision specs that UnderSky omits from /v1/models. Failures are non-fatal.
func (s *Server) enrichUnderSkySpecs(ctx context.Context, cfg config.Config, prov config.ProviderConfig, models []discoveredModel) {
	if len(models) == 0 {
		return
	}
	base, err := url.Parse(prov.BaseURL)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return
	}
	epURL := &url.URL{Scheme: base.Scheme, Host: base.Host, Path: "/api/v1/endpoints"}
	if err := validateDiscoveryURL(epURL.String(), prov.BaseURL, cfg.Server.AllowInsecureLAN); err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, epURL.String(), nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept", "application/json")
	client := s.noRedirectClient()
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	resp.Body.Close()
	if readErr != nil || len(body) > 2<<20 || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return
	}
	var doc struct {
		Data struct {
			Endpoints []struct {
				Models []struct {
					Model string `json:"model"`
					Specs *struct {
						ContextWindow int   `json:"contextWindow"`
						MaxOutput     int   `json:"maxOutput"`
						Reasoning     *bool `json:"reasoning"`
						Tools         *bool `json:"tools"`
						Vision        *bool `json:"vision"`
					} `json:"specs"`
				} `json:"models"`
			} `json:"endpoints"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return
	}
	type specInfo struct {
		contextWindow int
		maxOutput     int
		reasoning     *bool
		tools         *bool
		vision        *bool
	}
	byID := map[string]specInfo{}
	for _, ep := range doc.Data.Endpoints {
		for _, m := range ep.Models {
			id := strings.TrimSpace(m.Model)
			if id == "" || m.Specs == nil {
				continue
			}
			cur := byID[id]
			if cur.contextWindow == 0 && m.Specs.ContextWindow > 0 {
				cur.contextWindow = m.Specs.ContextWindow
			}
			if cur.maxOutput == 0 && m.Specs.MaxOutput > 0 {
				cur.maxOutput = m.Specs.MaxOutput
			}
			if cur.reasoning == nil && m.Specs.Reasoning != nil {
				v := *m.Specs.Reasoning
				cur.reasoning = &v
			}
			if cur.tools == nil && m.Specs.Tools != nil {
				v := *m.Specs.Tools
				cur.tools = &v
			}
			if cur.vision == nil && m.Specs.Vision != nil {
				v := *m.Specs.Vision
				cur.vision = &v
			}
			byID[id] = cur
		}
	}
	for i := range models {
		sp, ok := byID[models[i].ID]
		if !ok {
			continue
		}
		if models[i].ContextWindow == 0 && sp.contextWindow > 0 {
			models[i].ContextWindow = sp.contextWindow
		}
		if models[i].MaxTokens == 0 && sp.maxOutput > 0 {
			models[i].MaxTokens = sp.maxOutput
		}
		if models[i].Reasoning == nil && sp.reasoning != nil {
			v := *sp.reasoning
			models[i].Reasoning = &v
		}
		if models[i].SupportsTools == nil && sp.tools != nil {
			v := *sp.tools
			models[i].SupportsTools = &v
		}
		if len(models[i].Inputs) == 0 && sp.vision != nil {
			if *sp.vision {
				models[i].Inputs = []string{"text", "image"}
			} else {
				models[i].Inputs = []string{"text"}
			}
		}
	}
}

func discoveryString(object map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := object[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func discoveryNumber(object map[string]any, keys ...string) (float64, bool) {
	for _, key := range keys {
		var value float64
		var err error
		switch raw := object[key].(type) {
		case float64:
			value = raw
		case string:
			value, err = strconv.ParseFloat(raw, 64)
		default:
			continue
		}
		if err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 {
			return value, true
		}
	}
	return 0, false
}

func discoveryInt(object map[string]any, keys ...string) int {
	value, ok := discoveryNumber(object, keys...)
	if !ok || value > float64(int(^uint(0)>>1)) {
		return 0
	}
	return int(value)
}

func isNonChatDiscoveryCategory(category string) bool {
	for _, nonChat := range []string{"embedding", "rerank", "moderation", "text-to-speech", "speech-to-text", "audio-transcription", "whisper", "imagen", "veo"} {
		if strings.Contains(category, nonChat) {
			return true
		}
	}
	for _, token := range strings.FieldsFunc(category, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	}) {
		if token == "aqa" || token == "tts" || token == "embed" || token == "embeddings" {
			return true
		}
	}
	return false
}

func parseDiscoveredModel(raw any, kind string, isGoogleAI bool) (discoveredModel, bool) {
	object, ok := raw.(map[string]any)
	if !ok {
		if name, ok := raw.(string); ok {
			object = map[string]any{"id": name}
		} else {
			return discoveredModel{}, false
		}
	}
	id := discoveryString(object, "id", "name", "model")
	if id == "" {
		return discoveredModel{}, false
	}
	category := strings.ToLower(id + " " + discoveryString(object, "type", "task", "pipeline_tag", "sub_type"))
	if isNonChatDiscoveryCategory(category) {
		return discoveredModel{}, false
	}
	name := discoveryString(object, "display_name", "displayName", "name")
	if name == "" {
		name = id
	}
	// Google's native listing says which methods a model serves (none for
	// Interactions-API-only models) and omits "thinking" when it has none.
	methods, hasMethods := object["supportedGenerationMethods"].([]any)
	nativeListing := kind == "gemini" && (hasMethods || isGoogleAI)
	if nativeListing && !slices.Contains(methods, any("generateContent")) {
		return discoveredModel{}, false
	}
	model := discoveredModel{
		ID: id, Name: name,
		ContextWindow: discoveryInt(object, "contextWindow", "context_window", "context_length", "max_context_length", "inputTokenLimit"),
		MaxTokens:     discoveryInt(object, "maxTokens", "max_tokens", "max_output_tokens", "maxOutputTokens", "outputTokenLimit"),
	}
	if top, ok := object["top_provider"].(map[string]any); ok && model.MaxTokens == 0 {
		model.MaxTokens = discoveryInt(top, "max_completion_tokens", "max_output_tokens")
	}
	if limits, ok := object["limits"].(map[string]any); ok {
		if model.ContextWindow == 0 {
			model.ContextWindow = discoveryInt(limits, "context", "context_window", "input")
		}
		if model.MaxTokens == 0 {
			model.MaxTokens = discoveryInt(limits, "output", "max_output_tokens")
		}
	}
	if reasoning, ok := object["reasoning"].(bool); ok {
		model.Reasoning = &reasoning
	} else if parameters, ok := object["supported_parameters"].([]any); ok {
		for _, parameter := range parameters {
			name, ok := parameter.(string)
			if !ok {
				continue
			}
			if (name == "reasoning" || name == "reasoning_effort") && model.Reasoning == nil {
				reasoning := true
				model.Reasoning = &reasoning
			}
			if name == "tools" && model.SupportsTools == nil {
				tools := true
				model.SupportsTools = &tools
			}
		}
	}
	var inputs any
	for _, key := range []string{"inputs", "input_modalities", "inputModalities"} {
		if object[key] != nil {
			inputs = object[key]
			break
		}
	}
	if architecture, ok := object["architecture"].(map[string]any); ok && inputs == nil {
		inputs = architecture["input_modalities"]
	}
	if list, ok := inputs.([]any); ok {
		seen := map[string]bool{}
		for _, rawInput := range list {
			if input, ok := rawInput.(string); ok {
				input = strings.ToLower(strings.TrimSpace(input))
				if input != "" && !seen[input] {
					model.Inputs = append(model.Inputs, input)
					seen[input] = true
				}
			}
		}
	}
	if price, ok := object["pricing"].(map[string]any); ok {
		input, hasInput := discoveryNumber(price, "inputPerM", "input_per_million", "prompt_per_1m")
		output, hasOutput := discoveryNumber(price, "outputPerM", "output_per_million", "completion_per_1m")
		cache, hasCache := discoveryNumber(price, "cacheReadPerM", "cache_read_per_million", "cache_hit_per_1m", "cache_read_per_1m")
		cacheCreate, hasCacheCreate := discoveryNumber(price, "cacheCreatePerM", "cache_create_per_million", "cache_write_per_million", "cache_write_per_1m", "cache_create_per_1m")
		if kind == "openrouter" {
			if value, ok := discoveryNumber(price, "prompt"); ok {
				input, hasInput = value*1e6, true
			}
			if value, ok := discoveryNumber(price, "completion"); ok {
				output, hasOutput = value*1e6, true
			}
			if value, ok := discoveryNumber(price, "input_cache_read"); ok {
				cache, hasCache = value*1e6, true
			}
			if value, ok := discoveryNumber(price, "input_cache_write"); ok {
				cacheCreate, hasCacheCreate = value*1e6, true
			}
		}
		if hasInput || hasOutput || hasCache || hasCacheCreate {
			model.Pricing = &config.ModelPricingConfig{
				InputPerM:       input,
				OutputPerM:      output,
				CacheReadPerM:   cache,
				CacheCreatePerM: cacheCreate,
			}
		}
	}
	// A proxy may leave "thinking" out for every model, so only Google's
	// omission means no.
	if thinking, ok := object["thinking"].(bool); nativeListing && (ok || isGoogleAI) {
		model.Reasoning = &thinking
	}
	if isGoogleAI && strings.Contains(strings.ToLower(model.ID), "gemini") {
		if model.Reasoning == nil {
			r := true
			model.Reasoning = &r
		}
		if model.ContextWindow == 0 {
			model.ContextWindow = 1000000
		}
		if model.MaxTokens == 0 {
			model.MaxTokens = 65536
		}
	}
	return model, true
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
		if prov.API == "openai-responses" {
			prov.BaseURL = s.subscriptionResponsesURL(ti.AuthMode)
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
	if payload["stream"] == true {
		httpReq.Header.Set("Accept", "text/event-stream")
	}
	if ti != nil && ti.AuthMode == auth.AuthModeCodex {
		auth.ApplyCodexHeaders(httpReq, ti.ChatGPTAccountID, derivePromptCacheKey(prov.ID, fmt.Sprint(payload["model"]), ""))
	}
	applyProviderAuth(httpReq, prov)
	applyOpenCodeGoHeaders(httpReq, openCodeGoSession(httpReq.URL, prov.ID, ""))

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

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	if prov.API == "kiro" {
		gReq := &protocol.GeminiRequest{Contents: []protocol.GeminiContent{{
			Role:  "user",
			Parts: []protocol.GeminiPart{{Text: "Reply with exactly: OK"}},
		}}}
		aReq, aerr := protocol.GeminiToAnthropic(gReq, protocol.TranslateOptions{
			Model: config.ModelConfig{ID: modelID, SupportsTools: true, MaxTokens: 512, DefaultMaxOut: 64},
		})
		if aerr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "providerId": prov.ID, "modelId": modelID, "error": aerr.Error()})
			return
		}
		gResp, statusCode, latencyMs, usage, perr := s.kiroProbe(ctx, prov, modelID, aReq)
		if perr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "providerId": prov.ID, "modelId": modelID, "statusCode": statusCode, "latencyMs": latencyMs, "error": perr.Error()})
			return
		}
		var responseID string
		if gResp != nil {
			responseID = gResp.ResponseID
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "providerId": prov.ID, "modelId": modelID, "statusCode": statusCode, "latencyMs": latencyMs,
			"responseId": responseID, "inputTokens": usage.InputTokens, "outputTokens": usage.OutputTokens,
		})
		return
	}

	isSIWC := prov.AuthType == "chatgpt-oauth"
	provCopy := prov
	ti, err := s.hydrateActionAuth(ctx, &provCopy)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "providerId": prov.ID, "modelId": modelID, "error": err.Error()})
		return
	}
	isCodex := ti != nil && ti.AuthMode == auth.AuthModeCodex

	// probeByModelID: the configured mode says nothing about Gemini, so the
	// native dialect picks budget or level from the model ID, as the proxy does.
	probeReasoning, probeBudgetThinking, probeByModelID := false, false, false
	for _, m := range prov.Models {
		if strings.EqualFold(m.ID, modelID) && m.Reasoning && !strings.EqualFold(m.Thinking.Mode, "off") {
			probeReasoning = true
			probeBudgetThinking = strings.EqualFold(m.Thinking.Mode, "enabled")
			probeByModelID = m.Thinking.Mode == "" || strings.EqualFold(m.Thinking.Mode, "anthropic-adaptive")
			break
		}
	}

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
		if probeReasoning {
			testPayload["reasoning_effort"] = "low"
		}
	case "openai-responses":
		endpoint = buildOpenAIResponsesURL(provCopy.BaseURL)
		testPayload = map[string]any{
			"model":  modelID,
			"store":  false,
			"stream": isSIWC,
			"input": []map[string]any{{
				"role":    "user",
				"content": "Reply with exactly: OK",
			}},
		}
		if tier := chatGPTTier(prov, modelID); tier != "" {
			testPayload["service_tier"] = tier
		}
		if probeReasoning {
			testPayload["reasoning"] = map[string]string{"effort": "low"}
		}
		if !isSIWC {
			testPayload["max_output_tokens"] = 32
		}
		if isCodex {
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
	case "gemini-native":
		var uerr error
		endpoint, uerr = buildGeminiNativeURL(provCopy.BaseURL, modelID, false)
		if uerr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "providerId": prov.ID, "modelId": modelID, "error": uerr.Error()})
			return
		}
		gReq := &protocol.GeminiRequest{Contents: []protocol.GeminiContent{{
			Role:  "user",
			Parts: []protocol.GeminiPart{{Text: "Reply with exactly: OK"}},
		}}}
		override := "off"
		if probeReasoning {
			override = "low"
		}
		probeModel := config.ModelConfig{
			ID:            modelID,
			Reasoning:     probeReasoning,
			MaxTokens:     512,
			DefaultMaxOut: 32,
			Thinking:      config.ThinkingConfig{Mode: "gemini-level", DefaultLevel: "low"},
		}
		if probeBudgetThinking || probeByModelID && strings.Contains(strings.ToLower(modelID), "gemini-2.5") {
			// Budget models reject thinkingLevel; the output cap must exceed the budget.
			probeModel.Thinking = config.ThinkingConfig{Mode: "enabled", BudgetTokens: 1024}
			probeModel.MaxTokens, probeModel.DefaultMaxOut = 2048, 1056
		}
		nReq, nerr := protocol.GeminiToGeminiNative(gReq, protocol.TranslateOptions{
			Model:          probeModel,
			EffortOverride: override,
		})
		if nerr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "providerId": prov.ID, "modelId": modelID, "error": nerr.Error()})
			return
		}
		raw, _ := json.Marshal(nReq)
		_ = json.Unmarshal(raw, &testPayload)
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
		ServiceTier string `json:"service_tier"`
		ID          string `json:"id"`
		Model       string `json:"model"`
		Usage       struct {
			InputTokens      int `json:"input_tokens"`
			OutputTokens     int `json:"output_tokens"`
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	var inTok, outTok int
	if prov.API == "gemini-native" {
		gResp, usage, perr := protocol.GeminiNativeUnaryToGemini(respBody, modelID)
		if perr != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":         false,
				"providerId": prov.ID,
				"modelId":    modelID,
				"statusCode": statusCode,
				"latencyMs":  latencyMs,
				"error":      redactProviderSecrets(perr.Error(), provCopy),
			})
			return
		}
		if gResp != nil {
			parsed.ID = gResp.ResponseID
		}
		inTok = usage.InputTokens + usage.CacheReadTokens
		outTok = usage.OutputTokens
	} else {
		if isSIWC && prov.API == "openai-responses" {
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
				parsed.ServiceTier = collected.ServiceTier
				parsed.Model = collected.Model
				if collected.Usage != nil {
					parsed.Usage.InputTokens = collected.Usage.InputTokens
					parsed.Usage.OutputTokens = collected.Usage.OutputTokens
				}
			}
		} else {
			_ = json.Unmarshal(respBody, &parsed)
		}
		inTok = parsed.Usage.InputTokens
		if inTok == 0 {
			inTok = parsed.Usage.PromptTokens
		}
		outTok = parsed.Usage.OutputTokens
		if outTok == 0 {
			outTok = parsed.Usage.CompletionTokens
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"providerId":   prov.ID,
		"modelId":      modelID,
		"statusCode":   statusCode,
		"latencyMs":    latencyMs,
		"responseId":   parsed.ID,
		"serviceTier":  parsed.ServiceTier,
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

	if prov.API == "kiro" {
		aReq, aerr := protocol.GeminiToAnthropic(gReq, tOpts)
		if aerr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "providerId": prov.ID, "modelId": modelID, "error": aerr.Error()})
			return
		}
		gResp, statusCode, latencyMs, _, perr := s.kiroProbe(ctx, prov, modelID, aReq)
		toolCalled, toolName := false, ""
		if gResp != nil {
			for _, c := range gResp.Candidates {
				if c.Content == nil {
					continue
				}
				for _, p := range c.Content.Parts {
					if p.FunctionCall != nil {
						toolCalled, toolName = true, p.FunctionCall.Name
						break
					}
				}
			}
		}
		errMsg := ""
		if perr != nil {
			errMsg = perr.Error()
		} else if !toolCalled {
			errMsg = "upstream accepted request but did not emit a tool call"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": toolCalled, "toolCalled": toolCalled, "toolName": toolName,
			"providerId": prov.ID, "modelId": modelID, "statusCode": statusCode, "latencyMs": latencyMs, "error": errMsg,
		})
		return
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
		rReq.ServiceTier = chatGPTTier(prov, modelID)
		raw, _ := json.Marshal(rReq)
		_ = json.Unmarshal(raw, &payloadMap)
	case "gemini-native":
		var uerr error
		endpoint, uerr = buildGeminiNativeURL(provCopy.BaseURL, modelID, false)
		if uerr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": uerr.Error()})
			return
		}
		nReq, err := protocol.GeminiToGeminiNative(gReq, tOpts)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		raw, _ := json.Marshal(nReq)
		_ = json.Unmarshal(raw, &payloadMap)
	default:
		endpoint = buildAnthropicMessagesURL(provCopy.BaseURL)
		tOpts.OfficialAnthropic = isOfficialAnthropicBase(provCopy.BaseURL)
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
		if parseErr = json.Unmarshal(respBody, &oResp); parseErr == nil {
			if parseErr = protocol.ValidateOpenAIUnary(&oResp); parseErr == nil {
				gResp, _ = protocol.OpenAIUnaryToGemini(&oResp, modelID)
			}
		}
	case "openai-responses":
		if isSIWC {
			var collected *protocol.ResponsesObject
			collected, parseErr = protocol.CollectResponsesSSE(bytes.NewReader(respBody))
			if parseErr == nil {
				gResp, _, parseErr = protocol.ResponsesUnaryToGemini(collected, modelID, true)
			}
		} else {
			var rResp protocol.ResponsesObject
			if parseErr = json.Unmarshal(respBody, &rResp); parseErr == nil {
				gResp, _, parseErr = protocol.ResponsesUnaryToGemini(&rResp, modelID, isSIWC || isOfficialOpenAIBase(provCopy.BaseURL))
			}
		}
	case "gemini-native":
		gResp, _, parseErr = protocol.GeminiNativeUnaryToGemini(respBody, modelID)
	default:
		var aResp protocol.AnthropicResponse
		if parseErr = json.Unmarshal(respBody, &aResp); parseErr == nil {
			gResp, _ = protocol.AnthropicUnaryToGemini(&aResp, modelID)
		}
	}
	if parseErr != nil {
		parseErr = fmt.Errorf("decode upstream tool-test response: %w", parseErr)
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
				return redactProviderSecrets(parseErr.Error(), provCopy)
			}
			return "upstream accepted request but did not emit a tool call"
		}(),
	})
}

var defaultLocalRuntimes = config.DefaultLocalRuntimes()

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
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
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
