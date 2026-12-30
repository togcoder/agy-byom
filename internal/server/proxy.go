package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"agy-byom/internal/auth"
	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/router"
	"agy-byom/internal/telemetry"
)

const anthropicVersion = "2023-06-01"

// geminiMaxRequestBytes bounds buffered JSON decoding on the /v1beta/models
// Gemini proxy route. Oversized bodies are rejected with 413 instead of being
// silently truncated into invalid JSON.
var geminiMaxRequestBytes int64 = 256 << 20

func (s *Server) handleGeminiProxy(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	// Model discovery: GET /v1beta/models or GET /models
	if r.Method == http.MethodGet && (path == "/v1beta/models" || path == "/models" || path == "/v1beta/models/" || path == "/models/") {
		s.handleListModels(w, r)
		return
	}

	if r.Method != http.MethodPost {
		writeGeminiError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	requestedModel, action, ok := parseGeminiActionPath(path)
	if !ok {
		writeGeminiError(w, http.StatusNotFound, "unsupported Gemini endpoint: "+path)
		return
	}

	// Read bounded body without silently truncating oversized payloads.
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, geminiMaxRequestBytes+1))
	if err != nil {
		writeGeminiError(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	if int64(len(rawBody)) > geminiMaxRequestBytes {
		writeGeminiError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("request body exceeds %d bytes limit; run /compact or remove large attachments, then retry", geminiMaxRequestBytes))
		return
	}

	cfg := s.store.Get()
	index := router.NewModelIndex(cfg)
	// Support explicit variant effort encoded as "<model>@<effort>" (e.g.
	// "qwen4-max@high"). A literal configured model ID containing '@' wins
	// over suffix stripping so IDs like "foo@bar" stay routable.
	requestedModel, explicitEffort := splitModelEffortSuffixWithIndex(index, requestedModel)
	if shouldPassthroughGeminiWithIndex(r, index, requestedModel) {
		s.handleGeminiUpstreamPassthrough(w, r, rawBody)
		return
	}
	// Intentional invariant (2c2c4eb): unmapped native gemini-* models with the local
	// BYOM key must 404 before subagent/tier/default routing; see TestHandleGeminiProxyDoesNotFallbackNativeModelWithLocalKey.
	if shouldRejectUnmappedNativeGeminiWithIndex(r, index, requestedModel) {
		writeGeminiError(w, http.StatusNotFound, fmt.Sprintf("unmapped Gemini model %q cannot be routed with the local BYOM credential; choose a configured BYOM model or provide a real Google credential", requestedModel))
		return
	}

	var gReq protocol.GeminiRequest
	if err := json.Unmarshal(rawBody, &gReq); err != nil {
		writeGeminiError(w, http.StatusBadRequest, "invalid Gemini JSON request: "+err.Error())
		return
	}

	// Fast local token estimation for :countTokens
	if action == "countTokens" {
		sig := protocol.ExtractRequestSignals(&gReq)
		writeJSON(w, http.StatusOK, map[string]int{
			"totalTokens": sig.ApproxInputTokens,
		})
		return
	}

	release, err := s.guard.Acquire()
	if err != nil {
		// Local guardrail rejections look identical to upstream quota 429s
		// otherwise; tag them so debug output is unambiguous.
		w.Header().Set("Retry-After", "5")
		writeGeminiError(w, http.StatusTooManyRequests, "[agy-byom local guardrail] "+err.Error())
		return
	}
	defer release()

	// Passthrough forwards fields the bridge does not model; see
	// CaptureNativeFields. It also decodes snake_case, which routing must see.
	if slices.ContainsFunc(cfg.Providers, func(p config.ProviderConfig) bool { return p.Enabled && p.API == "gemini-native" }) {
		if err := protocol.CaptureNativeFields(rawBody, &gReq); err != nil {
			writeGeminiError(w, http.StatusBadRequest, "invalid Gemini JSON request: "+err.Error())
			return
		}
	}

	sig := protocol.ExtractRequestSignals(&gReq)
	subagentMode := router.NormalizeSubagentMode(sig.SubagentMode)
	plan, err := router.ResolveWithIndex(cfg, index, requestedModel, sig, s.guard)
	if err != nil {
		writeGeminiError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	// Apply explicit @effort from model picker unless background-guard already
	// lowered it or an explicit subagent route owns the request; carry it onto
	// reasoning fallbacks too so a failover keeps the effort picked in the catalog.
	if explicitEffort != "" && !sig.IsCompaction && plan.Primary.Reason != "background-guard" && !strings.HasPrefix(plan.Primary.Reason, "subagent:") {
		if plan.Primary.EffortOverride == "" {
			plan.Primary.EffortOverride = explicitEffort
		}
		for i := range plan.Fallbacks {
			if plan.Fallbacks[i].EffortOverride == "" && plan.Fallbacks[i].Model.Reasoning {
				plan.Fallbacks[i].EffortOverride = explicitEffort
			}
		}
	}

	isStream := action == "streamGenerateContent"
	wantSSE := strings.EqualFold(r.URL.Query().Get("alt"), "sse")
	if isStream && !wantSSE {
		// Default to SSE when Accept asks for event-stream
		if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			wantSSE = true
		}
	}

	targets := append([]router.ResolvedTarget{plan.Primary}, plan.Fallbacks...)

	// Long bodies can make some relays drop or ignore tool definitions even
	// when the model's nominal context window is larger. Fold older turns
	// proactively instead of waiting for a 400 or a text-only reply.
	if budget := inputTokenBudget(); budget > 0 && sig.ApproxInputTokens > budget {
		beforeCount := len(gReq.Contents)
		if compacted, changed := compactGeminiForInputBudget(&gReq, budget); changed {
			gReq = *compacted
			after := protocol.ExtractRequestSignals(&gReq)
			log.Printf("input compaction: approx=%d budget=%d contents=%d -> %d approx_after=%d tools=%t",
				sig.ApproxInputTokens, budget, beforeCount, len(gReq.Contents), after.ApproxInputTokens, after.HasTools)
		}
	}

	reqID := newRequestID()
	start := time.Now()

	var lastErr error
	var lastStatus int
	var skipped []string
	var skippedContext int
	var chain []telemetry.FallbackAttempt
	var rootClass ErrorClass
	var rootStatus int
	var rootRef, rootSummary string
	rootSet := false
	failedContextWindow := 0
	failedPayloadEndpoints := map[string]bool{}
	payloadErrAttempts := 0

	for attemptIdx, target := range targets {
		// #1 (fallback storm): once the client has gone away or the request
		// deadline expired, every remaining attempt is guaranteed to fail the same
		// way. Continuing would walk the whole fallback list, burn each provider's
		// circuit breaker, and flood telemetry with thousands of phantom 504s
		// inside a couple of milliseconds.
		if ctxErr := r.Context().Err(); ctxErr != nil {
			if !rootSet {
				rootSet = true
				rootStatus = upstreamContextStatus(ctxErr)
				rootClass, rootSummary, _, _ = classifyUpstreamError(rootStatus, ctxErr)
				rootRef = target.Ref
			}
			break
		}
		// #5 (context overflow): a fallback only helps if it can hold the prompt.
		// Candidates whose window is not larger than the one that just overflowed
		// cannot succeed, so they are skipped instead of being tried and failed.
		if failedContextWindow > 0 && target.Model.ContextWindow > 0 && target.Model.ContextWindow <= failedContextWindow {
			skippedContext++
			continue
		}
		// #1b (fallback storm): a payload error is a property of the request, not
		// of the target. Every other key and model served by the same endpoint
		// will reject it identically, so those are skipped instead of burning
		// the whole fallback list on one bad parameter.
		if len(failedPayloadEndpoints) > 0 && failedPayloadEndpoints[providerEndpointKey(target.Provider)] {
			continue
		}
		fallbackUsed := attemptIdx > 0
		if fallbackUsed && !s.guard.AllowProvider(target.Provider.ID) {
			// Breaker open for this fallback: skip it without counting an
			// attempt or recording a failure. The primary (attemptIdx 0) is
			// never skipped: the router already decided it, including the
			// all-breakers-open case. AllowProvider grants a half-open probe
			// slot only when it returns true, and every allowed target below
			// records a terminal outcome (Success/Failure/Neutral) that
			// releases the slot, so the check cannot leak a probe.
			skipped = append(skipped, target.Ref)
			continue
		}
		var statusCode int
		var ttftMs int64
		var usage protocol.UsageSnapshot
		var callErr error
		var accountID string
		approxIn := sig.ApproxInputTokens
		attemptReq := &gReq
		if cfg.Antigravity.EnableContextTrim {
			var trimmed bool
			var trimErr error
			attemptReq, trimmed, trimErr = protocol.TrimGeminiContext(&gReq, target.Model)
			if trimErr != nil {
				statusCode, callErr = http.StatusBadRequest, trimErr
			} else if trimmed {
				approxIn = protocol.ExtractRequestSignals(attemptReq).ApproxInputTokens
			}
		}
		var attempt upstreamAttempt
		if callErr == nil {
			switch target.Provider.API {
			case "openai-compatible":
				statusCode, ttftMs, usage, callErr = s.executeOpenAITarget(r.Context(), w, cfg, attemptReq, target, isStream, wantSSE, &attempt.effort, approxIn)
			case "openai-responses":
				statusCode, ttftMs, usage, accountID, callErr = s.executeResponsesAttempt(r.Context(), w, cfg, attemptReq, target, isStream, wantSSE, &attempt, approxIn)
			case "gemini-native":
				statusCode, ttftMs, usage, callErr = s.executeGeminiNativeTarget(r.Context(), w, cfg, attemptReq, target, isStream, wantSSE, &attempt.effort, approxIn)
			case "kiro":
				statusCode, ttftMs, usage, callErr = s.executeKiroTarget(r.Context(), w, attemptReq, target, isStream, wantSSE, &attempt.effort, approxIn)
			default:
				statusCode, ttftMs, usage, callErr = s.executeAnthropicTarget(r.Context(), w, cfg, attemptReq, target, isStream, wantSSE, &attempt.effort, approxIn)
			}
		}
		latencyMs := time.Since(start).Milliseconds()
		routeReason := target.Reason
		if len(skipped) > 0 {
			routeReason += " (breaker-skipped: " + strings.Join(skipped, ", ") + ")"
		}
		if callErr == nil {
			s.guard.RecordSuccess(target.Provider.ID)
			if s.telemetry != nil {
				s.telemetry.Record(telemetry.RequestEvent{
					ID:                reqID,
					Timestamp:         time.Now().UTC(),
					RequestedModel:    requestedModel,
					ProviderID:        target.Provider.ID,
					AccountID:         accountID,
					ModelID:           target.Model.ID,
					ModelRef:          target.Ref,
					RouteReason:       routeReason,
					SubagentMode:      subagentMode,
					Effort:            attempt.effort,
					RequestedTier:     attempt.requestedTier,
					ActualTier:        usage.ActualTier,
					Stream:            isStream,
					FallbackUsed:      fallbackUsed,
					StatusCode:        statusCode,
					LatencyMs:         latencyMs,
					TTFTMs:            ttftMs,
					InputTokens:       usage.InputTokens,
					OutputTokens:      usage.OutputTokens,
					CacheReadTokens:   usage.CacheReadTokens,
					CacheCreateTokens: usage.CacheCreationToken,
					CacheUnknown:      usage.CacheUnknown,
					EstimatedCostUSD:  estimatedCostUSD(target.Model.Pricing, usage),
					ContextWindow:     target.Model.ContextWindow,
				})
			}
			return
		}

		// Redact any secrets before classifying or recording error
		safeErr := redactProviderSecrets(callErr.Error(), target.Provider)
		lastErr = &redactedError{msg: safeErr, cause: callErr}
		lastStatus = statusCode
		errClass, errSummary, isCtxOverflow, isModeration := classifyUpstreamError(statusCode, lastErr)
		if !rootSet {
			rootSet = true
			rootClass = errClass
			rootStatus = statusCode
			rootRef = target.Ref
			rootSummary = errSummary
		}
		chain = append(chain, telemetry.FallbackAttempt{
			ModelRef:   target.Ref,
			Class:      string(errClass),
			StatusCode: statusCode,
			LatencyMs:  latencyMs,
		})

		// #5/#6: a prompt that is too large or was refused by moderation is not
		// the provider's fault. Tripping its breaker would shut out a healthy
		// provider for every later request that could have fit.
		if r.Context().Err() == nil && !isCtxOverflow && !isModeration && (statusCode == 0 || statusCode >= 500 || statusCode == http.StatusTooManyRequests ||
			(errors.Is(callErr, errStreamCommitted) && !errors.Is(callErr, context.Canceled))) && !isAccountPoolCooldown(target, callErr) {
			s.guard.RecordFailure(target.Provider.ID, string(errClass)+": "+sanitizeTelemetryError(statusCode, safeErr))
		} else {
			// Neutral terminal outcomes (non-retryable 4xx, client cancellation,
			// context overflow, moderation): neither a provider failure nor a
			// success. Still release any half-open probe slot so the provider is
			// not excluded forever.
			s.guard.RecordNeutral(target.Provider.ID)
		}

		recordedStatus := statusCode
		if recordedStatus == 0 {
			if ctxErr := r.Context().Err(); ctxErr != nil {
				recordedStatus = upstreamContextStatus(ctxErr)
			} else {
				recordedStatus = http.StatusBadGateway
			}
		}
		if s.telemetry != nil {
			s.telemetry.Record(telemetry.RequestEvent{
				ID:             reqID,
				Timestamp:      time.Now().UTC(),
				RequestedModel: requestedModel,
				ProviderID:     target.Provider.ID,
				AccountID:      accountID,
				ModelID:        target.Model.ID,
				ModelRef:       target.Ref,
				RouteReason:    routeReason,
				SubagentMode:   subagentMode,
				Effort:         attempt.effort,
				RequestedTier:  attempt.requestedTier,
				ActualTier:     usage.ActualTier,
				Stream:         isStream,
				FallbackUsed:   fallbackUsed,
				StatusCode:     recordedStatus,
				LatencyMs:      latencyMs,
				ErrorClass:     string(errClass),
				Error:          string(errClass) + ": " + telemetrySummary(statusCode, errClass),
			})
		}

		// If headers were already committed to the client stream, we cannot retry/fallback.
		if errors.Is(callErr, errStreamCommitted) {
			return
		}
		// The client is gone: the request is over, whatever the upstream said.
		if ctxErr := r.Context().Err(); ctxErr != nil {
			if !rootSet {
				rootSet = true
				rootStatus = upstreamContextStatus(ctxErr)
				rootClass, rootSummary, _, _ = classifyUpstreamError(rootStatus, ctxErr)
				rootRef = target.Ref
			}
			break
		}
		if isCtxOverflow && target.Model.ContextWindow > failedContextWindow {
			failedContextWindow = target.Model.ContextWindow
		}
		// Fallback policy is operator-configurable via routing.fallbackOnStatuses.
		// Empty policy keeps the historical behavior: transport errors, 5xx,
		// 429, 408 and context-budget overflow onto a larger fallback.
		if isPayloadErrorClass(errClass) {
			failedPayloadEndpoints[providerEndpointKey(target.Provider)] = true
			payloadErrAttempts++
			if payloadErrAttempts >= maxPayloadErrorAttempts {
				break
			}
		}
		if !shouldFallbackStatus(cfg.Routing, statusCode, lastErr, isCtxOverflow) {
			break
		}
	}

	finalStatus := rootStatus
	if finalStatus == 0 {
		finalStatus = lastStatus
	}
	if finalStatus < 400 {
		if ctxErr := r.Context().Err(); ctxErr != nil {
			finalStatus = upstreamContextStatus(ctxErr)
		} else {
			finalStatus = http.StatusBadGateway
		}
	}
	role := strings.TrimSpace(subagentMode)
	if role == "" {
		role = strings.TrimSpace(plan.Primary.Reason)
	}
	if role == "" {
		role = "direct"
	}
	if rootSet {
		if s.telemetry != nil {
			s.telemetry.RecordError(telemetry.ErrorRecord{
				ID:             reqID,
				Timestamp:      time.Now().UTC(),
				RequestedModel: requestedModel,
				Role:           role,
				RootModelRef:   rootRef,
				RootClass:      string(rootClass),
				RootStatus:     rootStatus,
				RootSummary:    telemetrySummary(rootStatus, rootClass),
				Attempts:       len(chain),
				SkippedBreaker: len(skipped),
				SkippedContext: skippedContext,
				LatencyMs:      time.Since(start).Milliseconds(),
				Chain:          chain,
			})
		}
		writeGeminiError(w, finalStatus, formatUserFacingError(role, rootRef, rootClass, finalStatus, rootSummary, len(chain), len(skipped), skippedContext))
		return
	}
	msg := "all upstream targets failed"
	if lastErr != nil {
		msg = lastErr.Error()
	}
	if len(skipped) > 0 {
		msg += " (skipped, breaker open: " + strings.Join(skipped, ", ") + ")"
	}
	writeGeminiError(w, finalStatus, msg)
}

