package protocol

import (
	"bufio"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"agy-byom/internal/config"
)

// OpenAIRequest models an OpenAI-compatible /v1/chat/completions request.
type OpenAIRequest struct {
	Model               string               `json:"model"`
	Messages            []OpenAIMessage      `json:"messages"`
	Tools               []OpenAITool         `json:"tools,omitempty"`
	ToolChoice          any                  `json:"tool_choice,omitempty"`
	Stream              bool                 `json:"stream,omitempty"`
	StreamOptions       *OpenAIStreamOptions `json:"stream_options,omitempty"`
	MaxCompletionTokens int                  `json:"max_completion_tokens,omitempty"`
	Temperature         *float64             `json:"temperature,omitempty"`
	TopP                *float64             `json:"top_p,omitempty"`
	Stop                []string             `json:"stop,omitempty"`
	ReasoningEffort     string               `json:"reasoning_effort,omitempty"`
}

type OpenAIStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type OpenAIMessage struct {
	Role             string           `json:"role"` // system, user, assistant, tool
	Content          any              `json:"content,omitempty"`
	ReasoningContent string           `json:"reasoning_content,omitempty"`
	ToolCalls        []OpenAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string           `json:"tool_call_id,omitempty"`
	Name             string           `json:"name,omitempty"`
}

type OpenAIContentPart struct {
	Type       string            `json:"type"`
	Text       string            `json:"text,omitempty"`
	ImageURL   *OpenAIImageURL   `json:"image_url,omitempty"`
	InputAudio *OpenAIInputAudio `json:"input_audio,omitempty"`
}

type OpenAIInputAudio struct {
	Data   string `json:"data"`
	Format string `json:"format"`
}

type OpenAIImageURL struct {
	URL string `json:"url"`
}

type OpenAITool struct {
	Type     string         `json:"type"` // "function"
	Function OpenAIFunction `json:"function"`
}

type OpenAIFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type OpenAIToolCall struct {
	Index        *int                 `json:"index,omitempty"`
	ID           string               `json:"id,omitempty"`
	Type         string               `json:"type,omitempty"` // "function"
	Function     OpenAIFunctionCall   `json:"function"`
	ExtraContent *OpenAIToolCallExtra `json:"extra_content,omitempty"`
}

// OpenAIToolCallExtra carries provider-specific metadata attached to a tool
// call. Google's OpenAI-compatible dialect uses it to hand back the Gemini
// thought signature that must be echoed on the next turn (only some calls in a
// parallel batch are signed); dropping it makes the follow-up request fail
// with HTTP 400 ("Function call is missing a thought_signature in functionCall
// parts").
type OpenAIToolCallExtra struct {
	Google *OpenAIGoogleExtra `json:"google,omitempty"`
}

type OpenAIGoogleExtra struct {
	ThoughtSignature string `json:"thought_signature,omitempty"`
}

// UnmarshalJSON ignores an unfamiliar extra_content shape instead of
// discarding the rest of a valid tool call or streaming delta, since the
// field is provider-specific.
func (e *OpenAIToolCallExtra) UnmarshalJSON(data []byte) error {
	type wireExtra OpenAIToolCallExtra
	var extra wireExtra
	if json.Unmarshal(data, &extra) != nil {
		*e = OpenAIToolCallExtra{}
		return nil
	}
	*e = OpenAIToolCallExtra(extra)
	return nil
}

