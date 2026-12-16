package odxReader

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// DataObject is a simple data object, a DATA-OBJECT-PROP or a DTC-DOP,
// made ready for use. It says how a value lies in a message (the coded
// type), how the internal value that is taken out of the message becomes
// the physical one a person reads (the COMPU-METHOD), and which values
// are valid.
type DataObject struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	Object
	coded    *codedType
	compu    *compuMethod
	physical DataType
	// INTERNAL-CONSTR and PHYS-CONSTR
	internalRange, physicalRange *constraint
	unit                         string
	radix                        string // DISPLAY-RADIX
	precision                    int    // PRECISION, -1 if the file gives none
	dtcs                         []*DTC
	byCode                       map[uint32]*DTC
}

// DTC is a diagnostic trouble code.
type DTC struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	ShortName string
	// TroubleCode is the number of the code, which is what a message
	// holds.
	TroubleCode uint32
	// DisplayCode is the code as people write it (DISPLAY-TROUBLE-CODE),
	// for example P0BBC; "" if the file gives none.
	DisplayCode string
	// Text says what the code means.
	Text string
	// Level is the LEVEL of the code, 0 if the file gives none.
	Level   int
	Element *Element
}

// constraint is an INTERNAL-CONSTR or a PHYS-CONSTR: the range of the
// valid values, and ranges inside it that are something else.
type constraint struct {
	lower, upper compuLimit
	scales       []constraintScale
}

type constraintScale struct {
	lower, upper compuLimit
	validity     string
	label        string // SHORT-LABEL
}

// valid is the VALIDITY of a value that may be used.
const valid = "VALID"

// DataObject returns the simple data object the layer sees under a
// SHORT-NAME, made ready for use. It is an error if the layer sees no
// data object of that name, if the object is a complex one (a
// structure, a field, a multiplexer), or if the file describes it in a
// way that cannot be used.
func (l *Layer) DataObject(shortName string) (*DataObject, error) {
	o, ok := l.Object(DOPs, shortName)
	if !ok {
		return nil, fmt.Errorf("the layer %s sees no data object %s", l.ShortName, shortName)
	}
	return l.db.dataObject(o.Element)
}

// DataObject returns the simple data object of the parameter, made
// ready for use. Parameters without a data object and parameters with a
// complex one (a structure, a field, a multiplexer) have none.
func (p *Param) DataObject() (*DataObject, error) {
	o, ok := p.DOP()
	if !ok {
		return nil, fmt.Errorf("the parameter %s has no data object", p.ShortName)
	}
	return p.view.db.dataObject(o.Element)
}

// made is what the database keeps of an element it made ready.
type made struct {
	object *DataObject
	coded  *codedType
	err    error
}

// childrenOf returns the elements inside an element, none for no
// element.
func childrenOf(e *Element) []*Element {
	if e == nil {
		return nil
	}
	return e.Children
}

// isSimple reports whether an element is a simple data object.
func isSimple(e *Element) bool {
	return e != nil && (e.Name == "DATA-OBJECT-PROP" || e.Name == "DTC-DOP")
}

// dataObject makes a simple data object ready, once for every element.
func (db *Database) dataObject(e *Element) (*DataObject, error) {
	if m, ok := db.ready.Load(e); ok {
		return m.(*made).object, m.(*made).err
	}
	o, err := db.newDataObject(e)
	if err != nil {
		o, err = nil, fmt.Errorf("%s %s: %v", e.Name, e.ShortName(), err)
	}
	m, _ := db.ready.LoadOrStore(e, &made{object: o, err: err})
	return m.(*made).object, m.(*made).err
}

// codedType makes the DIAG-CODED-TYPE of a parameter ready, once for
// every element.
func (db *Database) codedType(e *Element) (*codedType, error) {
	if m, ok := db.ready.Load(e); ok {
		return m.(*made).coded, m.(*made).err
	}
	c, err := newCodedType(e)
	m, _ := db.ready.LoadOrStore(e, &made{coded: c, err: err})
	return m.(*made).coded, m.(*made).err
}

