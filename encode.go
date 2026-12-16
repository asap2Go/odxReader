package odxReader

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// encoder puts one message together.
type encoder struct {
	view *Layer
	db   *Database
	pdu  []byte
	// LENGTH-KEY parameters: the length in bits that the caller gave or
	// that the parameter it belongs to turned out to have, and those
	// still waiting for it
	lengths  map[*Element]int
	waiting  map[*Element]*lengthSlot
	rows     map[*Element]*Element // TABLE-KEY: the row that was chosen
	rowNames map[string]*Element
	depth    int
}

// lengthSlot is a LENGTH-KEY parameter whose bytes are kept free until
// the parameter it belongs to has its length.
type lengthSlot struct {
	name     string
	object   *DataObject
	pos, bit int
}

// Encode puts a message together. values are the physical values of the
// parameters by their SHORT-NAMEs: a Value, a number, a text, bytes or
// a truth value for a parameter with one value, a map of the same kind
// for a structure, and a slice of such maps for the items of a field.
// A text for a number is read as the number, and a parameter whose
// conversion is a table of texts takes one of its texts.
//
// A parameter that is left out gets the default value of the file
// (PHYSICAL-DEFAULT-VALUE); it is an error if it has none. Parameters
// with a fixed value (CODED-CONST, PHYS-CONST) need no value, and one
// that is given all the same has to be the fixed one. A parameter that
// says how long another one is (LENGTH-KEY) is filled in. The key of a
// table (TABLE-KEY) is given as the key itself or as the SHORT-NAME of
// the row. A name in values that is no parameter is an error.
//
// What Decoding.Values returns for a message gives the bytes of the
// message again, as long as every parameter of it had a physical
// value: one that had none (Decoded.Problem) is not among the values
// and is written like one that is left out. Bits that no value depends on
// may differ, and where the file gives a conversion its own way back
// (COMPU-PHYS-TO-INTERNAL), that one is used as it is written: if it is
// not the exact reverse, as it easily is not for whole numbers, whose
// division drops the fraction, other bytes come out.
func (m *Message) Encode(values map[string]interface{}) ([]byte, error) {
	e := &encoder{view: m.view, db: m.view.db}
	if _, _, err := e.members(m.Element, 0, values); err != nil {
		return nil, err
	}
	for _, slot := range e.waiting {
		return nil, fmt.Errorf("parameter %s: no value, and no parameter whose length it names", slot.name)
	}
	return e.pdu, nil
}

// EncodeRequest puts a request of the service together, see
// Message.Encode.
func (c *DiagComm) EncodeRequest(values map[string]interface{}) ([]byte, error) {
	m := c.Request()
	if m == nil {
		return nil, fmt.Errorf("%s has no request", c.ShortName)
	}
	return m.Encode(values)
}

// maxMessage is the longest message that is put together, in bytes. A
// description that asks for more (a position, a size, a number of
// items) is taken for wrong before memory is taken for it.
const maxMessage = 1 << 24

// grow makes the message at least n bytes long.
func (e *encoder) grow(n int) error {
	if n < 0 || n > maxMessage {
		return fmt.Errorf("the message would be longer than %d bytes", maxMessage)
	}
	e.pdu = grow(e.pdu, n)
	return nil
}

// members writes the parameters an element holds, see decoder.members.
func (e *encoder) members(holder *Element, base int, values map[string]interface{}) (end, next int, err error) {
	end, cursor := base, base
	list := e.view.params(holder)
	known := 0
	for _, p := range list {
		pos := cursor
		if p.plan.hasPos {
			pos = base + p.plan.pos
		}
		if pos < 0 || pos > maxMessage {
			return end, cursor, fmt.Errorf("parameter %s: the message would be longer than %d bytes", p.ShortName, maxMessage)
		}
		x, given := values[p.ShortName]
		if given {
			known++
		}
		after, err := e.param(p, pos, p.plan.bit, x, given)
		if err != nil {
			return end, cursor, fmt.Errorf("parameter %s: %w", p.ShortName, err)
		}
		if cursor = after; cursor > end {
			end = cursor
		}
	}
	if known < len(values) {
		var unknown []string
		for name := range values {
			if find := func() bool {
				for _, p := range list {
					if p.ShortName == name {
						return true
					}
				}
				return false
			}; !find() {
				unknown = append(unknown, name)
			}
		}
		sort.Strings(unknown)
		return end, cursor, fmt.Errorf("there is no parameter %s", strings.Join(unknown, ", "))
	}
	return end, cursor, nil
}

