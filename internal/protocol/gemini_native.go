package protocol

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"agy-byom/internal/config"
)

// geminiModelLevels lists the thinkingLevel values Google documents per model,
// most specific prefix first.
var geminiModelLevels = []struct {
	prefix string
	levels []string
}{
	{"gemma-4", []string{"minimal", "high"}},
	{"gemini-helium", []string{"minimal", "low", "medium", "high", "xhigh"}},
	{"gemini-4-neon", []string{"low", "medium", "high", "xhigh"}},
	{"gemini-4-hydrogen", []string{"low", "medium", "high", "xhigh"}},
	{"gemini-3.6-flash", []string{"minimal", "low", "medium", "high"}},
	{"gemini-3.5-flash-lite", []string{"minimal", "low", "medium", "high"}},
	{"gemini-3.1-flash-lite-image", []string{"minimal", "high"}},
	{"gemini-3.1-flash-lite", []string{"minimal", "low", "medium", "high"}},
	{"gemini-3-flash", []string{"minimal", "low", "medium", "high"}},
	{"gemini-3-pro", []string{"low", "high"}},
	{"gemini-nano-banana", []string{"minimal", "medium", "high"}},
	{"gemini-robotics-er-2", []string{"minimal", "low", "medium", "high"}},
}

// Typed errors for native Gemini responses that carry nothing usable.
var (
	ErrGeminiEmptyStream       = errors.New("empty gemini SSE stream")
	ErrGeminiMalformedStream   = errors.New("malformed gemini SSE stream")
	ErrGeminiTruncatedStream   = errors.New("gemini SSE stream ended without finishReason")
	ErrGeminiEmptyResponse     = errors.New("empty gemini upstream response")
	ErrGeminiMalformedResponse = errors.New("decode gemini unary response")
)

// GeminiUpstreamError models an error payload emitted by a native Gemini endpoint
// (either as a unary JSON error or inside an SSE stream).
type GeminiUpstreamError struct {
	Code    int    `json:"code,omitempty"`
	Status  string `json:"status,omitempty"`
	Message string `json:"message"`
}

func (e *GeminiUpstreamError) Error() string {
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = "unknown upstream error"
	}
	if e.Status != "" {
		return fmt.Sprintf("%s: %s", e.Status, msg)
	}
	if e.Code > 0 {
		return fmt.Sprintf("HTTP %d: %s", e.Code, msg)
	}
	return msg
}

