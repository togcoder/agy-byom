package antigravity

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"
)

// The IDE user settings file is JSONC: VS Code accepts // and /* */ comments
// and trailing commas, and users annotate their setup with them. The document
// is therefore parsed by a scanner that keeps the byte range of every value,
// so a single key can be patched in place instead of re-serializing the whole
// file (which would drop every comment and every trailing comma).
type ideJSONCKind uint8

const (
	ideJSONCObject ideJSONCKind = iota
	ideJSONCArray
	ideJSONCString
	ideJSONCNumber
	ideJSONCBool
	ideJSONCNull
)

// ideJSONCMember is one "key": value pair of an object together with the byte
// range it occupies in the source document.
type ideJSONCMember struct {
	key      string
	keyStart int // offset of the opening quote of the key
	keyEnd   int // offset just past the closing quote of the key
	value    *ideJSONCValue
	// commaAfter is the offset of the ',' that follows this member's value,
	// or -1 when the member is not followed by a comma.
	commaAfter int
}

type ideJSONCValue struct {
	kind    ideJSONCKind
	start   int // offset of the first byte of the value
	end     int // offset just past the last byte of the value
	text    string
	members []ideJSONCMember
}

// ideJSONCDoc is a parsed JSON/JSONC document that can be patched in place.
type ideJSONCDoc struct {
	src  []byte
	root *ideJSONCValue
}

// parseIDEJSONCDoc parses plain JSON or JSONC. Duplicate object keys are
// rejected: the byte range of a duplicated key is ambiguous, and guessing
// could rewrite the wrong entry.
func parseIDEJSONCDoc(src []byte) (*ideJSONCDoc, error) {
	p := &ideJSONCParser{src: src}
	if err := p.skipSpace(); err != nil {
		return nil, err
	}
	node, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	if err := p.skipSpace(); err != nil {
		return nil, err
	}
	if p.pos != len(p.src) {
		return nil, fmt.Errorf("unexpected trailing content at byte %d", p.pos)
	}
	if node.kind != ideJSONCObject {
		return nil, fmt.Errorf("settings document root must be an object")
	}
	return &ideJSONCDoc{src: src, root: node}, nil
}

type ideJSONCParser struct {
	src []byte
	pos int
}

// skipSpace advances past whitespace and comments.
func (p *ideJSONCParser) skipSpace() error {
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			p.pos++
		case c == '/' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '/':
			for p.pos < len(p.src) && p.src[p.pos] != '\n' {
				p.pos++
			}
		case c == '/' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '*':
			end := strings.Index(string(p.src[p.pos+2:]), "*/")
			if end < 0 {
				return fmt.Errorf("unterminated block comment starting at byte %d", p.pos)
			}
			p.pos += 2 + end + 2
		default:
			return nil
		}
	}
	return nil
}

func (p *ideJSONCParser) parseValue() (*ideJSONCValue, error) {
	if p.pos >= len(p.src) {
		return nil, fmt.Errorf("unexpected end of settings document")
	}
	start := p.pos
	switch c := p.src[p.pos]; {
	case c == '{':
		return p.parseObject()
	case c == '[':
		return p.parseArray()
	case c == '"':
		text, err := p.parseString()
		if err != nil {
			return nil, err
		}
		return &ideJSONCValue{kind: ideJSONCString, start: start, end: p.pos, text: text}, nil
	case c == 't' || c == 'f' || c == 'n':
		return p.parseLiteral()
	default:
		return p.parseNumber()
	}
}

