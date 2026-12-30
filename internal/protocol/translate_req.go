package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"agy-byom/internal/config"
)

// TranslateOptions customizes how a Gemini request is mapped to an upstream
// Anthropic Messages or OpenAI request.
type TranslateOptions struct {
	Model             config.ModelConfig
	Stream            bool
	EffortOverride    string       // Non-empty overrides model/client effort (e.g., background guard -> "minimal")
	PromptCache       bool         // Inject ephemeral cache_control breakpoints / prompt_cache_key
	SkipCache         bool         // True for background utility calls so they don't create dead cache entries
	PromptCacheKey    string       // Optional cache key for OpenAI Responses / OpenAI endpoints
	ReplayCache       *ReplayCache // Optional replay/signature cache; nil uses DefaultReplayCache
	OfficialAnthropic bool         // True when targeting api.anthropic.com directly
	// GoogleOpenAICompat is true when the target is Google's OpenAI-compatible
	// surface (generativelanguage.googleapis.com/v1beta/openai). That endpoint
	// validates the Gemini thought signature carried on every tool call, so the
	// translator must round-trip `extra_content.google.thought_signature`
	// instead of dropping it.
	GoogleOpenAICompat bool
	TargetRef          string // Provider/model identity for session-scoped reasoning replay
	ChatEndpoint       string // Resolved Chat Completions URL for signature discovery
	// ApproxInputTokens is the handler's estimate of the prompt size, used to
	// keep maxOutputTokens within the model's context window.
	ApproxInputTokens int
}

