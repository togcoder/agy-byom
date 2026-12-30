package protocol

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"strings"
)

func canonicalAudioMIME(mime string) string {
	base, _, _ := strings.Cut(mime, ";")
	switch strings.ToLower(strings.TrimSpace(base)) {
	case "audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave":
		return "audio/wav"
	case "audio/mpeg", "audio/mp3":
		return "audio/mpeg"
	case "audio/mp4", "audio/m4a", "audio/x-m4a":
		return "audio/mp4"
	case "audio/webm":
		return "audio/webm"
	case "audio/ogg":
		return "audio/ogg"
	default:
		return ""
	}
}

func openAIAudioFormat(mime string) string {
	switch canonicalAudioMIME(mime) {
	case "audio/wav":
		return "wav"
	case "audio/mpeg":
		return "mp3"
	default:
		return ""
	}
}

// AudioInputMIMETypes lists the inline audio types the translator for a
// provider dialect forwards upstream; every other dialect degrades audio to a
// text note. chatgpt-oauth is assumed to use a Codex account (the default).
func AudioInputMIMETypes(api, authType string) []string {
	switch {
	case api == "gemini-native":
		// The documented types, plus audio/mp4 which is sent as audio/m4a.
		return []string{"audio/wav", "audio/mpeg", "audio/mp3", "audio/m4a", "audio/mp4", "audio/aac", "audio/flac",
			"audio/ogg", "audio/webm", "audio/aiff", "audio/opus", "audio/l16", "audio/alaw", "audio/mulaw"}
	case api == "openai-compatible":
		return []string{"audio/wav", "audio/mpeg"}
	case api == "openai-responses" && authType == "chatgpt-oauth":
		return []string{"audio/wav", "audio/mpeg", "audio/mp4", "audio/ogg", "audio/webm"}
	default:
		return nil
	}
}

// geminiAudioMIME maps audio aliases to the names Gemini documents and leaves
// every other type alone.
func geminiAudioMIME(mime string) string {
	base, _, _ := strings.Cut(mime, ";")
	base = strings.ToLower(strings.TrimSpace(base))
	if !strings.HasPrefix(base, "audio/") {
		return mime
	}
	switch base {
	case "audio/x-wav", "audio/wave", "audio/vnd.wave":
		return "audio/wav"
	case "audio/mp4", "audio/x-m4a":
		return "audio/m4a"
	case "audio/x-aac":
		return "audio/aac"
	case "audio/x-flac":
		return "audio/flac"
	case "audio/x-aiff":
		return "audio/aiff"
	case "audio/x-mp3", "audio/x-mpeg":
		return "audio/mpeg"
	case "audio/x-ogg":
		return "audio/ogg"
	case "audio/pcm", "audio/l16", "audio/alaw", "audio/mulaw":
		return mime // raw samples need their rate parameter
	}
	return base
}

// ForwardsAudioMP4Video reports whether a dialect sends a sound-bearing
// video/mp4 upstream as audio.
func ForwardsAudioMP4Video(api, authType string) bool {
	return api == "openai-responses" && authType == "chatgpt-oauth"
}

// codexInlineAudioMIME maps an inline Gemini media part to a Codex input_audio
// MIME type. Antigravity may tag an MP4 clip as video/mp4 when reading media;
// allow video/mp4 only when the MP4 container declares an audio track (hdlr=soun)
// so video-only clips degrade to a text note instead of failing upstream.
func codexInlineAudioMIME(mime, b64 string) string {
	if c := canonicalAudioMIME(mime); c != "" {
		return c
	}
	base, _, _ := strings.Cut(mime, ";")
	if !strings.EqualFold(strings.TrimSpace(base), "video/mp4") {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil {
			return ""
		}
	}
	if mp4HasAudioTrack(raw) {
		return "audio/mp4"
	}
	return ""
}

func mp4HasAudioTrack(data []byte) bool {
	return mp4BoxHasSoundHandler(data, 0)
}

func mp4BoxHasSoundHandler(data []byte, depth int) bool {
	if depth > 8 {
		return false
	}
	for off := 0; off+8 <= len(data); {
		size := int64(binary.BigEndian.Uint32(data[off : off+4]))
		kind := string(data[off+4 : off+8])
		hdr := 8
		if size == 1 {
			if off+16 > len(data) {
				return false
			}
			size = int64(binary.BigEndian.Uint64(data[off+8 : off+16]))
			hdr = 16
		} else if size == 0 {
			size = int64(len(data) - off)
		}
		if size < int64(hdr) || size > int64(len(data)-off) {
			return false
		}
		body := data[off+hdr : off+int(size)]
		switch kind {
		case "hdlr":
			if len(body) >= 12 && bytes.Equal(body[8:12], []byte("soun")) {
				return true
			}
		case "moov", "trak", "mdia":
			if mp4BoxHasSoundHandler(body, depth+1) {
				return true
			}
		}
		off += int(size)
	}
	return false
}
