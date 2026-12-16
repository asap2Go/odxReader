package odxReader

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
)

// Decoding is a message taken apart: the values of its parameters.
type Decoding struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	// Message is the description the bytes were read with.
	Message *Message
	// Params are the parameters of the message in the order of the file.
	Params []*Decoded
	// Rest are the bytes at the end of the message that no parameter
	// covers. A message that fits its description has none.
	Rest []byte
}

// Kind says what the parts of a decoded parameter are.
type Kind int

const (
	// Single is a parameter without parts: one value, or reserved bits.
	Single Kind = iota
	// Group is a parameter whose parts are parameters themselves: a
	// structure, the case a multiplexer chose, the row of a table,
	// environment data.
	Group
	// List is a field: its parts are its items, each of them a Group.
	List
)

func (k Kind) String() string {
	switch k {
	case Single:
		return "single"
	case Group:
		return "group"
	case List:
		return "list"
	}
	return "unknown kind"
}

// Decoded is a parameter of a message with what the message holds for
// it.
type Decoded struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	// Name is the SHORT-NAME of the parameter, "" for the item of a
	// field.
	Name string
	// Param is the parameter, nil for the item of a field.
	Param *Param
	// Kind says what Children are.
	Kind Kind
	// DataObject is the simple data object that read the value, nil for
	// a parameter without one.
	DataObject *DataObject
	// BytePosition and BitPosition say where the parameter starts in the
	// message, BitLength how many bits its value has there.
	BytePosition, BitPosition, BitLength int
	// Internal is the value as it was taken out of the message.
	Internal Value
	// Value is the physical value: the internal one after the conversion
	// of the data object. It is no value (IsZero) where there is none,
	// which Problem explains. For a multiplexer it is the key that
	// chose the case, for a field whose length the message names the
	// number of items.
	Value Value
	// Unit is the unit of the physical value, "" if it has none.
	Unit string
	// DTC is the trouble code the value stands for, if the data object
	// is a DTC-DOP and knows the code.
	DTC *DTC
	// Validity is NOT-VALID, NOT-DEFINED or NOT-AVAILABLE where the data
	// object says that of the value, "" otherwise.
	Validity string
	// Problem says why there is no physical value: the data object does
	// not allow the internal one, or its conversion has no result for
	// it.
	Problem string
	// Selected is the SHORT-NAME of what the value chose: the CASE of a
	// multiplexer, the TABLE-ROW of a table key or of the data that
	// belongs to it, the ENV-DATA of a trouble code.
	Selected string
	// Children are the parts, see Kind.
	Children []*Decoded

	end int // the byte behind the parameter
}

// ByteLength returns the number of bytes the parameter covers in the
// message, from the byte it starts in.
func (d *Decoded) ByteLength() int { return d.end - d.BytePosition }

// Child returns the part with a SHORT-NAME, nil if there is none.
func (d *Decoded) Child(name string) *Decoded { return find(d.Children, name) }

// Param returns the parameter with a SHORT-NAME, nil if the message has
// none.
func (d *Decoding) Param(name string) *Decoded { return find(d.Params, name) }

func find(list []*Decoded, name string) *Decoded {
	for _, d := range list {
		if d.Name == name {
			return d
		}
	}
	return nil
}

// Values returns the physical values of the parameters by their
// SHORT-NAMEs, in the form that Encode takes: a whole number as int64,
// a float as float64, a text as string, bytes as []byte, a structure as
// a map of its parameters and a field as a slice of such maps.
// Parameters without a physical value are left out.
func (d *Decoding) Values() map[string]interface{} { return valuesOf(d.Params) }

func valuesOf(list []*Decoded) map[string]interface{} {
	out := make(map[string]interface{}, len(list))
	for _, d := range list {
		switch {
		case d.Kind == List:
			items := make([]map[string]interface{}, len(d.Children))
			for i, item := range d.Children {
				items[i] = valuesOf(item.Children)
			}
			out[d.Name] = items
		case d.Kind == Group:
			out[d.Name] = valuesOf(d.Children)
		case !d.Value.IsZero():
			out[d.Name] = d.Value.Interface()
		}
	}
	return out
}

// Interface returns the value as a plain value of Go: int64, float64,
// string or []byte, nil for no value.
func (v Value) Interface() interface{} {
	switch {
	case v.Type.isInt():
		return v.Int
	case v.Type.isFloat():
		return v.Float
	case v.Type.isText():
		return v.Text
	case v.Type == ByteField:
		return v.Bytes
	}
	return nil
}