func (p *ideJSONCParser) parseObject() (*ideJSONCValue, error) {
	node := &ideJSONCValue{kind: ideJSONCObject, start: p.pos}
	p.pos++ // '{'
	seen := map[string]bool{}
	for {
		if err := p.skipSpace(); err != nil {
			return nil, err
		}
		if p.pos >= len(p.src) {
			return nil, fmt.Errorf("unterminated object")
		}
		if p.src[p.pos] == '}' {
			p.pos++
			node.end = p.pos
			return node, nil
		}
		if p.src[p.pos] != '"' {
			return nil, fmt.Errorf("expected object key at byte %d", p.pos)
		}
		keyStart := p.pos
		key, err := p.parseString()
		if err != nil {
			return nil, err
		}
		if seen[key] {
			return nil, fmt.Errorf("duplicate key %q at byte %d", key, keyStart)
		}
		seen[key] = true
		keyEnd := p.pos
		if err := p.skipSpace(); err != nil {
			return nil, err
		}
		if p.pos >= len(p.src) || p.src[p.pos] != ':' {
			return nil, fmt.Errorf("expected ':' after key %q", key)
		}
		p.pos++
		if err := p.skipSpace(); err != nil {
			return nil, err
		}
		value, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		node.members = append(node.members, ideJSONCMember{
			key:        key,
			keyStart:   keyStart,
			keyEnd:     keyEnd,
			value:      value,
			commaAfter: -1,
		})
		if err := p.skipSpace(); err != nil {
			return nil, err
		}
		if p.pos < len(p.src) && p.src[p.pos] == ',' {
			node.members[len(node.members)-1].commaAfter = p.pos
			p.pos++
			continue
		}
		if p.pos < len(p.src) && p.src[p.pos] == '}' {
			p.pos++
			node.end = p.pos
			return node, nil
		}
		return nil, fmt.Errorf("expected ',' or '}' at byte %d", p.pos)
	}
}

func (p *ideJSONCParser) parseArray() (*ideJSONCValue, error) {
	node := &ideJSONCValue{kind: ideJSONCArray, start: p.pos}
	p.pos++ // '['
	for {
		if err := p.skipSpace(); err != nil {
			return nil, err
		}
		if p.pos >= len(p.src) {
			return nil, fmt.Errorf("unterminated array")
		}
		if p.src[p.pos] == ']' {
			p.pos++
			node.end = p.pos
			return node, nil
		}
		if _, err := p.parseValue(); err != nil {
			return nil, err
		}
		if err := p.skipSpace(); err != nil {
			return nil, err
		}
		if p.pos < len(p.src) && p.src[p.pos] == ',' {
			p.pos++
			continue
		}
		if p.pos < len(p.src) && p.src[p.pos] == ']' {
			p.pos++
			node.end = p.pos
			return node, nil
		}
		return nil, fmt.Errorf("expected ',' or ']' at byte %d", p.pos)
	}
}

func (p *ideJSONCParser) parseString() (string, error) {
	start := p.pos
	p.pos++ // opening quote
	var sb strings.Builder
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		switch c {
		case '"':
			p.pos++
			return sb.String(), nil
		case '\\':
			p.pos++
			if p.pos >= len(p.src) {
				return "", fmt.Errorf("unterminated escape in string")
			}
			switch p.src[p.pos] {
			case '"':
				sb.WriteByte('"')
			case '\\':
				sb.WriteByte('\\')
			case '/':
				sb.WriteByte('/')
			case 'b':
				sb.WriteByte('\b')
			case 'f':
				sb.WriteByte('\f')
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			case 'u':
				if p.pos+4 >= len(p.src) {
					return "", fmt.Errorf("truncated \\u escape")
				}
				n, err := strconv.ParseUint(string(p.src[p.pos+1:p.pos+5]), 16, 32)
				if err != nil {
					return "", fmt.Errorf("invalid \\u escape")
				}
				r := rune(n)
				if utf16.IsSurrogate(r) {
					if r >= 0xDC00 || p.pos+10 >= len(p.src) || p.src[p.pos+5] != '\\' || p.src[p.pos+6] != 'u' {
						return "", fmt.Errorf("invalid UTF-16 surrogate escape at byte %d", p.pos-1)
					}
					n2, err := strconv.ParseUint(string(p.src[p.pos+7:p.pos+11]), 16, 32)
					if err != nil {
						return "", fmt.Errorf("invalid \\u escape")
					}
					r2 := rune(n2)
					if r2 < 0xDC00 || r2 > 0xDFFF {
						return "", fmt.Errorf("invalid UTF-16 low surrogate escape at byte %d", p.pos+5)
					}
					sb.WriteRune(utf16.DecodeRune(r, r2))
					p.pos += 10
				} else {
					sb.WriteRune(r)
					p.pos += 4
				}
			default:
				return "", fmt.Errorf("invalid escape %q", string(p.src[p.pos]))
			}
			p.pos++
		default:
			if c < 0x20 {
				return "", fmt.Errorf("unescaped control character 0x%02x in string at byte %d", c, p.pos)
			}
			sb.WriteByte(c)
			p.pos++
		}
	}
	return "", fmt.Errorf("unterminated string starting at byte %d", start)
}

