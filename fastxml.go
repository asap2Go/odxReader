package odxReader

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// The files of a vehicle are many megabytes of XML, nearly all of it
// of one plain shape: elements, attributes, text. fastParse reads
// that shape several times as fast as the XML decoder of the standard
// library. It reads nothing else: at the first thing that is unusual or
// wrong it gives up, and the file is read by the decoder of the
// standard library (slowParse), which also words the errors. So a file
// is read the same way by both, or by the slow one alone; a fuzz target
// compares the two.

// fastParser holds what fastParse keeps while it reads.
type fastParser struct {
	data []byte
	pos  int
	// names and short texts are kept once however often they occur
	strings map[string]string
	// memory for elements, lists of children and attributes, taken in
	// large pieces
	elements []Element
	children []*Element
	attrs    []Attr
	// the elements that are open, with the name each was opened under
	// and the place in closed where its children start
	open []openElement
	// the children of the open elements that are complete
	closed []*Element
	// the prefixes that stand for the namespace of xsi:type, with the
	// depth of the element that declares each
	bindings []binding
	scratch  []byte
}

type openElement struct {
	e        *Element
	raw      []byte // the name as the start tag writes it
	children int
}

type binding struct {
	depth    int
	prefix   string
	instance bool
}

// intern returns a text as a string, the same string for the same text.
func (p *fastParser) intern(b []byte) string {
	if s, ok := p.strings[string(b)]; ok { // no memory is taken for this lookup
		return s
	}
	s := string(b)
	p.strings[s] = s
	return s
}

// maxInterned is the length up to which texts are kept once: names,
// numbers, the words of enumerations. Longer texts rarely repeat.
const maxInterned = 32

func (p *fastParser) text(b []byte) string {
	if len(b) <= maxInterned {
		return p.intern(b)
	}
	return string(b)
}

func (p *fastParser) newElement() *Element {
	if len(p.elements) == 0 {
		p.elements = make([]Element, 1024)
	}
	e := &p.elements[0]
	p.elements = p.elements[1:]
	return e
}

// isSpace reports whether a byte is white space of XML.
func isSpace(b byte) bool { return b == ' ' || b == '\n' || b == '\t' || b == '\r' }

// nameEnd returns the end of the name that starts at i: letters,
// digits, and the signs _ - . of ASCII, with at most one colon that is
// neither first nor last. It returns i if there is no such name.
func nameEnd(data []byte, i int) (end, colon int) {
	colon = -1
	j := i
	for ; j < len(data); j++ {
		c := data[j]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '_':
		case (c >= '0' && c <= '9' || c == '-' || c == '.') && j > i && j-1 != colon:
		case c == ':' && colon < 0 && j > i:
			colon = j
		default:
			if j-1 == colon && colon >= 0 {
				return i, -1
			}
			return j, colon
		}
	}
	return i, -1 // a name at the very end of the data is no element
}

// plain reports whether the data is something fastParse may read at
// all: valid UTF-8 without the characters XML does not allow.
func plain(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	for i, c := range data {
		switch {
		case c < 0x20 && c != '\n' && c != '\t' && c != '\r':
			return false
		case c == 0xEF && i+2 < len(data) && data[i+1] == 0xBF && data[i+2] >= 0xBE: // U+FFFE, U+FFFF
			return false
		}
	}
	return true
}

// unescape turns the raw bytes of a text or of an attribute value into
// what they stand for: the five entities of XML and characters given
// by their numbers are replaced, and every line end becomes one line
// feed. ok is false for anything else that starts with &.
func (p *fastParser) unescape(raw []byte) (out []byte, ok bool) {
	if bytes.IndexByte(raw, '&') < 0 && bytes.IndexByte(raw, '\r') < 0 {
		return raw, true
	}
	out = p.scratch[:0]
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; c {
		case '\r':
			out = append(out, '\n')
			if i+1 < len(raw) && raw[i+1] == '\n' {
				i++
			}
		case '&':
			end := bytes.IndexByte(raw[i:min(len(raw), i+12)], ';')
			if end < 2 {
				return nil, false
			}
			name := raw[i+1 : i+end]
			switch string(name) {
			case "lt":
				out = append(out, '<')
			case "gt":
				out = append(out, '>')
			case "amp":
				out = append(out, '&')
			case "apos":
				out = append(out, '\'')
			case "quot":
				out = append(out, '"')
			default:
				r, ok := charRef(name)
				if !ok {
					return nil, false
				}
				out = utf8.AppendRune(out, r)
			}
			i += end
		default:
			out = append(out, c)
		}
	}
	p.scratch = out
	return out, true
}