// GeminiToAnthropic converts a Gemini GenerateContentRequest into an Anthropic
// Messages API request with deterministic tool schemas, correlated tool IDs,
// adaptive thinking/effort mapping, multimodal blocks, and prompt cache hints.
func GeminiToAnthropic(req *GeminiRequest, opts TranslateOptions) (*AnthropicRequest, error) {
	if req == nil {
		return nil, fmt.Errorf("empty gemini request")
	}

	out := &AnthropicRequest{
		Model:  opts.Model.ID,
		Stream: opts.Stream,
	}

	// 1. Max tokens
	out.MaxTokens = resolveMaxOutputTokens(req, opts)

	useCache := opts.PromptCache && !opts.SkipCache
	replayCache := opts.ReplayCache
	if replayCache == nil {
		replayCache = DefaultReplayCache
	}

	// 2. Preserve the IDE instruction first, then append model-specific guidance.
	if sys := req.EffectiveSystem(); sys != nil {
		var sysTexts []string
		for _, p := range sys.Parts {
			if strings.TrimSpace(p.Text) != "" {
				sysTexts = append(sysTexts, p.Text)
			}
		}
		if len(sysTexts) > 0 {
			out.System = append(out.System, AnthropicTextBlock{Type: "text", Text: strings.Join(sysTexts, "\n\n")})
		}
	}
	if prompt := strings.TrimSpace(opts.Model.SystemPrompt); prompt != "" {
		out.System = append(out.System, AnthropicTextBlock{Type: "text", Text: prompt})
	}
	if useCache && len(out.System) > 0 {
		out.System[len(out.System)-1].CacheControl = &AnthropicCacheControl{Type: "ephemeral"}
	}

	// 3. Tools & tool choice (emit tool_choice only when tools are present)
	toolChoiceNone := false
	var desiredToolChoice *AnthropicToolChoice
	if req.ToolConfig != nil && req.ToolConfig.FunctionCallingConfig != nil {
		mode := strings.ToUpper(strings.TrimSpace(req.ToolConfig.FunctionCallingConfig.Mode))
		switch mode {
		case "NONE":
			toolChoiceNone = true
		case "ANY":
			allowed := req.ToolConfig.FunctionCallingConfig.AllowedFunctionNames
			if len(allowed) == 1 {
				desiredToolChoice = &AnthropicToolChoice{Type: "tool", Name: allowed[0]}
			} else {
				desiredToolChoice = &AnthropicToolChoice{Type: "any"}
			}
		case "AUTO":
			desiredToolChoice = &AnthropicToolChoice{Type: "auto"}
		}
	}

	if opts.Model.SupportsTools && !toolChoiceNone {
		for _, t := range req.Tools {
			for _, fn := range t.FunctionDeclarations {
				if strings.TrimSpace(fn.Name) == "" {
					continue
				}
				schema := normalizeJSONSchema(fn.EffectiveParameters())
				if schema == nil {
					schema = map[string]any{"type": "object", "properties": map[string]any{}}
				}
				if tStr, _ := schema["type"].(string); !strings.EqualFold(tStr, "object") {
					schema["type"] = "object"
				}
				out.Tools = append(out.Tools, AnthropicTool{
					Name:        fn.Name,
					Description: fn.Description,
					InputSchema: schema,
				})
			}
		}
		if len(out.Tools) > 0 {
			if desiredToolChoice != nil {
				out.ToolChoice = desiredToolChoice
			}
			if useCache {
				out.Tools[len(out.Tools)-1].CacheControl = &AnthropicCacheControl{Type: "ephemeral"}
			}
		}
	}

	requireSig := opts.OfficialAnthropic || strings.Contains(strings.ToLower(opts.Model.ID), "claude")

	// 4. Messages (with alternating role merging and tool_use <-> tool_result ID correlation)
	pendingCallsByName := make(map[string][]string)
	callSeq := 0
	var messages []AnthropicMessage

	appendMsg := func(msgRole string, blk []AnthropicContentBlock) {
		if len(blk) == 0 {
			return
		}
		if len(messages) > 0 && messages[len(messages)-1].Role == msgRole {
			if msgRole == "assistant" {
				messages[len(messages)-1].Content = mergeAssistantThinkingBlocks(messages[len(messages)-1].Content, blk)
			} else {
				messages[len(messages)-1].Content = append(messages[len(messages)-1].Content, blk...)
			}
			return
		}
		messages = append(messages, AnthropicMessage{
			Role:    msgRole,
			Content: blk,
		})
	}

	for msgIdx, c := range req.Contents {
		role := normalizeRole(c.Role)
		var thinkingBlocks []AnthropicContentBlock
		var blocks []AnthropicContentBlock
		var frBlocks []AnthropicContentBlock
		var thoughtText strings.Builder
		var thoughtSig string

		flushThought := func() {
			if role == "assistant" && thoughtText.Len() > 0 {
				if thoughtSig == "" {
					thoughtSig = replayCache.lookupThinking(thoughtText.String())
				}
				if thoughtSig != "" || !requireSig {
					thinkingBlocks = append(thinkingBlocks, AnthropicContentBlock{Type: "thinking", Thinking: thoughtText.String(), Signature: thoughtSig})
				}
			}
			thoughtText.Reset()
			thoughtSig = ""
		}

		for partIdx, p := range c.Parts {
			if p.Thought {
				if role == "assistant" {
					if p.Text != "" {
						thoughtText.WriteString(p.Text)
					}
					if sig := DecodeAnthropicThoughtSignature(p.ThoughtSignature); sig != "" {
						thoughtSig = sig
					}
				}
				continue
			}
			flushThought()

			switch {
			case p.FunctionCall != nil:
				callSeq++
				callID := strings.TrimSpace(p.FunctionCall.ID)
				if callID == "" {
					callID = deterministicToolID(msgIdx, partIdx, callSeq, p.FunctionCall.Name)
				}
				pendingCallsByName[p.FunctionCall.Name] = append(pendingCallsByName[p.FunctionCall.Name], callID)
				input := p.FunctionCall.Args
				if input == nil {
					input = map[string]any{}
				}
				blocks = append(blocks, AnthropicContentBlock{
					Type:  "tool_use",
					ID:    callID,
					Name:  p.FunctionCall.Name,
					Input: input,
				})

			case p.FunctionResponse != nil:
				callID := strings.TrimSpace(p.FunctionResponse.ID)
				if callID == "" {
					queue := pendingCallsByName[p.FunctionResponse.Name]
					if len(queue) > 0 {
						callID = queue[0]
						pendingCallsByName[p.FunctionResponse.Name] = queue[1:]
					} else {
						callSeq++
						callID = deterministicToolID(msgIdx, partIdx, callSeq, p.FunctionResponse.Name)
					}
				}
				resultContent := anthropicToolResultContent(p.FunctionResponse, opts.Model.SupportsMedia("image"))
				isErr := false
				if p.FunctionResponse.Response != nil {
					if _, hasErr := p.FunctionResponse.Response["error"]; hasErr {
						isErr = true
					}
				}
				// Antigravity/Gemini sometimes tags functionResponse turns with role="model";
				// Anthropic strictly requires tool_result inside a "user" message.
				frBlocks = append(frBlocks, AnthropicContentBlock{
					Type:      "tool_result",
					ToolUseID: callID,
					Content:   resultContent,
					IsError:   isErr,
				})

			case p.InlineData != nil:
				mime := strings.TrimSpace(p.InlineData.MimeType)
				if isMimePrefix(mime, "image/") && opts.Model.SupportsMedia("image") {
					blocks = append(blocks, AnthropicContentBlock{
						Type: "image",
						Source: &AnthropicMediaSource{
							Type:      "base64",
							MediaType: mime,
							Data:      p.InlineData.Data,
						},
					})
				} else if isMimePrefix(mime, "image/") || isMimePrefix(mime, "video/") || isMimePrefix(mime, "audio/") {
					blocks = append(blocks, AnthropicContentBlock{
						Type: "text",
						Text: fmt.Sprintf("[Attached inline media (%s) — not supported by selected model or transport]", mime),
					})
				} else {
					blocks = append(blocks, AnthropicContentBlock{
						Type: "text",
						Text: fmt.Sprintf("[Attached binary content: %s (%d base64 chars)]", mime, len(p.InlineData.Data)),
					})
				}

			case p.FileData != nil:
				if strings.TrimSpace(p.FileData.FileURI) == "" {
					continue
				}
				mime := strings.TrimSpace(p.FileData.MimeType)
				if isMimePrefix(mime, "image/") && opts.Model.SupportsMedia("image") {
					blocks = append(blocks, AnthropicContentBlock{
						Type: "image",
						Source: &AnthropicMediaSource{
							Type:      "url",
							MediaType: p.FileData.MimeType,
							URL:       p.FileData.FileURI,
						},
					})
				} else if isMimePrefix(mime, "image/") {
					blocks = append(blocks, AnthropicContentBlock{
						Type: "text",
						Text: fmt.Sprintf("[Attached file (%s) — not supported by selected model or transport]", p.FileData.MimeType),
					})
				} else {
					blocks = append(blocks, AnthropicContentBlock{
						Type: "text",
						Text: fmt.Sprintf("[Referenced file: %s (%s)]", p.FileData.FileURI, p.FileData.MimeType),
					})
				}

			case p.Text != "":
				blocks = append(blocks, AnthropicContentBlock{
					Type: "text",
					Text: p.Text,
				})
			}
		}
		flushThought()
		if len(thinkingBlocks) > 0 {
			blocks = append(thinkingBlocks, blocks...)
		}

		appendMsg(role, blocks)
		appendMsg("user", frBlocks)
	}

	if len(messages) == 0 {
		messages = []AnthropicMessage{{
			Role:    "user",
			Content: []AnthropicContentBlock{{Type: "text", Text: "Hello"}},
		}}
	}
	if messages[0].Role != "user" {
		messages = append([]AnthropicMessage{{
			Role:    "user",
			Content: []AnthropicContentBlock{{Type: "text", Text: "Continue."}},
		}}, messages...)
	}
	messages = sanitizeToolPairs(messages)

	// Place up to 2 sliding prompt-cache breakpoints on the last two user turns
	// (total <= 4 breakpoints including system + tools) so multi-turn agent loops
	// preserve exact prefix hits across consecutive turns.
	if useCache {
		attachTailCacheControl(messages)
	}
	out.Messages = messages

	// 5. Sampling & Thinking / Effort config
	var incomingStops []string
	if req.GenerationConfig != nil {
		gc := req.GenerationConfig
		if gc.Temperature != nil {
			t := *gc.Temperature
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
			out.Temperature = &t
		}
		if gc.TopP != nil {
			out.TopP = gc.TopP
		}
		if gc.TopK != nil && *gc.TopK > 0 {
			out.TopK = gc.TopK
		}
		incomingStops = gc.StopSequences
	}
	if merged := mergeStopSequences(incomingStops, opts.Model.StopSequences); len(merged) > 0 {
		out.StopSequences = merged
	}

	applyThinkingConfig(out, req, opts)

	// Non-Claude Anthropic-compatible endpoints (e.g., DeepSeek) reject tool_use
	// assistant turns lacking a leading thinking block while thinking mode is active.
	if !requireSig && out.Thinking != nil && out.Thinking.Type != "disabled" {
		backfillAnthropicThinkingBlocks(out.Messages)
	}

	// Anthropic forbids temperature != 1 when thinking is enabled in many implementations
	if out.Thinking != nil && out.Thinking.Type == "enabled" && out.Temperature != nil {
		out.Temperature = nil
	}

	return out, nil
}