func (p *ideJSONCParser) parseLiteral() (*ideJSONCValue, error) {
	start := p.pos
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			p.pos++
			continue
		}
		break
	}
	lit := string(p.src[start:p.pos])
	switch lit {
	case "true", "false":
		return &ideJSONCValue{kind: ideJSONCBool, start: start, end: p.pos}, nil
	case "null":
		return &ideJSONCValue{kind: ideJSONCNull, start: start, end: p.pos}, nil
	}
	return nil, fmt.Errorf("invalid literal %q at byte %d", lit, start)
}

func (p *ideJSONCParser) parseNumber() (*ideJSONCValue, error) {
	start := p.pos
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if (c >= '0' && c <= '9') || c == '-' || c == '+' || c == '.' || c == 'e' || c == 'E' {
			p.pos++
			continue
		}
		break
	}
	lit := string(p.src[start:p.pos])
	if !ideJSONCValidNumber(lit) {
		return nil, fmt.Errorf("invalid number %q at byte %d", lit, start)
	}
	return &ideJSONCValue{kind: ideJSONCNumber, start: start, end: p.pos}, nil
}

// ideJSONCValidNumber reports whether lit is a JSON number. strconv would
// also accept "Inf" and "NaN", which are not JSON.
func ideJSONCValidNumber(lit string) bool {
	i := 0
	if i < len(lit) && lit[i] == '-' {
		i++
	}
	intStart := i
	digits := 0
	for i < len(lit) && lit[i] >= '0' && lit[i] <= '9' {
		i++
		digits++
	}
	if digits == 0 {
		return false
	}
	if lit[intStart] == '0' && digits > 1 {
		return false // no leading zeroes
	}
	if i < len(lit) && lit[i] == '.' {
		i++
		fraction := 0
		for i < len(lit) && lit[i] >= '0' && lit[i] <= '9' {
			i++
			fraction++
		}
		if fraction == 0 {
			return false
		}
	}
	if i < len(lit) && (lit[i] == 'e' || lit[i] == 'E') {
		i++
		if i < len(lit) && (lit[i] == '+' || lit[i] == '-') {
			i++
		}
		exponent := 0
		for i < len(lit) && lit[i] >= '0' && lit[i] <= '9' {
			i++
			exponent++
		}
		if exponent == 0 {
			return false
		}
	}
	return i == len(lit)
}

func ideJSONCMemberOf(node *ideJSONCValue, key string) *ideJSONCMember {
	if node == nil || node.kind != ideJSONCObject {
		return nil
	}
	for i := range node.members {
		if node.members[i].key == key {
			return &node.members[i]
		}
	}
	return nil
}

// member returns the member addressed by path. The first path element is a
// top-level key; an optional second element selects a member of the object
// stored under that key.
func (d *ideJSONCDoc) member(path []string) *ideJSONCMember {
	if len(path) == 0 {
		return nil
	}
	top := ideJSONCMemberOf(d.root, path[0])
	if top == nil {
		return nil
	}
	if len(path) == 1 {
		return top
	}
	if top.value.kind != ideJSONCObject {
		return nil
	}
	return ideJSONCMemberOf(top.value, path[1])
}

// rawValue returns the raw source text of the value at path.
func (d *ideJSONCDoc) rawValue(path []string) (string, bool) {
	m := d.member(path)
	if m == nil {
		return "", false
	}
	return string(d.src[m.value.start:m.value.end]), true
}

// decodedValue returns the decoded JSON value at path.
func (d *ideJSONCDoc) decodedValue(path []string) (any, bool) {
	raw, ok := d.rawValue(path)
	if !ok {
		return nil, false
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return nil, false
	}
	return v, true
}

