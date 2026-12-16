package odxReader

import (
	"math"
	"testing"
)

func TestValues(t *testing.T) {
	for _, c := range []struct {
		v      Value
		text   string
		number float64
		isNum  bool
		plain  interface{}
	}{
		{Int32Value(-5), "-5", -5, true, int64(-5)},
		{UInt32Value(7), "7", 7, true, int64(7)},
		{Float64Value(1.5), "1.5", 1.5, true, 1.5},
		{Value{Type: Float32, Float: float64(float32(0.1))}, "0.1", float64(float32(0.1)), true, float64(float32(0.1))},
		{TextValue("abc"), "abc", 0, false, "abc"},
		{BytesValue([]byte{0xDE, 0xAD}), "DEAD", 0, false, nil},
		{Value{}, "", 0, false, nil},
	} {
		n, isNum := c.v.Number()
		if c.v.String() != c.text || n != c.number || isNum != c.isNum || c.v.IsZero() != (c.v.Type == "") {
			t.Errorf("%s %q: number %v (%v)", c.v.Type, c.v, n, isNum)
		}
		if c.v.Type != ByteField && c.v.Interface() != c.plain {
			t.Errorf("%s %q as a plain value: %v", c.v.Type, c.v, c.v.Interface())
		}
	}
	// values as files write them
	for _, c := range []struct {
		text string
		t    DataType
		want string // "!" for none
	}{
		{"5", Int32, "5"}, {" -5 ", Int32, "-5"}, {"9223372036854775807", Int32, "9223372036854775807"}, {"9223372036854775808", Int32, "!"}, {"x", Int32, "!"}, {"1.5", Int32, "!"},
		{"5", UInt32, "5"}, {"-5", UInt32, "!"}, {"9223372036854775808", UInt32, "!"}, {"1.5", Float64, "1.5"}, {"1e3", Float32, "1000"}, {"INF", Float64, "+Inf"}, {" -INF ", Float64, "-Inf"},
		{"x", Float64, "!"}, {"any text", ASCIIString, "any text"}, {"", UTF8String, ""}, {"ä", UnicodeString, "ä"}, {"0A0b", ByteField, "0A0B"}, {"", ByteField, ""}, {"0", ByteField, "!"},
		{"xy", ByteField, "!"}, {"5", DataType("A_OTHER"), "!"},
	} {
		v, err := parseValue(c.text, c.t)
		got := v.String()
		if err != nil {
			got = "!"
		}
		if got != c.want || (err == nil && v.Type != internalType(c.t)) {
			t.Errorf("%q as %s: %s %q (%v), want %q", c.text, c.t, v.Type, got, err, c.want)
		}
	}
	// the order of values
	big := Int32Value(0)
	big.Int = math.MaxInt64
	for _, c := range []struct {
		a, b    Value
		order   int
		ordered bool
		ok      bool
	}{
		{Int32Value(1), UInt32Value(2), -1, true, true}, {UInt32Value(2), Int32Value(2), 0, true, true}, {big, Int32Value(-1), 1, true, true}, {Int32Value(-1), big, -1, true, true},
		{Int32Value(1), Float64Value(1.5), -1, true, true}, {Float64Value(2), UInt32Value(1), 1, true, true}, {Float64Value(1), Int32Value(1), 0, true, true},
		{Float64Value(math.NaN()), Int32Value(1), 0, false, false}, {TextValue("a"), TextValue("a"), 0, false, true}, {TextValue("a"), TextValue("b"), 1, false, true},
		{BytesValue([]byte{0, 1}), BytesValue([]byte{1}), 0, true, true}, {BytesValue([]byte{1, 0}), BytesValue([]byte{2}), 1, true, true}, {BytesValue([]byte{1}), BytesValue([]byte{2}), -1, true, true},
		{TextValue("1"), Int32Value(1), 0, false, false}, {BytesValue([]byte{1}), Int32Value(1), 0, false, false}, {Value{}, Value{}, 0, false, false},
	} {
		order, ordered, ok := compare(c.a, c.b)
		if order != c.order || ordered != c.ordered || ok != c.ok || equal(c.a, c.b) != (ok && order == 0) {
			t.Errorf("%s %q and %s %q: %d %v %v", c.a.Type, c.a, c.b.Type, c.b, order, ordered, ok)
		}
	}
	// from one type to another
	for _, c := range []struct {
		v    Value
		to   DataType
		want string
	}{
		{Int32Value(5), UInt32, "5"}, {Int32Value(-5), UInt32, "!"}, {UInt32Value(5), Int32, "5"}, {Int32Value(5), Float64, "5"}, {Int32Value(16777217), Float32, "1.6777216e+07"},
		{Float64Value(2.5), Int32, "3"}, {Float64Value(-2.5), Int32, "-3"}, {Float64Value(2.4), UInt32, "2"}, {Float64Value(-0.4), UInt32, "0"}, {Float64Value(-0.6), UInt32, "!"},
		{Float64Value(1e19), Int32, "!"}, {Float64Value(-1e19), Int32, "!"}, {Float64Value(math.NaN()), Int32, "!"}, {Float64Value(math.Inf(1)), UInt32, "!"}, {Float64Value(0.1), Float32, "0.1"},
		{TextValue("a"), ASCIIString, "a"}, {TextValue("a"), UTF8String, "a"}, {TextValue("5"), Int32, "!"}, {Int32Value(5), UnicodeString, "!"}, {BytesValue([]byte{5}), UInt32, "!"},
		{BytesValue([]byte{5}), ByteField, "05"}, {Value{}, Int32, "!"},
	} {
		got, err := convert(c.v, c.to)
		text := got.String()
		if err != nil {
			text = "!"
		}
		if text != c.want || (err == nil && got.Type != internalType(c.to)) {
			t.Errorf("%s %q as %s: %s %q (%v), want %q", c.v.Type, c.v, c.to, got.Type, text, err, c.want)
		}
	}
	// the values of a program
	for _, c := range []struct {
		x    interface{}
		to   DataType
		want string
	}{
		{int(-1), Int32, "-1"}, {int8(-2), Int32, "-2"}, {int16(-3), Int32, "-3"}, {int32(-4), Int32, "-4"}, {int64(-5), Int32, "-5"}, {uint(1), UInt32, "1"}, {uint8(2), UInt32, "2"}, {uint16(3), UInt32, "3"},
		{uint32(4), UInt32, "4"}, {uint64(5), UInt32, "5"}, {uint64(math.MaxUint64), UInt32, "!"}, {uint8(6), Int32, "6"}, {int(-1), UInt32, "!"}, {float32(1.5), Float64, "1.5"}, {2.5, Int32, "3"},
		{true, UInt32, "1"}, {false, Int32, "0"}, {true, Float64, "1"}, {"7", UInt32, "7"}, {"seven", UnicodeString, "seven"}, {"0102", ByteField, "0102"}, {[]byte{1, 2}, ByteField, "0102"},
		{[]byte{1}, UInt32, "!"}, {UInt32Value(8), Float32, "8"}, {TextValue("x"), UTF8String, "x"}, {nil, UInt32, "!"}, {struct{}{}, UInt32, "!"}, {[]int{1}, ByteField, "!"}, {7, UnicodeString, "!"},
	} {
		got, err := toValue(c.x, c.to)
		text := got.String()
		if err != nil {
			text = "!"
		}
		if text != c.want || (err == nil && got.Type != internalType(c.to)) {
			t.Errorf("%T %v as %s: %s %q (%v), want %q", c.x, c.x, c.to, got.Type, text, err, c.want)
		}
	}
	for _, d := range []DataType{Int32, UInt32, Float32, Float64, ASCIIString, UTF8String, UnicodeString, ByteField} {
		if !d.known() || d.isNumber() != (d.isInt() || d.isFloat()) || (d.isText() && internalType(d) != UnicodeString) || (!d.isText() && internalType(d) != d) {
			t.Errorf("the data type %s", d)
		}
	}
	if DataType("A_OTHER").known() || DataType("").isNumber() {
		t.Error("an unknown data type is known")
	}
}
