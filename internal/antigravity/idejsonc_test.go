package antigravity

import (
	"strings"
	"testing"
)

// TestIDEJSONCParseAcceptsCommentsAndTrailingCommas makes sure the scanner
// understands the file format VS Code writes for its user settings.
func TestIDEJSONCParseAcceptsCommentsAndTrailingCommas(t *testing.T) {
	src := "{\n  // a comment\n  \"a\": 1, /* block */\n  \"b\": [1, 2,],\n}\n"
	doc, err := parseIDEJSONCDoc([]byte(src))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got, ok := doc.rawValue([]string{"a"}); !ok || got != "1" {
		t.Fatalf("a = %q (ok=%v)", got, ok)
	}
	if got, ok := doc.rawValue([]string{"b"}); !ok || got != "[1, 2,]" {
		t.Fatalf("b = %q (ok=%v)", got, ok)
	}
}

// TestIDEJSONCParseRejectsDuplicateKey makes sure a duplicated key is
// refused: the byte range of such a key is ambiguous, and patching the
// wrong entry would corrupt the file.
func TestIDEJSONCParseRejectsDuplicateKey(t *testing.T) {
	src := "{\n  \"jetski.cloudCodeUrl\": \"http://127.0.0.1:1\",\n  \"jetski.cloudCodeUrl\": \"http://127.0.0.1:2\",\n}\n"
	if _, err := parseIDEJSONCDoc([]byte(src)); err == nil {
		t.Fatal("a duplicate key must be rejected")
	}
}