func isAnthropicThinkingBlock(b AnthropicContentBlock) bool {
	return b.Type == "thinking" || b.Type == "redacted_thinking"
}

func mergeAssistantThinkingBlocks(existing, incoming []AnthropicContentBlock) []AnthropicContentBlock {
	var thinking, rest []AnthropicContentBlock
	for _, b := range existing {
		if isAnthropicThinkingBlock(b) {
			thinking = append(thinking, b)
		} else {
			rest = append(rest, b)
		}
	}
	for _, b := range incoming {
		if isAnthropicThinkingBlock(b) {
			thinking = append(thinking, b)
		} else {
			rest = append(rest, b)
		}
	}
	return append(thinking, rest...)
}

func backfillAnthropicThinkingBlocks(messages []AnthropicMessage) {
	for i := range messages {
		if messages[i].Role != "assistant" || len(messages[i].Content) == 0 {
			continue
		}
		if isAnthropicThinkingBlock(messages[i].Content[0]) {
			continue
		}
		hasToolUse := false
		for _, b := range messages[i].Content {
			if b.Type == "tool_use" {
				hasToolUse = true
				break
			}
		}
		if hasToolUse {
			messages[i].Content = append([]AnthropicContentBlock{{Type: "thinking", Thinking: "..."}}, messages[i].Content...)
		}
	}
}