// charRef reads a character given by its number: #65 or #x41. Only
// characters that XML allows in a text are read.
func charRef(name []byte) (rune, bool) {
	if len(name) < 2 || name[0] != '#' {
		return 0, false
	}
	digits, base := name[1:], rune(10)
	if digits[0] == 'x' {
		digits, base = digits[1:], 16
	}
	if len(digits) == 0 || len(digits) > 7 {
		return 0, false
	}
	var r rune
	for _, c := range digits {
		var d rune
		switch {
		case c >= '0' && c <= '9':
			d = rune(c - '0')
		case base == 16 && c >= 'a' && c <= 'f':
			d = rune(c-'a') + 10
		case base == 16 && c >= 'A' && c <= 'F':
			d = rune(c-'A') + 10
		default:
			return 0, false
		}
		r = r*base + d
	}
	if r == '\t' || r == '\n' || r == '\r' || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || (r >= 0x10000 && r <= 0x10FFFF) {
		return r, true
	}
	return 0, false
}

// declaration reads the XML declaration at the start of the data and
// returns where it ends. ok is false if it says something fastParse
// does not read: another version, an encoding that is not known. high
// says that the data is in a coding of one byte for a character: its
// table for the bytes 0x80 to 0x9F, which is latin1 for ISO 8859-1.
// Data without a declaration is fine.
func declaration(data []byte) (end int, high *[32]rune, ok bool) {
	if !bytes.HasPrefix(data, []byte("<?xml")) {
		return 0, nil, true
	}
	if len(data) < 6 || !isSpace(data[5]) {
		return 0, nil, false
	}
	stop := bytes.Index(data, []byte("?>"))
	if stop < 0 {
		return 0, nil, false
	}
	content := string(data[5:stop])
	if version := pseudoAttr("version", content); version != "" && version != "1.0" {
		return 0, nil, false
	}
	// the same names as charsetReader knows
	switch strings.ToLower(strings.TrimSpace(pseudoAttr("encoding", content))) {
	case "", "utf-8", "utf8", "us-ascii", "ascii", "utf-16", "utf-16le", "utf-16be": // UTF-16 was converted by its byte order mark
		return stop + 2, nil, true
	case "iso-8859-1", "iso8859-1", "latin1", "latin-1":
		return stop + 2, &latin1, true
	case "windows-1252", "cp1252":
		return stop + 2, &windows1252, true
	}
	return 0, nil, false
}

// latin1 are the characters of the bytes 0x80 to 0x9F in ISO 8859-1:
// the control characters of the same numbers.
var latin1 = func() (t [32]rune) {
	for i := range t {
		t[i] = rune(0x80 + i)
	}
	return t
}()

// singleByte turns data in a coding of one byte for a character into
// UTF-8. Data without a byte above 0x7F is returned as it is.
func singleByte(data []byte, high *[32]rune) []byte {
	first := -1
	for i, b := range data {
		if b >= 0x80 {
			first = i
			break
		}
	}
	if first < 0 {
		return data
	}
	out := make([]byte, first, len(data)+len(data)/8+16)
	copy(out, data)
	for _, b := range data[first:] {
		switch {
		case b < 0x80:
			out = append(out, b)
		case b <= 0x9F:
			out = utf8.AppendRune(out, high[b-0x80])
		default:
			out = append(out, 0xC0|b>>6, 0x80|b&0x3F)
		}
	}
	return out
}

// pseudoAttr finds name="value" in the content of an XML declaration
// the way the decoder of the standard library does: the first place
// where the name with = is followed by a quote, and the text up to the
// next quote of that kind.
func pseudoAttr(name, s string) string {
	name += "="
	i := 0
	var quote byte
	for i < len(s) {
		k := strings.Index(s[i:], name)
		if k < 0 || len(name)+k >= len(s[i:]) {
			return ""
		}
		c := s[i+k+len(name)]
		i += k + len(name) + 1
		if c == '\'' || c == '"' {
			quote = c
			break
		}
	}
	if quote == 0 {
		return ""
	}
	j := strings.IndexByte(s[i:], quote)
	if j < 0 {
		return ""
	}
	return s[i : i+j]
}