// valueKind returns the kind of the value at path.
func (d *ideJSONCDoc) valueKind(path []string) (ideJSONCKind, bool) {
	m := d.member(path)
	if m == nil {
		return ideJSONCNull, false
	}
	return m.value.kind, true
}

// memberCount returns the number of members of the object stored under the
// top-level key path[0]; 0 when the key is missing or holds a scalar.
func (d *ideJSONCDoc) memberCount(path []string) int {
	if len(path) == 0 {
		return 0
	}
	m := ideJSONCMemberOf(d.root, path[0])
	if m == nil || m.value.kind != ideJSONCObject {
		return 0
	}
	return len(m.value.members)
}

// setValue writes rawJSON at path. The top-level key must already exist for
// paths with two elements; use ensureObject to create it.
func (d *ideJSONCDoc) setValue(path []string, rawJSON string) error {
	if len(path) == 0 {
		return fmt.Errorf("empty settings path")
	}
	if len(path) == 1 {
		m := ideJSONCMemberOf(d.root, path[0])
		if m == nil {
			return d.insertTopLevel(path[0], rawJSON)
		}
		return d.replaceRange(m.value.start, m.value.end, rawJSON)
	}
	top := ideJSONCMemberOf(d.root, path[0])
	if top == nil {
		return fmt.Errorf("settings key %q is missing", path[0])
	}
	if top.value.kind != ideJSONCObject {
		return fmt.Errorf("settings key %q is not an object", path[0])
	}
	m := ideJSONCMemberOf(top.value, path[1])
	if m == nil {
		return d.insertMember(top.value, path[1], rawJSON, d.keyLineIndent(top))
	}
	return d.replaceRange(m.value.start, m.value.end, rawJSON)
}

// deleteValue removes the value at path together with the comma that
// separated it from its neighbours.
func (d *ideJSONCDoc) deleteValue(path []string) error {
	if len(path) == 0 {
		return fmt.Errorf("empty settings path")
	}
	if len(path) == 1 {
		return d.deleteMember(d.root, path[0])
	}
	top := ideJSONCMemberOf(d.root, path[0])
	if top == nil || top.value.kind != ideJSONCObject {
		return nil
	}
	return d.deleteMember(top.value, path[1])
}

// ensureObject creates an empty object under the top-level key when it is
// missing, and reports whether it had to create it.
func (d *ideJSONCDoc) ensureObject(key string) (bool, error) {
	if m := ideJSONCMemberOf(d.root, key); m != nil {
		if m.value.kind != ideJSONCObject {
			return false, fmt.Errorf("settings key %q is not an object", key)
		}
		return false, nil
	}
	if err := d.insertTopLevel(key, "{}"); err != nil {
		return false, err
	}
	return true, nil
}

// bytes returns the current source of the document.
func (d *ideJSONCDoc) bytes() []byte {
	return d.src
}

// insertTopLevel adds a new top-level member to the root object.
func (d *ideJSONCDoc) insertTopLevel(key string, rawJSON string) error {
	quoted := ideJSONCQuote(key)
	base := d.lineIndent(d.root.start)
	if len(d.root.members) == 0 {
		text := "\n" + base + d.indentUnit() + quoted + ": " + rawJSON + "\n" + base
		return d.replaceRange(d.root.start+1, d.root.start+1, text)
	}
	last := d.root.members[len(d.root.members)-1]
	if last.commaAfter >= 0 {
		// The last member already carries a trailing comma: the new member
		// goes after that comma, which then separates the two.
		if d.isMultiline(d.root) {
			text := "\n" + d.memberIndent() + quoted + ": " + rawJSON
			return d.replaceRange(last.commaAfter+1, last.commaAfter+1, text)
		}
		text := " " + quoted + ": " + rawJSON
		return d.replaceRange(last.commaAfter+1, last.commaAfter+1, text)
	}
	if d.isMultiline(d.root) {
		text := ",\n" + d.memberIndent() + quoted + ": " + rawJSON
		return d.replaceRange(last.value.end, last.value.end, text)
	}
	text := ", " + quoted + ": " + rawJSON
	return d.replaceRange(last.value.end, last.value.end, text)
}