// anthropicToolResultContent preserves supported nested media as content blocks
// and never embeds encoded media in a text fallback.
func anthropicToolResultContent(resp *GeminiFunctionResponse, supportsImage bool) any {
	if len(resp.Parts) == 0 {
		return serializeToolResponse(resp.Response)
	}
	var blocks []AnthropicContentBlock
	if len(resp.Response) > 0 {
		blocks = append(blocks, AnthropicContentBlock{Type: "text", Text: serializeToolResponse(resp.Response)})
	}
	var addPart func(GeminiPart, int)
	addPart = func(p GeminiPart, depth int) {
		switch {
		case p.Thought:
			return
		case p.FunctionResponse != nil:
			if len(p.FunctionResponse.Response) > 0 {
				blocks = append(blocks, AnthropicContentBlock{Type: "text", Text: serializeToolResponse(p.FunctionResponse.Response)})
			}
			if depth < 4 {
				for _, nested := range p.FunctionResponse.Parts {
					addPart(nested, depth+1)
				}
			}
		case p.InlineData != nil:
			mime := strings.TrimSpace(p.InlineData.MimeType)
			if isMimePrefix(mime, "image/") && supportsImage {
				blocks = append(blocks, AnthropicContentBlock{Type: "image", Source: &AnthropicMediaSource{Type: "base64", MediaType: mime, Data: p.InlineData.Data}})
			} else {
				blocks = append(blocks, AnthropicContentBlock{Type: "text", Text: fmt.Sprintf("[Attached inline media (%s) — not supported by selected model or transport]", mime)})
			}
		case p.FileData != nil:
			if strings.TrimSpace(p.FileData.FileURI) == "" {
				return
			}
			mime := strings.TrimSpace(p.FileData.MimeType)
			if isMimePrefix(mime, "image/") && supportsImage {
				blocks = append(blocks, AnthropicContentBlock{Type: "image", Source: &AnthropicMediaSource{Type: "url", MediaType: mime, URL: p.FileData.FileURI}})
			} else {
				blocks = append(blocks, AnthropicContentBlock{Type: "text", Text: fmt.Sprintf("[Attached file (%s) — not supported by selected model or transport]", mime)})
			}
		case p.Text != "":
			blocks = append(blocks, AnthropicContentBlock{Type: "text", Text: p.Text})
		}
	}
	for _, p := range resp.Parts {
		addPart(p, 1)
	}
	if len(blocks) == 0 {
		return serializeToolResponse(resp.Response)
	}
	return blocks
}