// fastParse reads a document into a tree of elements. ok is false if
// the document is not of the plain shape it reads, see above.
func fastParse(data []byte) (root *Element, ok bool) {
	start, high, ok := declaration(data)
	if !ok {
		return nil, false
	}
	if high != nil {
		data = singleByte(data, high) // the declaration is ASCII and keeps its length
	}
	if !plain(data) {
		return nil, false
	}
	p := &fastParser{data: data, pos: start, strings: make(map[string]string, 512)}
	for p.pos < len(data) {
		if data[p.pos] != '<' {
			if !p.charData() {
				return nil, false
			}
			continue
		}
		if p.pos+1 >= len(data) {
			return nil, false
		}
		switch data[p.pos+1] {
		case '/':
			if !p.endTag() {
				return nil, false
			}
		case '!':
			if !p.comment() && !p.cdata() {
				return nil, false
			}
		case '?':
			return nil, false
		default:
			if !p.startTag(&root) {
				return nil, false
			}
		}
	}
	if root == nil || len(p.open) != 0 {
		return nil, false
	}
	return root, true
}

// addText gives the open element a piece of text.
func (p *fastParser) addText(raw []byte, escaped bool) bool {
	decoded := raw
	if escaped {
		var ok bool
		if decoded, ok = p.unescape(raw); !ok {
			return false
		}
	} else if bytes.IndexByte(raw, '\r') >= 0 {
		decoded = bytes.ReplaceAll(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")), []byte("\r"), []byte("\n"))
	}
	decoded = bytes.TrimSpace(decoded)
	if len(decoded) == 0 {
		return true
	}
	if len(p.open) == 0 {
		return false // text outside the root
	}
	cur := p.open[len(p.open)-1].e
	if cur.Text != "" {
		cur.Text += " " + string(decoded)
	} else {
		cur.Text = p.text(decoded)
	}
	return true
}

// charData reads the text up to the next tag.
func (p *fastParser) charData() bool {
	data := p.data
	// most text is the white space between two tags
	i := p.pos
	for i < len(data) && isSpace(data[i]) {
		i++
	}
	if i < len(data) && data[i] == '<' {
		p.pos = i
		return true
	}
	end := bytes.IndexByte(data[i:], '<')
	if end < 0 {
		end = len(data)
	} else {
		end += i
	}
	raw := data[p.pos:end]
	if bytes.Contains(raw, []byte("]]>")) {
		return false
	}
	p.pos = end
	return p.addText(raw, true)
}

// comment skips <!-- ... -->.
func (p *fastParser) comment() bool {
	data := p.data
	if !bytes.HasPrefix(data[p.pos:], []byte("<!--")) {
		return false
	}
	end := bytes.Index(data[p.pos+4:], []byte("--"))
	if end < 0 || p.pos+4+end+2 >= len(data) || data[p.pos+4+end+2] != '>' {
		return false // no end, or -- inside the comment
	}
	p.pos += 4 + end + 3
	return true
}

// cdata reads <![CDATA[ ... ]]> as a piece of text.
func (p *fastParser) cdata() bool {
	data := p.data
	if !bytes.HasPrefix(data[p.pos:], []byte("<![CDATA[")) {
		return false
	}
	end := bytes.Index(data[p.pos+9:], []byte("]]>"))
	if end < 0 {
		return false
	}
	raw := data[p.pos+9 : p.pos+9+end]
	p.pos += 9 + end + 3
	return p.addText(raw, false)
}

// startTag reads <NAME attr="value" ...> or <NAME ... />.
func (p *fastParser) startTag(root **Element) bool {
	data := p.data
	nameStart := p.pos + 1
	end, _ := nameEnd(data, nameStart)
	if end == nameStart {
		return false
	}
	if len(p.open) >= maxDepth || (len(p.open) == 0 && *root != nil) {
		return false // too deep, or a second root
	}
	e := p.newElement()
	raw := data[nameStart:end]
	e.Name = p.intern(raw[bytes.IndexByte(raw, ':')+1:]) // without its prefix
	if len(p.open) > 0 {
		e.parent = p.open[len(p.open)-1].e
	}
	depth := len(p.open) + 1
	i := end
	first := len(p.attrs)
	count := 0
	for {
		spaces := 0
		for i < len(data) && isSpace(data[i]) {
			i++
			spaces++
		}
		if i >= len(data) {
			return false
		}
		if data[i] == '>' || data[i] == '/' {
			break
		}
		if spaces == 0 {
			return false
		}
		attrEnd, attrColon := nameEnd(data, i)
		if attrEnd == i || attrEnd+1 >= len(data) || data[attrEnd] != '=' {
			return false
		}
		quote := data[attrEnd+1]
		if quote != '"' && quote != '\'' {
			return false
		}
		valueEnd := bytes.IndexByte(data[attrEnd+2:], quote)
		if valueEnd < 0 {
			return false
		}
		rawValue := data[attrEnd+2 : attrEnd+2+valueEnd]
		if bytes.IndexByte(rawValue, '<') >= 0 {
			return false
		}
		value, ok := p.unescape(rawValue)
		if !ok {
			return false
		}
		// the name is settled when all attributes are read, because one of
		// them may declare the prefix of another
		name := data[i:attrEnd] // with its prefix, for now
		if len(p.attrs) == cap(p.attrs) {
			// a new piece of memory; the attributes of this element move into it
			grown := make([]Attr, count, 4096+count)
			copy(grown, p.attrs[first:])
			p.attrs, first = grown, 0
		}
		p.attrs = append(p.attrs, Attr{Name: p.intern(name), Value: p.text(value)})
		count++
		if attrColon >= 0 && string(data[i:attrColon]) == "xmlns" {
			p.bindings = append(p.bindings, binding{depth: depth, prefix: p.intern(data[attrColon+1 : attrEnd]), instance: string(value) == instanceNamespace})
		}
		i = attrEnd + 2 + valueEnd + 1
	}
	if count > 0 {
		e.Attrs = p.attrs[first : first+count : first+count]
		for k := range e.Attrs {
			name := e.Attrs[k].Name
			c := strings.IndexByte(name, ':')
			if c < 0 {
				continue
			}
			prefix, local := name[:c], name[c+1:]
			switch {
			case prefix == "xmlns":
				// stays xmlns:local
			case p.isInstance(prefix):
				e.Attrs[k].Name = p.intern(append(append(p.scratch[:0], "xsi:"...), local...))
			default:
				e.Attrs[k].Name = local
			}
		}
	}
	selfClosing := data[i] == '/'
	if selfClosing {
		if i+1 >= len(data) || data[i+1] != '>' {
			return false
		}
		i++
	}
	p.pos = i + 1
	if *root == nil {
		*root = e
	}
	if selfClosing {
		p.dropBindings(depth)
		if len(p.open) > 0 {
			p.closed = append(p.closed, e)
		}
		return true
	}
	p.open = append(p.open, openElement{e: e, raw: raw, children: len(p.closed)})
	return true
}

// isInstance reports whether a prefix stands for the namespace of
// xsi:type where the parser is.
func (p *fastParser) isInstance(prefix string) bool {
	for k := len(p.bindings) - 1; k >= 0; k-- {
		if p.bindings[k].prefix == prefix {
			return p.bindings[k].instance
		}
	}
	return false
}

// dropBindings forgets the prefixes an element declared.
func (p *fastParser) dropBindings(depth int) {
	for len(p.bindings) > 0 && p.bindings[len(p.bindings)-1].depth >= depth {
		p.bindings = p.bindings[:len(p.bindings)-1]
	}
}

// endTag reads </NAME> and gives the element its children.
func (p *fastParser) endTag() bool {
	data := p.data
	if len(p.open) == 0 {
		return false
	}
	top := p.open[len(p.open)-1]
	i := p.pos + 2
	if !bytes.HasPrefix(data[i:], top.raw) {
		return false
	}
	i += len(top.raw)
	for i < len(data) && isSpace(data[i]) {
		i++
	}
	if i >= len(data) || data[i] != '>' {
		return false
	}
	p.pos = i + 1
	if n := len(p.closed) - top.children; n > 0 {
		if len(p.children) < n {
			p.children = make([]*Element, max(4096, n))
		}
		top.e.Children = p.children[:n:n]
		p.children = p.children[n:]
		copy(top.e.Children, p.closed[top.children:])
		p.closed = p.closed[:top.children]
	}
	p.dropBindings(len(p.open))
	p.open = p.open[:len(p.open)-1]
	if len(p.open) > 0 {
		p.closed = append(p.closed, top.e)
	}
	return true
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