var errStreamCommitted = errors.New("stream already committed to client")

func estimatedCostUSD(pricing *config.ModelPricingConfig, usage protocol.UsageSnapshot) float64 {
	if pricing == nil {
		return 0
	}
	cost := (float64(usage.InputTokens)*pricing.InputPerM +
		float64(usage.OutputTokens)*pricing.OutputPerM +
		float64(usage.CacheReadTokens)*pricing.CacheReadPerM +
		float64(usage.CacheCreationToken)*pricing.CacheCreatePerM) / 1_000_000
	return telemetry.SanitizeEstimatedCost(cost)
}

// isAccountPoolCooldown reports whether a ChatGPT account-pool failure is an
// account cooldown (pool exhausted, or every account 429/usage-limited) rather
// than a provider fault. The account pool already tracks per-account cooldown
// timers; tripping the provider circuit breaker on top would keep rejecting
// requests long after the accounts recover (and `chatgpt reset-cooldown`
// cannot clear the breaker).
func isAccountPoolCooldown(target router.ResolvedTarget, err error) bool {
	if target.Provider.AuthType != "chatgpt-oauth" {
		return false
	}
	var pe *auth.PoolExhaustedError
	if errors.As(err, &pe) {
		return true
	}
	var af *accountUpstreamFailure
	return errors.As(err, &af) && af.Status == http.StatusTooManyRequests
}