// String lists the parameters with their values, one in a line and the
// parts of a parameter indented below it.
func (d *Decoding) String() string {
	var b strings.Builder
	write(&b, d.Params, "")
	return b.String()
}

func write(b *strings.Builder, list []*Decoded, indent string) {
	for i, d := range list {
		name := d.Name
		if name == "" {
			name = fmt.Sprintf("[%d]", i)
		}
		b.WriteString(indent + name)
		switch {
		case d.Problem != "":
			fmt.Fprintf(b, " ? %s (%s)", d.Internal, d.Problem)
		case d.DTC != nil:
			b.WriteString(" = " + d.DataObject.Format(d.Value))
			if d.DTC.DisplayCode != "" {
				b.WriteString(" " + d.DTC.DisplayCode)
			}
			b.WriteString(" " + d.DTC.Text)
		case !d.Value.IsZero() && d.DataObject != nil:
			b.WriteString(" = " + d.DataObject.Format(d.Value))
		case !d.Value.IsZero():
			b.WriteString(" = " + d.Value.String())
		}
		if d.Unit != "" && d.Problem == "" {
			b.WriteString(" " + d.Unit)
		}
		if d.Selected != "" {
			b.WriteString(" -> " + d.Selected)
		}
		b.WriteByte('\n')
		write(b, d.Children, indent+"  ")
	}
}

// MismatchError says that a message is not the one a description is
// for: a parameter with a fixed value holds another one.
type MismatchError struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	// Param is the SHORT-NAME of the parameter.
	Param string
	// Want is the value the description fixes, Got the one of the
	// message.
	Want, Got string
}

func (e *MismatchError) Error() string {
	return fmt.Sprintf("the parameter %s is %s, not %s", e.Param, e.Got, e.Want)
}

// within says where an error happened. A *MismatchError stays what it
// is: it names its parameter itself.
func within(where string, err error) error {
	if _, ok := err.(*MismatchError); ok {
		return err
	}
	return fmt.Errorf("%s: %w", where, err)
}

// Limits against descriptions that lead in circles or to messages
// without end.
const (
	maxNesting = 64      // data objects inside data objects
	maxNodes   = 1 << 18 // parameters and items in one message
)

// decoder takes one message apart.
type decoder struct {
	view    *Layer
	db      *Database
	pdu     []byte
	request []byte
	// what parameters before the current one said, for those that refer
	// to them
	lengths  map[*Element]int      // LENGTH-KEY: the length in bits
	rows     map[*Element]*Element // TABLE-KEY: the row its key chose, nil if no row has the key
	rowNames map[string]*Element   // the same by the SHORT-NAME of the TABLE-KEY
	seen     []*Decoded            // the parameters with one value, in the order they were read
	depth    int
	nodes    int
	spare    []Decoded // memory for decoded parameters, see node
	batch    int
}

// Decode takes a message apart: pdu are its bytes, from the first byte
// of the service on. request are the bytes of the request a response
// answers; they are needed for parameters that repeat a part of the
// request (MATCHING-REQUEST-PARAM) and may be nil, which leaves these
// parameters unchecked.
//
// A parameter with a fixed value that the message does not hold makes
// the error a *MismatchError: the message is not of this kind. Other
// errors say that the message is shorter than its description or that
// the description cannot be followed. What was read before an error is
// returned with it. A value that its data object cannot convert is no
// error; its Decoded has a Problem and no physical value.
func (m *Message) Decode(pdu, request []byte) (*Decoding, error) {
	d := &decoder{view: m.view, db: m.view.db, pdu: pdu, request: request}
	out := &Decoding{Message: m}
	end, _, err := d.members(m.Element, 0, 0, &out.Params)
	if end < len(pdu) {
		out.Rest = pdu[end:]
	}
	return out, err
}

// Negative reports whether the message is a negative response.
func (m *Message) Negative() bool {
	return m.Element.Name == "NEG-RESPONSE" || m.Element.Name == "GLOBAL-NEG-RESPONSE"
}

// DecodeRequest takes a request of the service apart.
func (c *DiagComm) DecodeRequest(pdu []byte) (*Decoding, error) {
	m := c.Request()
	if m == nil {
		return nil, fmt.Errorf("%s has no request", c.ShortName)
	}
	return m.Decode(pdu, nil)
}