// replayableGoogleSignature reports whether sig is a genuine upstream Gemini
// signature. Gemini clients decode Part.thoughtSignature as bytes, so only
// base64 values qualify, excluding the bridge's placeholder and its own
// replay envelopes.
func replayableGoogleSignature(sig string) bool {
	if IsPlaceholderThoughtSignature(sig) {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || len(raw) == 0 {
		return false
	}
	decoded := string(raw)
	return decoded != rawPlaceholderThoughtSignature && !hasBYOMSignaturePrefix(decoded)
}

// signature returns the replayable Google signature on this tool call, or "".
func (e *OpenAIToolCallExtra) signature() string {
	if e != nil && e.Google != nil && replayableGoogleSignature(strings.TrimSpace(e.Google.ThoughtSignature)) {
		return strings.TrimSpace(e.Google.ThoughtSignature)
	}
	return ""
}

// Match Gemini at the start of a name token, optionally followed by a version
// (e.g. "gemini3pro"). A digit before Gemini is still part of the same token.
var geminiChatName = regexp.MustCompile(`(?i)(^|[^\pL\pN])gemini($|[^\pL])`)

func geminiChatTarget(m config.ModelConfig) bool {
	return geminiChatName.MatchString(m.ID + " " + m.Alias + " " + m.Name)
}

type OpenAIFunctionCall struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type OpenAIResponse struct {
	ID      string         `json:"id"`
	Model   string         `json:"model"`
	Choices []OpenAIChoice `json:"choices"`
	Usage   *OpenAIUsage   `json:"usage,omitempty"`
	Error   *OpenAIError   `json:"error,omitempty"`
}

// OpenAIError models the error object providers emit either as a unary error
// body or as a mid-stream `data: {"error":{...}}` event (rate limit, content
// filter, upstream crash). Code may be a string or a number depending on the
// provider, so it is kept as any.
type OpenAIError struct {
	Message string `json:"message"`
	Type    string `json:"type,omitempty"`
	Code    any    `json:"code,omitempty"`
}

func (e *OpenAIError) Error() string {
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = "unknown upstream error"
	}
	if e.Type != "" {
		return fmt.Sprintf("%s: %s", e.Type, msg)
	}
	return msg
}

type OpenAIChoice struct {
	Index        int            `json:"index"`
	Message      *OpenAIRespMsg `json:"message,omitempty"`
	Delta        *OpenAIRespMsg `json:"delta,omitempty"`
	FinishReason string         `json:"finish_reason,omitempty"`
}

type OpenAIRespMsg struct {
	Role             string           `json:"role,omitempty"`
	Content          string           `json:"content,omitempty"`
	ReasoningContent string           `json:"reasoning_content,omitempty"`
	Reasoning        string           `json:"reasoning,omitempty"`
	ToolCalls        []OpenAIToolCall `json:"tool_calls,omitempty"`
}

type OpenAIUsage struct {
	PromptTokens         int                  `json:"prompt_tokens"`
	CompletionTokens     int                  `json:"completion_tokens"`
	TotalTokens          int                  `json:"total_tokens"`
	PromptTokensDetails  *OpenAIPromptDetails `json:"prompt_tokens_details,omitempty"`
	PromptCacheHitTokens int                  `json:"prompt_cache_hit_tokens,omitempty"`
}

type OpenAIPromptDetails struct {
	CachedTokens int `json:"cached_tokens"`
}

