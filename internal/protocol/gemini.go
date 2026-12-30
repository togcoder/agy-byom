package protocol

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"maps"
	"strings"
)

const (
	rawPlaceholderThoughtSignature  = "skip_thought_signature_validator"
	anthropicThoughtSignaturePrefix = "agy-anthropic-sig-v1:"
	rawThoughtSignaturePrefix       = "agy-raw-sig-v1:"

	// PlaceholderThoughtSignature is the standard-base64 encoding of
	// "skip_thought_signature_validator". Gemini protobuf / Go SDK clients
	// unmarshal Part.thoughtSignature into []byte, so every emitted
	// thoughtSignature must be valid standard base64.
	PlaceholderThoughtSignature = "c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I="
)

// ConversationFingerprint returns a stable, non-reversible identifier for the
// conversation carried by req. It hashes the first user turn; callers prefer
// the client-provided sessionId when it is present. The value is used as a
// cache/session key so separate chats do not share the upstream provider's
// per-session request quota.
func ConversationFingerprint(req *GeminiRequest) string {
	if req == nil {
		return ""
	}
	h := sha256.New()
	for _, c := range req.Contents {
		if c.Role != "user" && c.Role != "" {
			continue
		}
		for _, p := range c.Parts {
			if p.Text != "" {
				_, _ = h.Write([]byte(p.Text))
				sum := h.Sum(nil)
				return hex.EncodeToString(sum[:8])
			}
		}
	}
	return ""
}

// IsPlaceholderThoughtSignature reports whether sig is empty or represents the
// synthetic Gemini placeholder thought signature (in either base64 or raw form).
func IsPlaceholderThoughtSignature(sig string) bool {
	s := strings.TrimSpace(sig)
	return s == "" || s == PlaceholderThoughtSignature || s == rawPlaceholderThoughtSignature
}

// IsBYOMSyntheticThoughtSignature reports signatures encoded by this bridge,
// which are not valid native Gemini thought signatures.
func IsBYOMSyntheticThoughtSignature(sig string) bool {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig))
	if err != nil {
		return false
	}
	return hasBYOMSignaturePrefix(string(decoded))
}

func hasBYOMSignaturePrefix(s string) bool {
	return strings.HasPrefix(s, responsesSignaturePrefix) || strings.HasPrefix(s, anthropicThoughtSignaturePrefix) || strings.HasPrefix(s, rawThoughtSignaturePrefix)
}

// EncodeThoughtSignature wraps an Anthropic thinking signature with a
// provider-scoped prefix and encodes it as canonical standard base64.
// This guarantees two invariants:
//  1. Gemini protobuf / Go []byte clients can always unmarshal and round-trip
//     it bit-for-bit regardless of whether the upstream emitted base64, hex,
//     or arbitrary opaque tokens.
//  2. On replay, DecodeAnthropicThoughtSignature can distinguish genuine
//     Anthropic signatures from foreign Gemini native or OpenAI Responses
//     signatures when switching models mid-conversation.
func EncodeThoughtSignature(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if s == rawPlaceholderThoughtSignature || s == PlaceholderThoughtSignature {
		return PlaceholderThoughtSignature
	}
	return base64.StdEncoding.EncodeToString(append([]byte(anthropicThoughtSignaturePrefix), []byte(s)...))
}

// DecodeAnthropicThoughtSignature unwraps an Anthropic thinking block signature
// produced by EncodeThoughtSignature. Placeholder signatures, foreign Gemini
// native thought signatures, and OpenAI Responses replay blobs return "" so
// switching models mid-conversation never triggers HTTP 400 from Anthropic.
func DecodeAnthropicThoughtSignature(sig string) string {
	if IsPlaceholderThoughtSignature(sig) {
		return ""
	}
	s := strings.TrimSpace(sig)
	decoded, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return ""
	}
	dec := string(decoded)
	if strings.HasPrefix(dec, anthropicThoughtSignaturePrefix) {
		return strings.TrimPrefix(dec, anthropicThoughtSignaturePrefix)
	}
	if strings.HasPrefix(dec, rawThoughtSignaturePrefix) {
		return strings.TrimPrefix(dec, rawThoughtSignaturePrefix)
	}
	return ""
}