// GeminiToGeminiNative deep-copies and sanitizes a Gemini GenerateContentRequest
// for forwarding to a native Gemini v1beta upstream without mutating req.
func GeminiToGeminiNative(req *GeminiRequest, opts TranslateOptions) (*GeminiRequest, error) {
	if req == nil {
		return nil, errors.New("empty gemini request")
	}

	out := &GeminiRequest{
		CachedContent: req.CachedContent,
		Extra:         maps.Clone(req.Extra),
	}
	// "model" names the BYOM entry; the Gemini API rejects the others.
	for _, key := range []string{"model", "labels", "requestType", "userAgent"} {
		delete(out.Extra, key)
	}

	// Normalize system_instruction -> systemInstruction and append model SystemPrompt.
	var sysParts []GeminiPart
	if sys := req.EffectiveSystem(); sys != nil {
		for _, p := range sys.Parts {
			sysParts = append(sysParts, cloneGeminiPart(p))
		}
	}
	if prompt := strings.TrimSpace(opts.Model.SystemPrompt); prompt != "" {
		sysParts = append(sysParts, GeminiPart{Text: prompt})
	}
	if len(sysParts) > 0 {
		role := ""
		if sys := req.EffectiveSystem(); sys != nil {
			role = sys.Role
		}
		degradeUnsupportedMedia(sysParts, opts.Model)
		out.SystemInstruction = &GeminiContent{Role: role, Parts: sysParts}
	}

	// Preserve contents, thought parts, and genuine native signatures while
	// stripping only foreign BYOM-synthetic or placeholder signatures.
	if len(req.Contents) > 0 {
		out.Contents = make([]GeminiContent, len(req.Contents))
		for i, c := range req.Contents {
			copied := GeminiContent{Role: c.Role}
			if len(c.Parts) > 0 {
				copied.Parts = make([]GeminiPart, len(c.Parts))
				for j, p := range c.Parts {
					copied.Parts[j] = cloneGeminiPart(p)
				}
				degradeUnsupportedMedia(copied.Parts, opts.Model)
				repairParts(c.Role, copied.Parts)
			}
			out.Contents[i] = copied
		}
	}

	// Preserve tools & toolConfig while honoring SupportsTools and NONE mode.
	toolChoiceNone := req.ToolConfig != nil &&
		req.ToolConfig.FunctionCallingConfig != nil &&
		strings.EqualFold(strings.TrimSpace(req.ToolConfig.FunctionCallingConfig.Mode), "NONE")

	if opts.Model.SupportsTools {
		hasDecls := false
		for _, t := range req.Tools {
			// Server-side tools (googleSearch, codeExecution, ...) live in Extra;
			// NONE only turns function calling off.
			tool := GeminiTool{Extra: t.Extra}
			for _, fn := range t.FunctionDeclarations {
				if toolChoiceNone || strings.TrimSpace(fn.Name) == "" {
					continue
				}
				// parameters takes Google's Schema subset only, so JSON Schema
				// must stay in parametersJsonSchema.
				if len(fn.ParametersJsonSchema) > 0 {
					fn.ParametersJsonSchema = normalizeJSONSchema(fn.ParametersJsonSchema)
					fn.Parameters = nil
				}
				tool.FunctionDeclarations = append(tool.FunctionDeclarations, fn)
			}
			hasDecls = hasDecls || len(tool.FunctionDeclarations) > 0
			if len(tool.FunctionDeclarations) > 0 || len(tool.Extra) > 0 {
				out.Tools = append(out.Tools, tool)
			}
		}
		if len(out.Tools) > 0 && req.ToolConfig != nil {
			tc := *req.ToolConfig
			if !hasDecls {
				tc.FunctionCallingConfig = nil
			} else if tc.FunctionCallingConfig != nil {
				fcc := *tc.FunctionCallingConfig
				fcc.AllowedFunctionNames = slices.Clone(fcc.AllowedFunctionNames)
				tc.FunctionCallingConfig = &fcc
			}
			if tc.FunctionCallingConfig != nil || len(tc.Extra) > 0 {
				out.ToolConfig = &tc
			}
		}
	}

	if len(req.SafetySettings) > 0 {
		out.SafetySettings = make([]json.RawMessage, len(req.SafetySettings))
		for i, raw := range req.SafetySettings {
			out.SafetySettings[i] = append(json.RawMessage(nil), raw...)
		}
	}

	gc := &GeminiGenConfig{}
	var incomingStops []string
	if req.GenerationConfig != nil {
		*gc = *req.GenerationConfig
		gc.Temperature, gc.TopP, gc.TopK = clonePtr(gc.Temperature), clonePtr(gc.TopP), clonePtr(gc.TopK)
		incomingStops = gc.StopSequences
		gc.StopSequences = nil
	}
	gc.MaxOutputTokens = resolveMaxOutputTokens(req, opts)
	if merged := mergeStopSequences(incomingStops, opts.Model.StopSequences); len(merged) > 0 {
		gc.StopSequences = merged[:min(len(merged), 5)] // Google's limit
	}
	gc.ThinkingConfig = buildGeminiNativeThinkingConfig(req, opts)
	out.GenerationConfig = gc

	return out, nil
}