// fixed checks a value the caller gave for a parameter whose value the
// file fixes.
func fixed(x interface{}, given bool, want Value) error {
	if !given {
		return nil
	}
	if got, err := toValue(x, want.Type); err != nil || !equal(got, want) {
		return fmt.Errorf("its value is fixed to %s", want)
	}
	return nil
}

// param writes one parameter and returns the byte behind it.
func (e *encoder) param(p *Param, pos, bit int, x interface{}, given bool) (int, error) {
	el := p.Element
	switch p.Type {
	case "CODED-CONST", "NRC-CONST":
		coded, err := p.plan.coded, p.plan.codedErr
		if err != nil {
			return 0, fmt.Errorf("DIAG-CODED-TYPE: %v", err)
		}
		t := internalType(coded.base)
		texts := []*Element{el.Child("CODED-VALUE")}
		if p.Type == "NRC-CONST" {
			texts = el.Child("CODED-VALUES").All("CODED-VALUE")
		}
		var v Value
		for i, text := range texts {
			if text == nil {
				continue
			}
			want, err := readValue(text.Text, t)
			if err != nil {
				return 0, fmt.Errorf("CODED-VALUE: %v", err)
			}
			// the first of several, unless the caller names another one
			if i == 0 {
				v = want
			} else if given {
				if got, err := toValue(x, t); err == nil && equal(got, want) {
					v = want
				}
			}
		}
		if v.IsZero() {
			return 0, errors.New("it has no CODED-VALUE")
		}
		if err := fixed(x, given, v); err != nil {
			return 0, err
		}
		return e.pack(coded, pos, bit, v, nil)
	case "RESERVED":
		n, ok := number(el.Child("BIT-LENGTH"))
		if !ok {
			return 0, errors.New("BIT-LENGTH is no number")
		}
		end := pos + byteCount(bit, n)
		return end, e.grow(end) // its bits stay 0
	case "MATCHING-REQUEST-PARAM", "DYNAMIC":
		// bytes that only the caller knows: of the request, or of what was
		// defined at run time
		v, err := toValue(x, ByteField)
		if !given || err != nil {
			return 0, errors.New("it takes its bytes as the value")
		}
		if n, ok := number(el.Child("BYTE-LENGTH")); p.Type != "DYNAMIC" && (!ok || n != len(v.Bytes)) {
			return 0, fmt.Errorf("it takes %d bytes, not %d", n, len(v.Bytes))
		}
		if err := e.grow(pos + len(v.Bytes)); err != nil {
			return 0, err
		}
		copy(e.pdu[pos:], v.Bytes)
		return pos + len(v.Bytes), nil
	case "VALUE", "PHYS-CONST", "SYSTEM", "LENGTH-KEY":
		if p.plan.dop == nil {
			return 0, errors.New("its data object is not found")
		}
		if !isSimple(p.plan.dop) {
			return e.object(p.plan.dop, pos, x, given)
		}
		object, err := p.plan.object, p.plan.objectErr
		if err != nil {
			return 0, err
		}
		switch {
		case p.Type == "PHYS-CONST":
			want, err := readValue(el.Value("PHYS-CONSTANT-VALUE"), object.physical)
			if err != nil {
				return 0, fmt.Errorf("PHYS-CONSTANT-VALUE: %v", err)
			}
			if err := fixed(x, given, want); err != nil {
				return 0, err
			}
			x = want
		case given:
		case p.Type == "LENGTH-KEY":
			// kept free until the parameter it belongs to has its length
			if object.coded.kind != standardLength {
				return 0, errors.New("a LENGTH-KEY whose own length is not fixed")
			}
			end := pos + byteCount(bit, object.coded.bitLength)
			if err := e.grow(end); err != nil {
				return 0, err
			}
			if e.waiting == nil {
				e.waiting = map[*Element]*lengthSlot{}
			}
			e.waiting[el] = &lengthSlot{p.ShortName, object, pos, bit}
			return end, nil
		case el.Child("PHYSICAL-DEFAULT-VALUE") != nil:
			x = el.Value("PHYSICAL-DEFAULT-VALUE")
		case p.Type == "SYSTEM":
			return 0, fmt.Errorf("no value; it is one the program has to supply (%s)", el.Attr("SYSPARAM"))
		default:
			return 0, errors.New("no value, and the file gives no default")
		}
		end, physical, err := e.simple(object, pos, bit, x)
		if err == nil && p.Type == "LENGTH-KEY" {
			if !physical.Type.isInt() || physical.Int < 0 {
				return 0, errors.New("a length is a whole number")
			}
			if e.lengths == nil {
				e.lengths = map[*Element]int{}
			}
			e.lengths[el] = int(physical.Int)
		}
		return end, err
	case "TABLE-KEY":
		return e.tableKey(p, pos, bit, x, given)
	case "TABLE-STRUCT":
		var row *Element
		var chosen bool
		if ref := el.Child("TABLE-KEY-REF"); ref != nil {
			row, chosen = e.rows[e.db.Target(ref)]
		} else {
			row, chosen = e.rowNames[el.Child("TABLE-KEY-SNREF").Attr("SHORT-NAME")]
		}
		if !chosen {
			return 0, errors.New("its TABLE-KEY does not come before it")
		}
		return e.row(row, pos, bit, x, given)
	case "TABLE-ENTRY":
		row := e.db.Target(el.Child("TABLE-ROW-REF"))
		if row == nil || row.Parent() == nil {
			return 0, errors.New("its TABLE-ROW is not found")
		}
		if el.Value("TARGET") != "KEY" {
			return e.row(row, pos, bit, x, given)
		}
		key, err := e.keyObject(row.Parent())
		if err != nil {
			return 0, err
		}
		want, err := readValue(row.Value("KEY"), key.physical)
		if err == nil {
			err = fixed(x, given, want)
		}
		if err != nil {
			return 0, err
		}
		end, _, err := e.simple(key, pos, bit, want)
		return end, err
	}
	return 0, fmt.Errorf("the kind %q of parameter is not known", p.Type)
}

