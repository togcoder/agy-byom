package server

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/telemetry"
)

func TestSignatureScrubReader(t *testing.T) {
	const placeholder = protocol.PlaceholderThoughtSignature
	synthetic := func(prefix string) string {
		return base64.StdEncoding.EncodeToString([]byte(prefix + strings.Repeat("p", 2*signatureScrubWindow)))
	}
	reasoning := synthetic("agy-openai-reasoning-v1:")
	long := strings.Repeat("a", signatureScrubWindow-2)
	tests := []struct{ name, in, want string }{
		{"openai longer than window", `{"thoughtSignature":"` + reasoning + `"}`, `{"thoughtSignature":"` + placeholder + `"}`},
		{"anthropic with spacing", "{\"thought_signature\" :\n\t\"" + synthetic("agy-anthropic-sig-v1:") + `"}`, "{\"thought_signature\" :\n\t\"" + placeholder + `"}`},
		{"raw short", `{"thoughtSignature":"YWd5LXJhdy1zaWctdjE6c2ln"}`, `{"thoughtSignature":"` + placeholder + `"}`},
		{"after escapes split by window", `["` + long + `\\","\"",{"thoughtSignature":"` + reasoning + `"}]`, `["` + long + `\\","\"",{"thoughtSignature":"` + placeholder + `"}]`},
		{"key split by window", `{"x":"` + long[:len(long)-12] + `","thoughtSignature":"` + reasoning + `"}`, `{"x":"` + long[:len(long)-12] + `","thoughtSignature":"` + placeholder + `"}`},
		{"native untouched", `{"thoughtSignature":"native","thought_signature":null}`, ""},
		{"text mentioning the key untouched", `{"text":"\"thoughtSignature\":\"` + reasoning + `\"","v":"thoughtSignature"}`, ""},
		{"truncated input untouched", `{"thoughtSignature":`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.want == "" {
				tt.want = tt.in
			}
			got, err := io.ReadAll(newSignatureScrubReader(strings.NewReader(tt.in)))
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if string(got) != tt.want {
				t.Fatalf("got %d bytes, want %d: %.200s", len(got), len(tt.want), got)
			}
		})
	}
}

// Bodies too large to buffer-sanitize must still never carry BYOM synthetic
// thought signatures upstream.
func TestCloudCodeOversizedPassthroughSanitizesSyntheticSignatures(t *testing.T) {
	const synthetic = "YWd5LW9wZW5haS1yZWFzb25pbmctdjE6ZXhhbXBsZQ==" // agy-openai-reasoning-v1:example
	// thoughtSignature deliberately precedes functionCall.
	plain := []byte(`{"request":{"contents":[{"parts":[{"thoughtSignature":"` + synthetic + `","functionCall":{"name":"run"}},{"thought_signature" : "` + synthetic + `","text":"` + strings.Repeat("a", 4096) + `"},{"thoughtSignature":"native-google-signature"}]}]}}`)

	tests := []struct {
		name          string
		gzip          bool
		bufferLimit   int64
		sanitizeLimit int64
	}{
		{name: "plain over buffer limit", bufferLimit: 64, sanitizeLimit: 1 << 20},
		{name: "gzip over buffer limit", gzip: true, bufferLimit: 64, sanitizeLimit: 1 << 20},
		{name: "gzip over decompression limit only", gzip: true, bufferLimit: 1 << 20, sanitizeLimit: 64},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origBuffer, origSanitize := passthroughBufferLimit, sanitizeMaxRequestBytes
			passthroughBufferLimit, sanitizeMaxRequestBytes = tt.bufferLimit, tt.sanitizeLimit
			t.Cleanup(func() { passthroughBufferLimit, sanitizeMaxRequestBytes = origBuffer, origSanitize })

			var received []byte
			var gotEncoding string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received, _ = io.ReadAll(r.Body)
				gotEncoding = r.Header.Get("Content-Encoding")
				_, _ = w.Write([]byte(`{}`))
			}))
			defer upstream.Close()

			dir := t.TempDir()
			store, err := config.NewStore(filepath.Join(dir, "config.json"))
			if err != nil {
				t.Fatalf("NewStore: %v", err)
			}
			srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
			srv.cloudCode.overrideURL = upstream.URL
			ts := httptest.NewServer(srv.Handler())
			defer ts.Close()

			body := plain
			if tt.gzip {
				var compressed bytes.Buffer
				gz := gzip.NewWriter(&compressed)
				if _, err := gz.Write(plain); err != nil {
					t.Fatalf("gzip write: %v", err)
				}
				if err := gz.Close(); err != nil {
					t.Fatalf("gzip close: %v", err)
				}
				body = compressed.Bytes()
			}
			req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1internal:generateContent", bytes.NewReader(body))
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			req.Header.Set("Content-Type", "application/json")
			if tt.gzip {
				req.Header.Set("Content-Encoding", "gzip")
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("expected 200, got %d", resp.StatusCode)
			}
			if gotEncoding != "" {
				t.Fatalf("upstream Content-Encoding should be removed, got %q", gotEncoding)
			}
			want := bytes.ReplaceAll(plain, []byte(synthetic), []byte(protocol.PlaceholderThoughtSignature))
			if !bytes.Equal(received, want) {
				t.Fatalf("upstream body wasn't sanitized (%d bytes): %.300s", len(received), received)
			}
		})
	}
}

// A truncated gzip stream must fail the request, not reach upstream as a
// complete, shortened body.
func TestSignatureScrubReaderPropagatesTruncatedGzip(t *testing.T) {
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	_, _ = gz.Write([]byte(`{"thoughtSignature":"` + strings.Repeat("a", 4096) + `"}`))
	_ = gz.Close()
	zr, err := gzip.NewReader(bytes.NewReader(compressed.Bytes()[:compressed.Len()-10]))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	if _, err := io.ReadAll(newSignatureScrubReader(zr)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected unexpected EOF, got %v", err)
	}
}