// GeminiToOpenAI translates a Gemini GenerateContentRequest to an OpenAI-compatible
// /v1/chat/completions payload (text, multimodal images, tool calls, reasoning effort).
func GeminiToOpenAI(req *GeminiRequest, opts TranslateOptions) (*OpenAIRequest, error) {
	if req == nil {
		return nil, fmt.Errorf("empty gemini request")
	}

	maxOut := resolveMaxOutputTokens(req, opts)
	toolCtx := NewToolResponseContext(req)
	cache := opts.ReplayCache
	if cache == nil {
		cache = DefaultReplayCache
	}

	out := &OpenAIRequest{
		Model:               opts.Model.ID,
		Stream:              opts.Stream,
		MaxCompletionTokens: maxOut,
	}
	if opts.Stream {
		out.StreamOptions = &OpenAIStreamOptions{IncludeUsage: true}
	}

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
		out.Messages = append(out.Messages, OpenAIMessage{Role: "system", Content: strings.Join(systemTexts, "\n\n")})
	}

	// 2. Tools & tool_choice (only emit tool_choice when tools are present)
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
				desiredToolChoice = map[string]any{"type": "function", "function": map[string]any{"name": allowed[0]}}
			} else {
				desiredToolChoice = "required"
			}
		case "AUTO":
			desiredToolChoice = "auto"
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
				out.Tools = append(out.Tools, OpenAITool{
					Type: "function",
					Function: OpenAIFunction{
						Name:        fn.Name,
						Description: fn.Description,
						Parameters:  schema,
					},
				})
			}
		}
	}
	if len(out.Tools) > 0 && desiredToolChoice != nil {
		out.ToolChoice = desiredToolChoice
	}

	// 3. Conversation contents -> OpenAI messages
	// All signed calls in this history go to the same upstream. Defer the
	// capability lookup until the first signature and reuse it for the rest.
	var checked, supported bool
	supportsGoogleSignatures := func() bool {
		if !checked {
			supported = geminiChatTarget(opts.Model) || cache.hasGoogleChatSignatures(opts.TargetRef, opts.ChatEndpoint)
			checked = true
		}
		return supported
	}
	pendingCalls := map[string][]string{}
	callSeq := 0
	for msgIdx, c := range req.Contents {
		role := normalizeRole(c.Role)
		var textParts []string
		var thoughtParts []string
		var multiParts []OpenAIContentPart
		var toolTextParts []string
		var toolMultiParts []OpenAIContentPart
		var toolCalls []OpenAIToolCall
		var toolMsgs []OpenAIMessage
		hasMedia := false
		toolHasMedia := false
		var appendPartTo func(GeminiPart, int, func(string), func(OpenAIContentPart))
		appendPartTo = func(p GeminiPart, depth int, addText func(string), addImage func(OpenAIContentPart)) {
			switch {
			case p.Thought:
				return
			case p.FunctionResponse != nil:
				if len(p.FunctionResponse.Response) > 0 {
					addText(serializeToolResponse(p.FunctionResponse.Response))
				}
				if depth < 4 {
					for _, nested := range p.FunctionResponse.Parts {
						appendPartTo(nested, depth+1, addText, addImage)
					}
				}
			case p.InlineData != nil && isMimePrefix(p.InlineData.MimeType, "image/") && opts.Model.SupportsMedia("image"):
				addImage(OpenAIContentPart{Type: "image_url", ImageURL: &OpenAIImageURL{URL: fmt.Sprintf("data:%s;base64,%s", p.InlineData.MimeType, p.InlineData.Data)}})
			case p.InlineData != nil && opts.Model.SupportsMedia("audio") && openAIAudioFormat(p.InlineData.MimeType) != "":
				addImage(OpenAIContentPart{Type: "input_audio", InputAudio: &OpenAIInputAudio{Data: strings.TrimSpace(p.InlineData.Data), Format: openAIAudioFormat(p.InlineData.MimeType)}})
			case p.InlineData != nil:
				addText(fmt.Sprintf("[Attached inline media (%s) — not supported by selected model or transport]", p.InlineData.MimeType))
			case p.FileData != nil && strings.TrimSpace(p.FileData.FileURI) == "":
				return
			case p.FileData != nil && isMimePrefix(p.FileData.MimeType, "image/") && opts.Model.SupportsMedia("image") && strings.TrimSpace(p.FileData.FileURI) != "":
				addImage(OpenAIContentPart{Type: "image_url", ImageURL: &OpenAIImageURL{URL: p.FileData.FileURI}})
			case p.FileData != nil:
				addText(fmt.Sprintf("[Attached file (%s) — not supported by selected model or transport]", p.FileData.MimeType))
			case p.Text != "":
				addText(p.Text)
			}
		}
		addMainPart := func(p GeminiPart) {
			appendPartTo(p, 0, func(text string) {
				textParts = append(textParts, text)
				multiParts = append(multiParts, OpenAIContentPart{Type: "text", Text: text})
			}, func(part OpenAIContentPart) {
				hasMedia = true
				multiParts = append(multiParts, part)
			})
		}
		addToolPart := func(p GeminiPart) {
			appendPartTo(p, 1, func(text string) {
				toolTextParts = append(toolTextParts, text)
				toolMultiParts = append(toolMultiParts, OpenAIContentPart{Type: "text", Text: text})
			}, func(part OpenAIContentPart) {
				toolHasMedia = true
				toolMultiParts = append(toolMultiParts, part)
			})
		}

		for partIdx, p := range c.Parts {
			switch {
			case p.Thought:
				if opts.Model.PreserveReasoning && role == "assistant" && p.Text != "" {
					thoughtParts = append(thoughtParts, p.Text)
				}
				continue
			case p.FunctionCall != nil:
				callSeq++
				cid := strings.TrimSpace(p.FunctionCall.ID)
				if cid == "" {
					cid = deterministicToolID(msgIdx, partIdx, callSeq, p.FunctionCall.Name)
				}
				pendingCalls[p.FunctionCall.Name] = append(pendingCalls[p.FunctionCall.Name], cid)
				argBytes, _ := json.Marshal(p.FunctionCall.Args)
				if len(argBytes) == 0 || string(argBytes) == "null" {
					argBytes = []byte("{}")
				}
				tc := OpenAIToolCall{
					ID:   cid,
					Type: "function",
					Function: OpenAIFunctionCall{
						Name:      p.FunctionCall.Name,
						Arguments: string(argBytes),
					},
				}
				switch {
				case opts.GoogleOpenAICompat:
					// Google's own endpoint validates every call: send the genuine
					// signature or its documented skip sentinel.
					tc.ExtraContent = googleToolCallExtra(p.ThoughtSignature, true)
				case replayableGoogleSignature(strings.TrimSpace(p.ThoughtSignature)) && supportsGoogleSignatures():
					// Gemini behind another gateway: only echo signatures it minted.
					tc.ExtraContent = &OpenAIToolCallExtra{Google: &OpenAIGoogleExtra{ThoughtSignature: strings.TrimSpace(p.ThoughtSignature)}}
				}
				toolCalls = append(toolCalls, tc)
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
				toolMsgs = append(toolMsgs, OpenAIMessage{
					Role:       "tool",
					ToolCallID: cid,
					Name:       p.FunctionResponse.Name,
					Content:    serializeToolResponse(p.FunctionResponse.Response),
				})
				for _, nested := range p.FunctionResponse.Parts {
					addToolPart(nested)
				}
			default:
				addMainPart(p)
			}
		}

		if len(toolCalls) > 0 {
			msg := OpenAIMessage{Role: "assistant", ToolCalls: toolCalls}
			if opts.Model.PreserveReasoning {
				msg.ReasoningContent = strings.Join(thoughtParts, "")
				if role == "assistant" && msg.ReasoningContent == "" {
					for _, tc := range toolCalls {
						args := NormalizeOutgoingToolCall(tc.Function.Name, decodeToolArgs(tc.Function.Arguments), toolCtx)
						if thought := cache.lookupOpenAIReasoning(toolCtx.SessionScope, opts.TargetRef, tc.ID, tc.Function.Name, args); thought != "" {
							msg.ReasoningContent = thought
							break
						}
					}
				}
			}
			if len(textParts) > 0 {
				msg.Content = strings.Join(textParts, "\n")
			}
			out.Messages = append(out.Messages, msg)
		} else if len(toolMsgs) == 0 || role != "user" {
			reasoning := ""
			if opts.Model.PreserveReasoning && role == "assistant" {
				reasoning = strings.Join(thoughtParts, "")
			}
			if hasMedia {
				out.Messages = append(out.Messages, OpenAIMessage{Role: role, Content: multiParts, ReasoningContent: reasoning})
			} else if len(textParts) > 0 {
				out.Messages = append(out.Messages, OpenAIMessage{Role: role, Content: strings.Join(textParts, "\n"), ReasoningContent: reasoning})
			}
		}
		if len(toolMsgs) > 0 {
			out.Messages = append(out.Messages, toolMsgs...)
			if len(toolCalls) == 0 && role == "user" {
				toolTextParts = append(textParts, toolTextParts...)
				toolMultiParts = append(multiParts, toolMultiParts...)
				toolHasMedia = hasMedia || toolHasMedia
			}
		}
		if toolHasMedia {
			out.Messages = append(out.Messages, OpenAIMessage{Role: "user", Content: toolMultiParts})
		} else if len(toolTextParts) > 0 {
			out.Messages = append(out.Messages, OpenAIMessage{Role: "user", Content: strings.Join(toolTextParts, "\n")})
		}
	}

	out.Messages = sanitizeOpenAIMessages(out.Messages)

	var incomingStops []string
	if req.GenerationConfig != nil {
		out.Temperature = req.GenerationConfig.Temperature
		out.TopP = req.GenerationConfig.TopP
		incomingStops = req.GenerationConfig.StopSequences
	}
	if merged := mergeStopSequences(incomingStops, opts.Model.StopSequences); len(merged) > 0 {
		out.Stop = merged
	}

	if opts.Model.Reasoning && !thinkingOff(opts.Model.Thinking.Mode) {
		effort := strings.ToLower(strings.TrimSpace(opts.EffortOverride))
		if effort == "" && req.GenerationConfig != nil && req.GenerationConfig.ThinkingConfig != nil {
			effort = strings.ToLower(strings.TrimSpace(req.GenerationConfig.ThinkingConfig.ThinkingLevel))
		}
		if effort == "" {
			effort = strings.ToLower(strings.TrimSpace(opts.Model.Thinking.DefaultLevel))
		}
		if effort != "" && !thinkingOff(effort) {
			out.ReasoningEffort = mapOpenAIEffort(effort, opts.Model.Thinking.Efforts)
		} else if thinkingOff(effort) && declaresOff(opts.Model) {
			out.ReasoningEffort = "none"
		}
	}

	return out, nil
}