// pack writes an internal value. key is the LENGTH-KEY parameter that
// names the length of the value, nil if none does.
func (e *encoder) pack(coded *codedType, pos, bit int, internal Value, key *Element) (int, error) {
	keyBits, named := -1, false
	if key != nil {
		if keyBits, named = e.lengths[key]; !named {
			keyBits = -1
			if coded.base.isNumber() {
				return 0, errors.New("its length is not known; the parameter that names it (LENGTH-KEY) needs a value")
			}
		}
	}
	pdu, end, length, err := coded.pack(e.pdu, pos, bit, internal, keyBits)
	if err != nil {
		return 0, err
	}
	e.pdu = pdu
	if key != nil && !named {
		// now the length is known: fill in the parameter that names it
		slot := e.waiting[key]
		if slot == nil {
			return 0, errors.New("the parameter that names its length (LENGTH-KEY) does not come before it")
		}
		delete(e.waiting, key)
		if e.lengths == nil {
			e.lengths = map[*Element]int{}
		}
		e.lengths[key] = length
		if _, _, err := e.simple(slot.object, slot.pos, slot.bit, int64(length)); err != nil {
			return 0, fmt.Errorf("its length of %d bits for the parameter %s: %w", length, slot.name, err)
		}
	}
	return end, nil
}

// simple writes a physical value with a simple data object.
func (e *encoder) simple(o *DataObject, pos, bit int, x interface{}) (end int, physical Value, err error) {
	if physical, err = toValue(x, o.physical); err != nil {
		return 0, Value{}, err
	}
	internal, err := o.internalOf(physical)
	if err != nil {
		return 0, Value{}, err
	}
	var key *Element
	if o.coded.kind == paramLength {
		if key = e.db.Target(o.coded.lengthKey); key == nil {
			return 0, Value{}, errors.New("the parameter that names its length (LENGTH-KEY) is not found")
		}
	}
	end, err = e.pack(o.coded, pos, bit, internal, key)
	return end, physical, err
}

// asMap reads the value of a structure.
func asMap(x interface{}, given bool) (map[string]interface{}, error) {
	if !given || x == nil {
		return nil, nil
	}
	if m, ok := x.(map[string]interface{}); ok {
		return m, nil
	}
	return nil, fmt.Errorf("it takes a map of its parameters, not a %T", x)
}