func (db *Database) newDataObject(e *Element) (*DataObject, error) {
	if !isSimple(e) {
		return nil, errors.New("it is no simple data object")
	}
	o := &DataObject{Object: Object{ShortName: e.ShortName(), Element: e, Layer: db.LayerOf(e)}, precision: -1}
	var err error
	if o.coded, err = newCodedType(e.Child("DIAG-CODED-TYPE")); err != nil {
		return nil, fmt.Errorf("DIAG-CODED-TYPE: %v", err)
	}
	internal := internalType(o.coded.base)
	physical := e.Child("PHYSICAL-TYPE")
	o.physical = DataType(physical.Attr("BASE-DATA-TYPE"))
	if o.physical == "" {
		// the type the conversion leads to anyway
		if o.physical = internal; e.Child("COMPU-METHOD").Value("CATEGORY") == textTable {
			o.physical = UnicodeString
		}
	}
	if !o.physical.known() {
		return nil, fmt.Errorf("the physical data type %q is not known", o.physical)
	}
	o.physical = internalType(o.physical)
	o.radix = physical.Attr("DISPLAY-RADIX")
	if n, ok := number(physical.Child("PRECISION")); ok {
		o.precision = n
	}
	if o.compu, err = newCompuMethod(e.Child("COMPU-METHOD"), internal, o.physical); err != nil {
		return nil, fmt.Errorf("COMPU-METHOD: %v", err)
	}
	if o.internalRange, err = newConstraint(e.Child("INTERNAL-CONSTR"), internal); err != nil {
		return nil, fmt.Errorf("INTERNAL-CONSTR: %v", err)
	}
	if o.physicalRange, err = newConstraint(e.Child("PHYS-CONSTR"), o.physical); err != nil {
		return nil, fmt.Errorf("PHYS-CONSTR: %v", err)
	}
	if ref := e.Child("UNIT-REF"); ref != nil {
		if unit := db.Target(ref); unit != nil {
			if o.unit = unit.Value("DISPLAY-NAME"); o.unit == "" {
				o.unit = unit.ShortName()
			}
		}
	}
	if e.Name == "DTC-DOP" {
		o.byCode = map[uint32]*DTC{}
		db.collectDTCs(e, o, nil, map[*Element]bool{})
	}
	return o, nil
}

// collectDTCs gathers the trouble codes of a DTC-DOP: its own, those it
// brings in by a link, and those of the DTC-DOPs it is linked to, less
// the ones such a link leaves out. A code that only documents the work
// on the file (IS-TEMPORARY) is none.
func (db *Database) collectDTCs(e *Element, o *DataObject, without map[string]bool, seen map[*Element]bool) {
	if seen[e] {
		return
	}
	seen[e] = true
	for _, d := range childrenOf(e.Child("DTCS")) {
		if IsRef(d) {
			d = db.Target(d)
		}
		if d == nil || d.Name != "DTC" || d.Attr("IS-TEMPORARY") == "true" || without[d.ShortName()] {
			continue
		}
		code, err := strconv.ParseUint(d.Value("TROUBLE-CODE"), 10, 32)
		if err != nil || o.byCode[uint32(code)] != nil {
			continue
		}
		dtc := &DTC{ShortName: d.ShortName(), TroubleCode: uint32(code), DisplayCode: d.Value("DISPLAY-TROUBLE-CODE"),
			Text: d.Child("TEXT").PlainText(), Element: d}
		dtc.Level, _ = number(d.Child("LEVEL"))
		o.dtcs = append(o.dtcs, dtc)
		o.byCode[dtc.TroubleCode] = dtc
	}
	for _, link := range e.Child("LINKED-DTC-DOPS").All("LINKED-DTC-DOP") {
		target := db.Target(link.Child("DTC-DOP-REF"))
		if target == nil {
			continue
		}
		less := map[string]bool{}
		for name := range without {
			less[name] = true
		}
		for _, ref := range childrenOf(link.Child("NOT-INHERITED-DTC-SNREFS")) {
			less[ref.Attr("SHORT-NAME")] = true
		}
		db.collectDTCs(target, o, less, seen)
	}
}

// newConstraint reads an INTERNAL-CONSTR or a PHYS-CONSTR.
func newConstraint(e *Element, t DataType) (*constraint, error) {
	if e == nil {
		return nil, nil
	}
	c := &constraint{}
	var err error
	if c.lower, err = readLimit(e.Child("LOWER-LIMIT"), t); err != nil {
		return nil, fmt.Errorf("LOWER-LIMIT: %v", err)
	}
	if c.upper, err = readLimit(e.Child("UPPER-LIMIT"), t); err != nil {
		return nil, fmt.Errorf("UPPER-LIMIT: %v", err)
	}
	for i, s := range e.Child("SCALE-CONSTRS").All("SCALE-CONSTR") {
		scale := constraintScale{validity: s.Attr("VALIDITY"), label: s.Value("SHORT-LABEL")}
		if scale.lower, err = readLimit(s.Child("LOWER-LIMIT"), t); err != nil {
			return nil, fmt.Errorf("SCALE-CONSTR %d: LOWER-LIMIT: %v", i+1, err)
		}
		if scale.upper, err = readLimit(s.Child("UPPER-LIMIT"), t); err != nil {
			return nil, fmt.Errorf("SCALE-CONSTR %d: UPPER-LIMIT: %v", i+1, err)
		}
		c.scales = append(c.scales, scale)
	}
	return c, nil
}

