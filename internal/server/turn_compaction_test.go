package server

import (
	"strings"
	"testing"

	"agy-byom/internal/protocol"
)

func TestTurnLimitErrorDetectionAndParsing(t *testing.T) {
	limited := []struct {
		body string
		want int
	}{
		{
			`{"error":{"code":"session_turn_limit_exceeded","message":"当前会话模型已回复 100 轮，达到上限。This conversation has reached 100 model turns."}}`,
			100,
		},
		{
			`{"error":{"code":"session_turn_limit_exceeded","message":"当前会话已满 20 轮对话，请新开一个会话继续。This conversation has reached 20 turns."}}`,
			20,
		},
		{
			`{"error":{"code":"session_turn_limit_exceeded","max_turns":10}}`,
			10,
		},
		{
			`{"error":{"code":"session_turn_limit_exceeded","message":"reached 42 model turns"}}`,
			42,
		},
		{
			`{"error":{"code":"session_turn_limit_exceeded","message":"turn limit reached"}}`,
			defaultTurnLimit,
		},
	}
	for _, tc := range limited {
		if !isTurnLimitError([]byte(tc.body)) {
			t.Fatalf("expected turn limit error for %q", tc.body)
		}
		if got := parseTurnLimit([]byte(tc.body)); got != tc.want {
			t.Fatalf("parseTurnLimit(%q) = %d, want %d", tc.body, got, tc.want)
		}
	}

	notLimited := []string{
		`{"error":{"code":"session_request_limit_exceeded","message":"100 requests per session"}}`,
		`{"error":{"message":"invalid api key"}}`,
	}
	for _, body := range notLimited {
		if isTurnLimitError([]byte(body)) {
			t.Fatalf("unrelated error treated as turn limit: %q", body)
		}
	}
}

func TestTurnCompactionBoundaryKeepsToolCall(t *testing.T) {
	contents := []protocol.GeminiContent{
		{Role: "user", Parts: []protocol.GeminiPart{{Text: "old task"}}},
		{Role: "model", Parts: []protocol.GeminiPart{{FunctionCall: &protocol.GeminiFunctionCall{Name: "read_file", Args: map[string]any{"path": "main.go"}}}}},
		{Role: "user", Parts: []protocol.GeminiPart{{FunctionResponse: &protocol.GeminiFunctionResponse{Name: "read_file", Response: map[string]any{"output": "package main"}}}}},
		{Role: "model", Parts: []protocol.GeminiPart{{Text: "answer 1"}}},
		{Role: "model", Parts: []protocol.GeminiPart{{Text: "answer 2"}}},
		{Role: "model", Parts: []protocol.GeminiPart{{Text: "answer 3"}}},
		{Role: "user", Parts: []protocol.GeminiPart{{Text: "latest question"}}},
	}

	start := turnCompactionBoundary(contents, 3)
	if start != 1 {
		t.Fatalf("boundary = %d, want 1 (must retain the function call before its output)", start)
	}
	if contents[start].Parts[0].FunctionCall == nil {
		t.Fatal("compacted suffix must start with the function call")
	}
}

func TestCompactGeminiForTurnLimit(t *testing.T) {
	contents := make([]protocol.GeminiContent, 0, 241)
	for i := 1; i <= 120; i++ {
		contents = append(contents,
			protocol.GeminiContent{Role: "user", Parts: []protocol.GeminiPart{{Text: "question"}}},
			protocol.GeminiContent{Role: "model", Parts: []protocol.GeminiPart{{Text: "answer"}}},
		)
	}
	contents = append(contents, protocol.GeminiContent{Role: "user", Parts: []protocol.GeminiPart{{Text: "latest question"}}})

	sys := &protocol.GeminiContent{Role: "user", Parts: []protocol.GeminiPart{{Text: "system prompt"}}}
	req := &protocol.GeminiRequest{Contents: contents, SystemInstruction: sys}
	originalLen := len(req.Contents)

	compacted, changed := compactGeminiForTurnLimit(req, 100, 0)
	if !changed {
		t.Fatal("expected compaction")
	}
	if len(req.Contents) != originalLen {
		t.Fatalf("original request was mutated: %d -> %d", originalLen, len(req.Contents))
	}
	if compacted == req {
		t.Fatal("expected a copied request")
	}
	if compacted.SystemInstruction != sys {
		t.Fatal("system instruction was not preserved")
	}
	if len(compacted.Contents) >= originalLen {
		t.Fatalf("compaction did not reduce contents: %d -> %d", originalLen, len(compacted.Contents))
	}
	if got := compacted.Contents[len(compacted.Contents)-1].Parts[0].Text; got != "latest question" {
		t.Fatalf("latest turn was not preserved: %q", got)
	}
	if !strings.Contains(compacted.Contents[0].Parts[0].Text, "[agy-byom compacted history]") {
		t.Fatal("compacted history marker is missing")
	}

	assistants, users := 0, 0
	for _, c := range compacted.Contents {
		if isAssistantTurn(c) {
			assistants++
		} else {
			users++
		}
	}
	if assistants > 95 || users > 95 {
		t.Fatalf("compacted history still has too many turns: assistants=%d users=%d", assistants, users)
	}
}