// degradeUnsupportedMedia replaces media the model does not accept with a text
// note. It edits parts in place, so callers must pass cloned parts.
func degradeUnsupportedMedia(parts []GeminiPart, model config.ModelConfig) {
	for i := range parts {
		p := &parts[i]
		if note := unsupportedMediaNote(*p, model); note != "" {
			p.Text, p.InlineData, p.FileData = note, nil, nil
			p.Extra = nil // videoMetadata and friends describe the removed media
		}
		fr := p.FunctionResponse
		if fr == nil {
			continue
		}
		// functionResponse.parts accepts media only, so notes go in the response.
		var kept []GeminiPart
		var notes []string
		for _, nested := range fr.Parts {
			if note := unsupportedMediaNote(nested, model); note != "" {
				notes = append(notes, note)
			} else {
				kept = append(kept, nested)
			}
		}
		if len(notes) > 0 {
			if fr.Response == nil {
				fr.Response = map[string]any{}
			}
			fr.Parts, fr.Response["omitted_media"] = kept, notes
		}
	}
}

func unsupportedMediaNote(p GeminiPart, model config.ModelConfig) string {
	switch {
	case p.InlineData != nil && !acceptsGeminiMedia(model, p.InlineData.MimeType):
		return fmt.Sprintf("[Attached inline media (%s) — not supported by selected model or transport]", p.InlineData.MimeType)
	case p.FileData != nil && !acceptsGeminiMedia(model, p.FileData.MimeType):
		return fmt.Sprintf("[Attached file (%s) — not supported by selected model or transport]", p.FileData.MimeType)
	}
	return ""
}

// acceptsGeminiMedia gates images, video and audio on their own input kind.
// Documents have no Studio input toggle, so any multimodal model receives them.
func acceptsGeminiMedia(model config.ModelConfig, mime string) bool {
	mime = strings.TrimSpace(mime)
	switch {
	case isMimePrefix(mime, "image/"):
		return model.SupportsMedia("image")
	case isMimePrefix(mime, "video/"):
		return model.SupportsMedia("video")
	case isMimePrefix(mime, "audio/"):
		return model.SupportsMedia("audio")
	}
	return slices.ContainsFunc(model.Inputs, func(in string) bool { return in != "text" })
}

// geminiModelName is the lower-case model ID without "models/" or a gateway prefix.
func geminiModelName(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	return id[strings.LastIndex(id, "/")+1:]
}

func buildGeminiNativeThinkingConfig(req *GeminiRequest, opts TranslateOptions) *GeminiThinkingConfig {
	if !opts.Model.Reasoning || thinkingOff(opts.Model.Thinking.Mode) {
		return nil
	}

	name := geminiModelName(opts.Model.ID)
	mode := strings.ToLower(strings.TrimSpace(opts.Model.Thinking.Mode))
	// Neither value says anything about Gemini, so the model ID decides: 2.5
	// takes thinkingBudget, newer models thinkingLevel.
	if mode == "" || mode == "anthropic-adaptive" {
		mode = "gemini-level"
		if strings.HasPrefix(name, "gemini-2.5") {
			mode = "enabled"
		}
	}

	effort := strings.ToLower(strings.TrimSpace(opts.EffortOverride))
	incomingBudget, clientOff := 0, false
	if effort == "" && req != nil && req.GenerationConfig != nil && req.GenerationConfig.ThinkingConfig != nil {
		tc := req.GenerationConfig.ThinkingConfig
		effort = strings.ToLower(strings.TrimSpace(tc.ThinkingLevel))
		incomingBudget = tc.ThinkingBudget // -1 asks for dynamic thinking
		clientOff = tc.ZeroBudget && effort == ""
	}
	if effort == "" {
		effort = strings.ToLower(strings.TrimSpace(opts.Model.Thinking.DefaultLevel))
	}
	if clientOff || thinkingOff(effort) {
		return disabledGeminiThinking(mode, opts.Model, clientOff)
	}

	switch mode {
	case "gemini-level":
		if effort == "" {
			effort = "high"
		}
		return &GeminiThinkingConfig{
			IncludeThoughts: true,
			ThinkingLevel:   geminiThinkingLevel(effort, opts.Model),
		}
	case "enabled":
		budget := incomingBudget
		if budget == 0 {
			budget = opts.Model.Thinking.BudgetTokens
		}
		if budget == 0 && effort != "" {
			// Thinking counts against maxOutputTokens, so a budget guessed from
			// the effort must leave room for the answer.
			maxOut := resolveMaxOutputTokens(req, opts)
			budget = min(effortToBudget(effort), max(maxOut/2, maxOut-4096))
		}
		if budget == 0 {
			return nil
		}
		if budget > 0 {
			budget = clampGeminiBudget(name, budget)
		}
		return &GeminiThinkingConfig{IncludeThoughts: true, ThinkingBudget: budget}
	default:
		return nil
	}
}

