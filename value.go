package odxReader

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// DataType is one of the data types of ODX.
type DataType string

// The data types of ODX. A value in a message has any of them (its
// coded type). An internal or a physical value has no A_ASCIISTRING or
// A_UTF8STRING: a text that was decoded is an A_UNICODE2STRING.
const (
	Int32         DataType = "A_INT32"
	UInt32        DataType = "A_UINT32"
	Float32       DataType = "A_FLOAT32"
	Float64       DataType = "A_FLOAT64"
	ASCIIString   DataType = "A_ASCIISTRING"
	UTF8String    DataType = "A_UTF8STRING"
	UnicodeString DataType = "A_UNICODE2STRING"
	ByteField     DataType = "A_BYTEFIELD"
)

func (t DataType) isInt() bool    { return t == Int32 || t == UInt32 }
func (t DataType) isFloat() bool  { return t == Float32 || t == Float64 }
func (t DataType) isNumber() bool { return t.isInt() || t.isFloat() }
func (t DataType) isText() bool   { return t == ASCIIString || t == UTF8String || t == UnicodeString }

func (t DataType) known() bool {
	return t.isNumber() || t.isText() || t == ByteField
}

// Value is a value of one of the data types: the internal value that was
// taken out of a message, or the physical value a conversion made of it.
// The zero Value is no value.
type Value struct {
	Type DataType
	// Int is the value of an A_INT32 or an A_UINT32. An A_UINT32 of 2^63
	// or more does not fit: such a value in a message has a Problem (see
	// Decoded), and one given for a request is refused.
	Int int64
	// Float is the value of an A_FLOAT32 or an A_FLOAT64.
	Float float64
	// Text is the value of a string.
	Text string
	// Bytes is the value of an A_BYTEFIELD.
	Bytes []byte
}

// Int32Value, UInt32Value, Float64Value, TextValue and BytesValue make
// values, for example for a request.
func Int32Value(v int32) Value     { return Value{Type: Int32, Int: int64(v)} }
func UInt32Value(v uint32) Value   { return Value{Type: UInt32, Int: int64(v)} }
func Float64Value(v float64) Value { return Value{Type: Float64, Float: v} }
func TextValue(v string) Value     { return Value{Type: UnicodeString, Text: v} }
func BytesValue(v []byte) Value    { return Value{Type: ByteField, Bytes: v} }

// IsZero reports whether v is no value.
func (v Value) IsZero() bool { return v.Type == "" }

// Number returns a numerical value as a float.
func (v Value) Number() (float64, bool) {
	switch {
	case v.Type.isInt():
		return float64(v.Int), true
	case v.Type.isFloat():
		return v.Float, true
	}
	return 0, false
}

// String writes the value the way an ODX file writes values: numbers in
// decimal, a byte field in hexadecimal digits.
func (v Value) String() string {
	switch {
	case v.Type.isInt():
		return strconv.FormatInt(v.Int, 10)
	case v.Type == Float32:
		return strconv.FormatFloat(v.Float, 'g', -1, 32)
	case v.Type == Float64:
		return strconv.FormatFloat(v.Float, 'g', -1, 64)
	case v.Type.isText():
		return v.Text
	case v.Type == ByteField:
		return strings.ToUpper(hex.EncodeToString(v.Bytes))
	}
	return ""
}

// parseValue reads a value the way an ODX file writes it.
func parseValue(text string, t DataType) (Value, error) {
	switch {
	case t == Int32:
		n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		if err != nil {
			return Value{}, fmt.Errorf("%q is no %s", text, t)
		}
		return Value{Type: t, Int: n}, nil
	case t == UInt32:
		n, err := strconv.ParseUint(strings.TrimSpace(text), 10, 63)
		if err != nil {
			return Value{}, fmt.Errorf("%q is no %s", text, t)
		}
		return Value{Type: t, Int: int64(n)}, nil
	case t.isFloat():
		f, err := parseFloat(text)
		if err != nil {
			return Value{}, fmt.Errorf("%q is no %s", text, t)
		}
		return Value{Type: t, Float: f}, nil
	case t.isText():
		return Value{Type: UnicodeString, Text: text}, nil
	case t == ByteField:
		b, err := parseHexDigits([]byte(text))
		if err != nil {
			return Value{}, fmt.Errorf("%q is no %s", text, t)
		}
		return Value{Type: t, Bytes: b}, nil
	}
	return Value{}, fmt.Errorf("the data type %q is not known", t)
}

// parseFloat reads a float as XML Schema writes it, which has INF and
// NaN in capitals of its own.
func parseFloat(text string) (float64, error) {
	text = strings.TrimSpace(text)
	switch text {
	case "INF":
		return math.Inf(1), nil
	case "-INF":
		return math.Inf(-1), nil
	}
	return strconv.ParseFloat(text, 64)
}

// internalType is the type of the internal value of a coded type: a text
// of any coding is a text.
func internalType(coded DataType) DataType {
	if coded.isText() {
		return UnicodeString
	}
	return coded
}

