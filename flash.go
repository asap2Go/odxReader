package odxReader

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ECUMem is the description of what can be programmed into an ECU, or
// read out of it (ECU-MEM in a file of the category FLASH): sessions,
// the data blocks they are made of, and the flash data.
type ECUMem struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	ShortName string
	LongName  string
	Element   *Element
	File      *File
	db        *Database
}

// ECUMems returns the ECU-MEM objects of all flash files of the
// database, in the order of the files.
func (db *Database) ECUMems() []*ECUMem {
	var out []*ECUMem
	for _, f := range db.Files {
		if f.Category.Name != "FLASH" {
			continue
		}
		for _, e := range f.Category.Child("ECU-MEMS").All("ECU-MEM") {
			out = append(out, db.ecuMem(e))
		}
	}
	return out
}

// ECUMem returns the ECU-MEM of that SHORT-NAME, nil if there is none.
func (db *Database) ECUMem(shortName string) *ECUMem {
	for _, m := range db.ECUMems() {
		if m.ShortName == shortName {
			return m
		}
	}
	return nil
}

func (db *Database) ecuMem(e *Element) *ECUMem {
	return &ECUMem{ShortName: e.ShortName(), LongName: e.Value("LONG-NAME"), Element: e, File: db.FileOf(e), db: db}
}

// Sessions returns the sessions of the ECU-MEM. A session is what a
// user chooses to program: a list of data blocks.
func (m *ECUMem) Sessions() []*Session {
	var out []*Session
	for _, e := range m.Element.Child("MEM").Child("SESSIONS").All("SESSION") {
		out = append(out, &Session{ShortName: e.ShortName(), LongName: e.Value("LONG-NAME"), Element: e, db: m.db})
	}
	return out
}

// Session returns the session of that SHORT-NAME, nil if there is
// none.
func (m *ECUMem) Session(shortName string) *Session {
	for _, s := range m.Sessions() {
		if s.ShortName == shortName {
			return s
		}
	}
	return nil
}

// DataBlocks returns all data blocks of the ECU-MEM, in the order of
// the file.
func (m *ECUMem) DataBlocks() []*DataBlock {
	var out []*DataBlock
	for _, e := range m.Element.Child("MEM").Child("DATABLOCKS").All("DATABLOCK") {
		out = append(out, m.db.dataBlock(e))
	}
	return out
}

// DataBlock returns the data block of that SHORT-NAME, nil if there is
// none.
func (m *ECUMem) DataBlock(shortName string) *DataBlock {
	for _, b := range m.DataBlocks() {
		if b.ShortName == shortName {
			return b
		}
	}
	return nil
}

// PhysSegment is a part of the physical memory of the ECU
// (PHYS-SEGMENT).
type PhysSegment struct {
	ShortName string
	Start     uint64
	End       uint64 // the last address of the segment
	BlockSize uint64 // 0 if the file gives none
	FillByte  []byte // what fills the gaps between the data, nil if the file gives none
	Element   *Element
}

// PhysSegments returns the layout of the physical memory, if the file
// describes it.
func (m *ECUMem) PhysSegments() ([]PhysSegment, error) {
	var out []PhysSegment
	for _, e := range m.Element.Child("PHYS-MEM").Child("PHYS-SEGMENTS").All("PHYS-SEGMENT") {
		start, end, err := addressRange(e, "START-ADDRESS", "END-ADDRESS", "SIZE")
		if err != nil {
			return nil, fmt.Errorf("PHYS-SEGMENT %s: %w", e.ShortName(), err)
		}
		fill, err := hexBytes(e.Child("FILLBYTE"))
		if err != nil {
			return nil, fmt.Errorf("PHYS-SEGMENT %s: FILLBYTE: %w", e.ShortName(), err)
		}
		blockSize, _ := size(e.Child("BLOCK-SIZE"))
		out = append(out, PhysSegment{ShortName: e.ShortName(), Start: start, End: end, BlockSize: blockSize, FillByte: fill, Element: e})
	}
	return out, nil
}

// Session is a unit that can be programmed: data blocks in the order
// in which they are programmed, and what is checked before and after.
type Session struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	ShortName string
	LongName  string
	Element   *Element
	db        *Database
}

// DataBlocks returns the data blocks of the session in the order in
// which they are programmed. A link that leads to no data block is
// left out (the warnings of the database name it).
func (s *Session) DataBlocks() []*DataBlock {
	var out []*DataBlock
	for _, ref := range s.Element.Child("DATABLOCK-REFS").All("DATABLOCK-REF") {
		if target := s.db.Target(ref); target != nil && target.Name == "DATABLOCK" {
			out = append(out, s.db.dataBlock(target))
		}
	}
	return out
}