// splitModelEffortSuffix separates "<model>@<effort>" picker variants from
// literal model IDs. A configured literal ID containing '@' is never split;
// otherwise the suffix is treated as an effort override only when it names a
// known reasoning effort level.
func splitModelEffortSuffix(cfg config.Config, requestedModel string) (model, effort string) {
	return splitModelEffortSuffixWithIndex(router.NewModelIndex(cfg), requestedModel)
}

func splitModelEffortSuffixWithIndex(index *router.ModelIndex, requestedModel string) (model, effort string) {
	model = strings.TrimSpace(requestedModel)
	at := strings.LastIndex(model, "@")
	if at <= 0 || at >= len(model)-1 {
		return model, ""
	}
	if _, ok := index.ResolveExplicit(model); ok {
		return model, ""
	}
	suffix := strings.ToLower(strings.TrimSpace(model[at+1:]))
	switch suffix {
	case "off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
		head := strings.TrimSpace(model[:at])
		if target, ok := splitBYOMEffortMarker(head); ok {
			_, headConfigured := index.ResolveExplicit(head)
			_, targetConfigured := index.ResolveExplicit(target)
			if !headConfigured && targetConfigured {
				return target, suffix
			}
		}
		return head, suffix
	}
	return model, ""
}

// splitBYOMEffortMarker recognizes only the private marker syntax emitted for
// collision-safe catalog URLs. Literal configured IDs continue to win first.
func splitBYOMEffortMarker(head string) (string, bool) {
	const marker = "@~byom"
	at := strings.LastIndex(head, marker)
	if at < 0 {
		return "", false
	}
	tail := head[at+len(marker):]
	if tail == "" {
		return head[:at], true
	}
	if len(tail) < 2 || tail[0] != '-' {
		return "", false
	}
	for i := 1; i < len(tail); i++ {
		if tail[i] < '0' || tail[i] > '9' {
			return "", false
		}
	}
	return head[:at], true
}

func (s *Server) executeAnthropicTarget(
	ctx context.Context,
	w http.ResponseWriter,
	cfg config.Config,
	gReq *protocol.GeminiRequest,
	target router.ResolvedTarget,
	isStream bool,
	wantSSE bool,
	actualEffort *string,
	approxTokens ...int,
) (int, int64, protocol.UsageSnapshot, error) {
	baseURL, err := config.ExpandProviderURL(target.Provider.BaseURL, target.Provider.AccountID)
	if err != nil {
		return http.StatusBadRequest, 0, protocol.UsageSnapshot{}, err
	}
	var approxInputTokens int
	if len(approxTokens) > 0 {
		approxInputTokens = approxTokens[0]
	}
	aReq, err := protocol.GeminiToAnthropic(gReq, protocol.TranslateOptions{
		Model:             target.Model,
		Stream:            isStream,
		EffortOverride:    target.EffortOverride,
		PromptCache:       cfg.Routing.PromptCacheControl,
		SkipCache:         target.SkipCache || target.Reason == "background-guard",
		OfficialAnthropic: isOfficialAnthropicBase(baseURL),
		ApproxInputTokens: approxInputTokens,
	})
	if err != nil {
		return http.StatusBadRequest, 0, protocol.UsageSnapshot{}, err
	}
	if actualEffort != nil {
		*actualEffort = anthropicWireEffort(aReq)
	}

	payload, err := json.Marshal(aReq)
	if err != nil {
		return http.StatusInternalServerError, 0, protocol.UsageSnapshot{}, err
	}

	endpoint := buildAnthropicMessagesURL(baseURL)
	reqStart := time.Now()

	retries := cfg.Guardrails.MaxRetries
	if retries < 0 {
		retries = 0
	}

	var resp *http.Response
	var reqErr error

	for try := 0; try <= retries; try++ {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return http.StatusBadRequest, 0, protocol.UsageSnapshot{}, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("anthropic-version", anthropicVersion)
		if isStream {
			httpReq.Header.Set("Accept", "text/event-stream")
		}
		applyProviderAuth(httpReq, target.Provider)

		resp, reqErr = s.httpClient.Do(httpReq)
		if reqErr == nil && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
			break
		}
		if resp != nil && (reqErr != nil || try < retries) {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			resp = nil
		}
		if try < retries {
			select {
			case <-ctx.Done():
				return upstreamContextStatus(ctx.Err()), 0, protocol.UsageSnapshot{}, ctx.Err()
			case <-time.After(time.Duration(250*(try+1)) * time.Millisecond):
			}
		}
	}

	if reqErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return upstreamContextStatus(ctxErr), 0, protocol.UsageSnapshot{}, ctxErr
		}
		return http.StatusBadGateway, 0, protocol.UsageSnapshot{}, fmt.Errorf("upstream network error (%s): %w", target.Provider.ID, reqErr)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return resp.StatusCode, 0, protocol.UsageSnapshot{}, fmt.Errorf("upstream %s HTTP %d: %s", target.Provider.ID, resp.StatusCode, parseUpstreamErrorMessage(string(errBody)))
	}

	// Unary response
	if !isStream {
		ttft := time.Since(reqStart).Milliseconds()
		var aResp protocol.AnthropicResponse
		if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&aResp); err != nil {
			return http.StatusBadGateway, ttft, protocol.UsageSnapshot{}, fmt.Errorf("decode upstream unary response: %w", err)
		}
		gResp, usage := protocol.AnthropicUnaryToGemini(&aResp, target.Ref, protocol.NewToolResponseContext(gReq))
		w.Header().Set("X-BYOM-Provider", target.Provider.ID)
		w.Header().Set("X-BYOM-Model", target.Model.ID)
		w.Header().Set("X-BYOM-Route", target.Reason)
		writeJSON(w, http.StatusOK, gResp)
		return http.StatusOK, ttft, usage, nil
	}

	// Streaming response
	flusher, _ := w.(http.Flusher)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-BYOM-Provider", target.Provider.ID)
	w.Header().Set("X-BYOM-Model", target.Model.ID)
	w.Header().Set("X-BYOM-Route", target.Reason)
	if wantSSE {
		w.Header().Set("Content-Type", "text/event-stream")
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(http.StatusOK)

	var firstChunk bool
	var ttftMs int64
	var arrayStarted bool

	if !wantSSE {
		_, _ = io.WriteString(w, "[")
	}

	usage, streamErr := protocol.StreamAnthropicToGemini(resp.Body, target.Ref, func(chunk *protocol.GeminiResponse) error {
		if !firstChunk {
			firstChunk = true
			ttftMs = time.Since(reqStart).Milliseconds()
		}
		b, err := json.Marshal(chunk)
		if err != nil {
			return err
		}
		if wantSSE {
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return err
			}
		} else {
			if arrayStarted {
				if _, err := io.WriteString(w, ",\n"); err != nil {
					return err
				}
			}
			arrayStarted = true
			if _, err := w.Write(b); err != nil {
				return err
			}
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}, protocol.NewToolResponseContext(gReq))

	if !wantSSE && streamErr == nil {
		_, _ = io.WriteString(w, "]")
		if flusher != nil {
			flusher.Flush()
		}
	}

	if streamErr != nil {
		return http.StatusOK, ttftMs, usage, fmt.Errorf("%w: %v", errStreamCommitted, streamErr)
	}
	return http.StatusOK, ttftMs, usage, nil
}

func (s *Server) handleListModels(w http.ResponseWriter, _ *http.Request) {
	cfg := s.store.Get()
	list := protocol.GeminiModelList{
		Models: make([]protocol.GeminiModelInfo, 0),
	}
	for _, p := range cfg.Providers {
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			// Hidden models stay routable but must not leak into Gemini model
			// discovery, the same way they are omitted from the BYOM catalog.
			if !m.Enabled || m.Hidden {
				continue
			}
			alias := m.Alias
			if alias == "" {
				alias = strings.ToLower(m.ID)
			}
			list.Models = append(list.Models, protocol.GeminiModelInfo{
				Name:                       "models/" + alias,
				DisplayName:                fmt.Sprintf("%s [%s]", m.Name, p.Name),
				Description:                fmt.Sprintf("BYOM via %s (%s) — inputs: %s", p.ID, p.API, strings.Join(m.Inputs, ",")),
				InputTokenLimit:            m.ContextWindow,
				OutputTokenLimit:           m.MaxTokens,
				SupportedGenerationMethods: []string{"generateContent", "streamGenerateContent", "countTokens"},
			})
		}
	}
	writeJSON(w, http.StatusOK, list)
}