// insertMember adds a new member to an object value. baseIndent is the
// indentation of the line the containing key sits on.
func (d *ideJSONCDoc) insertMember(node *ideJSONCValue, key string, rawJSON string, baseIndent string) error {
	quoted := ideJSONCQuote(key)
	if len(node.members) == 0 {
		text := "\n" + baseIndent + d.indentUnit() + quoted + ": " + rawJSON + "\n" + baseIndent
		return d.replaceRange(node.start+1, node.start+1, text)
	}
	last := node.members[len(node.members)-1]
	if last.commaAfter >= 0 {
		// The last member already carries a trailing comma: the new member
		// goes after that comma, which then separates the two.
		if d.isMultiline(node) {
			text := "\n" + d.indentOf(node) + quoted + ": " + rawJSON
			return d.replaceRange(last.commaAfter+1, last.commaAfter+1, text)
		}
		text := " " + quoted + ": " + rawJSON
		return d.replaceRange(last.commaAfter+1, last.commaAfter+1, text)
	}
	if d.isMultiline(node) {
		text := ",\n" + d.indentOf(node) + quoted + ": " + rawJSON
		return d.replaceRange(last.value.end, last.value.end, text)
	}
	text := ", " + quoted + ": " + rawJSON
	return d.replaceRange(last.value.end, last.value.end, text)
}

// deleteMember removes a member from an object, dropping the comma that
// would otherwise be left dangling.
func (d *ideJSONCDoc) deleteMember(node *ideJSONCValue, key string) error {
	idx := -1
	for i := range node.members {
		if node.members[i].key == key {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil
	}
	m := node.members[idx]
	var edits []ideJSONCEdit
	end := m.value.end
	lineStart, ownsLine := d.ownsLine(m.keyStart)
	switch {
	case m.commaAfter >= 0:
		// The member has a trailing comma: drop the member and that comma.
		end = m.commaAfter + 1
		edits = append(edits, ideJSONCEdit{start: d.memberStart(node, m, lineStart, ownsLine), end: end})
	case idx > 0 && node.members[idx-1].commaAfter >= 0:
		// Last member: the previous comma becomes dangling, drop it too.
		prevComma := node.members[idx-1].commaAfter
		if ownsLine && end < len(d.src) && d.src[end] == '\n' {
			end++
		}
		edits = append(edits, ideJSONCEdit{start: d.memberStart(node, m, lineStart, ownsLine), end: end})
		edits = append(edits, ideJSONCEdit{start: prevComma, end: prevComma + 1})
	default:
		// Only member of the object.
		if ownsLine && end < len(d.src) && d.src[end] == '\n' {
			end++
		}
		edits = append(edits, ideJSONCEdit{start: d.memberStart(node, m, lineStart, ownsLine), end: end})
	}
	return d.applyEdits(edits)
}

// memberStart returns the offset where the text of a member begins: the
// whole line when the member owns it, and the whitespace that separated it
// from the previous member otherwise. The whitespace belongs to the member,
// so removing the member leaves the object exactly as it was.
func (d *ideJSONCDoc) memberStart(node *ideJSONCValue, m ideJSONCMember, lineStart int, ownsLine bool) int {
	if ownsLine {
		if lineStart > node.start && lineStart > 0 && d.src[lineStart-1] == '\n' {
			return lineStart - 1
		}
		return lineStart
	}
	start := m.keyStart
	for start > node.start+1 && (d.src[start-1] == ' ' || d.src[start-1] == '\t') {
		start--
	}
	return start
}

type ideJSONCEdit struct {
	start, end int
}

// applyEdits removes the given byte ranges and re-parses the result.
func (d *ideJSONCDoc) applyEdits(edits []ideJSONCEdit) error {
	sorted := append([]ideJSONCEdit(nil), edits...)
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j].start < sorted[j-1].start; j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	out := make([]byte, 0, len(d.src))
	prev := 0
	for _, e := range sorted {
		if e.start < prev || e.end > len(d.src) || e.start > e.end {
			return fmt.Errorf("invalid byte range %d-%d", e.start, e.end)
		}
		out = append(out, d.src[prev:e.start]...)
		prev = e.end
	}
	out = append(out, d.src[prev:]...)
	next, err := parseIDEJSONCDoc(out)
	if err != nil {
		return fmt.Errorf("edited settings document is invalid: %w", err)
	}
	d.src = out
	d.root = next.root
	return nil
}