// ExpectedIdents returns what the ECU has to be for the session to fit
// it. Every one of them has to match, with one of its values.
func (s *Session) ExpectedIdents() []Ident {
	var out []Ident
	for _, e := range s.Element.Child("EXPECTED-IDENTS").All("EXPECTED-IDENT") {
		out = append(out, ident(e, e.Child("IDENT-VALUES").All("IDENT-VALUE")))
	}
	return out
}

// Checksums returns the checksums a flash job can calculate over
// what was programmed.
func (s *Session) Checksums() ([]Checksum, error) {
	var out []Checksum
	for _, e := range s.Element.Child("CHECKSUMS").All("CHECKSUM") {
		start, end, err := addressRange(e, "SOURCE-START-ADDRESS", "SOURCE-END-ADDRESS", "UNCOMPRESSED-SIZE")
		if err != nil {
			return nil, fmt.Errorf("CHECKSUM %s: %w", e.ShortName(), err)
		}
		fill, err := hexBytes(e.Child("FILLBYTE"))
		if err != nil {
			return nil, fmt.Errorf("CHECKSUM %s: FILLBYTE: %w", e.ShortName(), err)
		}
		out = append(out, Checksum{ShortName: e.ShortName(), Algorithm: e.Value("CHECKSUM-ALG"), Start: start, End: end,
			FillByte: fill, Result: typedValue(e.Child("CHECKSUM-RESULT")), Element: e})
	}
	return out, nil
}

// Securities returns what a flash job needs to check that the data of
// the session is intact and authentic.
func (s *Session) Securities() []Security { return securities(s.Element) }

// Checksum is a checksum over a range of addresses (CHECKSUM). The
// library does not calculate it: the algorithm is a name that only the
// flash job knows.
type Checksum struct {
	ShortName string
	Algorithm string
	Start     uint64
	End       uint64 // the last address that is part of the checksum
	FillByte  []byte // what stands for the gaps between segments, nil if the file gives none
	Result    TypedValue
	Element   *Element
}

// Security is what a flash job needs to check a session or a data
// block (SECURITY). Every part may be missing.
type Security struct {
	Method      TypedValue
	Signature   TypedValue
	Checksum    TypedValue
	ValidityFor TypedValue
	Element     *Element
}

func securities(holder *Element) []Security {
	var out []Security
	for _, e := range holder.Child("SECURITYS").All("SECURITY") {
		out = append(out, Security{Method: typedValue(e.Child("SECURITY-METHOD")), Signature: typedValue(e.Child("FW-SIGNATURE")),
			Checksum: typedValue(e.Child("FW-CHECKSUM")), ValidityFor: typedValue(e.Child("VALIDITY-FOR")), Element: e})
	}
	return out
}

// TypedValue is a value with the data type the file gives it: a number
// (A_UINT32), bytes written as hexadecimal digits (A_BYTEFIELD) or a
// text (A_ASCIISTRING). It is kept as it is written: the data type says
// how a flash job reads it.
type TypedValue struct {
	// Type is the attribute TYPE of the element, as the file writes it.
	Type DataType
	Text string
}

func typedValue(e *Element) TypedValue {
	if e == nil {
		return TypedValue{}
	}
	return TypedValue{Type: DataType(e.Attr("TYPE")), Text: e.Text}
}

// Ident is an identification an ECU is asked for, with the values it
// may or shall have: what a session expects of the ECU (EXPECTED-IDENT)
// or what a data block or a session is itself (OWN-IDENT). Its
// SHORT-NAME leads to the service that reads it (IdentDesc).
type Ident struct {
	ShortName string
	LongName  string
	Values    []TypedValue
	Element   *Element
}

func ident(e *Element, values []*Element) Ident {
	out := Ident{ShortName: e.ShortName(), LongName: e.Value("LONG-NAME"), Element: e}
	for _, v := range values {
		out.Values = append(out.Values, typedValue(v))
	}
	return out
}

// MemConnector connects an ECU-MEM with the diagnostic layers it is
// for (ECU-MEM-CONNECTOR): which sessions there are to choose from,
// and which services read the identification of the ECU.
type MemConnector struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	ShortName string
	LongName  string
	Element   *Element
	db        *Database
}

// MemConnectors returns the ECU-MEM-CONNECTOR objects of all flash
// files of the database.
func (db *Database) MemConnectors() []*MemConnector {
	var out []*MemConnector
	for _, f := range db.Files {
		if f.Category.Name != "FLASH" {
			continue
		}
		for _, e := range f.Category.Child("ECU-MEM-CONNECTORS").All("ECU-MEM-CONNECTOR") {
			out = append(out, &MemConnector{ShortName: e.ShortName(), LongName: e.Value("LONG-NAME"), Element: e, db: db})
		}
	}
	return out
}