func parseGeminiActionPath(path string) (model string, action string, ok bool) {
	// Support:
	//   /v1beta/models/<model>:<action>
	//   /v1/models/<model>:<action>
	//   /models/<model>:<action>
	//   /models/<prefix>/v1beta/models/<model>:<action>
	//   including model IDs containing "models/" (e.g. accounts/fireworks/models/deepseek-v3)
	p := strings.TrimPrefix(path, "/")
	var rest string
	switch {
	case strings.Contains(p, "v1beta/models/"):
		idx := strings.Index(p, "v1beta/models/")
		rest = p[idx+len("v1beta/models/"):]
	case strings.Contains(p, "v1/models/"):
		idx := strings.Index(p, "v1/models/")
		rest = p[idx+len("v1/models/"):]
	case strings.HasPrefix(p, "models/"):
		rest = strings.TrimPrefix(p, "models/")
	default:
		idx := strings.Index(p, "models/")
		if idx < 0 {
			return "", "", false
		}
		rest = p[idx+len("models/"):]
	}
	colon := strings.LastIndex(rest, ":")
	if colon <= 0 || colon == len(rest)-1 {
		return "", "", false
	}
	model = strings.TrimSpace(rest[:colon])
	action = strings.TrimSpace(rest[colon+1:])
	switch action {
	case "generateContent", "streamGenerateContent", "countTokens":
		return model, action, true
	default:
		return "", "", false
	}
}

func hasVersionedOrOpenAISuffix(baseURL string) bool {
	low := strings.ToLower(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	for _, suf := range []string{"/v1", "/v2", "/v3", "/v4", "/v1beta", "/v1beta/openai", "/openai"} {
		if strings.HasSuffix(low, suf) {
			return true
		}
	}
	return false
}

func buildAnthropicMessagesURL(baseURL string) string {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(b, "/v1/messages") {
		return b
	}
	if strings.HasSuffix(b, "/v1") {
		return b + "/messages"
	}
	return b + "/v1/messages"
}

func buildOpenAIChatURL(baseURL string) string {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(b, "/chat/completions") {
		return b
	}
	if hasVersionedOrOpenAISuffix(b) {
		return b + "/chat/completions"
	}
	return b + "/v1/chat/completions"
}

func buildGeminiNativeURL(baseURL, modelID string, stream bool) (string, error) {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	low := strings.ToLower(b)
	if !strings.HasSuffix(low, "/v1beta") && !strings.HasSuffix(low, "/v1") {
		b += "/v1beta"
	}
	trimmed := strings.Trim(strings.TrimSpace(modelID), "/")
	trimmed = strings.TrimPrefix(trimmed, "models/")
	if trimmed == "" {
		return "", errors.New("gemini-native model id is empty")
	}
	rawSegs := strings.Split(trimmed, "/")
	escapedSegs := make([]string, 0, len(rawSegs))
	for _, seg := range rawSegs {
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." {
			return "", fmt.Errorf("invalid model id path segment %q", seg)
		}
		escapedSegs = append(escapedSegs, url.PathEscape(seg))
	}
	if len(escapedSegs) == 0 {
		return "", errors.New("gemini-native model id is empty")
	}
	action := ":generateContent"
	if stream {
		action = ":streamGenerateContent?alt=sse"
	}
	return b + "/models/" + strings.Join(escapedSegs, "/") + action, nil
}

func (s *Server) executeGeminiNativeTarget(
	ctx context.Context,
	w http.ResponseWriter,
	cfg config.Config,
	gReq *protocol.GeminiRequest,
	target router.ResolvedTarget,
	isStream bool,
	wantSSE bool,
	actualEffort *string,
	approxTokens ...int,
) (int, int64, protocol.UsageSnapshot, error) {
	var approxInputTokens int
	if len(approxTokens) > 0 {
		approxInputTokens = approxTokens[0]
	}
	baseURL, err := config.ExpandProviderURL(target.Provider.BaseURL, target.Provider.AccountID)
	if err != nil {
		return http.StatusBadRequest, 0, protocol.UsageSnapshot{}, err
	}
	endpoint, err := buildGeminiNativeURL(baseURL, target.Model.ID, isStream)
	if err != nil {
		return http.StatusBadRequest, 0, protocol.UsageSnapshot{}, err
	}
	nReq, err := protocol.GeminiToGeminiNative(gReq, protocol.TranslateOptions{
		Model:             target.Model,
		Stream:            isStream,
		EffortOverride:    target.EffortOverride,
		ApproxInputTokens: approxInputTokens,
	})
	if err != nil {
		return http.StatusBadRequest, 0, protocol.UsageSnapshot{}, err
	}
	if actualEffort != nil && nReq.GenerationConfig != nil && nReq.GenerationConfig.ThinkingConfig != nil {
		tc := nReq.GenerationConfig.ThinkingConfig
		if tc.ThinkingLevel != "" {
			*actualEffort = strings.ToLower(strings.TrimSpace(tc.ThinkingLevel))
		} else if tc.ThinkingBudget > 0 {
			*actualEffort = fmt.Sprintf("budget-%d", tc.ThinkingBudget)
		}
	}
	payload, err := json.Marshal(nReq)
	if err != nil {
		return http.StatusInternalServerError, 0, protocol.UsageSnapshot{}, err
	}

	reqStart := time.Now()
	retries := max(0, cfg.Guardrails.MaxRetries)

	var resp *http.Response
	var reqErr error
	for try := 0; try <= retries; try++ {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return http.StatusBadRequest, 0, protocol.UsageSnapshot{}, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if isStream {
			httpReq.Header.Set("Accept", "text/event-stream")
		}
		applyProviderAuth(httpReq, target.Provider)

		resp, reqErr = s.httpClient.Do(httpReq)
		if reqErr == nil && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
			break
		}
		if resp != nil && (reqErr != nil || try < retries) {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			resp = nil
		}
		if try < retries {
			select {
			case <-ctx.Done():
				return upstreamContextStatus(ctx.Err()), 0, protocol.UsageSnapshot{}, ctx.Err()
			case <-time.After(time.Duration(250*(try+1)) * time.Millisecond):
			}
		}
	}
	if reqErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return upstreamContextStatus(ctxErr), 0, protocol.UsageSnapshot{}, ctxErr
		}
		return http.StatusBadGateway, 0, protocol.UsageSnapshot{}, fmt.Errorf("upstream network error (%s): %w", target.Provider.ID, reqErr)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return resp.StatusCode, 0, protocol.UsageSnapshot{}, fmt.Errorf("upstream %s HTTP %d: %s", target.Provider.ID, resp.StatusCode, parseUpstreamErrorMessage(string(errBody)))
	}

	if !isStream {
		ttft := time.Since(reqStart).Milliseconds()
		rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		if err != nil {
			return http.StatusBadGateway, ttft, protocol.UsageSnapshot{}, fmt.Errorf("read gemini unary response: %w", err)
		}
		gResp, usage, err := protocol.GeminiNativeUnaryToGemini(rawBody, target.Ref)
		if err != nil {
			return geminiNativeErrorStatus(err), ttft, usage, err
		}
		w.Header().Set("X-BYOM-Provider", target.Provider.ID)
		w.Header().Set("X-BYOM-Model", target.Model.ID)
		w.Header().Set("X-BYOM-Route", target.Reason)
		writeJSON(w, http.StatusOK, gResp)
		return http.StatusOK, ttft, usage, nil
	}

	status, ttft, usage, err := s.writeGeminiStreamResponse(w, reqStart, wantSSE, target, func(emit func(*protocol.GeminiResponse) error) (protocol.UsageSnapshot, error) {
		return protocol.StreamGeminiNativeChunks(resp.Body, target.Ref, emit)
	})
	if err != nil && !errors.Is(err, errStreamCommitted) {
		status = geminiNativeErrorStatus(err)
	}
	return status, ttft, usage, err
}

func geminiNativeErrorStatus(err error) int {
	var upstream *protocol.GeminiUpstreamError
	// An HTTP 200 body carrying a 400 is still a request-level rejection, so it
	// must reach the ADR 0003 cap as one.
	if errors.As(err, &upstream) && (upstream.Code == http.StatusBadRequest || upstream.Code == 0 && upstream.Status == "INVALID_ARGUMENT") {
		return http.StatusBadRequest
	}
	return http.StatusBadGateway
}