// googleToolCallExtra builds the `extra_content` block Google's OpenAI-compatible
// endpoint requires on every tool call it will be asked about again. A genuine
// signature is forwarded verbatim; the bridge's own synthetic signatures (and an
// absent one) become Google's documented "skip validation" sentinel, because the
// upstream cannot verify a signature it did not mint.
func googleToolCallExtra(sig string, enabled bool) *OpenAIToolCallExtra {
	if !enabled {
		return nil
	}
	trimmed := strings.TrimSpace(sig)
	if IsPlaceholderThoughtSignature(trimmed) || IsBYOMSyntheticThoughtSignature(trimmed) {
		trimmed = rawPlaceholderThoughtSignature
	}
	return &OpenAIToolCallExtra{Google: &OpenAIGoogleExtra{ThoughtSignature: trimmed}}
}

// thoughtSignatureForGeminiPart returns the signature to expose on a Gemini
// part produced from an OpenAI-compatible response. A genuine provider-minted
// signature wins; otherwise the placeholder keeps the Gemini client happy.
func thoughtSignatureForGeminiPart(extra *OpenAIToolCallExtra) string {
	return cmp.Or(extra.signature(), PlaceholderThoughtSignature)
}

func mapOpenAIEffort(effort string, supported []string) string {
	switch e := strings.ToLower(strings.TrimSpace(effort)); e {
	case "minimal", "low":
		return "low"
	case "medium":
		return "medium"
	case "high":
		return "high"
	case "xhigh", "max", "ultra":
		for _, s := range supported {
			if strings.EqualFold(strings.TrimSpace(s), e) {
				return e
			}
		}
		return "high"
	default:
		return "high"
	}
}