// DecodeResponse takes a response to the service apart. It tries the
// positive responses of the service, then its negative ones, then the
// global negative responses of the layer, and takes the first whose
// fixed values the message holds and whose parameters cover all of its
// bytes; if none covers all bytes, the first that fits otherwise.
// Decoding.Message says which one it was. request are the bytes of the
// request, nil if they are not at hand (see Message.Decode).
func (c *DiagComm) DecodeResponse(pdu, request []byte) (*Decoding, error) {
	candidates := append(c.PosResponses(), c.NegResponses()...)
	for _, o := range c.view.Objects(GlobalNegResponses) {
		candidates = append(candidates, &Message{Element: o.Element, ShortName: o.ShortName, view: c.view})
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("%s has no responses", c.ShortName)
	}
	var loose *Decoding
	for _, m := range candidates {
		if m.differs(pdu) {
			continue // the full reading would say the same, with more work
		}
		decoding, err := m.Decode(pdu, request)
		switch {
		case err != nil:
		case len(decoding.Rest) == 0:
			return decoding, nil
		case loose == nil:
			loose = decoding
		}
	}
	if loose != nil {
		return loose, nil
	}
	// no response fits: each of them says why
	var reasons []string
	for _, m := range candidates {
		if _, err := m.Decode(pdu, request); err != nil {
			reasons = append(reasons, m.ShortName+": "+err.Error())
		}
	}
	return nil, fmt.Errorf("the message is no response of %s (%s)", c.ShortName, strings.Join(reasons, "; "))
}

// differs reports whether a message can be told at once not to be of
// this kind: one of its parameters with a fixed value at a fixed place
// holds another value. The full reading finds the same, after it has
// read everything before that parameter.
func (m *Message) differs(pdu []byte) bool {
	for _, p := range m.view.params(m.Element) {
		plan := p.plan
		if plan.coded == nil || !plan.hasPos || plan.coded.kind != standardLength || len(plan.wanted) == 0 {
			continue
		}
		v, _, _, err := plan.coded.extract(pdu, plan.pos, plan.bit, 0)
		if err != nil {
			continue
		}
		same := false
		for i := range plan.wanted {
			same = same || equal(plan.wanted[i], v)
		}
		if !same {
			return true
		}
	}
	return false
}

// members reads the parameters an element holds (a message, a
// structure, environment data). base is the byte their positions count
// from, cursor the byte at which a parameter without a position
// starts. It returns the byte behind the parameter that reaches
// furthest and the cursor behind the last one.
func (d *decoder) members(holder *Element, base, cursor int, out *[]*Decoded) (end, next int, err error) {
	end = base
	if cursor > end {
		end = cursor
	}
	list := d.view.params(holder)
	if *out == nil && len(list) > 0 {
		*out = make([]*Decoded, 0, len(list))
	}
	for _, p := range list {
		pos := cursor
		if p.plan.hasPos {
			pos = base + p.plan.pos
		}
		node := d.node()
		node.Name, node.Param, node.BytePosition, node.BitPosition, node.end = p.ShortName, p, pos, p.plan.bit, pos
		*out = append(*out, node)
		if err := d.param(p, node); err != nil {
			return end, cursor, within("parameter "+p.ShortName, err)
		}
		if cursor = node.end; cursor > end {
			end = cursor
		}
	}
	return end, cursor, nil
}