// clampGeminiBudget keeps a budget inside the documented 2.5 ranges.
func clampGeminiBudget(name string, budget int) int {
	switch {
	case strings.HasPrefix(name, "gemini-2.5-pro"):
		return min(max(budget, 128), 32768)
	case strings.HasPrefix(name, "gemini-2.5-flash-lite"):
		return min(max(budget, 512), 24576)
	case strings.HasPrefix(name, "gemini-2.5-flash"):
		return min(budget, 24576)
	}
	return budget
}

// disabledGeminiThinking expresses "off" upstream; omitting thinkingConfig
// would leave the model's default thinking on. Level models cannot disable
// thinking, so they get their lowest level. Other budget models get a zero
// budget only when asked for or declared, because some reject it.
func disabledGeminiThinking(mode string, model config.ModelConfig, clientAsked bool) *GeminiThinkingConfig {
	name := geminiModelName(model.ID)
	switch mode {
	case "gemini-level":
		return &GeminiThinkingConfig{ThinkingLevel: geminiThinkingLevel("minimal", model)}
	case "enabled":
		if strings.HasPrefix(name, "gemini-2.5-pro") {
			return &GeminiThinkingConfig{ThinkingBudget: 128} // cannot be disabled
		}
		declaresOff := slices.ContainsFunc(model.Thinking.Efforts, func(e string) bool { return strings.EqualFold(strings.TrimSpace(e), "off") })
		if clientAsked || declaresOff || strings.HasPrefix(name, "gemini-2.5-flash") {
			return &GeminiThinkingConfig{ZeroBudget: true}
		}
	}
	return nil
}

// geminiThinkingLevel clamps effort to the user's declared ladder, then to the
// levels documented for the model: add-provider writes low/medium/high for
// every model, which some of them reject.
func geminiThinkingLevel(effort string, model config.ModelConfig) string {
	var declared, documented []string
	for _, e := range model.Thinking.Efforts {
		switch norm := strings.ToLower(strings.TrimSpace(e)); norm {
		case "minimal", "low", "medium", "high", "xhigh":
			if !slices.Contains(declared, norm) {
				declared = append(declared, norm)
			}
		}
	}
	name := geminiModelName(model.ID)
	for _, known := range geminiModelLevels {
		if strings.HasPrefix(name, known.prefix) {
			documented = known.levels
			break
		}
	}
	if len(declared) == 0 && len(documented) == 0 {
		declared = []string{"low", "medium", "high"}
	}
	return clampEffort(clampEffort(effort, declared), documented)
}

// repairParts fixes what stripping foreign signatures leaves behind: an emptied
// part keeps a data field, and the first functionCall of a model turn gets the
// placeholder Google requires there.
func repairParts(role string, parts []GeminiPart) {
	firstCall := !strings.EqualFold(role, "user")
	for i := range parts {
		p := &parts[i]
		if p.Text == "" && p.InlineData == nil && p.FileData == nil && p.FunctionCall == nil && p.FunctionResponse == nil && len(p.Extra) == 0 {
			p.EmptyText = true
		}
		if p.FunctionCall != nil && firstCall {
			firstCall = false
			if p.ThoughtSignature == "" {
				p.ThoughtSignature = PlaceholderThoughtSignature
			}
		}
	}
}