// asList reads the value of a field.
func asList(x interface{}, given bool) ([]map[string]interface{}, error) {
	if !given || x == nil {
		return nil, nil
	}
	switch list := x.(type) {
	case []map[string]interface{}:
		return list, nil
	case []interface{}:
		out := make([]map[string]interface{}, len(list))
		for i := range list {
			m, err := asMap(list[i], true)
			if err != nil {
				return nil, fmt.Errorf("item %d: %v", i+1, err)
			}
			out[i] = m
		}
		return out, nil
	}
	return nil, fmt.Errorf("it takes a slice of maps, one for every item, not a %T", x)
}

// object writes what a complex data object describes.
func (e *encoder) object(el *Element, pos int, x interface{}, given bool) (int, error) {
	if e.depth++; e.depth > maxNesting {
		return 0, fmt.Errorf("data objects are nested more than %d deep", maxNesting)
	}
	defer func() { e.depth-- }()
	switch el.Name {
	case "STRUCTURE", "ENV-DATA":
		values, err := asMap(x, given)
		if err != nil {
			return 0, err
		}
		end, _, err := e.members(el, pos, values)
		if size, sized := number(el.Child("BYTE-SIZE")); sized && err == nil {
			if end > pos+size {
				return 0, fmt.Errorf("its parameters take %d bytes, its BYTE-SIZE is %d", end-pos, size)
			}
			end = pos + size
			err = e.grow(end)
		}
		return end, err
	case "STATIC-FIELD", "DYNAMIC-LENGTH-FIELD", "DYNAMIC-ENDMARKER-FIELD", "END-OF-PDU-FIELD":
		return e.field(el, pos, x, given)
	}
	return 0, fmt.Errorf("a %s cannot be put into a message", el.Name)
}

// field writes the items of a field.
func (e *encoder) field(el *Element, pos int, x interface{}, given bool) (int, error) {
	items, err := asList(x, given)
	if err != nil {
		return 0, err
	}
	item := follow(e.view, el, "BASIC-STRUCTURE-REF", "BASIC-STRUCTURE-SNREF", DOPs)
	if item == nil {
		return 0, errors.New("the structure of its items is not found")
	}
	cursor, least := pos, pos // least: the byte behind what comes before the items
	switch el.Name {
	case "STATIC-FIELD":
		n, ok := number(el.Child("FIXED-NUMBER-OF-ITEMS"))
		size, ok2 := number(el.Child("ITEM-BYTE-SIZE"))
		if !ok || !ok2 || int64(n)*int64(size) > maxMessage {
			return 0, errors.New("FIXED-NUMBER-OF-ITEMS or ITEM-BYTE-SIZE is no number that can be used")
		}
		if given && len(items) != n {
			return 0, fmt.Errorf("it has %d items, not %d", n, len(items))
		}
		if err := e.grow(pos + n*size); err != nil {
			return 0, err
		}
		for i := 0; i < n; i++ {
			var values interface{}
			if i < len(items) {
				values = items[i]
			}
			end, err := e.object(item, pos+i*size, values, i < len(items))
			if err == nil && end > pos+(i+1)*size {
				err = fmt.Errorf("it takes %d bytes, ITEM-BYTE-SIZE is %d", end-pos-i*size, size)
			}
			if err != nil {
				return 0, fmt.Errorf("item %d: %w", i+1, err)
			}
		}
		return pos + n*size, nil
	case "DYNAMIC-LENGTH-FIELD":
		how := el.Child("DETERMINE-NUMBER-OF-ITEMS")
		at, _ := number(how.Child("BYTE-POSITION"))
		bit, _ := number(how.Child("BIT-POSITION"))
		target := e.db.Target(how.Child("DATA-OBJECT-PROP-REF"))
		if target == nil {
			return 0, errors.New("the data object of its number of items is not found")
		}
		count, err := e.db.dataObject(target)
		if err != nil {
			return 0, err
		}
		end, _, err := e.simple(count, pos+at, bit, int64(len(items)))
		if err != nil {
			return 0, fmt.Errorf("the number of items: %w", err)
		}
		offset, _ := number(el.Child("OFFSET"))
		cursor, least = pos+offset, end
	case "END-OF-PDU-FIELD":
		if least, ok := number(el.Child("MIN-NUMBER-OF-ITEMS")); ok && len(items) < least {
			return 0, fmt.Errorf("it has %d items, and at least %d are needed", len(items), least)
		}
		if most, ok := number(el.Child("MAX-NUMBER-OF-ITEMS")); ok && len(items) > most {
			return 0, fmt.Errorf("it has %d items, and at most %d are allowed", len(items), most)
		}
	}
	if err := e.grow(cursor); err != nil {
		return 0, err
	}
	for i := range items {
		end, err := e.object(item, cursor, items[i], true)
		if err != nil {
			return 0, fmt.Errorf("item %d: %w", i+1, err)
		}
		cursor = end
	}
	if cursor < least {
		cursor = least
	}
	if el.Name == "DYNAMIC-ENDMARKER-FIELD" {
		// the mark that ends the items; it is no part of the field, so what
		// comes next starts on it
		link := el.Child("DATA-OBJECT-PROP-REF")
		target := e.db.Target(link)
		if target == nil {
			return 0, errors.New("the data object of its end marker is not found")
		}
		marker, err := e.db.dataObject(target)
		if err != nil {
			return 0, err
		}
		if _, _, err := e.simple(marker, cursor, 0, link.Value("TERMINATION-VALUE")); err != nil {
			return 0, fmt.Errorf("its end marker: %w", err)
		}
	}
	return cursor, nil
}

