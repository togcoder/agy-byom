package protocol

import (
	"encoding/base64"
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func mp4Box(kind string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], kind)
	copy(out[8:], payload)
	return out
}

func syntheticMP4(handler string) string {
	hdlr := make([]byte, 12)
	copy(hdlr[8:12], handler)
	moov := mp4Box("moov", mp4Box("trak", mp4Box("mdia", mp4Box("hdlr", hdlr))))
	ftyp := mp4Box("ftyp", []byte("isom0000"))
	return base64.StdEncoding.EncodeToString(append(ftyp, moov...))
}

func TestGeminiToResponsesCodexInlineAudio(t *testing.T) {
	audioMP4 := syntheticMP4("soun")
	silentMP4 := syntheticMP4("vide")

	opts := codexTestOptions()
	opts.Model.Inputs = []string{"text", "image", "audio", "video"}

	req := &GeminiRequest{
		Contents: []GeminiContent{{
			Role: "user",
			Parts: []GeminiPart{
				{Text: "transcribe"},
				{InlineData: &GeminiInlineData{MimeType: "audio/wav", Data: "UklGRg=="}},
				{InlineData: &GeminiInlineData{MimeType: "video/mp4", Data: audioMP4}},
				{InlineData: &GeminiInlineData{MimeType: "video/mp4", Data: silentMP4}},
				{FunctionResponse: &GeminiFunctionResponse{
					ID:       "call_read",
					Name:     "read_file",
					Response: map[string]any{"ok": true},
					Parts: []GeminiPart{
						{InlineData: &GeminiInlineData{MimeType: "video/mp4", Data: audioMP4}},
					},
				}},
			},
		}},
	}

	out, err := GeminiToResponses(req, opts)
	if err != nil {
		t.Fatalf("GeminiToResponses: %v", err)
	}

	var audioURLs []string
	var texts []string
	for _, item := range out.Input {
		msg, ok := item.(ResponsesInputMessage)
		if !ok {
			continue
		}
		parts, _ := msg.Content.([]ResponsesInputPart)
		for _, part := range parts {
			if part.Type == "input_audio" {
				audioURLs = append(audioURLs, part.AudioURL)
			}
			if part.Type == "input_text" {
				texts = append(texts, part.Text)
			}
		}
	}
	if len(audioURLs) != 3 {
		t.Fatalf("expected 3 input_audio parts (wav + user mp4 + tool mp4), got %d: %v", len(audioURLs), audioURLs)
	}
	if !strings.HasPrefix(audioURLs[0], "data:audio/wav;base64,") {
		t.Fatalf("unexpected wav data URL: %q", audioURLs[0])
	}
	if !strings.HasPrefix(audioURLs[1], "data:audio/mp4;base64,") || !strings.HasPrefix(audioURLs[2], "data:audio/mp4;base64,") {
		t.Fatalf("expected video/mp4 with audio track to map to audio/mp4: %v", audioURLs)
	}
	joined := strings.Join(texts, "\n")
	if !strings.Contains(joined, "[Attached inline media (video/mp4) — not supported by selected model or transport]") {
		t.Fatalf("expected video-only mp4 to degrade to a text notice, got texts=%q", joined)
	}

	// Non-Codex Responses and models without audio/video must keep degrading to text notes.
	nonCodex := opts
	nonCodex.CodexBackend = false
	nonCodexOut, err := GeminiToResponses(&GeminiRequest{Contents: []GeminiContent{{
		Role:  "user",
		Parts: []GeminiPart{{InlineData: &GeminiInlineData{MimeType: "audio/wav", Data: "UklGRg=="}}},
	}}}, nonCodex)
	if err != nil {
		t.Fatalf("non-codex: %v", err)
	}
	msg := nonCodexOut.Input[0].(ResponsesInputMessage)
	if !strings.Contains(msg.Content.(string), "not supported by selected model or transport") {
		t.Fatalf("non-codex should keep degrading audio, got %#v", msg.Content)
	}
}