func TestCompactGeminiForTurnLimitSecondAttemptIsAggressive(t *testing.T) {
	contents := make([]protocol.GeminiContent, 0, 240)
	for i := 1; i <= 120; i++ {
		contents = append(contents,
			protocol.GeminiContent{Role: "user", Parts: []protocol.GeminiPart{{Text: "question"}}},
			protocol.GeminiContent{Role: "model", Parts: []protocol.GeminiPart{{Text: "answer"}}},
		)
	}
	req := &protocol.GeminiRequest{Contents: contents}

	first, changed := compactGeminiForTurnLimit(req, 100, 0)
	if !changed {
		t.Fatal("expected first compaction")
	}
	second, changed := compactGeminiForTurnLimit(first, 100, 1)
	if !changed {
		t.Fatal("expected second compaction")
	}
	if len(second.Contents) > 22 {
		t.Fatalf("second compaction kept too many contents: %d", len(second.Contents))
	}
}

func TestCompactGeminiForTurnLimitNoChangeWhenShort(t *testing.T) {
	req := &protocol.GeminiRequest{Contents: []protocol.GeminiContent{
		{Role: "user", Parts: []protocol.GeminiPart{{Text: "hi"}}},
		{Role: "model", Parts: []protocol.GeminiPart{{Text: "hello"}}},
	}}
	compacted, changed := compactGeminiForTurnLimit(req, 100, 0)
	if changed {
		t.Fatal("short request should not be compacted")
	}
	if compacted != req {
		t.Fatal("short request should be returned unchanged")
	}
}

func TestCompactGeminiForInputBudget(t *testing.T) {
	bulk := strings.Repeat("x", 8000)
	contents := make([]protocol.GeminiContent, 0, 200)
	for i := 1; i <= 100; i++ {
		contents = append(contents,
			protocol.GeminiContent{Role: "user", Parts: []protocol.GeminiPart{{Text: bulk + " question"}}},
			protocol.GeminiContent{Role: "model", Parts: []protocol.GeminiPart{{Text: bulk + " answer"}}},
		)
	}
	contents = append(contents, protocol.GeminiContent{Role: "user", Parts: []protocol.GeminiPart{{Text: "latest question"}}})
	req := &protocol.GeminiRequest{Contents: contents}

	const budget = 100_000
	before := protocol.ExtractRequestSignals(req).ApproxInputTokens
	if before <= budget {
		t.Fatalf("test request is not over budget: %d", before)
	}

	compacted, changed := compactGeminiForInputBudget(req, budget)
	if !changed {
		t.Fatal("expected input-budget compaction")
	}
	if len(compacted.Contents) >= len(req.Contents) {
		t.Fatalf("compaction did not reduce contents: %d -> %d", len(req.Contents), len(compacted.Contents))
	}
	after := protocol.ExtractRequestSignals(compacted).ApproxInputTokens
	if after > budget {
		t.Fatalf("compacted request still over budget: %d > %d", after, budget)
	}
	if got := compacted.Contents[len(compacted.Contents)-1].Parts[0].Text; got != "latest question" {
		t.Fatalf("latest turn was not preserved: %q", got)
	}
	if !strings.Contains(compacted.Contents[0].Parts[0].Text, "[agy-byom compacted history]") {
		t.Fatal("compacted history marker is missing")
	}
}

func TestCompactGeminiForInputBudgetDisabledWhenUnderBudget(t *testing.T) {
	req := &protocol.GeminiRequest{Contents: []protocol.GeminiContent{
		{Role: "user", Parts: []protocol.GeminiPart{{Text: "hi"}}},
		{Role: "model", Parts: []protocol.GeminiPart{{Text: "hello"}}},
	}}
	compacted, changed := compactGeminiForInputBudget(req, 180_000)
	if changed || compacted != req {
		t.Fatal("request under budget should be returned unchanged")
	}
	if compacted, changed := compactGeminiForInputBudget(req, 0); changed || compacted != req {
		t.Fatal("zero budget should disable compaction")
	}
}