// resolveMaxOutputTokens computes the outgoing output-token cap shared by
// every request translator: the model default (fallback 16384), overridden
// by an explicit client maxOutputTokens, clamped to the model's advertised
// output limit, and finally capped to the context-window headroom left by
// the estimated prompt so input + output never exceeds the window.
func resolveMaxOutputTokens(req *GeminiRequest, opts TranslateOptions) int {
	maxOut := opts.Model.DefaultMaxOut
	if maxOut <= 0 {
		maxOut = 16384
	}
	if req != nil && req.GenerationConfig != nil && req.GenerationConfig.MaxOutputTokens > 0 {
		maxOut = req.GenerationConfig.MaxOutputTokens
	}
	// An oversized parent-requested cap (e.g. an orchestrator asking for
	// 65536 from an executor with a smaller output limit) must clamp down.
	if opts.Model.MaxTokens > 0 && maxOut > opts.Model.MaxTokens {
		maxOut = opts.Model.MaxTokens
	}
	if opts.Model.ContextWindow > 0 && opts.ApproxInputTokens > 0 {
		// Small safety buffer for tokenizer error, never collapsing the
		// output budget below a usable floor.
		margin := min(2048, max(256, opts.ApproxInputTokens/20))
		headroom := opts.Model.ContextWindow - opts.ApproxInputTokens - margin
		if floor := min(1024, maxOut); headroom < floor {
			headroom = floor
		}
		if maxOut > headroom {
			maxOut = headroom
		}
	}
	return maxOut
}

// declaresOff reports whether the user listed "off" for the model, which is the
// opt-in for sending an explicit "none" upstream; many upstreams reject it.
func declaresOff(m config.ModelConfig) bool {
	return slices.ContainsFunc(m.Thinking.Efforts, func(e string) bool { return strings.EqualFold(strings.TrimSpace(e), "off") })
}