// TestIDEJSONCSetValueKeepsCommentsAndFormatting is the core promise of the
// JSONC editor: only the patched value changes.
func TestIDEJSONCSetValueKeepsCommentsAndFormatting(t *testing.T) {
	src := "{\n  // keep me\n  \"a\": 1,\n  \"b\": \"two\", // trailing\n}\n"
	doc, err := parseIDEJSONCDoc([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.setValue([]string{"b"}, `"changed"`); err != nil {
		t.Fatal(err)
	}
	got := string(doc.src)
	want := "{\n  // keep me\n  \"a\": 1,\n  \"b\": \"changed\", // trailing\n}\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// TestIDEJSONCSetValueWithSameTextIsByteIdentical makes sure a no-op patch
// does not rewrite the document.
func TestIDEJSONCSetValueWithSameTextIsByteIdentical(t *testing.T) {
	src := "{\n  \"a\": 1,\n}\n"
	doc, err := parseIDEJSONCDoc([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.setValue([]string{"a"}, "1"); err != nil {
		t.Fatal(err)
	}
	if string(doc.src) != src {
		t.Fatalf("the document changed: %q", doc.src)
	}
}

// TestIDEJSONCInsertIntoObjectWithTrailingComma makes sure a new member can
// be added to an object whose last member carries a trailing comma.
func TestIDEJSONCInsertIntoObjectWithTrailingComma(t *testing.T) {
	src := "{\n  \"env\": {\n    \"A\": \"1\",\n  },\n}\n"
	doc, err := parseIDEJSONCDoc([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.setValue([]string{"env", "B"}, `"2"`); err != nil {
		t.Fatal(err)
	}
	got := string(doc.src)
	if !strings.Contains(got, "\"A\": \"1\",\n    \"B\": \"2\"") {
		t.Fatalf("the new member was not inserted cleanly: %q", got)
	}
	if _, err := parseIDEJSONCDoc(doc.src); err != nil {
		t.Fatalf("the edited document does not parse: %v", err)
	}
}

// TestIDEJSONCDeleteMemberLeavesValidDocument makes sure removing a member
// does not leave a dangling comma behind.
func TestIDEJSONCDeleteMemberLeavesValidDocument(t *testing.T) {
	src := "{\n  \"a\": 1,\n  \"b\": 2,\n}\n"
	doc, err := parseIDEJSONCDoc([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.deleteValue([]string{"b"}); err != nil {
		t.Fatal(err)
	}
	got := string(doc.src)
	if strings.Contains(got, "\"b\"") {
		t.Fatalf("the member was not removed: %q", got)
	}
	if !strings.Contains(got, "\"a\": 1") {
		t.Fatalf("the other member was damaged: %q", got)
	}
	if _, err := parseIDEJSONCDoc(doc.src); err != nil {
		t.Fatalf("the edited document does not parse: %v", err)
	}
}

// TestIDEJSONCEnsureObjectReportsCreation makes sure the caller learns
// whether it created the container itself: that is what a rollback needs to
// know before it removes the container again.
func TestIDEJSONCEnsureObjectReportsCreation(t *testing.T) {
	doc, err := parseIDEJSONCDoc([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	created, err := doc.ensureObject("env")
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("the first call must report the creation")
	}
	created, err = doc.ensureObject("env")
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("the second call must not report a creation")
	}
	if _, err := parseIDEJSONCDoc(doc.src); err != nil {
		t.Fatalf("the edited document does not parse: %v", err)
	}
}

// TestIDEJSONCParseRejectsInvalidNumber makes sure the scanner only accepts
// JSON numbers: "Inf" and "NaN" are not JSON, even though strconv takes
// them.
func TestIDEJSONCParseRejectsInvalidNumber(t *testing.T) {
	for _, lit := range []string{"Inf", "NaN", "01", "1.", ".5", "1e", "+1"} {
		src := "{\"a\": " + lit + "}"
		if _, err := parseIDEJSONCDoc([]byte(src)); err == nil {
			t.Fatalf("the number %q must be rejected", lit)
		}
	}
	for _, lit := range []string{"0", "-1", "1.5", "1e10", "-2.5e-3"} {
		src := "{\"a\": " + lit + "}"
		if _, err := parseIDEJSONCDoc([]byte(src)); err != nil {
			t.Fatalf("the number %q must be accepted: %v", lit, err)
		}
	}
}

// TestIDEJSONCSetValueRefusesNonObjectContainer makes sure a container that
// is not an object is refused instead of being overwritten.
func TestIDEJSONCSetValueRefusesNonObjectContainer(t *testing.T) {
	doc, err := parseIDEJSONCDoc([]byte(`{"env": "not-an-object"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.setValue([]string{"env", "A"}, `"1"`); err == nil {
		t.Fatal("a container that is not an object must be refused")
	}
}

func TestIDEJSONCParserHardening(t *testing.T) {
	// Unterminated block comment.
	if _, err := parseIDEJSONCDoc([]byte(`{"a": 1} /* unterminated`)); err == nil {
		t.Fatal("unterminated block comment must be rejected")
	}
	// Negative leading zero.
	if _, err := parseIDEJSONCDoc([]byte(`{"a": -01}`)); err == nil {
		t.Fatal("negative leading zero -01 must be rejected")
	}
	// Unescaped control characters in strings.
	for _, src := range []string{"{\"a\": \"line1\nline2\"}", "{\"a\": \"bad\x00byte\"}"} {
		if _, err := parseIDEJSONCDoc([]byte(src)); err == nil {
			t.Fatalf("unescaped control character must be rejected: %q", src)
		}
	}
	// Valid UTF-16 surrogate pair decodes cleanly.
	doc, err := parseIDEJSONCDoc([]byte(`{"emoji": "\uD83D\uDE00"}`))
	if err != nil {
		t.Fatalf("valid surrogate pair rejected: %v", err)
	}
	if v, ok := doc.decodedValue([]string{"emoji"}); !ok || v != "😀" {
		t.Fatalf("decoded emoji = %#v (ok=%v), want 😀", v, ok)
	}
	// Lone high and low surrogates are rejected.
	for _, src := range []string{`{"a": "\uD83D"}`, `{"a": "\uDE00"}`, `{"a": "\uD83D\u0041"}`} {
		if _, err := parseIDEJSONCDoc([]byte(src)); err == nil {
			t.Fatalf("lone/invalid surrogate must be rejected: %q", src)
		}
	}
}