// ECUMem returns the ECU-MEM the connector is for, nil if its link
// leads to none.
func (c *MemConnector) ECUMem() *ECUMem {
	if target := c.db.Target(c.Element.Child("ECU-MEM-REF")); target != nil && target.Name == "ECU-MEM" {
		return c.db.ecuMem(target)
	}
	return nil
}

// Layers returns the diagnostic layers the sessions of the connector
// are for: the base variants and ECU variants it names, and every ECU
// variant of a base variant it names with all its variants.
func (c *MemConnector) Layers() []*Layer {
	var out []*Layer
	seen := map[*Layer]bool{}
	add := func(l *Layer) {
		if l != nil && !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	for _, ref := range c.Element.Child("LAYER-REFS").All("LAYER-REF") {
		add(c.db.byElement[c.db.Target(ref)])
	}
	for _, ref := range c.Element.Child("ALL-VARIANT-REFS").All("ALL-VARIANT-REF") {
		base := c.db.byElement[c.db.Target(ref)]
		if base == nil {
			continue
		}
		for _, l := range c.db.layers {
			if l.Kind != "ECU-VARIANT" {
				continue
			}
			for _, p := range l.parents {
				if p.layer == base {
					add(l)
				}
			}
		}
	}
	return out
}

// SessionDescs returns the sessions a user can choose from, in the
// order of the file.
func (c *MemConnector) SessionDescs() []*SessionDesc {
	var out []*SessionDesc
	for _, e := range c.Element.Child("SESSION-DESCS").All("SESSION-DESC") {
		d := &SessionDesc{ShortName: e.ShortName(), LongName: e.Value("LONG-NAME"), PartNumber: e.Value("PARTNUMBER"),
			Direction: e.Attr("DIRECTION"), Priority: 100, Element: e, connector: c}
		if priority, ok := size(e.Child("PRIORITY")); ok && priority <= math.MaxInt32 {
			d.Priority = int(priority)
		}
		out = append(out, d)
	}
	return out
}

// IdentDescs returns how the identifications of the ECU are read.
func (c *MemConnector) IdentDescs() []IdentDesc {
	var out []IdentDesc
	for _, e := range c.Element.Child("IDENT-DESCS").All("IDENT-DESC") {
		d := IdentDesc{Ident: e.Child("IDENT-IF-SNREF").Attr("SHORT-NAME"), DiagComm: e.Child("DIAG-COMM-SNREF").Attr("SHORT-NAME"), Element: e}
		if ref := e.Child("OUT-PARAM-IF-SNREF"); ref != nil {
			d.OutParam = []string{ref.Attr("SHORT-NAME")}
		} else if ref := e.Child("OUT-PARAM-IF-SNPATHREF"); ref != nil {
			d.OutParam = strings.Split(ref.Attr("SHORT-NAME-PATH"), ".")
		}
		out = append(out, d)
	}
	return out
}

// IdentDesc says how an identification of the ECU is read: the Ident
// of that SHORT-NAME is compared with a parameter of the response of a
// service, or with an output parameter of a job.
type IdentDesc struct {
	Ident    string   // the SHORT-NAME of the idents this is for
	DiagComm string   // the SHORT-NAME of the service or job
	OutParam []string // the SHORT-NAMEs that lead to the parameter, from the response inwards
	Element  *Element
}

// SessionDesc offers a session for programming (DIRECTION DOWNLOAD)
// or for reading out (UPLOAD).
type SessionDesc struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	ShortName  string
	LongName   string
	PartNumber string
	Direction  string
	// Priority orders several sessions that are programmed together:
	// the smaller number first; 100 if the file gives none.
	Priority  int
	Element   *Element
	connector *MemConnector
}

// Session returns the session that is offered, nil if the ECU-MEM of
// the connector has none of the name the file gives.
func (d *SessionDesc) Session() *Session {
	if m := d.connector.ECUMem(); m != nil {
		return m.Session(d.Element.Child("SESSION-SNREF").Attr("SHORT-NAME"))
	}
	return nil
}

// DiagCommName returns the SHORT-NAME of the service or job that does
// the programming, "" if the file names none. Layer.DiagComm finds it
// in one of the layers of the connector.
func (d *SessionDesc) DiagCommName() string {
	return d.Element.Child("DIAG-COMM-SNREF").Attr("SHORT-NAME")
}

// OwnIdent returns what tells whether the session is in the ECU
// already.
func (d *SessionDesc) OwnIdent() (Ident, bool) {
	e := d.Element.Child("OWN-IDENT")
	if e == nil {
		return Ident{}, false
	}
	return ident(e, e.All("IDENT-VALUE")), true
}