// param reads one parameter.
func (d *decoder) param(p *Param, node *Decoded) error {
	if d.nodes++; d.nodes > maxNodes {
		return fmt.Errorf("the message has more than %d parameters and items", maxNodes)
	}
	e := p.Element
	switch p.Type {
	case "CODED-CONST", "NRC-CONST":
		if p.plan.codedErr != nil {
			return fmt.Errorf("DIAG-CODED-TYPE: %v", p.plan.codedErr)
		}
		if err := d.extract(p.plan.coded, node); err != nil {
			return err
		}
		node.Value = node.Internal
		for i := range p.plan.wanted {
			if equal(p.plan.wanted[i], node.Internal) {
				d.seen = append(d.seen, node)
				return nil
			}
		}
		return &MismatchError{Param: p.ShortName, Want: p.plan.wantedText, Got: node.Internal.String()}
	case "RESERVED":
		n, ok := number(e.Child("BIT-LENGTH"))
		if !ok {
			return errors.New("BIT-LENGTH is no number")
		}
		node.BitLength, node.end = n, node.BytePosition+byteCount(node.BitPosition, n)
		if node.end > len(d.pdu) {
			return errShort
		}
	case "MATCHING-REQUEST-PARAM":
		from, ok := number(e.Child("REQUEST-BYTE-POS"))
		n, ok2 := number(e.Child("BYTE-LENGTH"))
		if !ok || !ok2 {
			return errors.New("REQUEST-BYTE-POS or BYTE-LENGTH is no number")
		}
		if node.BitPosition != 0 {
			return errors.New("a part of the request at a bit position")
		}
		if n > len(d.pdu) || node.BytePosition > len(d.pdu)-n {
			return errShort
		}
		got := d.pdu[node.BytePosition : node.BytePosition+n]
		node.Internal = Value{Type: ByteField, Bytes: append([]byte(nil), got...)}
		node.Value, node.BitLength, node.end = node.Internal, 8*n, node.BytePosition+n
		if d.request != nil {
			want := Value{Type: ByteField}
			inRequest := n <= len(d.request) && from <= len(d.request)-n
			if inRequest {
				want.Bytes = d.request[from : from+n]
			}
			if !bytes.Equal(want.Bytes, got) || !inRequest {
				return &MismatchError{Param: p.ShortName, Want: want.String() + " of the request", Got: node.Internal.String()}
			}
		}
	case "DYNAMIC":
		// what follows was defined while the control unit ran; no file says
		// what it is
		var rest []byte
		if node.BytePosition < len(d.pdu) {
			rest = d.pdu[node.BytePosition:]
		}
		node.Internal = Value{Type: ByteField, Bytes: append([]byte(nil), rest...)}
		node.BitLength, node.end = 8*len(rest), len(d.pdu)
		node.Problem = "the data was defined at run time (DYNAMIC); the file does not describe it"
	case "VALUE", "PHYS-CONST", "SYSTEM", "LENGTH-KEY":
		var err error
		switch {
		case p.plan.dop == nil:
			return errors.New("its data object is not found")
		case p.plan.object != nil:
			err = d.simpleObject(p.plan.object, node)
		default:
			err = d.object(p.plan.dop, node)
		}
		if err != nil {
			return err
		}
		switch p.Type {
		case "PHYS-CONST":
			text := e.Value("PHYS-CONSTANT-VALUE")
			want, err := readValue(text, node.Value.Type)
			if node.Kind != Single || node.Problem != "" || err != nil || !equal(want, node.Value) {
				got := node.Value.String()
				if node.Problem != "" {
					got = node.Problem
				}
				return &MismatchError{Param: p.ShortName, Want: text, Got: got}
			}
		case "LENGTH-KEY":
			if node.Kind != Single || !node.Value.Type.isInt() || node.Value.Int < 0 {
				return fmt.Errorf("it gives no length (%s)", node.Problem)
			}
			if d.lengths == nil {
				d.lengths = map[*Element]int{}
			}
			d.lengths[e] = int(node.Value.Int)
		}
	case "TABLE-KEY":
		return d.tableKey(p, node)
	case "TABLE-STRUCT":
		var row *Element
		var read bool
		if ref := e.Child("TABLE-KEY-REF"); ref != nil {
			row, read = d.rows[d.db.Target(ref)]
		} else {
			row, read = d.rowNames[e.Child("TABLE-KEY-SNREF").Attr("SHORT-NAME")]
		}
		switch {
		case !read:
			return errors.New("its TABLE-KEY was not read before it")
		case row == nil:
			return errors.New("no TABLE-ROW has the key of the message, so nothing says what the data is")
		}
		node.Selected = row.ShortName()
		return d.row(row, node)
	case "TABLE-ENTRY":
		row := d.db.Target(e.Child("TABLE-ROW-REF"))
		if row == nil {
			return errors.New("its TABLE-ROW is not found")
		}
		node.Selected = row.ShortName()
		if e.Value("TARGET") == "KEY" {
			return d.simple(d.db.Target(row.Parent().Child("KEY-DOP-REF")), node)
		}
		return d.row(row, node)
	default:
		return fmt.Errorf("the kind %q of parameter is not known", p.Type)
	}
	if node.Kind == Single && p.Type != "RESERVED" {
		d.seen = append(d.seen, node)
	}
	return nil
}