// Gemini GenerateContentRequest models the Gemini v1beta wire payload sent by
// Antigravity CLI / Desktop App and Gemini SDKs.
type GeminiRequest struct {
	SessionID         string            `json:"sessionId,omitempty"`
	Contents          []GeminiContent   `json:"contents"`
	SystemInstruction *GeminiContent    `json:"systemInstruction,omitempty"`
	SystemInstSnake   *GeminiContent    `json:"system_instruction,omitempty"`
	Tools             []GeminiTool      `json:"tools,omitempty"`
	ToolConfig        *GeminiToolConfig `json:"toolConfig,omitempty"`
	GenerationConfig  *GeminiGenConfig  `json:"generationConfig,omitempty"`
	SafetySettings    []json.RawMessage `json:"safetySettings,omitempty"`
	CachedContent     string            `json:"cachedContent,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (v GeminiRequest) MarshalJSON() ([]byte, error) {
	type plain GeminiRequest
	return encodeExtra(plain(v), v.Extra)
}

func (r *GeminiRequest) EffectiveSystem() *GeminiContent {
	if r.SystemInstruction != nil {
		return r.SystemInstruction
	}
	return r.SystemInstSnake
}

type GeminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []GeminiPart `json:"parts"`
}

type GeminiPart struct {
	Text             string                  `json:"text,omitempty"`
	Thought          bool                    `json:"thought,omitempty"`
	ThoughtSignature string                  `json:"thoughtSignature,omitempty"`
	InlineData       *GeminiInlineData       `json:"inlineData,omitempty"`
	FileData         *GeminiFileData         `json:"fileData,omitempty"`
	FunctionCall     *GeminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *GeminiFunctionResponse `json:"functionResponse,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
	// EmptyText records an explicit "text":"", which omitempty would drop and
	// leave a signature-only part without data.
	EmptyText bool `json:"-"`
}

func (p GeminiPart) MarshalJSON() ([]byte, error) {
	type plain GeminiPart
	extra := p.Extra
	if p.EmptyText && p.Text == "" {
		extra = map[string]json.RawMessage{"text": json.RawMessage(`""`)}
		maps.Copy(extra, p.Extra)
	}
	return encodeExtra(plain(p), extra)
}

type GeminiInlineData struct {
	MimeType    string `json:"mimeType"`
	Data        string `json:"data"`
	DisplayName string `json:"displayName,omitempty"` // referenced by $ref in function responses
}

type GeminiFileData struct {
	MimeType    string `json:"mimeType,omitempty"`
	FileURI     string `json:"fileUri"`
	DisplayName string `json:"displayName,omitempty"`
}

type GeminiFunctionCall struct {
	ID   string         `json:"id,omitempty"`
	Name string         `json:"name"`
	Args map[string]any `json:"args"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (v GeminiFunctionCall) MarshalJSON() ([]byte, error) {
	type plain GeminiFunctionCall
	return encodeExtra(plain(v), v.Extra)
}

type GeminiFunctionResponse struct {
	ID       string         `json:"id,omitempty"`
	Name     string         `json:"name"`
	Response map[string]any `json:"response"`
	Parts    []GeminiPart   `json:"parts,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (v GeminiFunctionResponse) MarshalJSON() ([]byte, error) {
	type plain GeminiFunctionResponse
	return encodeExtra(plain(v), v.Extra)
}

type GeminiTool struct {
	FunctionDeclarations []GeminiFunctionDeclaration `json:"functionDeclarations,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (v GeminiTool) MarshalJSON() ([]byte, error) {
	type plain GeminiTool
	return encodeExtra(plain(v), v.Extra)
}

type GeminiFunctionDeclaration struct {
	Name                 string         `json:"name"`
	Description          string         `json:"description,omitempty"`
	Parameters           map[string]any `json:"parameters,omitempty"`
	ParametersJsonSchema map[string]any `json:"parametersJsonSchema,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (v GeminiFunctionDeclaration) MarshalJSON() ([]byte, error) {
	type plain GeminiFunctionDeclaration
	return encodeExtra(plain(v), v.Extra)
}

// EffectiveParameters returns the tool parameter schema regardless of whether
// the Gemini client sent legacy `parameters` or JSON Schema `parametersJsonSchema`.
func (f GeminiFunctionDeclaration) EffectiveParameters() map[string]any {
	if len(f.ParametersJsonSchema) > 0 {
		return f.ParametersJsonSchema
	}
	return f.Parameters
}

