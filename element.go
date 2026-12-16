package odxReader

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
)

// Element is one element of an ODX file with everything it holds. The
// files are kept as a tree of elements, so that nothing a file says is
// lost; the types of this package (Layer, DiagComm, Param ...) are views
// of that tree.
type Element struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	// Name is the name of the element, for example DIAG-SERVICE.
	Name string
	// Attrs are the attributes in the order of the file. An attribute of
	// the namespace for schema instances has the prefix xsi (xsi:type).
	Attrs []Attr
	// Text is the text directly inside the element, without the white
	// space around it. Pieces of text between child elements are joined
	// by one space.
	Text string
	// Children are the elements inside the element, in the order of the
	// file.
	Children []*Element

	parent *Element
}

// Attr is an attribute of an element.
type Attr struct {
	Name, Value string
}

// Parent returns the element that holds e, nil for the root of a file.
// It may be called on nil, as Attr and Child may.
func (e *Element) Parent() *Element {
	if e == nil {
		return nil
	}
	return e.parent
}

// Attr returns the value of an attribute, "" if e does not have it.
func (e *Element) Attr(name string) string {
	if e == nil {
		return ""
	}
	for i := range e.Attrs {
		if e.Attrs[i].Name == name {
			return e.Attrs[i].Value
		}
	}
	return ""
}

// Child returns the first child element of that name, nil if there is
// none. It may be called on nil, so that a path can be walked in one
// expression: e.Child("PARAMS").Child("PARAM").
func (e *Element) Child(name string) *Element {
	if e == nil {
		return nil
	}
	for _, c := range e.Children {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// All returns the child elements of that name.
func (e *Element) All(name string) []*Element {
	if e == nil {
		return nil
	}
	var out []*Element
	for _, c := range e.Children {
		if c.Name == name {
			out = append(out, c)
		}
	}
	return out
}

// Value returns the text of the first child element of that name, ""
// if there is none.
func (e *Element) Value(name string) string {
	if c := e.Child(name); c != nil {
		return c.Text
	}
	return ""
}

// Type returns the type the element declares for itself (the attribute
// xsi:type), for example CODED-CONST for a PARAM.
func (e *Element) Type() string { return e.Attr("xsi:type") }

// ShortName returns the SHORT-NAME of the element, "" if it has none.
func (e *Element) ShortName() string { return e.Value("SHORT-NAME") }

// PlainText returns the text of the element and of everything inside
// it, the pieces joined by spaces. A DESC holds its text in paragraphs.
func (e *Element) PlainText() string {
	if e == nil {
		return ""
	}
	var parts []string
	var walk func(*Element)
	walk = func(x *Element) {
		if x.Text != "" {
			parts = append(parts, x.Text)
		}
		for _, c := range x.Children {
			walk(c)
		}
	}
	walk(e)
	return strings.Join(parts, " ")
}

// walk calls f for e and every element below it, parents first.
func (e *Element) walk(f func(*Element)) {
	f(e)
	for _, c := range e.Children {
		c.walk(f)
	}
}

// root returns the root of the file e is part of.
func (e *Element) root() *Element {
	for e.parent != nil {
		e = e.parent
	}
	return e
}

// path names an element for a message: the names of the elements above
// it that have a SHORT-NAME, and its own.
func (e *Element) path() string {
	var parts []string
	for x := e; x != nil; x = x.parent {
		if name := x.ShortName(); name != "" {
			parts = append(parts, x.Name+" "+name)
		} else if x == e {
			parts = append(parts, x.Name)
		}
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, " / ")
}

// instanceNamespace is the namespace of the attribute xsi:type.
const instanceNamespace = "http://www.w3.org/2001/XMLSchema-instance"

// maxDepth limits how deep elements may be nested. The schema of ODX
// nests less than 40 levels; a deeper file is not ODX, and walking it
// would use the stack of the program.
const maxDepth = 256

// parseElements reads an XML document into a tree of elements.
func parseElements(data []byte) (*Element, error) {
	data, err := toUTF8(data)
	if err != nil {
		return nil, err
	}
	if root, ok := fastParse(data); ok {
		return root, nil
	}
	return slowParse(data)
}

// slowParse reads a document with the XML decoder of the standard
// library: every document that fastParse does not read, and with it
// every document that is refused.
func slowParse(data []byte) (*Element, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.CharsetReader = charsetReader
	var root, cur *Element
	depth := 0
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth++; depth > maxDepth {
				return nil, fmt.Errorf("elements are nested deeper than %d levels", maxDepth)
			}
			e := &Element{Name: t.Name.Local, parent: cur}
			if len(t.Attr) > 0 {
				e.Attrs = make([]Attr, 0, len(t.Attr))
				for _, a := range t.Attr {
					name := a.Name.Local
					switch a.Name.Space {
					case instanceNamespace:
						name = "xsi:" + name
					case "xmlns":
						name = "xmlns:" + name
					}
					e.Attrs = append(e.Attrs, Attr{name, a.Value})
				}
			}
			switch {
			case cur != nil:
				cur.Children = append(cur.Children, e)
			case root != nil:
				return nil, errors.New("more than one root element")
			default:
				root = e
			}
			cur = e
		case xml.EndElement:
			depth--
			cur = cur.parent
		case xml.CharData:
			if text := bytes.TrimSpace(t); len(text) > 0 && cur != nil {
				if cur.Text != "" {
					cur.Text += " "
				}
				cur.Text += string(text)
			}
		}
	}
	if root == nil {
		return nil, errors.New("no element in the file")
	}
	return root, nil
}

