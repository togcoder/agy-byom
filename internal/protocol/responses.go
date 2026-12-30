package protocol

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

const responsesSignaturePrefix = "agy-openai-reasoning-v1:"

// ResponsesRequest models an OpenAI Responses API (/v1/responses) request.
type ResponsesRequest struct {
	ServiceTier       string              `json:"service_tier,omitempty"`
	Model             string              `json:"model"`
	Instructions      string              `json:"instructions,omitempty"`
	Input             []any               `json:"input"`
	Tools             []ResponsesTool     `json:"tools,omitempty"`
	ToolChoice        any                 `json:"tool_choice,omitempty"`
	ParallelToolCalls *bool               `json:"parallel_tool_calls,omitempty"`
	Reasoning         *ResponsesReasoning `json:"reasoning,omitempty"`
	Include           []string            `json:"include,omitempty"`
	Store             *bool               `json:"store,omitempty"`
	Stream            bool                `json:"stream"`
	MaxOutputTokens   int                 `json:"max_output_tokens,omitempty"`
	Temperature       *float64            `json:"temperature,omitempty"`
	TopP              *float64            `json:"top_p,omitempty"`
	PromptCacheKey    string              `json:"prompt_cache_key,omitempty"`
}

type ResponsesReasoning struct {
	Effort  string `json:"effort,omitempty"`
	Summary string `json:"summary,omitempty"`
}

type ResponsesTool struct {
	Type        string         `json:"type"` // "function"
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
	Strict      *bool          `json:"strict,omitempty"`
}

