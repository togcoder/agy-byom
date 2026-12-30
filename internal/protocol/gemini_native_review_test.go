package protocol

import (
	"errors"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

const reviewValidChunk = `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}]}` + "\n\n"

const reviewFinished = reviewValidChunk + `data: {"candidates":[{"finishReason":"STOP"}]}` + "\n\n"

func drainNative(sse string) error {
	_, err := StreamGeminiNativeChunks(strings.NewReader(sse), "gn/m", func(*GeminiResponse) error { return nil })
	return err
}

func TestStreamGeminiNativeTruncatedTailIsTypedError(t *testing.T) {
	err := drainNative(reviewValidChunk + `data: {"candidates":[{"content":{"par`)
	if !errors.Is(err, ErrGeminiMalformedStream) {
		t.Fatalf("err = %v, want ErrGeminiMalformedStream", err)
	}
}

func TestStreamGeminiNativeTolerantOfLegitimateEvents(t *testing.T) {
	for name, sse := range map[string]string{
		"comment keepalive":       reviewFinished + ": keepalive\n\nevent: ping\n\n",
		"empty object keepalive":  reviewFinished + "data: {}\n\n",
		"usage only":              reviewFinished + `data: {"usageMetadata":{"promptTokenCount":1}}` + "\n",
		"finishReason only":       reviewValidChunk + `data: {"candidates":[{"finishReason":"STOP"}]}` + "\n",
		"junk then recovery":      reviewValidChunk + "data: ping\n\n" + reviewFinished,
		"junk after finishReason": `data: {"candidates":[{"finishReason":"STOP"}]}` + "\n\ndata: ping\n",
		"DONE":                    reviewFinished + "data: [DONE]\n",
		"promptFeedback only":     `data: {"promptFeedback":{"blockReason":"SAFETY"}}` + "\n",
	} {
		if err := drainNative(sse); err != nil {
			t.Errorf("%s: unexpected error %v", name, err)
		}
	}
}

func TestGeminiNativeRejectsContentlessResponses(t *testing.T) {
	for _, body := range []string{`{}`, `null`, `{"candidates":[null]}`, `{"candidates":[{}]}`, `{"candidates":[]}`} {
		if _, _, err := GeminiNativeUnaryToGemini([]byte(body), "m"); !errors.Is(err, ErrGeminiEmptyResponse) {
			t.Errorf("unary %s: err = %v, want ErrGeminiEmptyResponse", body, err)
		}
		if err := drainNative("data: " + body + "\n"); !errors.Is(err, ErrGeminiMalformedStream) {
			t.Errorf("stream %s: err = %v, want ErrGeminiMalformedStream", body, err)
		}
	}
	if _, _, err := GeminiNativeUnaryToGemini([]byte(`{"cand`), "m"); !errors.Is(err, ErrGeminiMalformedResponse) {
		t.Errorf("truncated unary: %v", err)
	}
	if err := drainNative(""); !errors.Is(err, ErrGeminiEmptyStream) {
		t.Errorf("empty stream: %v", err)
	}
	for _, body := range []string{`{"promptFeedback":{"blockReason":"SAFETY"}}`, `{"usageMetadata":{"promptTokenCount":1}}`, `{"candidates":[{"finishReason":"STOP"}]}`} {
		if _, _, err := GeminiNativeUnaryToGemini([]byte(body), "m"); err != nil {
			t.Errorf("unary %s: unexpected %v", body, err)
		}
	}
}

func TestGeminiToGeminiNativeDegradesUnsupportedMedia(t *testing.T) {
	media := []GeminiPart{
		{InlineData: &GeminiInlineData{MimeType: "image/png", Data: "QUJD"}},
		{FileData: &GeminiFileData{MimeType: "video/mp4", FileURI: "gs://b/v.mp4"}},
		{InlineData: &GeminiInlineData{MimeType: "audio/wav", Data: "QUJD"}},
		{FileData: &GeminiFileData{MimeType: "application/pdf", FileURI: "gs://b/d.pdf"}},
		{FunctionResponse: &GeminiFunctionResponse{Name: "f", Response: map[string]any{}, Parts: []GeminiPart{
			{InlineData: &GeminiInlineData{MimeType: "image/png", Data: "QUJD"}},
		}}},
	}
	req := &GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: media}}}
	translate := func(inputs ...string) []GeminiPart {
		t.Helper()
		out, err := GeminiToGeminiNative(req, TranslateOptions{Model: config.ModelConfig{ID: "m", Inputs: inputs}})
		if err != nil {
			t.Fatal(err)
		}
		return out.Contents[0].Parts
	}
	isNote := func(p GeminiPart) bool {
		return p.InlineData == nil && p.FileData == nil && strings.Contains(p.Text, "not supported")
	}

	got := translate("text")
	for i := 0; i < 4; i++ {
		if !isNote(got[i]) {
			t.Errorf("text-only part %d not degraded: %+v", i, got[i])
		}
	}
	if fr := got[4].FunctionResponse; len(fr.Parts) != 0 || fr.Response["omitted_media"] == nil {
		t.Errorf("nested media not degraded: %+v", fr)
	}
	// Image-only: images pass, video and audio are degraded, documents still pass.
	got = translate("text", "image")
	if got[0].InlineData == nil || !isNote(got[1]) || !isNote(got[2]) || got[3].FileData == nil {
		t.Errorf("image model parts: %+v", got)
	}
	if media[0].InlineData == nil || media[0].Text != "" || len(media[4].FunctionResponse.Parts) != 1 || len(media[4].FunctionResponse.Response) != 0 {
		t.Error("request was mutated")
	}
}