// toUTF8 turns a document that begins with a byte order mark of UTF-16
// into UTF-8 and removes the mark of UTF-8. The XML declaration of such
// a document still names UTF-16, which charsetReader passes through.
func toUTF8(data []byte) ([]byte, error) {
	switch {
	case bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}):
		return data[3:], nil
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}), bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		big := data[0] == 0xFE
		data = data[2:]
		if len(data)%2 != 0 {
			return nil, errors.New("a UTF-16 file with an odd number of bytes")
		}
		units := make([]uint16, len(data)/2)
		for i := range units {
			if big {
				units[i] = uint16(data[2*i])<<8 | uint16(data[2*i+1])
			} else {
				units[i] = uint16(data[2*i+1])<<8 | uint16(data[2*i])
			}
		}
		return []byte(string(utf16.Decode(units))), nil
	}
	return data, nil
}

// windows1252 are the characters of the bytes 0x80 to 0x9F in Windows
// code page 1252; everywhere else it is ISO 8859-1.
var windows1252 = [32]rune{
	0x20AC, 0x81, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021, 0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0x8D, 0x017D, 0x8F,
	0x90, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014, 0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0x9D, 0x017E, 0x0178,
}

// charsetReader reads the encodings other than UTF-8 that an XML
// declaration may name.
func charsetReader(label string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "utf-8", "utf8", "us-ascii", "ascii", "utf-16", "utf-16le", "utf-16be":
		// UTF-16 was converted by its byte order mark before decoding
		return input, nil
	case "iso-8859-1", "iso8859-1", "latin1", "latin-1":
		return &singleByteReader{in: input}, nil
	case "windows-1252", "cp1252":
		return &singleByteReader{in: input, high: &windows1252}, nil
	}
	return nil, fmt.Errorf("the encoding %q is not supported", label)
}

// singleByteReader turns ISO 8859-1 or Windows-1252 into UTF-8.
type singleByteReader struct {
	in   io.Reader
	high *[32]rune // the characters of 0x80 to 0x9F, nil for ISO 8859-1
	out  []byte    // converted and not yet read
	buf  [1024]byte
}

func (r *singleByteReader) Read(p []byte) (int, error) {
	for len(r.out) == 0 {
		n, err := r.in.Read(r.buf[:])
		for _, b := range r.buf[:n] {
			c := rune(b)
			if r.high != nil && b >= 0x80 && b <= 0x9F {
				c = r.high[b-0x80]
			}
			r.out = append(r.out, string(c)...)
		}
		if err != nil && len(r.out) == 0 {
			return 0, err
		}
	}
	n := copy(p, r.out)
	r.out = r.out[n:]
	return n, nil
}