func TestGeminiToOpenAIInlineAudioAndAnthropicAudioNotice(t *testing.T) {
	model := config.ModelConfig{ID: "gpt-4o-audio-preview", Inputs: []string{"text", "audio"}, MaxTokens: 4096}
	req := &GeminiRequest{
		Contents: []GeminiContent{{
			Role: "user",
			Parts: []GeminiPart{
				{InlineData: &GeminiInlineData{MimeType: "audio/wav", Data: "UklGRg=="}},
				{InlineData: &GeminiInlineData{MimeType: "audio/mp3", Data: "SUQz"}},
				{InlineData: &GeminiInlineData{MimeType: "audio/ogg", Data: "T2dn"}},
			},
		}},
	}
	oReq, err := GeminiToOpenAI(req, TranslateOptions{Model: model})
	if err != nil {
		t.Fatalf("GeminiToOpenAI: %v", err)
	}
	parts, ok := oReq.Messages[0].Content.([]OpenAIContentPart)
	if !ok || len(parts) != 3 {
		t.Fatalf("expected 3 multipart entries, got %#v", oReq.Messages[0].Content)
	}
	if parts[0].Type != "input_audio" || parts[0].InputAudio == nil || parts[0].InputAudio.Format != "wav" {
		t.Fatalf("unexpected wav part: %+v", parts[0])
	}
	if parts[1].Type != "input_audio" || parts[1].InputAudio == nil || parts[1].InputAudio.Format != "mp3" {
		t.Fatalf("unexpected mp3 part: %+v", parts[1])
	}
	if parts[2].Type != "text" || !strings.Contains(parts[2].Text, "audio/ogg") {
		t.Fatalf("expected unsupported ogg audio to degrade to text notice, got %+v", parts[2])
	}

	aReq, err := GeminiToAnthropic(req, TranslateOptions{Model: model})
	if err != nil {
		t.Fatalf("GeminiToAnthropic: %v", err)
	}
	blocks := aReq.Messages[0].Content
	if len(blocks) == 0 || blocks[0].Type != "text" || !strings.Contains(blocks[0].Text, "not supported by selected model or transport") {
		t.Fatalf("expected Anthropic audio part to degrade to standard notice, got %+v", blocks)
	}

	sig := ExtractRequestSignals(req)
	if !sig.HasAudio {
		t.Fatalf("expected ExtractRequestSignals to detect audio: %+v", sig)
	}
}

func TestExtractRequestSignalsMP4Tracks(t *testing.T) {
	for _, tc := range []struct {
		name, data        string
		wantAV, wantVideo bool
	}{
		{"sound track", syntheticMP4("soun"), true, false},
		{"silent", syntheticMP4("vide"), false, true},
		{"unreadable", "!!!", false, true},
	} {
		part := GeminiPart{InlineData: &GeminiInlineData{MimeType: "video/mp4", Data: tc.data}}
		for _, p := range []GeminiPart{part, {FunctionResponse: &GeminiFunctionResponse{Parts: []GeminiPart{part}}}} {
			sig := ExtractRequestSignals(&GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{p}}}})
			if sig.HasAudioMP4 != tc.wantAV || sig.HasVideo != tc.wantVideo || sig.HasAudio {
				t.Fatalf("%s: got av=%v video=%v audio=%v", tc.name, sig.HasAudioMP4, sig.HasVideo, sig.HasAudio)
			}
		}
	}
}

func TestMP4HasAudioTrackOverflowingExtendedSize(t *testing.T) {
	huge := make([]byte, 16)
	binary.BigEndian.PutUint32(huge[0:4], 1)
	copy(huge[4:8], "moov")
	binary.BigEndian.PutUint64(huge[8:16], math.MaxInt64)
	// The preceding box makes off > 0, so off+size wraps negative.
	if mp4HasAudioTrack(append(mp4Box("ftyp", []byte("isom")), huge...)) {
		t.Fatal("oversized box must not report an audio track")
	}
}