// check says what a value is to the constraint: its VALIDITY, and the
// label of the range that says so. A constraint that is nil allows
// every value.
func (c *constraint) check(v Value) (validity, label string) {
	if c == nil {
		return valid, ""
	}
	for i := range c.scales {
		if s := &c.scales[i]; inInterval(s.lower, s.upper, v, false) {
			return s.validity, s.label
		}
	}
	if !inInterval(c.lower, c.upper, v, false) {
		return "NOT-VALID", ""
	}
	return valid, ""
}

// invalidError says that a value is outside what a data object allows.
type invalidError struct {
	what     string // "internal" or "physical"
	value    Value
	validity string
	label    string
}

func (e *invalidError) Error() string {
	text := fmt.Sprintf("the %s value %s is %s", e.what, e.value, e.validity)
	if e.label != "" {
		text += " (" + e.label + ")"
	}
	return text
}

// physicalOf converts an internal value. A value that the data object
// does not allow has no physical value; the error is an *invalidError
// then.
func (o *DataObject) physicalOf(internal Value) (Value, error) {
	if validity, label := o.internalRange.check(internal); validity != valid {
		return Value{}, &invalidError{"internal", internal, validity, label}
	}
	physical, err := o.compu.toPhysical(internal)
	if err != nil {
		return Value{}, err
	}
	if validity, label := o.physicalRange.check(physical); validity != valid {
		return Value{}, &invalidError{"physical", physical, validity, label}
	}
	return physical, nil
}

// internalOf converts a physical value.
func (o *DataObject) internalOf(physical Value) (Value, error) {
	if validity, label := o.physicalRange.check(physical); validity != valid {
		return Value{}, &invalidError{"physical", physical, validity, label}
	}
	internal, err := o.compu.toInternal(physical)
	if err != nil {
		return Value{}, err
	}
	if validity, label := o.internalRange.check(internal); validity != valid {
		return Value{}, &invalidError{"internal", internal, validity, label}
	}
	return internal, nil
}

// CodedType returns the data type the value has in a message.
func (o *DataObject) CodedType() DataType { return o.coded.base }

// PhysicalType returns the data type of the physical value. A text is
// an A_UNICODE2STRING, whatever its coding in the message.
func (o *DataObject) PhysicalType() DataType { return o.physical }

// Category returns the kind of the conversion between the internal and
// the physical value (the CATEGORY of the COMPU-METHOD): IDENTICAL,
// LINEAR, SCALE-LINEAR, TEXTTABLE, TAB-INTP, RAT-FUNC, SCALE-RAT-FUNC
// or COMPUCODE.
func (o *DataObject) Category() string { return o.compu.category }

// Unit returns the unit of the physical value as it is shown to people,
// "" if the data object has none.
func (o *DataObject) Unit() string { return o.unit }

// Texts returns the texts the physical value can be, if the conversion
// is one to text (TEXTTABLE): the choices a person has for a parameter
// of a request. They come in the order of the file.
func (o *DataObject) Texts() []string { return o.compu.texts() }

// DTCs returns the trouble codes of a DTC-DOP, with those of the
// DTC-DOPs it is linked to. A DATA-OBJECT-PROP has none.
func (o *DataObject) DTCs() []*DTC { return append([]*DTC(nil), o.dtcs...) }

// DTC returns the trouble code with a number, nil if the data object
// does not know it.
func (o *DataObject) DTC(troubleCode uint32) *DTC { return o.byCode[troubleCode] }

// ToPhysical converts an internal value into the physical one. It is an
// error if the conversion has no result for the value or if the data
// object says that the value is not valid.
func (o *DataObject) ToPhysical(internal Value) (Value, error) {
	internal, err := convert(internal, o.coded.base)
	if err != nil {
		return Value{}, err
	}
	return o.physicalOf(internal)
}

// ToInternal converts a physical value into the internal one, which is
// what a message holds. The value may be a Value, a number, a text,
// bytes or a truth value; a text for a number is read as the number.
func (o *DataObject) ToInternal(physical interface{}) (Value, error) {
	v, err := toValue(physical, o.physical)
	if err != nil {
		return Value{}, err
	}
	return o.internalOf(v)
}

// Format writes a physical value the way the data object wants it
// shown: a float with its PRECISION, a whole number in its
// DISPLAY-RADIX. The unit is not part of the text.
func (o *DataObject) Format(v Value) string {
	switch {
	case v.Type.isFloat() && o.precision >= 0:
		return strconv.FormatFloat(v.Float, 'f', o.precision, 64)
	case v.Type.isInt() && v.Int >= 0:
		switch o.radix {
		case "HEX":
			return "0x" + strings.ToUpper(strconv.FormatInt(v.Int, 16))
		case "BIN":
			return "0b" + strconv.FormatInt(v.Int, 2)
		case "OCT":
			return "0o" + strconv.FormatInt(v.Int, 8)
		}
	}
	return v.String()
}