func mergeStopSequences(incoming, configured []string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, list := range [][]string{incoming, configured} {
		for _, s := range list {
			if s == "" || seen[s] {
				continue
			}
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func thinkingOff(effort string) bool {
	effort = strings.ToLower(strings.TrimSpace(effort))
	return effort == "off" || effort == "none"
}

func applyThinkingConfig(out *AnthropicRequest, req *GeminiRequest, opts TranslateOptions) {
	if !opts.Model.Reasoning || thinkingOff(opts.Model.Thinking.Mode) {
		return
	}

	mode := opts.Model.Thinking.Mode
	if mode == "" {
		mode = "anthropic-adaptive"
	}

	requestedEffort := strings.ToLower(strings.TrimSpace(opts.EffortOverride))
	requestedBudget := 0

	if requestedEffort == "" && req.GenerationConfig != nil && req.GenerationConfig.ThinkingConfig != nil {
		tc := req.GenerationConfig.ThinkingConfig
		if tc.ThinkingLevel != "" {
			requestedEffort = strings.ToLower(strings.TrimSpace(tc.ThinkingLevel))
		}
		if tc.ThinkingBudget > 0 {
			requestedBudget = tc.ThinkingBudget
		}
	}
	if requestedEffort == "" {
		requestedEffort = strings.ToLower(strings.TrimSpace(opts.Model.Thinking.DefaultLevel))
	}
	if thinkingOff(requestedEffort) {
		out.Thinking = &AnthropicThinking{Type: "disabled"}
		if out.MaxTokens > 0 && out.MaxTokens < 512 {
			out.MaxTokens = 512
		}
		return
	}
	if requestedEffort == "" {
		requestedEffort = "high"
	}

	// For tiny utility calls (e.g., conversation title with max_tokens <= 256),
	// disable thinking when an effort override was forced and ensure headroom.
	if opts.EffortOverride != "" && out.MaxTokens > 0 && out.MaxTokens <= 256 {
		out.Thinking = &AnthropicThinking{Type: "disabled"}
		if out.MaxTokens < 512 {
			out.MaxTokens = 512
		}
		return
	}

	switch mode {
	case "anthropic-adaptive", "gemini-level":
		efforts := opts.Model.Thinking.Efforts
		// The picker offers "Off" and "Minimal" to models declaring "off", but
		// the API has neither as an effort.
		if declaresOff(opts.Model) {
			efforts = slices.DeleteFunc(slices.Clone(efforts), func(e string) bool {
				switch strings.ToLower(strings.TrimSpace(e)) {
				case "off", "none", "minimal":
					return true
				}
				return false
			})
		}
		if len(efforts) == 0 {
			efforts = []string{"low", "medium", "high", "max"}
		}
		effort := clampEffort(requestedEffort, efforts)
		if requestedEffort == "minimal" && declaresOff(opts.Model) {
			effort = clampEffort("low", efforts)
		}
		out.Thinking = &AnthropicThinking{Type: "adaptive"}
		if effort != "" {
			out.OutputConfig = &AnthropicOutputConfig{Effort: effort}
		}
	case "enabled":
		if out.MaxTokens > 0 && out.MaxTokens < 1025 {
			out.Thinking = &AnthropicThinking{Type: "disabled"}
			return
		}
		explicitBudget := requestedBudget > 0 || opts.Model.Thinking.BudgetTokens > 0
		budget := requestedBudget
		if budget <= 0 {
			budget = opts.Model.Thinking.BudgetTokens
		}
		if budget <= 0 {
			budget = effortToBudget(requestedEffort)
		}
		if out.MaxTokens > 0 {
			if explicitBudget {
				if budget >= out.MaxTokens {
					budget = min(max(1024, out.MaxTokens/2), out.MaxTokens-1)
				}
			} else {
				maxBudget := max(out.MaxTokens/2, out.MaxTokens-4096)
				capBudget := min(max(1024, maxBudget), out.MaxTokens-1)
				budget = min(budget, capBudget)
			}
		}
		out.Thinking = &AnthropicThinking{
			Type:         "enabled",
			BudgetTokens: budget,
		}
	}
}

func clampEffort(desired string, supported []string) string {
	desired = strings.ToLower(strings.TrimSpace(desired))
	if len(supported) == 0 {
		return desired
	}
	for _, s := range supported {
		if strings.EqualFold(s, desired) {
			return s
		}
	}
	// Rank ordering to pick nearest supported level
	rank := map[string]int{
		"none":    0,
		"minimal": 1,
		"low":     2,
		"medium":  3,
		"high":    4,
		"xhigh":   5,
		"max":     6,
		"ultra":   7,
	}
	wantRank, ok := rank[desired]
	if !ok {
		return supported[len(supported)/2]
	}
	best := supported[0]
	bestDist := 999
	for _, s := range supported {
		r := rank[strings.ToLower(s)]
		d := r - wantRank
		if d < 0 {
			d = -d
		}
		if d < bestDist {
			bestDist = d
			best = s
		}
	}
	return best
}

func effortToBudget(effort string) int {
	switch strings.ToLower(effort) {
	case "minimal":
		return 1024
	case "low":
		return 2048
	case "medium":
		return 8192
	case "high":
		return 16384
	case "xhigh", "max":
		return 32768
	case "ultra":
		return 49152
	default:
		return 8192
	}
}

func normalizeRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "model", "assistant":
		return "assistant"
	default:
		return "user"
	}
}

func deterministicToolID(msgIdx, partIdx, seq int, name string) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%d:%s", msgIdx, partIdx, seq, name)))
	return "toolu_" + hex.EncodeToString(h[:8])
}

