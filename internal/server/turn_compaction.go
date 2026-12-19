package server

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"agy-byom/internal/protocol"
)

const (
	defaultTurnLimit        = 100
	turnLimitMargin         = 5
	defaultInputTokenBudget = 180_000
	maxCompactedHistory     = 200_000
	maxCompactedPartSize    = 8_000
)

var turnLimitPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(?:上限|限制)\s*(?:为|是|[:：])?\s*(\d+)\s*轮`),
	regexp.MustCompile(`(?i)(?:已满|满)\s*(\d+)\s*轮`),
	regexp.MustCompile(`(?i)(?:limit|maximum|max)\s*(?:of|is|:|=)?\s*(\d+)\s*(?:model\s+)?(?:turns?|rounds?)`),
	regexp.MustCompile(`(?i)(?:reached|reaches|hit)\s+(\d+)\s*(?:model\s+)?(?:turns?|rounds?)`),
	regexp.MustCompile(`(?i)模型\s*(?:已\s*)?回复\s*(\d+)\s*轮`),
	regexp.MustCompile(`(?i)\b(\d+)\s*(?:轮|turns?|rounds?)\b`),
}

// isTurnLimitError reports whether the upstream rejected the request because
// the conversation history contains too many model turns. This is separate
// from a per-session request cap: rotating prompt_cache_key does not help,
// because the upstream counts the turns carried in the request body.
func isTurnLimitError(body []byte) bool {
	low := strings.ToLower(string(body))
	for _, marker := range []string{
		"session_turn_limit_exceeded",
		"session_turn_limit",
		"model turn limit",
		"model turns",
		"模型已回复",
		"轮，达到上限",
		"轮,达到上限",
	} {
		if strings.Contains(low, strings.ToLower(marker)) {
			return true
		}
	}
	return strings.Contains(low, "has reached") && strings.Contains(low, "turn")
}

// parseTurnLimit extracts the provider's current turn ceiling from an error
// body. It defaults to 100 when the message identifies a turn limit but does
// not expose the numeric value.
func parseTurnLimit(body []byte) int {
	var payload struct {
		Error struct {
			Code          string `json:"code"`
			Message       string `json:"message"`
			MaxTurns      int    `json:"max_turns"`
			MaxModelTurns int    `json:"max_model_turns"`
			TurnLimit     int    `json:"turn_limit"`
			Limit         int    `json:"limit"`
		} `json:"error"`
		Code          string `json:"code"`
		Message       string `json:"message"`
		MaxTurns      int    `json:"max_turns"`
		MaxModelTurns int    `json:"max_model_turns"`
		TurnLimit     int    `json:"turn_limit"`
		Limit         int    `json:"limit"`
	}
	if json.Unmarshal(body, &payload) == nil {
		for _, n := range []int{
			payload.Error.MaxModelTurns,
			payload.Error.MaxTurns,
			payload.Error.TurnLimit,
			payload.Error.Limit,
			payload.MaxModelTurns,
			payload.MaxTurns,
			payload.TurnLimit,
			payload.Limit,
		} {
			if n > 0 {
				return n
			}
		}
	}

	message := string(body)
	for _, re := range turnLimitPatterns {
		matches := re.FindAllStringSubmatch(message, -1)
		if len(matches) == 0 {
			continue
		}
		value := 0
		consistent := true
		for _, m := range matches {
			n, err := strconv.Atoi(m[1])
			if err != nil || n <= 0 {
				consistent = false
				break
			}
			if value == 0 {
				value = n
			} else if value != n {
				consistent = false
				break
			}
		}
		if consistent && value > 0 {
			return value
		}
	}
	return defaultTurnLimit
}

// turnKeepBudget returns how many recent native turns should survive
// compaction, leaving a safety margin below the provider's ceiling.
func turnKeepBudget(limit int) int {
	if limit <= 0 {
		limit = defaultTurnLimit
	}
	keep := limit - turnLimitMargin
	if keep < 1 {
		keep = 1
	}
	// Avoid retaining an unbounded history if a provider reports a very high
	// ceiling: the point is to keep the request comfortably under the cap.
	if keep > 90 {
		keep = 90
	}
	return keep
}

// inputTokenBudget is the proactive history budget. Requests estimated above
// it are folded before they reach the upstream. Zero disables the guard.
// Some relays accept a 400k-token model but silently degrade or drop tool
// definitions when the body grows past roughly 200k tokens; keeping a margin
// below that keeps tool calls reliable in long conversations.
func inputTokenBudget() int {
	if v := strings.TrimSpace(os.Getenv("AGY_BYOM_INPUT_TOKEN_BUDGET")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return n
		}
	}
	return defaultInputTokenBudget
}

// compactGeminiForInputBudget folds older turns until the local token estimate
// fits the budget. It tries progressively smaller suffixes so the most recent
// context is always preserved; when even the smallest suffix does not fit (for
// example, one huge recent message), it returns that smallest fold.
func compactGeminiForInputBudget(req *protocol.GeminiRequest, budget int) (*protocol.GeminiRequest, bool) {
	if req == nil || budget <= 0 || len(req.Contents) < 2 {
		return req, false
	}
	if protocol.ExtractRequestSignals(req).ApproxInputTokens <= budget {
		return req, false
	}

	for _, keep := range []int{90, 60, 40, 30, 20, 10, 3} {
		compacted, ok := compactGeminiForTurnLimit(req, keep+turnLimitMargin, 0)
		if !ok {
			continue
		}
		if protocol.ExtractRequestSignals(compacted).ApproxInputTokens <= budget {
			return compacted, true
		}
	}

	compacted, ok := compactGeminiForTurnLimit(req, 3+turnLimitMargin, 0)
	return compacted, ok
}

// compactGeminiForTurnLimit folds everything before a safe recent boundary
// into one user message. attempt 0 keeps the provider's ceiling minus a small
// margin; later attempts are more aggressive and keep only 10 (then 3) turns.
func compactGeminiForTurnLimit(req *protocol.GeminiRequest, limit, attempt int) (*protocol.GeminiRequest, bool) {
	if req == nil || len(req.Contents) < 2 {
		return req, false
	}

	candidates := []int{turnKeepBudget(limit), 10, 3}
	if attempt > 0 {
		candidates = []int{10, 3}
	}
	for _, keep := range candidates {
		if keep < 1 {
			keep = 1
		}
		start := turnCompactionBoundary(req.Contents, keep)
		if start <= 0 || start >= len(req.Contents) {
			continue
		}
		compacted := *req
		compacted.Contents = buildCompactedContents(req.Contents, start)
		if len(compacted.Contents) >= len(req.Contents) {
			continue
		}
		return &compacted, true
	}
	return req, false
}

// turnCompactionBoundary walks backwards from the newest turn and returns the
// first content index that can be preserved verbatim. Tool results are never
// separated from their preceding call.
func turnCompactionBoundary(contents []protocol.GeminiContent, keep int) int {
	if keep < 1 || len(contents) == 0 {
		return len(contents)
	}

	userBudget := keep - 1
	if userBudget < 1 {
		userBudget = 1
	}

	start := len(contents)
	assistants, users := 0, 0
	for start > 0 {
		c := contents[start-1]
		if isAssistantTurn(c) {
			if assistants >= keep {
				break
			}
			assistants++
		} else {
			if users >= userBudget {
				break
			}
			users++
		}
		start--
	}

	// A function_call_output without its preceding function_call is invalid in
	// the Responses payload. Pull the boundary back so the call is retained.
	for start > 0 && contentHasFunctionResponse(contents[start]) {
		start--
	}
	return start
}

func buildCompactedContents(contents []protocol.GeminiContent, start int) []protocol.GeminiContent {
	summaryText := flattenCompactedHistory(contents[:start])

	// If the first retained item is a plain user message, merge the summary
	// into it to avoid two consecutive user messages and to save one turn.
	if !isAssistantTurn(contents[start]) && !contentHasFunctionResponse(contents[start]) {
		first := contents[start]
		parts := make([]protocol.GeminiPart, 0, len(first.Parts)+1)
		parts = append(parts, protocol.GeminiPart{Text: summaryText})
		parts = append(parts, first.Parts...)
		first.Parts = parts

		out := make([]protocol.GeminiContent, 0, len(contents)-start)
		out = append(out, first)
		out = append(out, contents[start+1:]...)
		return out
	}

	out := make([]protocol.GeminiContent, 0, len(contents)-start+1)
	out = append(out, protocol.GeminiContent{
		Role:  "user",
		Parts: []protocol.GeminiPart{{Text: summaryText}},
	})
	out = append(out, contents[start:]...)
	return out
}

func flattenCompactedHistory(contents []protocol.GeminiContent) string {
	chunks := make([]string, 0, len(contents))
	for _, c := range contents {
		role := "USER"
		if isAssistantTurn(c) {
			role = "ASSISTANT"
		}

		var b strings.Builder
		b.WriteString(role)
		b.WriteString(":\n")
		wrote := false
		for _, p := range c.Parts {
			line := formatCompactedPart(p)
			if line == "" {
				continue
			}
			if wrote {
				b.WriteString("\n")
			}
			b.WriteString(line)
			wrote = true
		}
		if wrote {
			chunks = append(chunks, b.String())
		}
	}

	if len(chunks) == 0 {
		return "[agy-byom compacted history]\nEarlier turns contained no recoverable text."
	}

	// Keep the newest old chunks when the folded history would be too large.
	total := 0
	keepFrom := len(chunks)
	for i := len(chunks) - 1; i >= 0; i-- {
		if total+len(chunks[i]) > maxCompactedHistory && keepFrom < len(chunks) {
			break
		}
		total += len(chunks[i])
		keepFrom = i
	}

	var b strings.Builder
	b.WriteString("[agy-byom compacted history]\n")
	b.WriteString("The earliest turns of this conversation were folded into this single message to keep the request within the provider's turn and input limits. The most recent turns are preserved verbatim after this message.\n\n")
	if keepFrom > 0 {
		b.WriteString("[... earlier history omitted ...]\n\n")
	}
	for i := keepFrom; i < len(chunks); i++ {
		b.WriteString(chunks[i])
		b.WriteString("\n\n")
	}
	b.WriteString("[end of compacted history]")
	return b.String()
}

func formatCompactedPart(p protocol.GeminiPart) string {
	switch {
	case p.Thought:
		return ""
	case p.FunctionCall != nil:
		args, _ := json.Marshal(p.FunctionCall.Args)
		return truncateCompactedPart(fmt.Sprintf("[tool call id=%s name=%s args=%s]",
			p.FunctionCall.ID, p.FunctionCall.Name, string(args)))
	case p.FunctionResponse != nil:
		resp, _ := json.Marshal(p.FunctionResponse.Response)
		return truncateCompactedPart(fmt.Sprintf("[tool result id=%s name=%s response=%s]",
			p.FunctionResponse.ID, p.FunctionResponse.Name, string(resp)))
	case p.InlineData != nil:
		return fmt.Sprintf("[inline data mime=%s bytes=%d]", p.InlineData.MimeType, len(p.InlineData.Data))
	case p.FileData != nil:
		return fmt.Sprintf("[file mime=%s uri=%s]", p.FileData.MimeType, p.FileData.FileURI)
	case strings.TrimSpace(p.Text) != "":
		return truncateCompactedPart(p.Text)
	}
	return ""
}

func truncateCompactedPart(s string) string {
	if len(s) <= maxCompactedPartSize {
		return s
	}
	cut := maxCompactedPartSize
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n...[truncated by agy-byom]"
}

func isAssistantTurn(c protocol.GeminiContent) bool {
	switch strings.ToLower(strings.TrimSpace(c.Role)) {
	case "model", "assistant":
		return true
	}
	return false
}

func contentHasFunctionResponse(c protocol.GeminiContent) bool {
	for _, p := range c.Parts {
		if p.FunctionResponse != nil {
			return true
		}
	}
	return false
}