func cloneGeminiPart(p GeminiPart) GeminiPart {
	out := p
	if out.ThoughtSignature != "" && (IsBYOMSyntheticThoughtSignature(out.ThoughtSignature) || IsPlaceholderThoughtSignature(out.ThoughtSignature)) {
		out.ThoughtSignature = ""
	}
	if p.InlineData != nil {
		d := *p.InlineData
		d.MimeType = geminiAudioMIME(d.MimeType)
		out.InlineData = &d
	}
	if p.FileData != nil {
		f := *p.FileData
		f.MimeType = geminiAudioMIME(f.MimeType)
		out.FileData = &f
	}
	if p.FunctionCall != nil {
		fc := *p.FunctionCall
		fc.Args = cloneAnyMap(fc.Args)
		out.FunctionCall = &fc
	}
	if p.FunctionResponse != nil {
		fr := *p.FunctionResponse
		fr.Response = cloneAnyMap(fr.Response)
		if len(fr.Parts) > 0 {
			fr.Parts = make([]GeminiPart, len(p.FunctionResponse.Parts))
			for i, np := range p.FunctionResponse.Parts {
				fr.Parts[i] = cloneGeminiPart(np)
			}
		}
		out.FunctionResponse = &fr
	}
	return out
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAny(v)
	}
	return out
}

func cloneAny(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return cloneAnyMap(typed)
	case []any:
		arr := make([]any, len(typed))
		for i, elem := range typed {
			arr[i] = cloneAny(elem)
		}
		return arr
	default:
		return v
	}
}

// GeminiNativeUnaryToGemini parses a unary native Gemini GenerateContentResponse,
// returning a normalized response and usage snapshot or a typed error on error JSON.
func GeminiNativeUnaryToGemini(raw []byte, modelLabel string) (*GeminiResponse, UsageSnapshot, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, UsageSnapshot{}, ErrGeminiEmptyResponse
	}
	if err := parseGeminiErrorJSON(trimmed); err != nil {
		return nil, UsageSnapshot{}, err
	}
	var resp GeminiResponse
	err := json.Unmarshal(trimmed, &resp)
	if err == nil {
		err = CaptureNativeFields(trimmed, &resp)
	}
	if err != nil {
		return nil, UsageSnapshot{}, fmt.Errorf("%w: %w", ErrGeminiMalformedResponse, err)
	}
	if !hasGeminiResponseContent(&resp) {
		return nil, UsageSnapshot{}, ErrGeminiEmptyResponse
	}
	if modelLabel != "" {
		resp.ModelVersion = modelLabel
	}
	var usage UsageSnapshot
	extractGeminiNativeUsage(&resp, &usage)
	return &resp, usage, nil
}

// StreamGeminiNativeToGemini streams native Gemini SSE `data: {...}` events
// directly to w (flushing after each chunk when flusher is non-nil), preserving
// thought parts, native thoughtSignature values, and finishReason.
func StreamGeminiNativeToGemini(r io.Reader, w io.Writer, flusher http.Flusher, modelLabel string) (UsageSnapshot, error) {
	return StreamGeminiNativeChunks(r, modelLabel, func(chunk *GeminiResponse) error {
		b, err := json.Marshal(chunk)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	})
}