func serializeToolResponse(resp map[string]any) string {
	if resp == nil {
		return "{}"
	}
	if s, ok := resp["output"].(string); ok && len(resp) == 1 {
		return s
	}
	if s, ok := resp["result"].(string); ok && len(resp) == 1 {
		return s
	}
	b, err := json.Marshal(resp)
	if err != nil {
		return fmt.Sprintf("%v", resp)
	}
	return string(b)
}

// normalizeJSONSchema converts Gemini uppercase schema types (OBJECT, STRING, ...)
// and string-encoded integer keywords recursively to standard JSON Schema.
// Only the root schema synthesizes an empty "properties": {} map when omitted;
// nested object nodes without "properties" (e.g. call_mcp_tool.Arguments) are
// free-form maps, and adding "properties": {} causes Codex/OpenAI backends to
// strip all keys to {}.
func normalizeJSONSchema(in map[string]any) map[string]any {
	return normalizeJSONSchemaNode(in, true)
}

func normalizeJSONSchemaNode(in map[string]any, isRoot bool) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if k == "$schema" {
			continue
		}
		if k == "type" {
			if s, ok := v.(string); ok {
				out[k] = strings.ToLower(s)
				continue
			}
		}
		if isSchemaIntKeyword(k) {
			if s, ok := v.(string); ok {
				if n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
					out[k] = n
					continue
				}
			}
		}
		switch typed := v.(type) {
		case map[string]any:
			out[k] = normalizeJSONSchemaNode(typed, false)
		case []any:
			arr := make([]any, len(typed))
			for i, elem := range typed {
				if m, ok := elem.(map[string]any); ok {
					arr[i] = normalizeJSONSchemaNode(m, false)
				} else {
					arr[i] = elem
				}
			}
			out[k] = arr
		default:
			out[k] = v
		}
	}
	if isRoot {
		if t, _ := out["type"].(string); t == "object" {
			if _, hasProps := out["properties"]; !hasProps {
				out["properties"] = map[string]any{}
			}
		}
	}
	return out
}

func isSchemaIntKeyword(key string) bool {
	switch key {
	case "minItems", "maxItems", "minLength", "maxLength", "minProperties", "maxProperties":
		return true
	default:
		return false
	}
}

func attachTailCacheControl(messages []AnthropicMessage) {
	// Mark up to the last two user turns (sliding dual-breakpoint strategy) so
	// turn N's tail remains cached when turn N+1 appends new tool results/user text.
	placed := 0
	for i := len(messages) - 1; i >= 0 && placed < 2; i-- {
		if messages[i].Role == "user" && len(messages[i].Content) > 0 {
			lastIdx := len(messages[i].Content) - 1
			messages[i].Content[lastIdx].CacheControl = &AnthropicCacheControl{Type: "ephemeral"}
			placed++
		}
	}
}