func (s *Server) executeOpenAITarget(
	ctx context.Context,
	w http.ResponseWriter,
	cfg config.Config,
	gReq *protocol.GeminiRequest,
	target router.ResolvedTarget,
	isStream bool,
	wantSSE bool,
	actualEffort *string,
	approxTokens ...int,
) (int, int64, protocol.UsageSnapshot, error) {
	var approxInputTokens int
	if len(approxTokens) > 0 {
		approxInputTokens = approxTokens[0]
	}
	baseURL, err := config.ExpandProviderURL(target.Provider.BaseURL, target.Provider.AccountID)
	if err != nil {
		return http.StatusBadRequest, 0, protocol.UsageSnapshot{}, err
	}
	endpoint := buildOpenAIChatURL(baseURL)
	oReq, err := protocol.GeminiToOpenAI(gReq, protocol.TranslateOptions{
		Model:              target.Model,
		Stream:             isStream,
		EffortOverride:     target.EffortOverride,
		TargetRef:          target.Ref,
		ChatEndpoint:       endpoint,
		ApproxInputTokens:  approxInputTokens,
		GoogleOpenAICompat: isGoogleOpenAICompatBase(baseURL),
	})
	if err != nil {
		return http.StatusBadRequest, 0, protocol.UsageSnapshot{}, err
	}
	if actualEffort != nil {
		*actualEffort = strings.ToLower(strings.TrimSpace(oReq.ReasoningEffort))
	}
	payload, err := json.Marshal(oReq)
	if err != nil {
		return http.StatusInternalServerError, 0, protocol.UsageSnapshot{}, err
	}
	var opencodeSession string
	reqStart := time.Now()
	retries := max(0, cfg.Guardrails.MaxRetries)

	var resp *http.Response
	var reqErr error
	for try := 0; try <= retries; try++ {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return http.StatusBadRequest, 0, protocol.UsageSnapshot{}, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if isStream {
			httpReq.Header.Set("Accept", "text/event-stream")
		}
		// OpenAI-compatible endpoints default to Bearer when AuthType is unset,
		// while preserving explicit apiKey (x-api-key) or none.
		p := target.Provider
		if p.AuthType == "" {
			p.AuthType = "bearer"
		}
		applyProviderAuth(httpReq, p)
		if try == 0 {
			opencodeSession = openCodeGoSession(httpReq.URL, p.ID, gReq.SessionID)
		}
		applyOpenCodeGoHeaders(httpReq, opencodeSession)

		resp, reqErr = s.httpClient.Do(httpReq)
		if reqErr == nil && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
			break
		}
		if resp != nil && (reqErr != nil || try < retries) {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			resp = nil
		}
		if try < retries {
			select {
			case <-ctx.Done():
				return upstreamContextStatus(ctx.Err()), 0, protocol.UsageSnapshot{}, ctx.Err()
			case <-time.After(time.Duration(250*(try+1)) * time.Millisecond):
			}
		}
	}
	if reqErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return upstreamContextStatus(ctxErr), 0, protocol.UsageSnapshot{}, ctxErr
		}
		return http.StatusBadGateway, 0, protocol.UsageSnapshot{}, fmt.Errorf("upstream network error (%s): %w", target.Provider.ID, reqErr)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return resp.StatusCode, 0, protocol.UsageSnapshot{}, fmt.Errorf("upstream %s HTTP %d: %s", target.Provider.ID, resp.StatusCode, parseUpstreamErrorMessage(string(errBody)))
	}

	toolCtx := protocol.NewToolResponseContext(gReq)
	toolCtx.ChatEndpoint = endpoint
	if !isStream {
		ttft := time.Since(reqStart).Milliseconds()
		var oResp protocol.OpenAIResponse
		if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&oResp); err != nil {
			return http.StatusBadGateway, ttft, protocol.UsageSnapshot{}, fmt.Errorf("decode openai unary response: %w", err)
		}
		if err := protocol.ValidateOpenAIUnary(&oResp); err != nil {
			return http.StatusBadGateway, ttft, protocol.UsageSnapshot{}, err
		}
		gResp, usage := protocol.OpenAIUnaryToGemini(&oResp, target.Ref, toolCtx)
		w.Header().Set("X-BYOM-Provider", target.Provider.ID)
		w.Header().Set("X-BYOM-Model", target.Model.ID)
		w.Header().Set("X-BYOM-Route", target.Reason)
		writeJSON(w, http.StatusOK, gResp)
		return http.StatusOK, ttft, usage, nil
	}

	return s.writeGeminiStreamResponse(w, reqStart, wantSSE, target, func(emit func(*protocol.GeminiResponse) error) (protocol.UsageSnapshot, error) {
		return protocol.StreamOpenAIToGemini(resp.Body, target.Ref, emit, toolCtx)
	})
}

// Subscription credentials belong to the account's endpoint, not the last
// provider URL saved by the model picker.
func (s *Server) subscriptionResponsesURL(mode string) string {
	if mode == auth.AuthModeCodex {
		return s.siwc.CodexResponsesURL()
	}
	return strings.TrimRight(s.siwc.ResourceURL(), "/") + "/responses"
}

func buildOpenAIResponsesURL(baseURL string) string {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(b, "/responses") {
		return b
	}
	if hasVersionedOrOpenAISuffix(b) {
		return b + "/responses"
	}
	return b + "/v1/responses"
}

func isOfficialOpenAIBase(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, "api.openai.com")
}

func isOfficialAnthropicBase(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "api.anthropic.com")
}

func derivePromptCacheKey(providerID, modelID, subagentMode string) string {
	identity := providerID + ":" + modelID
	if mode := router.NormalizeSubagentMode(subagentMode); mode != "" {
		identity += ":subagent:" + mode
	}
	sum := sha256.Sum256([]byte(identity))
	return "agy-byom-" + hex.EncodeToString(sum[:8])
}

func shouldClampResponsesEffort(reason string) bool {
	switch reason {
	case "fallback", "breaker-failover", "background-guard", "multimodal-reroute", "default":
		return true
	default:
		return strings.HasPrefix(reason, "tier:")
	}
}
func deriveRelayKey(providerID, modelID, sessionKey string, bucket int) string {
	seed := fmt.Sprintf("%s:%s:%s:%d", providerID, modelID, sessionKey, bucket)
	sum := sha256.Sum256([]byte(seed))
	return "agy-byom-" + hex.EncodeToString(sum[:8])
}

// isSessionLimitError reports whether an upstream 400 is the relay's
// per-session request cap (Xingchi returns session_request_limit_exceeded).
func isSessionLimitError(body []byte) bool {
	low := strings.ToLower(string(body))
	for _, marker := range []string{
		"session_request_limit_exceeded",
		"session_request_limit",
		"100 次请求上限",
		"limit of 100 requests",
		"100 requests per session",
	} {
		if strings.Contains(low, strings.ToLower(marker)) {
			return true
		}
	}
	return false
}

type upstreamAttempt struct {
	effort        string
	requestedTier string
}

func (s *Server) executeResponsesTarget(
	ctx context.Context,
	w http.ResponseWriter,
	cfg config.Config,
	gReq *protocol.GeminiRequest,
	target router.ResolvedTarget,
	isStream bool,
	wantSSE bool,
	approxTokens ...int,
) (int, int64, protocol.UsageSnapshot, string, string, error) {
	var attempt upstreamAttempt
	status, ttft, usage, accountID, err := s.executeResponsesAttempt(ctx, w, cfg, gReq, target, isStream, wantSSE, &attempt, approxTokens...)
	return status, ttft, usage, accountID, attempt.effort, err
}