// node returns a new decoded parameter. Memory for them is taken for
// several at once, more with every time, since a message has few
// parameters or very many.
func (d *decoder) node() *Decoded {
	if len(d.spare) == 0 {
		if d.batch < 62 { // 62 of them stay below the size of a large object
			d.batch = 2*d.batch + 2
		}
		d.spare = make([]Decoded, d.batch)
	}
	n := &d.spare[0]
	d.spare = d.spare[1:]
	return n
}

// value returns the last parameter with one value that was read under
// a SHORT-NAME, nil if there is none.
func (d *decoder) value(name string) *Decoded {
	for i := len(d.seen) - 1; i >= 0; i-- {
		if d.seen[i].Name == name {
			return d.seen[i]
		}
	}
	return nil
}

// extract takes the internal value of a parameter out of the message.
func (d *decoder) extract(coded *codedType, node *Decoded) error {
	keyBits := 0
	if coded.kind == paramLength {
		n, ok := d.lengths[d.db.Target(coded.lengthKey)]
		if !ok {
			return errors.New("the parameter that gives its length (LENGTH-KEY) was not read before it")
		}
		keyBits = n
	}
	v, end, length, err := coded.extract(d.pdu, node.BytePosition, node.BitPosition, keyBits)
	if err != nil {
		return err
	}
	node.Internal, node.end, node.BitLength = v, end, length
	return nil
}

// object reads what a data object of any kind describes, at the place
// the node names.
func (d *decoder) object(e *Element, node *Decoded) error {
	if d.depth++; d.depth > maxNesting {
		return fmt.Errorf("data objects are nested more than %d deep", maxNesting)
	}
	defer func() { d.depth-- }()
	switch e.Name {
	case "DATA-OBJECT-PROP", "DTC-DOP":
		return d.simple(e, node)
	case "STRUCTURE", "ENV-DATA":
		node.Kind = Group
		end, _, err := d.members(e, node.BytePosition, node.BytePosition, &node.Children)
		if size, given := number(e.Child("BYTE-SIZE")); given {
			if size > len(d.pdu) || node.BytePosition > len(d.pdu)-size {
				if end = len(d.pdu); err == nil {
					err = errShort
				}
			} else {
				end = node.BytePosition + size
			}
		}
		node.end = end
		return err
	case "STATIC-FIELD", "DYNAMIC-LENGTH-FIELD", "DYNAMIC-ENDMARKER-FIELD", "END-OF-PDU-FIELD":
		return d.field(e, node)
	case "MUX":
		return d.mux(e, node)
	case "ENV-DATA-DESC":
		return d.environment(e, node)
	}
	return fmt.Errorf("a %s is no data object that can be read", e.Name)
}

// simple reads a value with a simple data object.
func (d *decoder) simple(e *Element, node *Decoded) error {
	if e == nil {
		return errors.New("its data object is not found")
	}
	o, err := d.db.dataObject(e)
	if err != nil {
		return err
	}
	return d.simpleObject(o, node)
}

// simpleObject reads a value with a simple data object that is ready.
func (d *decoder) simpleObject(o *DataObject, node *Decoded) error {
	if err := d.extract(o.coded, node); err != nil {
		return err
	}
	node.DataObject, node.Unit = o, o.unit
	physical, err := o.physicalOf(node.Internal)
	if err != nil {
		node.Problem = err.Error()
		if invalid, ok := err.(*invalidError); ok {
			node.Validity = invalid.validity
		}
		return nil
	}
	node.Value = physical
	if o.byCode != nil && physical.Type.isInt() && physical.Int >= 0 && physical.Int <= maxUInt32 {
		node.DTC = o.byCode[uint32(physical.Int)]
	}
	return nil
}

// ref follows the link or the SHORT-NAME by which an element names a
// data object. nil says that it names none or one that is not there.
func (d *decoder) ref(holder *Element, link, name string) *Element {
	return follow(d.view, holder, link, name, DOPs)
}

// follow follows a link by ID, or a SHORT-NAME among the objects of a
// class that a layer sees.
func follow(view *Layer, holder *Element, link, name string, class Class) *Element {
	if l := holder.Child(link); l != nil {
		return view.db.Target(l)
	}
	if s := holder.Child(name); s != nil {
		if o, ok := view.Object(class, s.Attr("SHORT-NAME")); ok {
			return o.Element
		}
	}
	return nil
}