// keyObject returns the data object of the keys of a table.
func (e *encoder) keyObject(table *Element) (*DataObject, error) {
	target := e.db.Target(table.Child("KEY-DOP-REF"))
	if target == nil {
		return nil, errors.New("the TABLE has no data object for its keys (KEY-DOP-REF)")
	}
	return e.db.dataObject(target)
}

// tableKey writes the key of a table and notes the row it stands for.
func (e *encoder) tableKey(p *Param, pos, bit int, x interface{}, given bool) (int, error) {
	table, row, err := tableOf(e.view, p.Element)
	if err != nil {
		return 0, err
	}
	key, err := e.keyObject(table)
	if err != nil {
		return 0, err
	}
	var want Value
	if row != nil { // the description fixes the row
		if want, err = readValue(row.Value("KEY"), key.physical); err != nil {
			return 0, fmt.Errorf("KEY: %v", err)
		}
		if name, isText := x.(string); !isText || name != row.ShortName() {
			if err := fixed(x, given, want); err != nil {
				return 0, err
			}
		}
	} else {
		if !given {
			return 0, errors.New("no value; it takes the key or the SHORT-NAME of a row of the TABLE")
		}
		got, convErr := toValue(x, key.physical)
		name, _ := x.(string)
		for _, r := range rowsOf(e.db, table) {
			k, err := readValue(r.Value("KEY"), key.physical)
			if err != nil {
				continue
			}
			if (convErr == nil && equal(k, got)) || (name != "" && r.ShortName() == name) {
				row, want = r, k
				break
			}
		}
		if row == nil {
			return 0, fmt.Errorf("the TABLE has no row with the key or the SHORT-NAME %v", x)
		}
	}
	if e.rows == nil {
		e.rows, e.rowNames = map[*Element]*Element{}, map[string]*Element{}
	}
	e.rows[p.Element], e.rowNames[p.ShortName] = row, row
	end, _, err := e.simple(key, pos, bit, want)
	return end, err
}

// row writes the data of a table row.
func (e *encoder) row(row *Element, pos, bit int, x interface{}, given bool) (int, error) {
	target := follow(e.view, row, "STRUCTURE-REF", "STRUCTURE-SNREF", DOPs)
	if target == nil {
		target = follow(e.view, row, "DATA-OBJECT-PROP-REF", "DATA-OBJECT-PROP-SNREF", DOPs)
	}
	switch {
	case target == nil: // a row without data
		if m, err := asMap(x, given); err != nil || len(m) > 0 {
			return 0, fmt.Errorf("the row %s has no data", row.ShortName())
		}
		return pos, e.grow(pos)
	case !isSimple(target):
		return e.object(target, pos, x, given)
	case !given:
		return 0, errors.New("no value")
	}
	object, err := e.db.dataObject(target)
	if err != nil {
		return 0, err
	}
	end, _, err := e.simple(object, pos, bit, x)
	return end, err
}
