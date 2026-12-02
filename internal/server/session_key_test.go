package server

import "testing"

func TestDerivePromptCacheKeySeparatesSessions(t *testing.T) {
	a := derivePromptCacheKey("xingchi", "gpt-6.1-sol", "session-a", 0)
	b := derivePromptCacheKey("xingchi", "gpt-6.1-sol", "session-b", 0)
	c := derivePromptCacheKey("xingchi", "gpt-6.1-sol", "session-a", 1)

	if a == b {
		t.Fatalf("different sessions produced the same key: %s", a)
	}
	if a == c {
		t.Fatalf("different buckets produced the same key: %s", a)
	}
}

func TestSessionBucketRotation(t *testing.T) {
	s := &Server{rotateEvery: 3}
	for i := 1; i <= 3; i++ {
		if got := s.nextSessionBucket("session"); got != 0 {
			t.Fatalf("request %d: bucket = %d, want 0", i, got)
		}
	}
	if got := s.nextSessionBucket("session"); got != 1 {
		t.Fatalf("request 4: bucket = %d, want 1", got)
	}
}

func TestAdvanceSessionBucketSkipsToNextBucket(t *testing.T) {
	s := &Server{rotateEvery: 3}
	_ = s.nextSessionBucket("session")

	if got := s.advanceSessionBucket("session"); got != 1 {
		t.Fatalf("advance bucket = %d, want 1", got)
	}
	if got := s.nextSessionBucket("session"); got != 1 {
		t.Fatalf("next request after advance bucket = %d, want 1", got)
	}
}

func TestIsSessionLimitError(t *testing.T) {
	limited := []string{
		`{"error":{"type":"session_request_limit_exceeded"}}`,
		`当前会话已达到 100 次请求上限，请新开一个会话后继续`,
		`This session has reached the limit of 100 requests.`,
	}
	for _, body := range limited {
		if !isSessionLimitError([]byte(body)) {
			t.Fatalf("expected session limit error for %q", body)
		}
	}
	if isSessionLimitError([]byte(`{"error":{"message":"invalid api key"}}`)) {
		t.Fatal("unrelated error was treated as a session limit")
	}
}