func (s *Server) executeResponsesAttempt(
	ctx context.Context,
	w http.ResponseWriter,
	cfg config.Config,
	gReq *protocol.GeminiRequest,
	target router.ResolvedTarget,
	isStream bool,
	wantSSE bool,
	meta *upstreamAttempt,
	approxTokens ...int,
) (int, int64, protocol.UsageSnapshot, string, error) {
	var approxInputTokens int
	if len(approxTokens) > 0 {
		approxInputTokens = approxTokens[0]
	}
	if target.Provider.AuthType != "chatgpt-oauth" {
		status, ttft, usage, err := s.executeResponsesOnce(ctx, w, cfg, gReq, target, isStream, wantSSE, auth.TokenInfo{}, false, approxInputTokens, meta)
		return status, ttft, usage, "", err
	}

	// ChatGPT subscription: rotate across the account pool. Per-account
	// cooldowns absorb 429/auth failures WITHOUT tripping the provider
	// breaker while another account can still serve the request.
	excludeIDs := make(map[string]bool)
	var lastStatus int
	var lastErr error
	for attempt := 0; attempt < 32; attempt++ {
		ti, terr := s.siwc.SelectPoolCandidate(ctx, target.Provider.AccountID, target.Model.ID, excludeIDs)
		if terr != nil {
			var pe *auth.PoolExhaustedError
			if errors.As(terr, &pe) && (lastStatus == http.StatusTooManyRequests || len(excludeIDs) == 0) {
				// All accounts cooling down: surface 429 + earliest reset.
				return http.StatusTooManyRequests, 0, protocol.UsageSnapshot{}, "", pe
			}
			if len(excludeIDs) > 0 && lastErr != nil {
				// Every candidate failed this request: surface the last real
				// upstream error (keeps single-account 401 semantics).
				return lastStatus, 0, protocol.UsageSnapshot{}, "", lastErr
			}
			if errors.As(terr, &pe) {
				return http.StatusTooManyRequests, 0, protocol.UsageSnapshot{}, "", pe
			}
			return http.StatusUnauthorized, 0, protocol.UsageSnapshot{}, "", terr
		}
		status, ttft, usage, err := s.executeResponsesOnce(ctx, w, cfg, gReq, target, isStream, wantSSE, ti, true, approxInputTokens, meta)
		if err == nil {
			s.siwc.MarkAccountSuccess(ti.Account.ID, target.Model.ID)
			return status, ttft, usage, ti.Account.ID, nil
		}
		if errors.Is(err, errStreamCommitted) || ctx.Err() != nil {
			// Headers already sent (or client gone): no failover possible.
			return status, ttft, usage, ti.Account.ID, err
		}
		lastStatus, lastErr = status, err
		var af *accountUpstreamFailure
		if errors.As(err, &af) {
			shouldFailover, _ := s.siwc.MarkAccountFailed(ti.Account.ID, target.Model.ID, af.Status, af.Body, af.RetryAfter)
			if !shouldFailover {
				// Request-scoped error (bad payload): identical on every
				// account — do not penalize or rotate.
				return status, ttft, usage, ti.Account.ID, err
			}
		} else {
			// Local failure (translation, decode): not the account's fault.
			return status, ttft, usage, ti.Account.ID, err
		}
		excludeIDs[ti.Account.ID] = true
	}
	if lastErr == nil {
		lastErr = errors.New("ChatGPT account pool exhausted")
		lastStatus = http.StatusTooManyRequests
	}
	return lastStatus, 0, protocol.UsageSnapshot{}, "", lastErr
}

// accountUpstreamFailure carries the raw upstream error body so the pool can
// classify cooldowns (Codex usage_limit_reached resets, Retry-After, …).
type accountUpstreamFailure struct {
	Status     int
	Body       []byte
	RetryAfter string
	Err        error
}

func (e *accountUpstreamFailure) Error() string { return e.Err.Error() }
func (e *accountUpstreamFailure) Unwrap() error { return e.Err }

// Only ChatGPT subscription GPTs can opt into priority processing.
func chatGPTTier(p config.ProviderConfig, model string) string {
	if p.FastMode && p.AuthType == "chatgpt-oauth" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "gpt-") {
		return "priority"
	}
	return ""
}

// executeResponsesOnce performs ONE upstream attempt for a resolved token.
// For subscription accounts ti is the selected pool account; for plain
// openai-responses providers ti is zero and isSIWC is false.
func (s *Server) executeResponsesOnce(
	ctx context.Context,
	w http.ResponseWriter,
	cfg config.Config,
	gReq *protocol.GeminiRequest,
	target router.ResolvedTarget,
	isStream bool,
	wantSSE bool,
	ti auth.TokenInfo,
	isSIWC bool,
	approxInputTokens int,
	meta *upstreamAttempt,
) (int, int64, protocol.UsageSnapshot, error) {
	if meta != nil {
		*meta = upstreamAttempt{}
	}
	baseURL, err := config.ExpandProviderURL(target.Provider.BaseURL, target.Provider.AccountID)
	if err != nil {
		return http.StatusBadRequest, 0, protocol.UsageSnapshot{}, err
	}
	officialOpenAI := isSIWC || isOfficialOpenAIBase(baseURL)
	subagentMode := ""
	if cfg.Routing.SubagentRoutingActive() {
		subagentMode = router.NormalizeSubagentMode(target.SubagentMode)
	}
	promptCacheKey := derivePromptCacheKey(target.Provider.ID, target.Model.ID, subagentMode)

	prov := target.Provider
	// The account's auth mode decides both the request dialect (Codex
	// backend vs SIWC) and the endpoint.
	var siwcToken, codexAccountID string
	isCodex := false
	if isSIWC {
		isCodex = ti.AuthMode == auth.AuthModeCodex
		siwcToken = ti.AccessToken
		codexAccountID = ti.ChatGPTAccountID
	}

	// Keep each conversation on its own prompt-cache/session key. Relays such
	// as Xingchi cap the number of requests sharing one key (100), so rotate
	// to a fresh key every 80 requests and fall back to a new key if the
	// upstream still reports the cap.
	sessionKey := strings.TrimSpace(gReq.SessionID)
	if sessionKey == "" {
		sessionKey = protocol.ConversationFingerprint(gReq)
	}
	bucket := s.nextSessionBucket(sessionKey)
	var rReq *protocol.ResponsesRequest
	buildPayload := func(bucket int) ([]byte, int, error) {
		cacheKey := promptCacheKey
		if target.Provider.ID == "xingchi" {
			cacheKey = deriveRelayKey(target.Provider.ID, target.Model.ID, sessionKey+subagentMode, bucket)
		}
		var err error
		rReq, err = protocol.GeminiToResponses(gReq, protocol.ResponsesOptions{
			TranslateOptions: protocol.TranslateOptions{
				Model:             target.Model,
				Stream:            isStream,
				EffortOverride:    target.EffortOverride,
				PromptCache:       cfg.Routing.PromptCacheControl,
				ApproxInputTokens: approxInputTokens,
				SkipCache:         target.SkipCache || target.Reason == "background-guard",
				PromptCacheKey:    cacheKey,
			},
			ClampToSupported: shouldClampResponsesEffort(target.Reason),
			OfficialOpenAI:   officialOpenAI,
			Subscription:     isSIWC && !isCodex,
			CodexBackend:     isCodex,
		})
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
		if meta != nil {
			meta.effort = ""
			if rReq.Reasoning != nil {
				meta.effort = strings.ToLower(strings.TrimSpace(rReq.Reasoning.Effort))
			}
		}
		rReq.ServiceTier = chatGPTTier(prov, target.Model.ID)
		payload, err := json.Marshal(rReq)
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}
		if os.Getenv("AGY_BYOM_DEBUG_SESSION") != "" {
			log.Printf("session debug: hasSessionId=%t bucket=%d bodyKey=%s", strings.TrimSpace(gReq.SessionID) != "", bucket, rReq.PromptCacheKey)
		}
		return payload, http.StatusOK, nil
	}
	payload, buildStatus, err := buildPayload(bucket)
	if err != nil {
		return buildStatus, 0, protocol.UsageSnapshot{}, err
	}

	endpoint := buildOpenAIResponsesURL(baseURL)
	if isSIWC {
		prov.AuthType = "bearer"
		prov.APIKey = config.NewSecret(siwcToken)
		endpoint = s.subscriptionResponsesURL(ti.AuthMode)
	} else if prov.AuthType == "" {
		prov.AuthType = "bearer"
	}

	toolCtx := protocol.NewToolResponseContext(gReq)
	// ChatGPT uses the session-id header for affinity, independently of the
	// accounting key in the body. Never send a local session ID or path.
	sessionID := promptCacheKey
	if isSIWC && toolCtx.SessionScope != "" {
		digest := sha256.Sum256([]byte(promptCacheKey + "\x00" + toolCtx.SessionScope))
		sessionID = "agy-byom-" + hex.EncodeToString(digest[:16])
	}

	reqStart := time.Now()
	retries := max(0, cfg.Guardrails.MaxRetries)
	if isSIWC {
		// Account rotation handles transient failures; retrying the same
		// rate-limited account only burns quota.
		retries = 0
	}
	refreshedOn401 := false
	sessionRetries := 0
	turnCompactions := 0
	var resp *http.Response
	var reqErr error
	for try := 0; ; try++ {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return http.StatusBadRequest, 0, protocol.UsageSnapshot{}, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if rReq.Stream {
			httpReq.Header.Set("Accept", "text/event-stream")
		}
		if isSIWC && rReq.PromptCacheKey != "" {
			httpReq.Header.Set("session-id", sessionID)
		}
		if isCodex {
			auth.ApplyCodexHeaders(httpReq, codexAccountID, sessionID)
		}
		applyProviderAuth(httpReq, prov)

		if meta != nil {
			meta.requestedTier = rReq.ServiceTier
		}
		resp, reqErr = s.httpClient.Do(httpReq)
		// A subscription token can be revoked server-side before its stated
		// expiry: force one refresh-token exchange and retry a single time.
		if reqErr == nil && resp.StatusCode == http.StatusUnauthorized && isSIWC && !refreshedOn401 {
			refreshedOn401 = true
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			resp = nil
			rti, terr := s.siwc.RefreshTokenForAccount(ctx, ti.Account.ID, siwcToken)
			if terr != nil {
				if isSIWC {
					return http.StatusUnauthorized, 0, protocol.UsageSnapshot{}, &accountUpstreamFailure{Status: http.StatusUnauthorized, Err: terr}
				}
				return http.StatusUnauthorized, 0, protocol.UsageSnapshot{}, terr
			}
			siwcToken = rti.AccessToken
			codexAccountID = rti.ChatGPTAccountID
			prov.APIKey = config.NewSecret(siwcToken)
			try-- // the auth retry does not consume an upstream retry slot
			continue
		}
		// A relay's per-session request cap can arrive as 400 or 429. Rotate
		// to a fresh key and retry transparently instead of surfacing it.
		// A turn-history cap is different: the request itself must be
		// compacted, because the upstream counts the turns it receives.
		if reqErr == nil && !isSIWC && resp.StatusCode >= 400 && resp.StatusCode != http.StatusUnauthorized &&
			(sessionRetries < 2 || turnCompactions < 2) {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
			_ = resp.Body.Close()
			if isTurnLimitError(body) && turnCompactions < 2 {
				limit := parseTurnLimit(body)
				compacted, changed := compactGeminiForTurnLimit(gReq, limit, turnCompactions)
				if changed {
					turnCompactions++
					log.Printf("turn compaction: limit=%d attempt=%d contents=%d->%d",
						limit, turnCompactions, len(gReq.Contents), len(compacted.Contents))
					gReq = compacted
					nextPayload, status, berr := buildPayload(bucket)
					if berr != nil {
						return status, 0, protocol.UsageSnapshot{}, berr
					}
					payload = nextPayload
					resp = nil
					try-- // the compaction retry does not consume a network retry slot
					continue
				}
			}
			if isSessionLimitError(body) && sessionRetries < 2 {
				sessionRetries++
				bucket = s.advanceSessionBucket(sessionKey)
				nextPayload, status, berr := buildPayload(bucket)
				if berr != nil {
					return status, 0, protocol.UsageSnapshot{}, berr
				}
				payload = nextPayload
				resp = nil
				try-- // the session retry does not consume a network retry slot
				continue
			}
			resp.Body = io.NopCloser(bytes.NewReader(body))
		}
		if (reqErr == nil && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests) || try >= retries {
			break
		}
		if resp != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			resp = nil
		}
		select {
		case <-ctx.Done():
			return upstreamContextStatus(ctx.Err()), 0, protocol.UsageSnapshot{}, ctx.Err()
		case <-time.After(time.Duration(250*(try+1)) * time.Millisecond):
		}
	}
	if reqErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return upstreamContextStatus(ctxErr), 0, protocol.UsageSnapshot{}, ctxErr
		}
		netErr := fmt.Errorf("upstream network error (%s): %w", target.Provider.ID, reqErr)
		if isSIWC {
			return http.StatusBadGateway, 0, protocol.UsageSnapshot{}, &accountUpstreamFailure{Status: 0, Err: netErr}
		}
		return http.StatusBadGateway, 0, protocol.UsageSnapshot{}, netErr
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		if isSIWC {
			return resp.StatusCode, 0, protocol.UsageSnapshot{}, &accountUpstreamFailure{
				Status:     resp.StatusCode,
				Body:       errBody,
				RetryAfter: resp.Header.Get("Retry-After"),
				Err:        auth.FormatSIWCError(resp.StatusCode, errBody),
			}
		}
		return resp.StatusCode, 0, protocol.UsageSnapshot{}, fmt.Errorf("upstream %s HTTP %d: %s", target.Provider.ID, resp.StatusCode, parseUpstreamErrorMessage(string(errBody)))
	}

	if !isStream {
		ttft := time.Since(reqStart).Milliseconds()
		var rResp *protocol.ResponsesObject
		// SIWC may omit Content-Type for SSE or return a JSON object after refresh.
		body := bufio.NewReader(resp.Body)
		first, err := body.Peek(1)
		if err != nil {
			return http.StatusBadGateway, ttft, protocol.UsageSnapshot{}, fmt.Errorf("read responses payload: %w", err)
		}
		if rReq.Stream && first[0] != '{' {
			collected, cerr := protocol.CollectResponsesSSE(body)
			if cerr != nil {
				return http.StatusBadGateway, ttft, protocol.UsageSnapshot{}, fmt.Errorf("collect responses stream: %w", cerr)
			}
			rResp = collected
		} else {
			var obj protocol.ResponsesObject
			if err := json.NewDecoder(io.LimitReader(body, 32<<20)).Decode(&obj); err != nil {
				return http.StatusBadGateway, ttft, protocol.UsageSnapshot{}, fmt.Errorf("decode responses unary payload: %w", err)
			}
			rResp = &obj
		}
		gResp, usage, cerr := protocol.ResponsesUnaryToGemini(rResp, target.Ref, officialOpenAI, toolCtx)
		if cerr != nil {
			return http.StatusBadGateway, ttft, usage, cerr
		}
		if isSIWC {
			w.Header().Set("X-BYOM-Account", ti.Account.ID)
		}
		w.Header().Set("X-BYOM-Provider", target.Provider.ID)
		w.Header().Set("X-BYOM-Model", target.Model.ID)
		w.Header().Set("X-BYOM-Route", target.Reason)
		writeJSON(w, http.StatusOK, gResp)
		return http.StatusOK, ttft, usage, nil
	}

	if isSIWC {
		w.Header().Set("X-BYOM-Account", ti.Account.ID)
	}
	status, ttft, usage, err := s.writeGeminiStreamResponse(w, reqStart, wantSSE, target, func(emit func(*protocol.GeminiResponse) error) (protocol.UsageSnapshot, error) {
		return protocol.StreamResponsesToGemini(resp.Body, target.Ref, officialOpenAI, emit, toolCtx)
	})
	return status, ttft, usage, err
}