type ResponsesInputMessage struct {
	Type    string `json:"type,omitempty"` // "message" (required by the Codex backend)
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type ResponsesInputPart struct {
	Type     string `json:"type"` // "input_text", "input_image", "input_audio", "output_text"
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
	AudioURL string `json:"audio_url,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

type ResponsesFunctionCallItem struct {
	Type      string `json:"type"` // "function_call"
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ResponsesFunctionOutputItem struct {
	Type   string `json:"type"` // "function_call_output"
	CallID string `json:"call_id"`
	Output string `json:"output"`
}

type ResponsesObject struct {
	ServiceTier       string                   `json:"service_tier,omitempty"`
	ID                string                   `json:"id"`
	Model             string                   `json:"model"`
	Status            string                   `json:"status"`
	IncompleteDetails *ResponsesIncompleteInfo `json:"incomplete_details,omitempty"`
	Error             *ResponsesErrorInfo      `json:"error,omitempty"`
	Output            []json.RawMessage        `json:"output"`
	Usage             *ResponsesUsage          `json:"usage,omitempty"`
}

type ResponsesIncompleteInfo struct {
	Reason string `json:"reason"`
}

type ResponsesErrorInfo struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type ResponsesOutputItem struct {
	Type             string                `json:"type"` // "message", "reasoning", "function_call"
	ID               string                `json:"id,omitempty"`
	Role             string                `json:"role,omitempty"`
	CallID           string                `json:"call_id,omitempty"`
	Name             string                `json:"name,omitempty"`
	Arguments        string                `json:"arguments,omitempty"`
	EncryptedContent string                `json:"encrypted_content,omitempty"`
	Content          []ResponsesOutputPart `json:"content,omitempty"`
	Summary          []ResponsesOutputPart `json:"summary,omitempty"`
}

type ResponsesOutputPart struct {
	Type    string `json:"type"` // "output_text", "refusal", "summary_text", "reasoning_text"
	Text    string `json:"text,omitempty"`
	Refusal string `json:"refusal,omitempty"`
}

type ResponsesUsage struct {
	InputTokens         int                          `json:"input_tokens"`
	OutputTokens        int                          `json:"output_tokens"`
	TotalTokens         int                          `json:"total_tokens"`
	InputTokensDetails  *ResponsesInputTokensDetail  `json:"input_tokens_details,omitempty"`
	OutputTokensDetails *ResponsesOutputTokensDetail `json:"output_tokens_details,omitempty"`
}

type ResponsesInputTokensDetail struct {
	CachedTokens     int `json:"cached_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens,omitempty"`
}

type ResponsesOutputTokensDetail struct {
	ReasoningTokens int `json:"reasoning_tokens"`
}

type ResponsesStreamEvent struct {
	Type     string              `json:"type"`
	Delta    string              `json:"delta,omitempty"`
	Response *ResponsesObject    `json:"response,omitempty"`
	Error    *ResponsesErrorInfo `json:"error,omitempty"`
}

type ResponsesOptions struct {
	TranslateOptions
	OfficialOpenAI   bool // Enables prompt_cache_key and reasoning.encrypted_content
	Subscription     bool // ChatGPT subscription (siwc): leading developer message, no max_output_tokens
	CodexBackend     bool // ChatGPT Codex backend: stream-only, typed message items, strict schema validation
	ClampToSupported bool // Clamp non-direct fallback efforts to the model's declared capabilities
}

type responsesReplaySig struct {
	Call   json.RawMessage   `json:"call"`
	Prefix []json.RawMessage `json:"prefix,omitempty"`
}

var gptGeneration = regexp.MustCompile(`^gpt-([1-9][0-9]*)(?:\.(0|[1-9][0-9]*))?(?:-[a-z0-9]+)*$`)

// Starting with GPT-6.2, instructions follow input outside the cacheable prefix.
// Keep pre-release 6.2 aliases on their original dialect.
func usesDeveloperPrefix(model string) bool {
	v := gptGeneration.FindStringSubmatch(model)
	if v == nil {
		return false
	}
	major, err := strconv.Atoi(v[1])
	if err != nil {
		return false
	}
	if major != 6 {
		return major > 6
	}
	minor, err := strconv.Atoi(v[2])
	if err != nil {
		return false
	}
	return minor > 2 || (minor == 2 && !strings.HasSuffix(model, "-preview"))
}

// GeminiToResponses translates a Gemini GenerateContentRequest into an OpenAI
// Responses API (/v1/responses) request.
func GeminiToResponses(req *GeminiRequest, opts ResponsesOptions) (*ResponsesRequest, error) {
	if req == nil {
		return nil, fmt.Errorf("empty gemini request")
	}
	cache := opts.ReplayCache
	if cache == nil {
		cache = DefaultReplayCache
	}

	storeFalse := false
	out := &ResponsesRequest{
		Model:  opts.Model.ID,
		Store:  &storeFalse,
		Stream: opts.Stream,
	}
	if opts.Subscription || opts.CodexBackend {
		// Both ChatGPT HTTP dialects require stream=true even for unary callers.
		out.Stream = true
	} else {
		out.MaxOutputTokens = resolveMaxOutputTokens(req, opts.TranslateOptions)
	}

	var input []any
	var developerPrefix string

	// 1. Keep the IDE instruction before model-specific guidance.
	var systemTexts []string
	if sys := req.EffectiveSystem(); sys != nil {
		for _, p := range sys.Parts {
			if strings.TrimSpace(p.Text) != "" {
				systemTexts = append(systemTexts, p.Text)
			}
		}
	}
	if prompt := strings.TrimSpace(opts.Model.SystemPrompt); prompt != "" {
		systemTexts = append(systemTexts, prompt)
	}
	if len(systemTexts) > 0 {
		joined := strings.Join(systemTexts, "\n\n")
		switch {
		case opts.CodexBackend && opts.PromptCache && !opts.SkipCache && usesDeveloperPrefix(opts.Model.ID):
			developerPrefix = joined
		case opts.CodexBackend:
			out.Instructions = joined
		case opts.Subscription:
			// ChatGPT subscription caches leading developer messages cleanly
			input = append(input, ResponsesInputMessage{Role: "developer", Content: joined})
		default:
			out.Instructions = joined
		}
	}
	if opts.CodexBackend && strings.TrimSpace(out.Instructions) == "" {
		out.Instructions = "You are a helpful coding assistant."
	}

	// 2. Tools & tool_choice
	toolChoiceNone := false
	var desiredToolChoice any
	if req.ToolConfig != nil && req.ToolConfig.FunctionCallingConfig != nil {
		switch strings.ToUpper(strings.TrimSpace(req.ToolConfig.FunctionCallingConfig.Mode)) {
		case "NONE":
			toolChoiceNone = true
			desiredToolChoice = "none"
		case "ANY":
			allowed := req.ToolConfig.FunctionCallingConfig.AllowedFunctionNames
			if len(allowed) == 1 {
				desiredToolChoice = map[string]any{"type": "function", "name": allowed[0]}
			} else {
				desiredToolChoice = "required"
			}
		case "AUTO":
			desiredToolChoice = "auto"
		}
	}

	if opts.Model.SupportsTools && !toolChoiceNone {
		strictFalse := false
		for _, t := range req.Tools {
			for _, fn := range t.FunctionDeclarations {
				if strings.TrimSpace(fn.Name) == "" {
					continue
				}
				schema := normalizeJSONSchema(fn.EffectiveParameters())
				if schema == nil {
					schema = map[string]any{"type": "object", "properties": map[string]any{}}
				}
				if opts.CodexBackend {
					stripUnicodePropertyPatterns(schema)
				}
				out.Tools = append(out.Tools, ResponsesTool{
					Type:        "function",
					Name:        fn.Name,
					Description: fn.Description,
					Parameters:  schema,
					Strict:      &strictFalse,
				})
			}
		}
	}
	if len(out.Tools) > 0 {
		if desiredToolChoice != nil {
			out.ToolChoice = desiredToolChoice
		}
		if !opts.CodexBackend {
			parallelFalse := false
			out.ParallelToolCalls = &parallelFalse
		}
	}

	// 3. Conversation contents -> Responses input items
	pendingCalls := map[string][]string{}
	originalCallIDs := map[string]string{}
	callSeq := 0

	for msgIdx, c := range req.Contents {
		role := normalizeRole(c.Role)
		if opts.CodexBackend && role == "system" {
			role = "developer"
		}
		var textParts []string
		var multiParts []ResponsesInputPart
		var toolTextParts []string
		var toolMultiParts []ResponsesInputPart
		var toolOutputs []ResponsesFunctionOutputItem
		hasMedia := false
		toolHasMedia := false
		var appendPartTo func(GeminiPart, int, string, func(string), func(ResponsesInputPart))
		appendPartTo = func(p GeminiPart, depth int, textRole string, addText func(string), addImage func(ResponsesInputPart)) {
			switch {
			case p.Thought:
				return
			case p.FunctionResponse != nil:
				if len(p.FunctionResponse.Response) > 0 {
					addText(serializeToolResponse(p.FunctionResponse.Response))
				}
				if depth < 4 {
					for _, nested := range p.FunctionResponse.Parts {
						appendPartTo(nested, depth+1, textRole, addText, addImage)
					}
				}
			case p.InlineData != nil && isMimePrefix(p.InlineData.MimeType, "image/") && opts.Model.SupportsMedia("image"):
				addImage(ResponsesInputPart{Type: "input_image", ImageURL: fmt.Sprintf("data:%s;base64,%s", p.InlineData.MimeType, p.InlineData.Data), Detail: "auto"})
			case p.InlineData != nil:
				if opts.CodexBackend && (opts.Model.SupportsMedia("audio") || (isMimePrefix(p.InlineData.MimeType, "video/") && opts.Model.SupportsMedia("video"))) {
					if audioMIME := codexInlineAudioMIME(p.InlineData.MimeType, p.InlineData.Data); audioMIME != "" {
						addImage(ResponsesInputPart{Type: "input_audio", AudioURL: fmt.Sprintf("data:%s;base64,%s", audioMIME, strings.TrimSpace(p.InlineData.Data))})
						return
					}
				}
				addText(fmt.Sprintf("[Attached inline media (%s) — not supported by selected model or transport]", p.InlineData.MimeType))
			case p.FileData != nil && strings.TrimSpace(p.FileData.FileURI) == "":
				return
			case p.FileData != nil && isMimePrefix(p.FileData.MimeType, "image/") && opts.Model.SupportsMedia("image") && strings.TrimSpace(p.FileData.FileURI) != "":
				addImage(ResponsesInputPart{Type: "input_image", ImageURL: p.FileData.FileURI, Detail: "auto"})
			case p.FileData != nil:
				addText(fmt.Sprintf("[Attached file (%s) — not supported by selected model or transport]", p.FileData.MimeType))
			case p.Text != "":
				addText(p.Text)
			}
		}
		addMainPart := func(p GeminiPart) {
			appendPartTo(p, 0, role, func(text string) {
				textParts = append(textParts, text)
				multiParts = append(multiParts, ResponsesInputPart{Type: inputPartTypeForRole(role), Text: text})
			}, func(part ResponsesInputPart) {
				hasMedia = true
				multiParts = append(multiParts, part)
			})
		}
		addToolPart := func(p GeminiPart) {
			appendPartTo(p, 1, "user", func(text string) {
				toolTextParts = append(toolTextParts, text)
				toolMultiParts = append(toolMultiParts, ResponsesInputPart{Type: "input_text", Text: text})
			}, func(part ResponsesInputPart) {
				toolHasMedia = true
				toolMultiParts = append(toolMultiParts, part)
			})
		}

		flushMsg := func(msgRole string, texts []string, parts []ResponsesInputPart, media bool) {
			if media && len(parts) > 0 {
				msg := ResponsesInputMessage{
					Role:    msgRole,
					Content: parts,
				}
				if opts.CodexBackend {
					msg.Type = "message"
				}
				input = append(input, msg)
			} else if len(texts) > 0 {
				msg := ResponsesInputMessage{Role: msgRole}
				if opts.CodexBackend {
					msg.Type = "message"
					codexParts := make([]ResponsesInputPart, 0, len(texts))
					for _, t := range texts {
						codexParts = append(codexParts, ResponsesInputPart{Type: inputPartTypeForRole(msgRole), Text: t})
					}
					msg.Content = codexParts
				} else {
					msg.Content = strings.Join(texts, "\n")
				}
				input = append(input, msg)
			}
		}
		flushBufferedMessage := func() {
			flushMsg(role, textParts, multiParts, hasMedia)
			textParts = nil
			multiParts = nil
			hasMedia = false
		}

		for partIdx, p := range c.Parts {
			switch {
			case p.Thought:
				continue

			case p.FunctionCall != nil:
				callSeq++
				cid := strings.TrimSpace(p.FunctionCall.ID)
				if cid == "" {
					cid = deterministicToolID(msgIdx, partIdx, callSeq, p.FunctionCall.Name)
				}
				pendingCalls[p.FunctionCall.Name] = append(pendingCalls[p.FunctionCall.Name], cid)

				replay, replayOK := decodeResponsesReplaySig(p.ThoughtSignature)
				if !replayOK {
					replay, replayOK = cache.lookupResponses(p.FunctionCall.ID, p.FunctionCall.Name, p.FunctionCall.Args)
				}
				if replayOK {
					// If the replayed prefix already carries the assistant message item,
					// discard the buffered duplicate text instead of emitting it twice.
					if responsesPrefixHasMessage(replay.Prefix) {
						textParts = nil
						multiParts = nil
						hasMedia = false
					} else {
						flushBufferedMessage()
					}
					for _, pref := range replay.Prefix {
						var rawMap map[string]any
						if json.Unmarshal(pref, &rawMap) == nil {
							input = append(input, rawMap)
						}
					}
					var callMap map[string]any
					if json.Unmarshal(replay.Call, &callMap) == nil {
						if origCID, _ := callMap["call_id"].(string); origCID != "" {
							originalCallIDs[cid] = origCID
						}
						input = append(input, callMap)
						continue
					}
				}
				flushBufferedMessage()

				argBytes, _ := json.Marshal(p.FunctionCall.Args)
				if len(argBytes) == 0 || string(argBytes) == "null" {
					argBytes = []byte("{}")
				}
				input = append(input, ResponsesFunctionCallItem{
					Type:      "function_call",
					CallID:    cid,
					Name:      p.FunctionCall.Name,
					Arguments: string(argBytes),
				})

			case p.FunctionResponse != nil:
				cid := strings.TrimSpace(p.FunctionResponse.ID)
				if cid == "" {
					q := pendingCalls[p.FunctionResponse.Name]
					if len(q) > 0 {
						cid = q[0]
						pendingCalls[p.FunctionResponse.Name] = q[1:]
					} else {
						callSeq++
						cid = deterministicToolID(msgIdx, partIdx, callSeq, p.FunctionResponse.Name)
					}
				}
				if orig, ok := originalCallIDs[cid]; ok {
					cid = orig
				}
				toolOutputs = append(toolOutputs, ResponsesFunctionOutputItem{
					Type:   "function_call_output",
					CallID: cid,
					Output: serializeToolResponse(p.FunctionResponse.Response),
				})
				for _, nested := range p.FunctionResponse.Parts {
					addToolPart(nested)
				}

			default:
				addMainPart(p)
			}
		}

		if len(toolOutputs) == 0 || role != "user" {
			flushBufferedMessage()
		}
		for _, to := range toolOutputs {
			input = append(input, to)
		}
		if len(toolOutputs) > 0 && role == "user" {
			toolTextParts = append(textParts, toolTextParts...)
			toolMultiParts = append(multiParts, toolMultiParts...)
			toolHasMedia = hasMedia || toolHasMedia
			textParts, multiParts, hasMedia = nil, nil, false
		}
		flushMsg("user", toolTextParts, toolMultiParts, toolHasMedia)
	}

	input = sanitizeResponsesInput(input)
	if opts.CodexBackend {
		input = sanitizeCodexReplayItems(input)
	}
	if len(input) == 0 {
		fallback := ResponsesInputMessage{Role: "user", Content: "Hello"}
		if opts.CodexBackend {
			fallback.Type = "message"
			fallback.Content = []ResponsesInputPart{{Type: "input_text", Text: "Hello"}}
		}
		input = append(input, fallback)
	}
	if developerPrefix != "" && developerPrefix != out.Instructions {
		prefix := ResponsesInputMessage{Type: "message", Role: "developer", Content: []ResponsesInputPart{
			{Type: "input_text", Text: developerPrefix},
		}}
		input = append([]any{prefix}, input...)
	}
	out.Input = input

	if !opts.Subscription && !opts.CodexBackend && req.GenerationConfig != nil {
		out.Temperature = req.GenerationConfig.Temperature
		out.TopP = req.GenerationConfig.TopP
	}

	if opts.Model.Reasoning && !thinkingOff(opts.Model.Thinking.Mode) {
		effort := strings.ToLower(strings.TrimSpace(opts.EffortOverride))
		if effort == "" && req.GenerationConfig != nil && req.GenerationConfig.ThinkingConfig != nil {
			effort = strings.ToLower(strings.TrimSpace(req.GenerationConfig.ThinkingConfig.ThinkingLevel))
		}
		if effort == "" {
			effort = strings.ToLower(strings.TrimSpace(opts.Model.Thinking.DefaultLevel))
		}
		if effort != "" && !strings.EqualFold(effort, "off") {
			if opts.CodexBackend {
				effort = clampEffort(effort, codexSupportedEfforts(opts.Model.Thinking.Efforts))
			} else if opts.OfficialOpenAI {
				effort = clampEffort(effort, officialOpenAIResponsesEfforts(opts.Model.Thinking.Efforts))
			} else if opts.ClampToSupported {
				effort = clampEffort(effort, responsesSupportedEfforts(opts.Model.Thinking.Efforts))
			}
			out.Reasoning = &ResponsesReasoning{Effort: mapResponsesEffort(effort)}
			if opts.CodexBackend && out.Reasoning.Effort != "none" {
				out.Reasoning.Summary = "auto"
			}
		} else if strings.EqualFold(effort, "off") && declaresOff(opts.Model) {
			// Codex has no "none", so it gets its lowest effort.
			if opts.CodexBackend {
				out.Reasoning = &ResponsesReasoning{Effort: "low", Summary: "auto"}
			} else {
				out.Reasoning = &ResponsesReasoning{Effort: "none"}
			}
		}
	}

	if opts.OfficialOpenAI || opts.Subscription || opts.CodexBackend {
		if len(out.Tools) > 0 || out.Reasoning != nil {
			out.Include = []string{"reasoning.encrypted_content"}
		}
	}
	// Some relays (e.g. Xingchi) use prompt_cache_key as the per-conversation
	// session identifier and cap the number of requests sharing one key. Send
	// the per-conversation key for third-party Responses endpoints too.
	if opts.PromptCache && !opts.SkipCache && opts.PromptCacheKey != "" {
		out.PromptCacheKey = opts.PromptCacheKey
	}

	return out, nil
}

func inputPartTypeForRole(role string) string {
	if role == "assistant" {
		return "output_text"
	}
	return "input_text"
}

// sanitizeCodexReplayItems drops item_reference items and strips
// server-generated item IDs (rs_/fc_/resp_/msg_…) from replayed reasoning and
// function_call items: the Codex backend rejects foreign server IDs with 400.
// call_id values are client-visible pairing keys and are preserved.
func sanitizeCodexReplayItems(items []any) []any {
	out := make([]any, 0, len(items))
	for _, it := range items {
		if msg, ok := it.(ResponsesInputMessage); ok {
			if s, ok := msg.Content.(string); ok {
				msg.Type = "message"
				msg.Content = []ResponsesInputPart{{Type: inputPartTypeForRole(msg.Role), Text: s}}
			}
			out = append(out, msg)
			continue
		}
		m, ok := it.(map[string]any)
		if !ok {
			out = append(out, it)
			continue
		}
		if t, _ := m["type"].(string); t == "item_reference" {
			continue
		}
		if id, _ := m["id"].(string); isCodexServerItemID(id) {
			delete(m, "id")
		}
		out = append(out, m)
	}
	return out
}

func isCodexServerItemID(id string) bool {
	for _, prefix := range []string{"rs_", "fc_", "resp_", "msg_"} {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	return false
}

// stripUnicodePropertyPatterns removes JSON Schema "pattern" values that use
// Unicode property escapes (\p{…} / \P{…}): the Codex backend's regex
// validator rejects them with HTTP 400.
func stripUnicodePropertyPatterns(schema map[string]any) {
	if schema == nil {
		return
	}
	if p, ok := schema["pattern"].(string); ok && (strings.Contains(p, `\p{`) || strings.Contains(p, `\P{`)) {
		delete(schema, "pattern")
	}
	for _, v := range schema {
		switch child := v.(type) {
		case map[string]any:
			stripUnicodePropertyPatterns(child)
		case []any:
			for _, item := range child {
				if cm, ok := item.(map[string]any); ok {
					stripUnicodePropertyPatterns(cm)
				}
			}
		}
	}
}

func responsesPrefixHasMessage(prefix []json.RawMessage) bool {
	for _, raw := range prefix {
		var item struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &item) == nil && item.Type == "message" {
			return true
		}
	}
	return false
}

// sanitizeResponsesInput strips orphaned function_call items (without a matching
// function_call_output) and orphaned function_call_output items (without a
// preceding function_call), and demotes duplicate function_call_output items
// for the same call_id to user text so cancelled or truncated turns never trigger HTTP 400.
func sanitizeResponsesInput(items []any) []any {
	extractCallMeta := func(item any) (typ, callID, output string) {
		switch v := item.(type) {
		case ResponsesFunctionCallItem:
			return "function_call", v.CallID, ""
		case ResponsesFunctionOutputItem:
			return "function_call_output", v.CallID, v.Output
		case map[string]any:
			t, _ := v["type"].(string)
			c, _ := v["call_id"].(string)
			var outStr string
			if s, ok := v["output"].(string); ok {
				outStr = s
			} else if v["output"] != nil {
				raw, _ := json.Marshal(v["output"])
				outStr = string(raw)
			}
			return t, c, outStr
		}
		return "", "", ""
	}
	hasOutput := make(map[string]bool)
	hasCall := make(map[string]bool)
	for _, it := range items {
		t, cid, _ := extractCallMeta(it)
		if t == "function_call" && cid != "" {
			hasCall[cid] = true
		} else if t == "function_call_output" && cid != "" {
			hasOutput[cid] = true
		}
	}
	seenOutput := make(map[string]bool)
	out := make([]any, 0, len(items))
	for _, it := range items {
		t, cid, output := extractCallMeta(it)
		if t == "function_call" && !hasOutput[cid] {
			continue
		}
		if t == "function_call_output" {
			if !hasCall[cid] {
				continue
			}
			if seenOutput[cid] {
				out = append(out, ResponsesInputMessage{
					Role:    "user",
					Content: "[Earlier tool result]\n" + truncate(output, 8000),
				})
				continue
			}
			seenOutput[cid] = true
		}
		out = append(out, it)
	}
	return out
}

func filterSupportedEfforts(configured []string, allowed map[string]bool, fallback []string) []string {
	out := make([]string, 0, len(configured))
	seen := make(map[string]bool, len(configured))
	for _, effort := range configured {
		name := strings.ToLower(strings.TrimSpace(effort))
		if allowed[name] && !seen[name] {
			out = append(out, name)
			seen[name] = true
		}
	}
	if len(out) == 0 {
		return fallback
	}
	return out
}

// codexSupportedEfforts narrows the configured effort list to values accepted
// by the ChatGPT Codex backend. It rejects minimal and ultra, then clamps them
// onto the nearest supported effort.
func codexSupportedEfforts(configured []string) []string {
	return filterSupportedEfforts(configured, map[string]bool{
		"low": true, "medium": true, "high": true, "xhigh": true, "max": true,
	}, []string{"low", "medium", "high", "xhigh"})
}

// officialOpenAIResponsesEfforts narrows configured efforts to the values
// accepted by api.openai.com/v1/responses, rejecting max and ultra.
func officialOpenAIResponsesEfforts(configured []string) []string {
	return filterSupportedEfforts(configured, map[string]bool{
		"none": true, "minimal": true, "low": true, "medium": true, "high": true, "xhigh": true,
	}, []string{"none", "minimal", "low", "medium", "high", "xhigh"})
}

func responsesSupportedEfforts(configured []string) []string {
	return filterSupportedEfforts(configured, map[string]bool{
		"none": true, "minimal": true, "low": true, "medium": true, "high": true,
		"xhigh": true, "max": true, "ultra": true,
	}, []string{"none", "minimal", "low", "medium", "high", "xhigh"})
}

func mapResponsesEffort(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "none":
		return "none"
	case "minimal":
		return "minimal"
	case "low":
		return "low"
	case "medium":
		return "medium"
	case "xhigh":
		return "xhigh"
	case "max", "ultra":
		return strings.ToLower(strings.TrimSpace(effort))
	default:
		return "high"
	}
}

func encodeResponsesReplaySig(callRaw json.RawMessage, prefix []json.RawMessage) string {
	for _, p := range prefix {
		var item ResponsesOutputItem
		if json.Unmarshal(p, &item) == nil && item.Type == "reasoning" && item.EncryptedContent == "" {
			return PlaceholderThoughtSignature
		}
	}
	b, err := json.Marshal(responsesReplaySig{Call: callRaw, Prefix: prefix})
	if err != nil {
		return PlaceholderThoughtSignature
	}
	return base64.StdEncoding.EncodeToString(append([]byte(responsesSignaturePrefix), b...))
}

func decodeResponsesReplaySig(sig string) (*responsesReplaySig, bool) {
	if IsPlaceholderThoughtSignature(sig) {
		return nil, false
	}
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		return nil, false
	}
	s := string(raw)
	if !strings.HasPrefix(s, responsesSignaturePrefix) {
		return nil, false
	}
	var out responsesReplaySig
	if err := json.Unmarshal([]byte(strings.TrimPrefix(s, responsesSignaturePrefix)), &out); err != nil {
		return nil, false
	}
	if len(out.Call) == 0 {
		return nil, false
	}
	return &out, true
}

// ResponsesUnaryToGemini converts a completed Responses object to Gemini.
// Optional trailing arguments: a *ReplayCache and/or a *ToolResponseContext.
func ResponsesUnaryToGemini(resp *ResponsesObject, modelLabel string, officialOpenAI bool, extras ...any) (*GeminiResponse, UsageSnapshot, error) {
	usage := extractResponsesUsage(resp)
	parts, finish, err := extractResponsesCompletedParts(resp, officialOpenAI, true, extras...)
	if err != nil {
		return nil, usage, err
	}
	return &GeminiResponse{
		ResponseID:   resp.ID,
		ModelVersion: modelLabel,
		Candidates: []GeminiCandidate{{
			Index:        0,
			FinishReason: finish,
			Content:      &GeminiContent{Role: "model", Parts: parts},
		}},
		UsageMetadata: toGeminiUsage(usage),
	}, usage, nil
}

// StreamResponsesToGemini reads a Responses SSE stream. Optional trailing
// arguments mirror ResponsesUnaryToGemini.
func StreamResponsesToGemini(src io.Reader, modelLabel string, officialOpenAI bool, emitChunk func(*GeminiResponse) error, extras ...any) (UsageSnapshot, error) {
	var usage UsageSnapshot
	var completed *ResponsesObject
	var finishReason = "STOP"
	sawTextDelta := false
	sawValidEvent := false
	var lastMalformed string

	scanner := bufio.NewScanner(src)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			if payload == "[DONE]" {
				break
			}
			continue
		}

		var ev ResponsesStreamEvent
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			// Skip a malformed line, but remember it: if the entire stream
			// carries no valid event we must fail instead of emitting STOP.
			lastMalformed = payload
			continue
		}

		// Only events we actually handle count as valid; unknown types
		// (e.g. response.in_progress) alone must not mask an empty stream.
		switch ev.Type {
		case "response.created",
			"response.output_text.delta", "response.refusal.delta",
			"response.reasoning_summary_text.delta", "response.reasoning_text.delta",
			"response.completed", "response.incomplete",
			"response.failed", "error":
			sawValidEvent = true
		}

		switch ev.Type {
		case "response.created":
			if ev.Response != nil && ev.Response.ID != "" {
				usage.ResponseID = ev.Response.ID
			}
		case "response.output_text.delta", "response.refusal.delta":
			if ev.Delta != "" {
				sawTextDelta = true
				if err := emitChunk(&GeminiResponse{
					ResponseID:   usage.ResponseID,
					ModelVersion: modelLabel,
					Candidates: []GeminiCandidate{{
						Index:   0,
						Content: &GeminiContent{Role: "model", Parts: []GeminiPart{{Text: ev.Delta}}},
					}},
				}); err != nil {
					return usage, err
				}
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if ev.Delta != "" {
				if err := emitChunk(&GeminiResponse{
					ResponseID:   usage.ResponseID,
					ModelVersion: modelLabel,
					Candidates: []GeminiCandidate{{
						Index:   0,
						Content: &GeminiContent{Role: "model", Parts: []GeminiPart{{Text: ev.Delta, Thought: true}}},
					}},
				}); err != nil {
					return usage, err
				}
			}
		case "response.completed", "response.incomplete":
			if ev.Response != nil {
				completed = ev.Response
				usage = extractResponsesUsage(ev.Response)
				toolParts, fr, err := extractResponsesCompletedParts(ev.Response, officialOpenAI, !sawTextDelta, extras...)
				if err != nil {
					return usage, err
				}
				finishReason = fr
				if len(toolParts) > 0 {
					if err := emitChunk(&GeminiResponse{
						ResponseID:   usage.ResponseID,
						ModelVersion: modelLabel,
						Candidates: []GeminiCandidate{{
							Index:   0,
							Content: &GeminiContent{Role: "model", Parts: toolParts},
						}},
					}); err != nil {
						return usage, err
					}
				}
			}
		case "response.failed", "error":
			msg := "upstream responses stream error"
			if ev.Response != nil && ev.Response.Error != nil && ev.Response.Error.Message != "" {
				msg = ev.Response.Error.Message
			} else if ev.Error != nil && ev.Error.Message != "" {
				msg = ev.Error.Message
			}
			return usage, fmt.Errorf("%s", msg)
		}
	}

	if err := scanner.Err(); err != nil {
		return usage, err
	}
	if !sawValidEvent {
		// The stream ended without a single valid event (empty body, only
		// comments/keepalives, [DONE] alone, or only malformed JSON).
		// Emitting a STOP here would report an empty truncated answer as a
		// successful completion; fail so the proxy can record the failure
		// and fall back, mirroring StreamOpenAIToGemini.
		if lastMalformed != "" {
			return usage, fmt.Errorf("upstream responses stream contained no valid events (last malformed payload: %s)", truncate(lastMalformed, 200))
		}
		return usage, fmt.Errorf("upstream responses stream ended without any valid events")
	}
	if completed == nil && usage.ResponseID == "" && usage.OutputTokens == 0 {
		// Emit clean stop even if upstream closed right after [DONE]
		finishReason = "STOP"
	}

	if err := emitChunk(&GeminiResponse{
		ResponseID:   usage.ResponseID,
		ModelVersion: modelLabel,
		Candidates: []GeminiCandidate{{
			Index:        0,
			FinishReason: finishReason,
			Content:      &GeminiContent{Role: "model", Parts: []GeminiPart{}},
		}},
		UsageMetadata: toGeminiUsage(usage),
	}); err != nil {
		return usage, err
	}
	return usage, nil
}

// CollectResponsesSSE drains the subscription stream for unary callers. It prefers
// the response.completed/incomplete payload; when the stream only produced
// text deltas it synthesizes a completed message from them.
func CollectResponsesSSE(src io.Reader) (*ResponsesObject, error) {
	var responseID, model string
	var completed *ResponsesObject
	var textBuf, refusalBuf strings.Builder
	var usage *ResponsesUsage

	scanner := bufio.NewScanner(src)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			if payload == "[DONE]" {
				break
			}
			continue
		}
		var ev ResponsesStreamEvent
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			continue
		}
		switch ev.Type {
		case "response.created", "response.in_progress":
			if ev.Response != nil {
				if ev.Response.ID != "" {
					responseID = ev.Response.ID
				}
				if ev.Response.Model != "" {
					model = ev.Response.Model
				}
			}
		case "response.output_text.delta":
			textBuf.WriteString(ev.Delta)
		case "response.refusal.delta":
			refusalBuf.WriteString(ev.Delta)
		case "response.completed", "response.incomplete":
			if ev.Response != nil {
				completed = ev.Response
			}
		case "response.failed", "error":
			msg := "upstream Codex stream error"
			if ev.Response != nil && ev.Response.Error != nil && ev.Response.Error.Message != "" {
				msg = ev.Response.Error.Message
			} else if ev.Error != nil && ev.Error.Message != "" {
				msg = ev.Error.Message
			}
			return nil, fmt.Errorf("%s", msg)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if completed != nil {
		return completed, nil
	}
	if textBuf.Len() == 0 && refusalBuf.Len() == 0 {
		return nil, fmt.Errorf("upstream Codex stream ended without response.completed")
	}
	part := ResponsesOutputPart{Type: "output_text", Text: textBuf.String()}
	if refusalBuf.Len() > 0 {
		part = ResponsesOutputPart{Type: "refusal", Refusal: refusalBuf.String()}
	}
	itemRaw, err := json.Marshal(ResponsesOutputItem{
		Type:    "message",
		Role:    "assistant",
		Content: []ResponsesOutputPart{part},
	})
	if err != nil {
		return nil, err
	}
	return &ResponsesObject{
		ID:     responseID,
		Model:  model,
		Status: "completed",
		Output: []json.RawMessage{itemRaw},
		Usage:  usage,
	}, nil
}

func extractResponsesUsage(resp *ResponsesObject) UsageSnapshot {
	var u UsageSnapshot
	if resp == nil {
		return u
	}
	u.ResponseID = resp.ID
	u.ActualTier = strings.TrimSpace(resp.ServiceTier)
	u.StopReason = resp.Status
	if resp.Usage != nil {
		u.InputTokens = max(0, resp.Usage.InputTokens)
		u.OutputTokens = resp.Usage.OutputTokens
		if details := resp.Usage.InputTokensDetails; details != nil {
			// Reads and writes are disjoint. Bound each by the remaining input.
			u.CacheReadTokens = min(max(0, details.CachedTokens), u.InputTokens)
			u.InputTokens -= u.CacheReadTokens
			u.CacheCreationToken = min(max(0, details.CacheWriteTokens), u.InputTokens)
			u.InputTokens -= u.CacheCreationToken
		}
		if resp.Usage.OutputTokensDetails != nil {
			u.ThoughtTokens = resp.Usage.OutputTokensDetails.ReasoningTokens
		}
	}
	return u
}

func canReplayResponsesPrefix(prefix []json.RawMessage) bool {
	for _, raw := range prefix {
		var item ResponsesOutputItem
		if err := json.Unmarshal(raw, &item); err != nil {
			return false
		}
		if item.Type == "reasoning" && strings.TrimSpace(item.EncryptedContent) == "" {
			return false
		}
	}
	return true
}

// extractResponsesCompletedParts is the single funnel for all completed
// Responses output (unary, streaming, and collected Codex streams). Optional
// trailing arguments: a *ReplayCache and/or a *ToolResponseContext; tool
// arguments are normalized BEFORE the replay cache stores them so replayed
// history always matches the arguments delivered to the client.
func extractResponsesCompletedParts(resp *ResponsesObject, officialOpenAI bool, includeText bool, extras ...any) ([]GeminiPart, string, error) {
	cache := DefaultReplayCache
	if c := replayCacheFromExtras(extras); c != nil {
		cache = c
	}
	toolCtx := firstToolResponseContext(toolContextsFromExtras(extras))
	if resp == nil {
		return nil, "STOP", nil
	}
	finish := "STOP"
	switch resp.Status {
	case "completed", "":
	case "incomplete":
		reason := ""
		if resp.IncompleteDetails != nil {
			reason = resp.IncompleteDetails.Reason
		}
		switch reason {
		case "max_output_tokens":
			finish = "MAX_TOKENS"
		case "content_filter":
			finish = "SAFETY"
		default:
			return nil, "STOP", fmt.Errorf("responses incomplete: %s", reason)
		}
	case "failed":
		msg := "responses request failed"
		if resp.Error != nil && resp.Error.Message != "" {
			msg = resp.Error.Message
		}
		return nil, "STOP", fmt.Errorf("%s", msg)
	}

	var parts []GeminiPart
	var prefix []json.RawMessage

	for _, raw := range resp.Output {
		var item ResponsesOutputItem
		if err := json.Unmarshal(raw, &item); err != nil {
			continue
		}
		switch item.Type {
		case "reasoning":
			if includeText {
				for _, s := range item.Summary {
					if s.Text != "" {
						parts = append(parts, GeminiPart{Text: s.Text, Thought: true})
					}
				}
			}
			if officialOpenAI || item.EncryptedContent != "" {
				prefix = append(prefix, raw)
			}
		case "message":
			if includeText {
				for _, c := range item.Content {
					if c.Text != "" {
						parts = append(parts, GeminiPart{Text: c.Text})
					} else if c.Refusal != "" {
						parts = append(parts, GeminiPart{Text: c.Refusal})
					}
				}
			}
			prefix = append(prefix, raw)
		case "function_call":
			args := NormalizeOutgoingToolCall(item.Name, decodeToolArgs(item.Arguments), toolCtx)
			callID := strings.TrimSpace(item.CallID)
			if callID == "" {
				callID = deterministicToolID(0, len(parts), len(parts), item.Name)
			}
			if officialOpenAI && len(prefix) > 0 && canReplayResponsesPrefix(prefix) {
				callRaw := raw
				if strings.TrimSpace(item.CallID) == "" {
					var callMap map[string]any
					if json.Unmarshal(raw, &callMap) == nil {
						callMap["call_id"] = callID
						if updated, err := json.Marshal(callMap); err == nil {
							callRaw = updated
						}
					}
				}
				cache.storeResponses(callID, item.Name, args, callRaw, prefix)
			}
			sig := PlaceholderThoughtSignature
			prefix = nil
			parts = append(parts, GeminiPart{
				ThoughtSignature: sig,
				FunctionCall: &GeminiFunctionCall{
					ID:   callID,
					Name: item.Name,
					Args: args,
				},
			})
		}
	}

	return parts, finish, nil
}