// replaceRange rewrites a byte range of the document and re-parses it.
func (d *ideJSONCDoc) replaceRange(start, end int, text string) error {
	if start < 0 || end < start || end > len(d.src) {
		return fmt.Errorf("invalid byte range %d-%d", start, end)
	}
	out := make([]byte, 0, len(d.src)-(end-start)+len(text))
	out = append(out, d.src[:start]...)
	out = append(out, text...)
	out = append(out, d.src[end:]...)
	next, err := parseIDEJSONCDoc(out)
	if err != nil {
		return fmt.Errorf("edited settings document is invalid: %w", err)
	}
	d.src = out
	d.root = next.root
	return nil
}

// isMultiline reports whether the value spans more than one line.
func (d *ideJSONCDoc) isMultiline(node *ideJSONCValue) bool {
	return strings.Contains(string(d.src[node.start:node.end]), "\n")
}

// indentOf returns the indentation used by the members of an object.
func (d *ideJSONCDoc) indentOf(node *ideJSONCValue) string {
	if len(node.members) > 0 {
		last := node.members[len(node.members)-1]
		if line, ok := d.ownsLine(last.keyStart); ok {
			return string(d.src[line:last.keyStart])
		}
	}
	return d.lineIndent(node.start) + d.indentUnit()
}

// memberIndent returns the indentation used by the members of the root.
func (d *ideJSONCDoc) memberIndent() string {
	return d.indentOf(d.root)
}

// keyLineIndent returns the indentation of the line the given key sits on.
func (d *ideJSONCDoc) keyLineIndent(m *ideJSONCMember) string {
	if line, ok := d.ownsLine(m.keyStart); ok {
		return string(d.src[line:m.keyStart])
	}
	return d.lineIndent(m.keyStart)
}

// ownsLine reports whether the byte at off is the first non-space character
// of its line, and returns the offset of that line's start.
func (d *ideJSONCDoc) ownsLine(off int) (int, bool) {
	lineStart := 0
	for i := off - 1; i >= 0; i-- {
		if d.src[i] == '\n' {
			lineStart = i + 1
			break
		}
	}
	for i := lineStart; i < off; i++ {
		if d.src[i] != ' ' && d.src[i] != '\t' {
			return lineStart, false
		}
	}
	return lineStart, true
}

// lineIndent returns the leading whitespace of the line containing off.
func (d *ideJSONCDoc) lineIndent(off int) string {
	lineStart := 0
	for i := off - 1; i >= 0; i-- {
		if d.src[i] == '\n' {
			lineStart = i + 1
			break
		}
	}
	i := lineStart
	for i < len(d.src) && (d.src[i] == ' ' || d.src[i] == '\t') {
		i++
	}
	return string(d.src[lineStart:i])
}

// indentUnit guesses the indentation unit of the document from the smallest
// non-zero indentation it contains.
func (d *ideJSONCDoc) indentUnit() string {
	best := ""
	bestWidth := 0
	for _, line := range strings.Split(string(d.src), "\n") {
		trimmed := strings.TrimLeft(line, " \t")
		if trimmed == "" || trimmed == line {
			continue
		}
		indent := line[:len(line)-len(trimmed)]
		width := 0
		for _, r := range indent {
			if r == '\t' {
				width += 4
				continue
			}
			width++
		}
		if width > 0 && (bestWidth == 0 || width < bestWidth) {
			bestWidth = width
			best = indent
		}
	}
	if best == "" {
		return "  "
	}
	return best
}

func ideJSONCQuote(key string) string {
	b, err := json.Marshal(key)
	if err != nil {
		return fmt.Sprintf("%q", key)
	}
	return string(b)
}