// field reads a field: a structure that repeats.
func (d *decoder) field(e *Element, node *Decoded) error {
	node.Kind = List
	item := d.ref(e, "BASIC-STRUCTURE-REF", "BASIC-STRUCTURE-SNREF")
	if item == nil {
		if item = d.ref(e, "ENV-DATA-DESC-REF", "ENV-DATA-DESC-SNREF"); item == nil {
			return errors.New("the structure of its items is not found")
		}
	}
	start := node.BytePosition
	add := func(at int) (int, error) {
		if d.nodes++; d.nodes > maxNodes {
			return at, fmt.Errorf("the message has more than %d parameters and items", maxNodes)
		}
		if at > len(d.pdu) {
			return at, errShort
		}
		child := d.node()
		child.BytePosition, child.end = at, at
		node.Children = append(node.Children, child)
		if err := d.object(item, child); err != nil {
			return child.end, within(fmt.Sprintf("item %d", len(node.Children)), err)
		}
		return child.end, nil
	}
	switch e.Name {
	case "STATIC-FIELD":
		n, ok := number(e.Child("FIXED-NUMBER-OF-ITEMS"))
		size, ok2 := number(e.Child("ITEM-BYTE-SIZE"))
		if !ok || !ok2 {
			return errors.New("FIXED-NUMBER-OF-ITEMS or ITEM-BYTE-SIZE is no number")
		}
		if int64(n)*int64(size) > int64(len(d.pdu)-start) {
			return errShort
		}
		node.end = start + n*size
		for i := 0; i < n; i++ {
			if _, err := add(start + i*size); err != nil {
				return err
			}
		}
	case "DYNAMIC-LENGTH-FIELD":
		how := e.Child("DETERMINE-NUMBER-OF-ITEMS")
		at, _ := number(how.Child("BYTE-POSITION"))
		bit, _ := number(how.Child("BIT-POSITION"))
		count := &Decoded{BytePosition: start + at, BitPosition: bit}
		if err := d.simple(d.db.Target(how.Child("DATA-OBJECT-PROP-REF")), count); err != nil {
			return within("the number of items", err)
		}
		if !count.Value.Type.isInt() || count.Value.Int < 0 {
			return fmt.Errorf("the number of items is no number (%s)", count.Problem)
		}
		node.Internal, node.Value, node.DataObject, node.BitLength = count.Internal, count.Value, count.DataObject, count.BitLength
		offset, _ := number(e.Child("OFFSET"))
		cursor := start + offset
		for i := int64(0); i < count.Value.Int; i++ {
			end, err := add(cursor)
			if err != nil {
				return err
			}
			cursor = end
		}
		if node.end = cursor; count.end > node.end {
			node.end = count.end
		}
	default: // to an end marker or to the end of the message
		var marker *DataObject
		var stop Value
		if e.Name == "DYNAMIC-ENDMARKER-FIELD" {
			link := e.Child("DATA-OBJECT-PROP-REF")
			target := d.db.Target(link)
			if target == nil {
				return errors.New("the data object of its end marker is not found")
			}
			var err error
			if marker, err = d.db.dataObject(target); err != nil {
				return err
			}
			if stop, err = readValue(link.Value("TERMINATION-VALUE"), marker.physical); err != nil {
				return fmt.Errorf("TERMINATION-VALUE: %v", err)
			}
		}
		cursor := start
		for cursor < len(d.pdu) {
			if marker != nil {
				if v, _, _, err := marker.coded.extract(d.pdu, cursor, 0, 0); err == nil {
					if physical, err := marker.physicalOf(v); err == nil && equal(physical, stop) {
						break
					}
				}
			}
			end, err := add(cursor)
			if err != nil {
				return err
			}
			if end <= cursor {
				return errors.New("its items take no bytes, so it would never end")
			}
			cursor = end
		}
		node.end = cursor
	}
	return nil
}