type GeminiToolConfig struct {
	FunctionCallingConfig *GeminiFunctionCallingConfig `json:"functionCallingConfig,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (v GeminiToolConfig) MarshalJSON() ([]byte, error) {
	type plain GeminiToolConfig
	return encodeExtra(plain(v), v.Extra)
}

type GeminiFunctionCallingConfig struct {
	Mode                 string   `json:"mode,omitempty"` // AUTO, ANY, NONE
	AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (v GeminiFunctionCallingConfig) MarshalJSON() ([]byte, error) {
	type plain GeminiFunctionCallingConfig
	return encodeExtra(plain(v), v.Extra)
}

type GeminiGenConfig struct {
	Temperature      *float64              `json:"temperature,omitempty"`
	TopP             *float64              `json:"topP,omitempty"`
	TopK             *int                  `json:"topK,omitempty"`
	MaxOutputTokens  int                   `json:"maxOutputTokens,omitempty"`
	StopSequences    []string              `json:"stopSequences,omitempty"`
	ResponseMimeType string                `json:"responseMimeType,omitempty"`
	ThinkingConfig   *GeminiThinkingConfig `json:"thinkingConfig,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (v GeminiGenConfig) MarshalJSON() ([]byte, error) {
	type plain GeminiGenConfig
	return encodeExtra(plain(v), v.Extra)
}

type GeminiThinkingConfig struct {
	IncludeThoughts bool   `json:"includeThoughts,omitempty"`
	ThinkingBudget  int    `json:"thinkingBudget,omitempty"`
	ZeroBudget      bool   `json:"-"`                       // send "thinkingBudget":0, which omitempty would drop
	ThinkingLevel   string `json:"thinkingLevel,omitempty"` // MINIMAL, LOW, MEDIUM, HIGH
}

// MarshalJSON emits an explicit zero budget when ZeroBudget is set.
func (c GeminiThinkingConfig) MarshalJSON() ([]byte, error) {
	type plain GeminiThinkingConfig
	if !c.ZeroBudget {
		return json.Marshal(plain(c))
	}
	return json.Marshal(struct {
		plain
		ThinkingBudget int `json:"thinkingBudget"`
	}{plain: plain(c)})
}

// GeminiResponse models GenerateContentResponse (used for both unary and SSE chunks).
type GeminiResponse struct {
	Candidates    []GeminiCandidate    `json:"candidates,omitempty"`
	UsageMetadata *GeminiUsageMetadata `json:"usageMetadata,omitempty"`
	ModelVersion  string               `json:"modelVersion,omitempty"`
	ResponseID    string               `json:"responseId,omitempty"`
	// PromptFeedback carries the block reason when a prompt yields no candidates.
	PromptFeedback json.RawMessage `json:"promptFeedback,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (v GeminiResponse) MarshalJSON() ([]byte, error) {
	type plain GeminiResponse
	return encodeExtra(plain(v), v.Extra)
}

type GeminiCandidate struct {
	Content      *GeminiContent `json:"content,omitempty"`
	FinishReason string         `json:"finishReason,omitempty"`
	Index        int            `json:"index"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (v GeminiCandidate) MarshalJSON() ([]byte, error) {
	type plain GeminiCandidate
	return encodeExtra(plain(v), v.Extra)
}

type GeminiUsageMetadata struct {
	PromptTokenCount        int `json:"promptTokenCount,omitempty"`
	CandidatesTokenCount    int `json:"candidatesTokenCount,omitempty"`
	TotalTokenCount         int `json:"totalTokenCount,omitempty"`
	CachedContentTokenCount int `json:"cachedContentTokenCount,omitempty"`
	ThoughtsTokenCount      int `json:"thoughtsTokenCount,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (v GeminiUsageMetadata) MarshalJSON() ([]byte, error) {
	type plain GeminiUsageMetadata
	return encodeExtra(plain(v), v.Extra)
}

// GeminiModelList is returned by GET /v1beta/models and GET /models.
type GeminiModelList struct {
	Models []GeminiModelInfo `json:"models"`
}

type GeminiModelInfo struct {
	Name                       string   `json:"name"`
	DisplayName                string   `json:"displayName"`
	Description                string   `json:"description,omitempty"`
	InputTokenLimit            int      `json:"inputTokenLimit,omitempty"`
	OutputTokenLimit           int      `json:"outputTokenLimit,omitempty"`
	SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
}