// checkFlash notes the names in flash files that lead nowhere. Links
// by ID are checked with all other links.
func (db *Database) checkFlash() {
	for _, c := range db.MemConnectors() {
		mem := c.ECUMem()
		if mem == nil {
			if target := db.Target(c.Element.Child("ECU-MEM-REF")); target != nil {
				db.warn(c.Element.Child("ECU-MEM-REF"), "ECU-MEM-CONNECTOR %s: its ECU-MEM-REF leads to %s, which is no ECU-MEM", c.ShortName, target.Name)
			}
			continue
		}
		layers := c.Layers()
		known := func(name string) bool {
			for _, l := range layers {
				if _, ok := l.Object(DiagComms, name); ok {
					return true
				}
			}
			return len(layers) == 0
		}
		for _, d := range c.SessionDescs() {
			if d.Session() == nil {
				db.warn(d.Element, "ECU-MEM-CONNECTOR %s: SESSION-DESC %s names the session %s, which ECU-MEM %s does not have",
					c.ShortName, d.ShortName, d.Element.Child("SESSION-SNREF").Attr("SHORT-NAME"), mem.ShortName)
			}
			if name := d.DiagCommName(); name != "" && !known(name) {
				db.warn(d.Element, "ECU-MEM-CONNECTOR %s: SESSION-DESC %s names the service or job %s, which none of its layers has", c.ShortName, d.ShortName, name)
			}
		}
		for _, d := range c.IdentDescs() {
			if !known(d.DiagComm) {
				db.warn(d.Element, "ECU-MEM-CONNECTOR %s: the IDENT-DESC for %s names the service or job %s, which none of its layers has", c.ShortName, d.Ident, d.DiagComm)
			}
		}
	}
}

// hexNumber reads an address: an unsigned number of at most 64 bits
// written as hexadecimal digits, with as many zeros in front as the file
// likes. Addresses of 32 bits are the common ones, but the schema gives
// the digits no limit, and controllers with more address bits exist.
func hexNumber(e *Element) (uint64, error) {
	if e == nil {
		return 0, fmt.Errorf("no value")
	}
	text := strings.TrimSpace(e.Text)
	if text == "" {
		return 0, fmt.Errorf("%s is empty", e.Name)
	}
	n, err := strconv.ParseUint(text, 16, 64)
	switch {
	case errors.Is(err, strconv.ErrRange):
		return 0, fmt.Errorf("%s %s is larger than 64 bits", e.Name, text)
	case err != nil:
		return 0, fmt.Errorf("%s %q is no hexadecimal number", e.Name, text)
	}
	return n, nil
}

// hexBytes reads bytes written as hexadecimal digits, nil for no
// element.
func hexBytes(e *Element) ([]byte, error) {
	if e == nil {
		return nil, nil
	}
	out, err := hex.DecodeString(strings.TrimSpace(e.Text))
	if err != nil {
		return nil, fmt.Errorf("%q is not made of pairs of hexadecimal digits", e.Text)
	}
	return out, nil
}

// size reads a size: an unsigned decimal number of at most 64 bits.
func size(e *Element) (uint64, bool) {
	if e == nil {
		return 0, false
	}
	n, err := strconv.ParseUint(strings.TrimSpace(e.Text), 10, 64)
	return n, err == nil
}

// addressRange reads a range of addresses that an element gives by its
// first address and either its last address or its size.
func addressRange(e *Element, startName, endName, sizeName string) (start, end uint64, err error) {
	if start, err = hexNumber(e.Child(startName)); err != nil {
		if e.Child(startName) == nil {
			err = fmt.Errorf("%s is missing", startName)
		}
		return 0, 0, err
	}
	if last := e.Child(endName); last != nil {
		if end, err = hexNumber(last); err != nil {
			return 0, 0, err
		}
		if end < start {
			return 0, 0, fmt.Errorf("%s %X lies before %s %X", endName, end, startName, start)
		}
		return start, end, nil
	}
	n, ok := size(e.Child(sizeName))
	switch {
	case e.Child(sizeName) == nil:
		return 0, 0, fmt.Errorf("neither %s nor %s is given", endName, sizeName)
	case !ok:
		return 0, 0, fmt.Errorf("%s %q is no size", sizeName, e.Child(sizeName).Text)
	case n == 0:
		return 0, 0, fmt.Errorf("%s is 0", sizeName)
	case n-1 > math.MaxUint64-start:
		return 0, 0, fmt.Errorf("%X with %s %d runs past the last address", start, sizeName, n)
	}
	return start, start + (n - 1), nil
}