// ValidateOpenAIUnary reports an error when a non-stream OpenAI response body
// carries an upstream error object instead of a completion. Callers decoding a
// unary response must check this before OpenAIUnaryToGemini, otherwise an error
// body would be translated into an empty STOP answer.
func ValidateOpenAIUnary(resp *OpenAIResponse) error {
	if resp != nil && resp.Error != nil {
		return fmt.Errorf("upstream openai error: %s", resp.Error.Error())
	}
	return nil
}

// OpenAIUnaryToGemini converts a Chat Completions response to Gemini.
// Optional trailing arguments are a *ReplayCache and/or a *ToolResponseContext.
func OpenAIUnaryToGemini(resp *OpenAIResponse, modelLabel string, extras ...any) (*GeminiResponse, UsageSnapshot) {
	toolCtx := firstToolResponseContext(toolContextsFromExtras(extras))
	cache := replayCacheFromExtras(extras)
	if cache == nil {
		cache = DefaultReplayCache
	}
	var sessionScope, chatEndpoint string
	if toolCtx != nil {
		sessionScope = toolCtx.SessionScope
		chatEndpoint = toolCtx.ChatEndpoint
	}
	var usage UsageSnapshot
	usage.ResponseID = resp.ID
	if resp.Usage != nil {
		usage.InputTokens = resp.Usage.PromptTokens
		usage.OutputTokens = resp.Usage.CompletionTokens
		if resp.Usage.PromptTokensDetails != nil && resp.Usage.PromptTokensDetails.CachedTokens > 0 {
			usage.CacheReadTokens = resp.Usage.PromptTokensDetails.CachedTokens
		} else if resp.Usage.PromptCacheHitTokens > 0 {
			usage.CacheReadTokens = resp.Usage.PromptCacheHitTokens
		}
		if usage.CacheReadTokens > 0 && usage.InputTokens >= usage.CacheReadTokens {
			usage.InputTokens -= usage.CacheReadTokens
		}
	}

	var parts []GeminiPart
	finish := "STOP"
	if len(resp.Choices) > 0 {
		ch := resp.Choices[0]
		finish = mapOpenAIFinishReason(ch.FinishReason)
		usage.StopReason = ch.FinishReason
		if ch.Message != nil {
			thought := ch.Message.ReasoningContent
			if thought == "" {
				thought = ch.Message.Reasoning
			}
			if thought != "" {
				parts = append(parts, GeminiPart{Text: thought, Thought: true})
			}
			if ch.Message.Content != "" {
				parts = append(parts, GeminiPart{Text: ch.Message.Content})
			}
			for _, tc := range ch.Message.ToolCalls {
				args := decodeToolArgs(tc.Function.Arguments)
				args = NormalizeOutgoingToolCall(tc.Function.Name, args, toolCtx)
				callID := strings.TrimSpace(tc.ID)
				if callID == "" {
					callID = deterministicToolID(0, len(parts), len(parts), tc.Function.Name)
				}
				cache.storeOpenAIReasoning(sessionScope, modelLabel, callID, tc.Function.Name, args, thought)
				if tc.ExtraContent.signature() != "" {
					cache.markGoogleChatSignatures(modelLabel, chatEndpoint)
				}
				parts = append(parts, GeminiPart{
					ThoughtSignature: thoughtSignatureForGeminiPart(tc.ExtraContent),
					FunctionCall: &GeminiFunctionCall{
						ID:   callID,
						Name: tc.Function.Name,
						Args: args,
					},
				})
			}
		}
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
	}, usage
}

