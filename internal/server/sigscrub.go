package server

import (
	"bufio"
	"bytes"
	"io"

	"agy-byom/internal/protocol"
)

// signatureScrubReader is the bounded-memory counterpart of
// sanitizeCloudCodeRequestBody for bodies too large to parse: it rewrites
// proxy-synthetic thought signatures while the JSON streams through, holding
// only one signatureScrubWindow of input at a time.
//
// It cannot tell whether a later sibling key is functionCall, so every synthetic
// signature becomes the placeholder instead of being dropped from other parts.
// All other bytes pass through unchanged; malformed JSON is left for upstream.
type signatureScrubReader struct {
	src *bufio.Reader
	out bytes.Buffer
	err error

	inString    bool
	stringStart bool // nothing of the current string has been read yet
	discard     bool // the current string is a signature being replaced
	modified    bool // at least one signature was replaced
	backslashes int  // backslash run carried over from the previous window
}

const (
	signatureScrubWindow = 64 << 10
	// signatureHeadLen base64 characters decode to 24 bytes, enough to hold the
	// longest proxy signature prefix.
	signatureHeadLen = 32
)

func newSignatureScrubReader(src io.Reader) *signatureScrubReader {
	return &signatureScrubReader{src: bufio.NewReaderSize(src, signatureScrubWindow)}
}

func (r *signatureScrubReader) Read(p []byte) (int, error) {
	for r.out.Len() == 0 && r.err == nil {
		r.err = r.step()
	}
	if r.out.Len() == 0 {
		return 0, r.err
	}
	return r.out.Read(p)
}

// step consumes input up to the next quote or the end of the window.
func (r *signatureScrubReader) step() error {
	chunk, err := r.src.ReadSlice('"')
	if err == bufio.ErrBufferFull {
		err = nil
	}
	quoted := len(chunk) > 0 && chunk[len(chunk)-1] == '"'
	if !r.inString {
		r.out.Write(chunk)
		if quoted {
			r.inString, r.stringStart, r.backslashes = true, true, 0
		}
		return err
	}

	isKey := r.stringStart && (string(chunk) == `thoughtSignature"` || string(chunk) == `thought_signature"`)
	r.stringStart = false
	if !r.discard {
		r.out.Write(chunk)
	}

	body := chunk
	if quoted {
		body = chunk[:len(chunk)-1]
	}
	run := len(body) - len(bytes.TrimRight(body, `\`))
	if run == len(body) {
		run += r.backslashes
	}
	r.backslashes = run
	if quoted {
		if run%2 == 0 {
			r.inString, r.discard = false, false
		}
		r.backslashes = 0
	}
	if isKey && err == nil {
		return r.replaceSyntheticValue()
	}
	return err
}

// replaceSyntheticValue runs right after a signature key. When the key's value is
// a proxy-synthetic signature it emits the placeholder and discards the original.
func (r *signatureScrubReader) replaceSyntheticValue() error {
	for _, want := range []byte{':', '"'} {
		for {
			next, err := r.src.Peek(1)
			if err != nil {
				return err
			}
			if next[0] != ' ' && next[0] != '\t' && next[0] != '\r' && next[0] != '\n' {
				if next[0] != want {
					return nil
				}
				break
			}
			r.out.WriteByte(next[0])
			_, _ = r.src.Discard(1)
		}
		if want == ':' {
			r.out.WriteByte(want)
			_, _ = r.src.Discard(1)
		}
	}

	head, err := r.src.Peek(signatureHeadLen + 1) // opening quote + head
	if err != nil && err != io.EOF {
		return err
	}
	head = head[1:]
	if end := bytes.IndexByte(head, '"'); end >= 0 {
		head = head[:end]
	}
	if protocol.IsBYOMSyntheticThoughtSignature(string(head)) {
		_, _ = r.src.Discard(1)
		r.out.WriteString(`"` + protocol.PlaceholderThoughtSignature + `"`)
		r.inString, r.discard, r.backslashes = true, true, 0
		r.modified = true
	}
	return nil
}