// StreamGeminiNativeChunks parses a native Gemini SSE stream and invokes
// emitChunk for each valid GenerateContentResponse event.
func StreamGeminiNativeChunks(r io.Reader, modelLabel string, emitChunk func(*GeminiResponse) error) (UsageSnapshot, error) {
	var usage UsageSnapshot
	sawValidEvent, finished := false, false
	var lastMalformed string
	var truncated string // broken JSON with no valid event after it
	var nonSSEBuf bytes.Buffer
	const maxNonSSEBytes = 8192

	scanner := bufio.NewScanner(r)
	// Inline images arrive as one line; match the unary response limit.
	scanner.Buffer(make([]byte, 64*1024), 32<<20)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			if !sawValidEvent && line != "" && nonSSEBuf.Len() < maxNonSSEBytes {
				remain := maxNonSSEBytes - nonSSEBuf.Len()
				if len(line) > remain {
					nonSSEBuf.WriteString(line[:remain])
				} else {
					nonSSEBuf.WriteString(line)
					if nonSSEBuf.Len() < maxNonSSEBytes {
						nonSSEBuf.WriteByte('\n')
					}
				}
			}
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		raw := []byte(payload)
		if err := parseGeminiErrorJSON(raw); err != nil {
			return usage, err
		}
		var chunk GeminiResponse
		if err := json.Unmarshal(raw, &chunk); err != nil || CaptureNativeFields(raw, &chunk) != nil || !hasGeminiResponseContent(&chunk) {
			lastMalformed = payload
			// Non-JSON keepalives and content-less objects are tolerated; a cut-off
			// JSON document means part of the response was lost.
			if (raw[0] == '{' || raw[0] == '[') && !json.Valid(raw) {
				truncated = payload
			}
			continue
		}
		sawValidEvent = true
		truncated = ""
		if modelLabel != "" {
			chunk.ModelVersion = modelLabel
		}
		extractGeminiNativeUsage(&chunk, &usage)
		// A blocked prompt is complete without any candidate.
		finished = finished || bytes.Contains(chunk.PromptFeedback, []byte("blockReason")) ||
			slices.ContainsFunc(chunk.Candidates, func(c GeminiCandidate) bool { return c.FinishReason != "" })
		if err := emitChunk(&chunk); err != nil {
			return usage, err
		}
	}
	if err := scanner.Err(); err != nil {
		return usage, fmt.Errorf("read gemini stream: %w", err)
	}
	if !sawValidEvent {
		if nonSSEBuf.Len() > 0 {
			if err := parseGeminiErrorJSON(bytes.TrimSpace(nonSSEBuf.Bytes())); err != nil {
				return usage, err
			}
		}
		if lastMalformed != "" {
			return usage, fmt.Errorf("%w: %s", ErrGeminiMalformedStream, truncate(lastMalformed, 200))
		}
		return usage, ErrGeminiEmptyStream
	}
	if truncated != "" {
		return usage, fmt.Errorf("%w: %s", ErrGeminiMalformedStream, truncate(truncated, 200))
	}
	if !finished {
		return usage, ErrGeminiTruncatedStream
	}
	return usage, nil
}

func hasGeminiResponseContent(resp *GeminiResponse) bool {
	if resp == nil {
		return false
	}
	for _, c := range resp.Candidates {
		if c.FinishReason != "" || len(c.Extra) > 0 || (c.Content != nil && (c.Content.Role != "" || len(c.Content.Parts) > 0)) {
			return true
		}
	}
	return resp.UsageMetadata != nil || len(resp.PromptFeedback) > 0
}

func extractGeminiNativeUsage(resp *GeminiResponse, usage *UsageSnapshot) {
	if resp == nil || usage == nil {
		return
	}
	if resp.ResponseID != "" {
		usage.ResponseID = resp.ResponseID
	}
	if len(resp.Candidates) > 0 && resp.Candidates[0].FinishReason != "" {
		usage.StopReason = resp.Candidates[0].FinishReason
	}
	if resp.UsageMetadata != nil {
		um := resp.UsageMetadata
		usage.CacheReadTokens = um.CachedContentTokenCount
		usage.InputTokens = um.PromptTokenCount
		if usage.CacheReadTokens > 0 && usage.InputTokens >= usage.CacheReadTokens {
			usage.InputTokens -= usage.CacheReadTokens
		}
		// Thinking is billed as output; the other dialects' counts include it.
		usage.OutputTokens = um.CandidatesTokenCount + um.ThoughtsTokenCount
		usage.ThoughtTokens = um.ThoughtsTokenCount
	}
}

func parseGeminiErrorJSON(raw []byte) error {
	var single struct {
		Error *GeminiUpstreamError `json:"error"`
	}
	if err := json.Unmarshal(raw, &single); err == nil && single.Error != nil && (single.Error.Message != "" || single.Error.Status != "" || single.Error.Code != 0) {
		return single.Error
	}
	var list []struct {
		Error *GeminiUpstreamError `json:"error"`
	}
	if err := json.Unmarshal(raw, &list); err == nil {
		for _, item := range list {
			if item.Error != nil && (item.Error.Message != "" || item.Error.Status != "" || item.Error.Code != 0) {
				return item.Error
			}
		}
	}
	return nil
}