// mux reads a multiplexer: a key in the message chooses the structure
// that follows.
func (d *decoder) mux(e *Element, node *Decoded) error {
	node.Kind = Group
	start := node.BytePosition
	how := e.Child("SWITCH-KEY")
	at, _ := number(how.Child("BYTE-POSITION"))
	bit, _ := number(how.Child("BIT-POSITION"))
	key := &Decoded{BytePosition: start + at, BitPosition: bit}
	if err := d.simple(d.db.Target(how.Child("DATA-OBJECT-PROP-REF")), key); err != nil {
		return within("SWITCH-KEY", err)
	}
	node.Internal, node.Value, node.DataObject, node.BitLength = key.Internal, key.Value, key.DataObject, key.BitLength
	node.Problem, node.Validity, node.end = key.Problem, key.Validity, key.end
	var chosen *Element
	if !key.Value.IsZero() {
		for _, c := range e.Child("CASES").All("CASE") {
			lower, err := readLimit(c.Child("LOWER-LIMIT"), key.Value.Type)
			upper, err2 := readLimit(c.Child("UPPER-LIMIT"), key.Value.Type)
			if err == nil && err2 == nil && lower.given && inInterval(lower, upper, key.Value, true) {
				chosen = c
				break
			}
		}
	}
	if chosen == nil {
		if chosen = e.Child("DEFAULT-CASE"); chosen == nil {
			return fmt.Errorf("no CASE is for the key %s, and there is no DEFAULT-CASE", key.Internal)
		}
	}
	node.Selected = chosen.ShortName()
	structure := d.ref(chosen, "STRUCTURE-REF", "STRUCTURE-SNREF")
	if structure == nil {
		return nil // a case without data
	}
	offset, _ := number(e.Child("BYTE-POSITION"))
	inner := &Decoded{BytePosition: start + offset, end: start + offset}
	err := d.object(structure, inner)
	if node.Children = inner.Children; inner.end > node.end {
		node.end = inner.end
	}
	return err
}