func (s *Server) writeGeminiStreamResponse(
	w http.ResponseWriter,
	reqStart time.Time,
	wantSSE bool,
	target router.ResolvedTarget,
	run func(emit func(*protocol.GeminiResponse) error) (protocol.UsageSnapshot, error),
) (int, int64, protocol.UsageSnapshot, error) {
	flusher, _ := w.(http.Flusher)
	var firstChunk bool
	var ttftMs int64
	var arrayStarted bool
	commit := func() {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-BYOM-Provider", target.Provider.ID)
		w.Header().Set("X-BYOM-Model", target.Model.ID)
		w.Header().Set("X-BYOM-Route", target.Reason)
		if wantSSE {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(http.StatusOK)
		if !wantSSE {
			_, _ = io.WriteString(w, "[")
		}
	}
	usage, streamErr := run(func(chunk *protocol.GeminiResponse) error {
		if !firstChunk {
			firstChunk = true
			ttftMs = time.Since(reqStart).Milliseconds()
			// Nothing may be written to the client before the first chunk:
			// a stream that dies before producing anything (empty/garbage
			// upstream SSE) must stay uncommitted so the proxy loop can
			// record the failure and try the next fallback target.
			commit()
		}
		b, err := json.Marshal(chunk)
		if err != nil {
			return err
		}
		if wantSSE {
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return err
			}
		} else {
			if arrayStarted {
				if _, err := io.WriteString(w, ",\n"); err != nil {
					return err
				}
			}
			arrayStarted = true
			if _, err := w.Write(b); err != nil {
				return err
			}
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	})
	if streamErr == nil && !firstChunk {
		// A translator that succeeds without emitting anything must still
		// produce a well-formed response (headers plus an empty JSON array
		// or an empty event stream), exactly as before the deferred commit.
		commit()
	}
	if !wantSSE && streamErr == nil {
		_, _ = io.WriteString(w, "]")
		if flusher != nil {
			flusher.Flush()
		}
	}
	if streamErr != nil {
		if !firstChunk {
			// Failed before any client bytes were written: report the
			// failure without errStreamCommitted so fallback stays possible,
			// and drop the account header staged for this attempt so it
			// cannot leak onto a later fallback's response.
			w.Header().Del("X-BYOM-Account")
			return http.StatusBadGateway, ttftMs, usage, streamErr
		}
		return http.StatusOK, ttftMs, usage, fmt.Errorf("%w: %v", errStreamCommitted, streamErr)
	}
	return http.StatusOK, ttftMs, usage, nil
}

func applyProviderAuth(req *http.Request, p config.ProviderConfig) {
	// Apply custom headers first so explicit AuthType / APIKey cannot be silently overridden.
	for k, v := range p.CustomHeaders {
		tk := strings.TrimSpace(k)
		if tk == "" || strings.EqualFold(tk, "host") || strings.EqualFold(tk, "content-length") {
			continue
		}
		req.Header.Set(tk, v)
	}
	key := p.APIKey.Expose()
	if key != "" {
		switch p.AuthType {
		case "bearer":
			req.Header.Set("Authorization", "Bearer "+key)
		case "none":
			// no auth header
		default:
			if p.API == "gemini-native" {
				req.Header.Set("x-goog-api-key", key)
			} else {
				req.Header.Set("x-api-key", key)
			}
		}
	}
}

func redactProviderSecrets(input string, p config.ProviderConfig) string {
	secrets := make([]config.SecretString, 0, 1+len(p.CustomHeaders))
	secrets = append(secrets, p.APIKey)
	for _, v := range p.CustomHeaders {
		if len(strings.TrimSpace(v)) >= 6 {
			secrets = append(secrets, config.NewSecret(v))
		}
	}
	return config.RedactText(input, secrets...)
}

// sanitizeTelemetryError strips echoed upstream request/JSON bodies before persisting
// errors to metrics.json so prompt or tool content never leaks into telemetry.
func sanitizeTelemetryError(statusCode int, safeErr string) string {
	if safeErr == "" {
		return ""
	}
	if strings.Contains(safeErr, "stream already committed") {
		return "stream interrupted mid-response"
	}
	if strings.Contains(safeErr, "upstream network error") {
		return "upstream network error"
	}
	if statusCode >= 400 {
		return fmt.Sprintf("upstream HTTP %d", statusCode)
	}
	if len(safeErr) > 120 {
		return safeErr[:120]
	}
	return safeErr
}

func shouldRejectUnmappedNativeGemini(r *http.Request, cfg config.Config, requestedModel string) bool {
	return shouldRejectUnmappedNativeGeminiWithIndex(r, router.NewModelIndex(cfg), requestedModel)
}

func shouldRejectUnmappedNativeGeminiWithIndex(r *http.Request, index *router.ModelIndex, requestedModel string) bool {
	model := strings.ToLower(strings.TrimSpace(requestedModel))
	if !strings.HasPrefix(model, "gemini-") || index.IsExplicitlyConfigured(requestedModel) {
		return false
	}
	if strings.TrimSpace(r.Header.Get("x-goog-api-key")) == "agy-byom-local" ||
		strings.TrimSpace(r.URL.Query().Get("key")) == "agy-byom-local" {
		return true
	}
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	return len(authHdr) > len("bearer ") && strings.EqualFold(authHdr[:len("bearer ")], "bearer ") &&
		strings.TrimSpace(authHdr[len("bearer "):]) == "agy-byom-local"
}

func shouldPassthroughGemini(r *http.Request, cfg config.Config, requestedModel string) bool {
	return shouldPassthroughGeminiWithIndex(r, router.NewModelIndex(cfg), requestedModel)
}

func shouldPassthroughGeminiWithIndex(r *http.Request, index *router.ModelIndex, requestedModel string) bool {
	if index.IsExplicitlyConfigured(requestedModel) {
		return false
	}
	if key := strings.TrimSpace(r.Header.Get("x-goog-api-key")); key != "" && key != "agy-byom-local" {
		return true
	}
	if qk := strings.TrimSpace(r.URL.Query().Get("key")); qk != "" && qk != "agy-byom-local" {
		return true
	}
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authHdr) > len("bearer ") && strings.EqualFold(authHdr[:len("bearer ")], "bearer ") {
		tok := strings.TrimSpace(authHdr[len("bearer "):])
		if tok != "" && tok != "agy-byom-local" {
			return true
		}
	}
	return false
}

