package server

import (
	"bytes"
	"compress/gzip"
	"runtime"
	"strings"
	"testing"

	"agy-byom/internal/protocol"
)

func gzipOf(s string) []byte {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return b.Bytes()
}

// A small gzip body must not be expanded into a JSON tree many times its size.
func TestSanitizeLargeGzipStaysBounded(t *testing.T) {
	synthetic := "YWd5LXJhdy1zaWctdjE6eA==" // agy-raw-sig-v1:x
	zeros := "[" + strings.Repeat("0,", 24<<20) + "0]"
	for name, body := range map[string]string{
		"no signature":   `{"a":` + zeros + `}`,
		"with signature": `{"a":` + zeros + `,"functionCall":{},"thoughtSignature":"` + synthetic + `"}`,
	} {
		raw := gzipOf(body)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		out, _, modified, _ := sanitizeCloudCodeRequestBody(raw, "gzip")
		runtime.ReadMemStats(&after)
		if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; mb > 600 {
			t.Errorf("%s: allocated %d MiB for a %d MiB body", name, mb, len(body)>>20)
		}
		if modified != (name == "with signature") {
			t.Errorf("%s: modified = %v", name, modified)
		}
		if modified && (bytes.Contains(out, []byte(synthetic)) || !bytes.Contains(out, []byte(protocol.PlaceholderThoughtSignature))) {
			t.Errorf("%s: signature not replaced", name)
		}
	}
}