// StreamOpenAIToGemini reads a Chat Completions SSE stream. Optional trailing
// arguments mirror OpenAIUnaryToGemini.
func StreamOpenAIToGemini(src io.Reader, modelLabel string, emitChunk func(*GeminiResponse) error, extras ...any) (UsageSnapshot, error) {
	toolCtx := firstToolResponseContext(toolContextsFromExtras(extras))
	cache := replayCacheFromExtras(extras)
	if cache == nil {
		cache = DefaultReplayCache
	}
	var sessionScope, chatEndpoint string
	if toolCtx != nil {
		sessionScope = toolCtx.SessionScope
		chatEndpoint = toolCtx.ChatEndpoint
	}
	var usage UsageSnapshot
	type accTool struct {
		id    string
		name  string
		args  strings.Builder
		extra *OpenAIToolCallExtra
	}
	tools := map[int]*accTool{}
	var finishReason string
	var allThought strings.Builder
	cacheThought := true
	sawValidEvent := false
	var lastMalformed string

	emitText := func(text string) error {
		if text == "" {
			return nil
		}
		return emitChunk(&GeminiResponse{
			ResponseID: usage.ResponseID, ModelVersion: modelLabel,
			Candidates: []GeminiCandidate{{Index: 0, Content: &GeminiContent{Role: "model", Parts: []GeminiPart{{Text: text}}}}},
		})
	}

	scanner := bufio.NewScanner(src)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" {
			continue
		}
		if payload == "[DONE]" {
			break
		}

		var ev OpenAIResponse
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			// Skip a malformed line, but remember it: if the entire stream
			// carries no valid chunk we must fail instead of emitting STOP.
			lastMalformed = payload
			continue
		}
		sawValidEvent = true
		if ev.Error != nil {
			return usage, fmt.Errorf("upstream openai stream error: %s", ev.Error.Error())
		}
		if ev.ID != "" {
			usage.ResponseID = ev.ID
		}
		if ev.Usage != nil {
			usage.InputTokens = ev.Usage.PromptTokens
			usage.OutputTokens = ev.Usage.CompletionTokens
			if ev.Usage.PromptTokensDetails != nil && ev.Usage.PromptTokensDetails.CachedTokens > 0 {
				usage.CacheReadTokens = ev.Usage.PromptTokensDetails.CachedTokens
			} else if ev.Usage.PromptCacheHitTokens > 0 {
				usage.CacheReadTokens = ev.Usage.PromptCacheHitTokens
			}
			if usage.CacheReadTokens > 0 && usage.InputTokens >= usage.CacheReadTokens {
				usage.InputTokens -= usage.CacheReadTokens
			}
		}
		if len(ev.Choices) == 0 {
			continue
		}
		ch := ev.Choices[0]
		if ch.FinishReason != "" {
			finishReason = ch.FinishReason
			usage.StopReason = ch.FinishReason
		}
		if ch.Delta == nil {
			continue
		}

		thought := ch.Delta.ReasoningContent
		if thought == "" {
			thought = ch.Delta.Reasoning
		}
		if thought != "" {
			if cacheThought {
				if len(thought) > maxOpenAIReasoningBytes-allThought.Len() {
					allThought.Reset()
					cacheThought = false
				} else {
					allThought.WriteString(thought)
				}
			}
			if err := emitChunk(&GeminiResponse{
				ResponseID:   usage.ResponseID,
				ModelVersion: modelLabel,
				Candidates: []GeminiCandidate{{
					Index:   0,
					Content: &GeminiContent{Role: "model", Parts: []GeminiPart{{Text: thought, Thought: true}}},
				}},
			}); err != nil {
				return usage, err
			}
		}
		if err := emitText(ch.Delta.Content); err != nil {
			return usage, err
		}
		for i, tc := range ch.Delta.ToolCalls {
			idx := i
			if tc.Index != nil {
				idx = *tc.Index
			}
			at, ok := tools[idx]
			if !ok {
				at = &accTool{}
				tools[idx] = at
			}
			if tc.ID != "" {
				at.id = tc.ID
			}
			if tc.Function.Name != "" {
				at.name = tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				at.args.WriteString(tc.Function.Arguments)
			}
			if tc.ExtraContent.signature() != "" {
				at.extra = tc.ExtraContent
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return usage, err
	}
	if !sawValidEvent {
		// The stream ended without a single parseable chunk (only malformed
		// JSON, comments/keepalives, or nothing at all). Emitting a STOP here
		// would report an empty truncated answer as a successful completion.
		if lastMalformed != "" {
			return usage, fmt.Errorf("upstream openai stream contained no valid JSON chunks (last malformed payload: %s)", truncate(lastMalformed, 200))
		}
		return usage, fmt.Errorf("upstream openai stream ended without any valid chunks")
	}

	// Emit assembled tool calls in sorted index order before final stop chunk
	indices := make([]int, 0, len(tools))
	for idx := range tools {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	for _, idx := range indices {
		at := tools[idx]
		if at == nil || at.name == "" {
			continue
		}
		args := decodeToolArgs(at.args.String())
		args = NormalizeOutgoingToolCall(at.name, args, toolCtx)
		callID := strings.TrimSpace(at.id)
		if callID == "" {
			callID = deterministicToolID(0, idx, idx, at.name)
		}
		cache.storeOpenAIReasoning(sessionScope, modelLabel, callID, at.name, args, allThought.String())
		if at.extra.signature() != "" {
			cache.markGoogleChatSignatures(modelLabel, chatEndpoint)
		}
		if err := emitChunk(&GeminiResponse{
			ResponseID:   usage.ResponseID,
			ModelVersion: modelLabel,
			Candidates: []GeminiCandidate{{
				Index: 0,
				Content: &GeminiContent{
					Role: "model",
					Parts: []GeminiPart{{
						ThoughtSignature: thoughtSignatureForGeminiPart(at.extra),
						FunctionCall:     &GeminiFunctionCall{ID: callID, Name: at.name, Args: args},
					}},
				},
			}},
		}); err != nil {
			return usage, err
		}
	}

	// Final stop + usage chunk
	if err := emitChunk(&GeminiResponse{
		ResponseID:   usage.ResponseID,
		ModelVersion: modelLabel,
		Candidates: []GeminiCandidate{{
			Index:        0,
			FinishReason: mapOpenAIFinishReason(finishReason),
			Content:      &GeminiContent{Role: "model", Parts: []GeminiPart{}},
		}},
		UsageMetadata: toGeminiUsage(usage),
	}); err != nil {
		return usage, err
	}
	return usage, nil
}

func mapOpenAIFinishReason(reason string) string {
	switch reason {
	case "length":
		return "MAX_TOKENS"
	default:
		return "STOP"
	}
}

// sanitizeOpenAIMessages enforces OpenAI tool-call pairing invariants after context
// truncation/summarization: every role:"tool" message must answer an immediately
// preceding assistant message's tool_calls, and dangling tool_calls are converted to prose.
func sanitizeOpenAIMessages(messages []OpenAIMessage) []OpenAIMessage {
	if len(messages) == 0 {
		return messages
	}
	activeIDs := map[string]bool{}
	valid := make([]bool, len(messages))
	matchedIDs := map[string]bool{}

	for i, m := range messages {
		switch m.Role {
		case "assistant":
			activeIDs = map[string]bool{}
			for _, tc := range m.ToolCalls {
				if tc.ID != "" {
					activeIDs[tc.ID] = true
				}
			}
			valid[i] = true
		case "tool":
			if m.ToolCallID != "" && activeIDs[m.ToolCallID] && !matchedIDs[m.ToolCallID] {
				valid[i] = true
				matchedIDs[m.ToolCallID] = true
			}
		default:
			activeIDs = map[string]bool{}
			valid[i] = true
		}
	}

	out := make([]OpenAIMessage, 0, len(messages))
	for i, m := range messages {
		if m.Role == "tool" && !valid[i] {
			txt := ""
			if s, ok := m.Content.(string); ok {
				txt = s
			} else {
				raw, _ := json.Marshal(m.Content)
				txt = string(raw)
			}
			out = append(out, OpenAIMessage{
				Role:    "user",
				Content: "[Earlier tool result]\n" + truncate(txt, 8000),
			})
			continue
		}
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			var kept []OpenAIToolCall
			var notes []string
			for _, tc := range m.ToolCalls {
				if matchedIDs[tc.ID] {
					kept = append(kept, tc)
				} else {
					notes = append(notes, fmt.Sprintf("[Earlier tool call %s(%s)]", tc.Function.Name, truncate(tc.Function.Arguments, 2000)))
				}
			}
			m.ToolCalls = kept
			if len(m.ToolCalls) == 0 {
				m.ReasoningContent = ""
			}
			if len(notes) > 0 {
				prefix := strings.Join(notes, "\n")
				if s, ok := m.Content.(string); ok && strings.TrimSpace(s) != "" {
					m.Content = prefix + "\n" + s
				} else if m.Content == nil {
					m.Content = prefix
				}
			}
			if len(m.ToolCalls) == 0 && (m.Content == nil || m.Content == "") {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}