func anthropicWireEffort(req *protocol.AnthropicRequest) string {
	if req == nil || req.Thinking == nil || strings.EqualFold(req.Thinking.Type, "disabled") {
		return ""
	}
	if req.OutputConfig != nil {
		if effort := strings.ToLower(strings.TrimSpace(req.OutputConfig.Effort)); effort != "" {
			return effort
		}
	}
	if strings.EqualFold(req.Thinking.Type, "enabled") && req.Thinking.BudgetTokens > 0 {
		return fmt.Sprintf("budget-%d", req.Thinking.BudgetTokens)
	}
	return ""
}

func (s *Server) handleGeminiUpstreamPassthrough(w http.ResponseWriter, r *http.Request, rawBody []byte) {
	base := strings.TrimRight(s.geminiUpstreamURL, "/")
	if base == "" {
		base = "https://generativelanguage.googleapis.com"
	}
	targetURL := base + r.URL.RequestURI()
	req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, bytes.NewReader(rawBody))
	if err != nil {
		writeGeminiError(w, http.StatusBadGateway, "upstream request error: "+err.Error())
		return
	}
	copyForwardHeaders(req.Header, r.Header, true)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		writeGeminiError(w, http.StatusBadGateway, "upstream error: "+err.Error())
		return
	}
	defer resp.Body.Close()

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

func writeGeminiError(w http.ResponseWriter, code int, msg string) {
	status := "INTERNAL"
	switch code {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		status = "INVALID_ARGUMENT"
	case http.StatusUnauthorized, http.StatusForbidden:
		status = "PERMISSION_DENIED"
	case http.StatusNotFound:
		status = "NOT_FOUND"
	case http.StatusTooManyRequests:
		status = "RESOURCE_EXHAUSTED"
	case statusClientClosedRequest:
		status = "CANCELLED"
	case http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusGatewayTimeout:
		status = "UNAVAILABLE"
	}
	writeJSON(w, code, map[string]any{
		"error": map[string]any{
			"code":    code,
			"message": msg,
			"status":  status,
		},
	})
}

func newRequestID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "req_" + hex.EncodeToString(b[:])
}

// defaultFallbackStatuses are the transient upstream outcomes the gateway has
// always failed over on when no explicit routing.fallbackOnStatuses is set.
var defaultFallbackStatuses = map[int]bool{
	http.StatusRequestTimeout:  true,
	http.StatusTooManyRequests: true,
}

// maxPayloadErrorAttempts bounds how many targets a request-level failure may
// visit. One alternative endpoint is worth trying (a provider-specific rejection
// is not necessarily shared); beyond that the prompt itself is the problem and
// every extra attempt only burns quota and trips breakers.
const maxPayloadErrorAttempts = 2

// isPayloadErrorClass reports whether the failure is a property of the request
// rather than of the provider that rejected it.
func isPayloadErrorClass(c ErrorClass) bool {
	return c == ClassBadRequest || c == ClassThoughtSig || c == ClassToolProto
}

// redactedError wraps an upstream error with a secret-redacted message while
// preserving sentinel errors for errors.Is/As unwrapping.
type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.cause }

// providerEndpointKey collapses every key, account and model served by the same
// endpoint+protocol (preserving host:port) into one identity, so a request-level
// failure skips the rest of that endpoint in a single decision instead of once per alias.
func providerEndpointKey(p config.ProviderConfig) string {
	host := strings.TrimSpace(p.BaseURL)
	if u, err := url.Parse(host); err == nil && u.Host != "" {
		host = strings.ToLower(u.Host)
	}
	return p.API + "|" + host
}

// isGoogleOpenAICompatBase reports whether baseURL is the vendor endpoint whose
// OpenAI-compatible surface re-reads tool-call thought signatures from the
// non-standard extra_content.google.thought_signature field. Other
// OpenAI-compatible endpoints reject that field, so it stays off by default.
func isGoogleOpenAICompatBase(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "generativelanguage.googleapis.com")
}

// shouldFallbackOnStatus reports whether the current attempt may continue to
// the next fallback target. Transport errors (0), 5xx, default transient statuses
// (408, 429), and context-budget overflows always continue; configured
// routing.fallbackOnStatuses extends those defaults.
func shouldFallbackOnStatus(routing config.RoutingConfig, statusCode int, callErr error) bool {
	_, _, isCtxOverflow, _ := classifyUpstreamError(statusCode, callErr)
	return shouldFallbackStatus(routing, statusCode, callErr, isCtxOverflow)
}

func shouldFallbackStatus(routing config.RoutingConfig, statusCode int, callErr error, isCtxOverflow bool) bool {
	// A canceled client or an expired deadline is terminal: every remaining
	// target would fail the same way and only burn breakers.
	if errors.Is(callErr, context.Canceled) || statusCode == statusClientClosedRequest {
		return false
	}
	// Context overflow must fail over even when the operator did not list 400 as
	// fallback-worthy: the next model may hold the prompt. Moderation refusals
	// remain governed by routing.fallbackOnStatuses while staying breaker-neutral.
	if isCtxOverflow || errors.Is(callErr, protocol.ErrContextBudgetExceeded) {
		return true
	}
	if statusCode == 0 || statusCode >= 500 {
		return true
	}
	if statusCode < 400 {
		return false
	}
	if defaultFallbackStatuses[statusCode] {
		return true
	}
	if len(routing.FallbackOnStatuses) == 0 {
		return false
	}
	for _, token := range routing.FallbackOnStatuses {
		switch token {
		case "any":
			return true
		case "4xx":
			if statusCode >= 400 && statusCode <= 499 {
				return true
			}
		case "5xx":
			if statusCode >= 500 && statusCode <= 599 {
				return true
			}
		default:
			if code, err := strconv.Atoi(token); err == nil && code == statusCode {
				return true
			}
		}
	}
	return false
}