// environment reads environment data: the data that comes with a
// trouble code, which differs from code to code. The code is the value
// of a parameter that was read before.
func (d *decoder) environment(e *Element, node *Decoded) error {
	node.Kind = Group
	name := e.Child("PARAM-SNREF").Attr("SHORT-NAME")
	if name == "" {
		// a path of names from the message down: the parameter is its end
		path := e.Child("PARAM-SNPATHREF").Attr("SHORT-NAME-PATH")
		name = path[strings.LastIndexByte(path, '.')+1:]
	}
	code, known := 0.0, false
	if key := d.value(name); key != nil {
		code, known = key.Value.Number()
	}
	var all, own *Element
	consider := func(data *Element) {
		if data == nil {
			return
		}
		if data.Child("ALL-VALUE") != nil {
			if all == nil {
				all = data
			}
			return
		}
		for _, v := range data.Child("DTC-VALUES").All("DTC-VALUE") {
			if f, err := parseFloat(v.Text); err == nil && known && f == code && own == nil {
				own = data
			}
		}
	}
	for _, link := range childrenOf(e.Child("ENV-DATA-REFS")) {
		consider(d.db.Target(link))
	}
	for _, data := range e.Child("ENV-DATAS").All("ENV-DATA") { // where older files keep them
		consider(data)
	}
	if all == nil && own == nil {
		node.Problem = "no ENV-DATA is for the trouble code"
		if !known {
			node.Problem = "the parameter " + name + " with the trouble code has no value"
		}
		return nil
	}
	if own != nil {
		node.Selected = own.ShortName()
	}
	// the part for all codes comes first, the part of the code behind it
	start := node.BytePosition
	cursor := start
	for _, data := range []*Element{all, own} {
		if data == nil {
			continue
		}
		end, next, err := d.members(data, start, cursor, &node.Children)
		if cursor = next; end > node.end {
			node.end = end
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// rowsOf returns the rows of a table: its own and those it brings in by
// a link.
func rowsOf(db *Database, table *Element) []*Element {
	var out []*Element
	for _, c := range childrenOf(table) {
		switch c.Name {
		case "TABLE-ROW":
			out = append(out, c)
		case "TABLE-ROW-REF":
			if row := db.Target(c); row != nil {
				out = append(out, row)
			}
		}
	}
	return out
}

// tableOf finds the table and, where the parameter fixes it, the row
// that a TABLE-KEY names.
func tableOf(view *Layer, e *Element) (table, row *Element, err error) {
	if link := e.Child("TABLE-ROW-REF"); link != nil {
		if row = view.db.Target(link); row == nil || row.Parent() == nil {
			return nil, nil, errors.New("its TABLE-ROW is not found")
		}
		return row.Parent(), row, nil
	}
	if table = follow(view, e, "TABLE-REF", "TABLE-SNREF", Tables); table == nil {
		return nil, nil, errors.New("its TABLE is not found")
	}
	if s := e.Child("TABLE-ROW-SNREF"); s != nil {
		for _, r := range rowsOf(view.db, table) {
			if r.ShortName() == s.Attr("SHORT-NAME") {
				return table, r, nil
			}
		}
		return nil, nil, fmt.Errorf("the TABLE has no TABLE-ROW %s", s.Attr("SHORT-NAME"))
	}
	return table, nil, nil
}

// tableKey reads the key of a table and finds the row it stands for.
func (d *decoder) tableKey(p *Param, node *Decoded) error {
	table, row, err := tableOf(d.view, p.Element)
	if err != nil {
		return err
	}
	if err := d.simple(d.db.Target(table.Child("KEY-DOP-REF")), node); err != nil {
		return within("the key of the TABLE", err)
	}
	if row != nil { // the description fixes the row
		want, err := readValue(row.Value("KEY"), node.Value.Type)
		if node.Value.IsZero() || err != nil || !equal(want, node.Value) {
			got := node.Value.String()
			if node.Value.IsZero() {
				got = node.Internal.String()
			}
			return &MismatchError{Param: p.ShortName, Want: row.Value("KEY"), Got: got}
		}
	} else if !node.Value.IsZero() {
		for _, r := range rowsOf(d.db, table) {
			if key, err := readValue(r.Value("KEY"), node.Value.Type); err == nil && equal(key, node.Value) {
				row = r
				break
			}
		}
		if row == nil {
			node.Problem = "no TABLE-ROW has the key " + node.Value.String()
		}
	}
	if row != nil {
		node.Selected = row.ShortName()
	}
	if d.rows == nil {
		d.rows, d.rowNames = map[*Element]*Element{}, map[string]*Element{}
	}
	d.rows[p.Element], d.rowNames[p.ShortName] = row, row
	d.seen = append(d.seen, node)
	return nil
}

// row reads the data of a table row: a structure, one value, or
// nothing.
func (d *decoder) row(row *Element, node *Decoded) error {
	if s := d.ref(row, "STRUCTURE-REF", "STRUCTURE-SNREF"); s != nil {
		return d.object(s, node)
	}
	if o := d.ref(row, "DATA-OBJECT-PROP-REF", "DATA-OBJECT-PROP-SNREF"); o != nil {
		return d.object(o, node)
	}
	node.Kind = Group // a row without data
	return nil
}

// params returns the parameters an element holds as a layer sees them,
// made once for every element and layer.
func (l *Layer) params(holder *Element) []*Param {
	if list, ok := l.lists.Load(holder); ok {
		return list.([]*Param)
	}
	made := params(holder, l)
	for _, p := range made {
		p.plan = l.plan(p)
	}
	list, _ := l.lists.LoadOrStore(holder, made)
	return list.([]*Param)
}

// paramPlan is what a parameter says in a form that needs no more
// reading of the file: where it lies, and what reads its value.
type paramPlan struct {
	pos    int
	hasPos bool
	bit    int
	// the data object the layer sees for the parameter, nil if it has
	// none or it is not found; made ready, if it is a simple one
	dop       *Element
	object    *DataObject
	objectErr error
	// a parameter with a fixed value: its coded type, the values it may
	// have, and how the file writes them
	coded      *codedType
	codedErr   error
	wanted     []Value
	wantedText string
}

// plan works out the plan of a parameter.
func (l *Layer) plan(p *Param) *paramPlan {
	plan := &paramPlan{bit: p.BitPosition()}
	plan.pos, plan.hasPos = p.BytePosition()
	if o, ok := p.DOP(); ok {
		if plan.dop = o.Element; isSimple(o.Element) {
			plan.object, plan.objectErr = l.db.dataObject(o.Element)
		}
	}
	if p.Type == "CODED-CONST" || p.Type == "NRC-CONST" {
		plan.coded, plan.codedErr = l.db.codedType(p.Element.Child("DIAG-CODED-TYPE"))
		texts := []*Element{p.Element.Child("CODED-VALUE")}
		if p.Type == "NRC-CONST" {
			texts = p.Element.Child("CODED-VALUES").All("CODED-VALUE")
		}
		var written []string
		for _, text := range texts {
			if text == nil {
				continue
			}
			written = append(written, text.Text)
			if plan.codedErr == nil {
				if want, err := readValue(text.Text, internalType(plan.coded.base)); err == nil {
					plan.wanted = append(plan.wanted, want)
				}
			}
		}
		plan.wantedText = strings.Join(written, " or ")
	}
	return plan
}