// compare compares two values of types that can be compared with each
// other. ordered is false for texts, which are equal or not and nothing
// else. Byte fields are compared as numbers, the last byte counting
// least, whatever their lengths.
func compare(a, b Value) (order int, ordered, ok bool) {
	switch {
	case a.Type.isInt() && b.Type.isInt():
		switch { // not by the difference, which may leave the range of 64 bits
		case a.Int < b.Int:
			return -1, true, true
		case a.Int > b.Int:
			return 1, true, true
		}
		return 0, true, true
	case a.Type.isNumber() && b.Type.isNumber():
		x, _ := a.Number()
		y, _ := b.Number()
		switch {
		case x < y:
			return -1, true, true
		case x > y:
			return 1, true, true
		case x == y:
			return 0, true, true
		}
		return 0, false, false // a NaN
	case a.Type.isText() && b.Type.isText():
		if a.Text == b.Text {
			return 0, false, true
		}
		return 1, false, true
	case a.Type == ByteField && b.Type == ByteField:
		x, y := bytes.TrimLeft(a.Bytes, "\x00"), bytes.TrimLeft(b.Bytes, "\x00")
		switch { // as numbers: the longer one is the larger one
		case len(x) < len(y):
			return -1, true, true
		case len(x) > len(y):
			return 1, true, true
		}
		return bytes.Compare(x, y), true, true
	}
	return 0, false, false
}

// equal reports whether two values are the same value.
func equal(a, b Value) bool {
	order, _, ok := compare(a, b)
	return ok && order == 0
}

// maxUInt32 is the largest number the standard gives an A_UINT32.
const maxUInt32 = 1<<32 - 1

// fits reports whether an integer is in the range of an integer type.
// The standard gives its integer types 32 bits, but files have numbers
// of up to 64 under the same names, so the range is the one of 64 bits
// with a sign: an A_UINT32 is a number that is not negative, an A_INT32
// any number.
func fits(n int64, t DataType) bool { return t != UInt32 || n >= 0 }

// convert turns a value into another type: a number into another kind of
// number, rounded to the nearest integer where it has to be and refused
// when it is out of the range; a text into a text.
func convert(v Value, to DataType) (Value, error) {
	to = internalType(to)
	switch {
	case v.Type == to:
		return v, nil
	case v.Type.isInt() && to.isInt():
		if !fits(v.Int, to) {
			return Value{}, fmt.Errorf("%d is out of the range of %s", v.Int, to)
		}
		return Value{Type: to, Int: v.Int}, nil
	case v.Type.isInt() && to.isFloat():
		return roundFloat(float64(v.Int), to), nil
	case v.Type.isFloat() && to.isFloat():
		return roundFloat(v.Float, to), nil
	case v.Type.isFloat() && to.isInt():
		r := math.Round(v.Float) // halves away from zero: 0.5 is 1, 1.5 is 2
		if math.IsNaN(r) || r < -1<<63 || r >= 1<<63 || !fits(int64(r), to) {
			return Value{}, fmt.Errorf("%v is out of the range of %s", v.Float, to)
		}
		return Value{Type: to, Int: int64(r)}, nil
	}
	return Value{}, fmt.Errorf("a value of the type %s is no %s", v.Type, to)
}

// roundFloat gives a float the precision of its type.
func roundFloat(f float64, t DataType) Value {
	if t == Float32 {
		f = float64(float32(f))
	}
	return Value{Type: t, Float: f}
}

// toValue turns what a program hands in into a value of a type: a Value,
// a number, a text, bytes or a truth value. A text for a number or a
// byte field is read the way an ODX file writes values.
func toValue(x any, t DataType) (Value, error) {
	t = internalType(t)
	var v Value
	switch x := x.(type) {
	case Value:
		v = x
	case int:
		v = Value{Type: Int32, Int: int64(x)}
	case int8:
		v = Value{Type: Int32, Int: int64(x)}
	case int16:
		v = Value{Type: Int32, Int: int64(x)}
	case int32:
		v = Value{Type: Int32, Int: int64(x)}
	case int64:
		v = Value{Type: Int32, Int: x}
	case uint:
		v = Value{Type: UInt32, Int: int64(x)}
	case uint8:
		v = Value{Type: UInt32, Int: int64(x)}
	case uint16:
		v = Value{Type: UInt32, Int: int64(x)}
	case uint32:
		v = Value{Type: UInt32, Int: int64(x)}
	case uint64:
		if x > math.MaxInt64 {
			return Value{}, fmt.Errorf("%d is out of the range of %s", x, t)
		}
		v = Value{Type: UInt32, Int: int64(x)}
	case float32:
		v = Value{Type: Float64, Float: float64(x)}
	case float64:
		v = Value{Type: Float64, Float: x}
	case bool:
		v = Value{Type: UInt32}
		if x {
			v.Int = 1
		}
	case string:
		return parseValue(x, t)
	case []byte:
		v = Value{Type: ByteField, Bytes: x}
	default:
		return Value{}, fmt.Errorf("a %T is no value", x)
	}
	if v.Type.isInt() && t.isInt() {
		// the range is what counts, not the type the number has in the program
		if !fits(v.Int, t) {
			return Value{}, fmt.Errorf("%d is out of the range of %s", v.Int, t)
		}
		v.Type = t
	}
	return convert(v, t)
}
