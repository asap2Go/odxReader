package odxReader

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// codedType is a DIAG-CODED-TYPE: how a value lies in a message. It
// takes the internal value out of the bytes of a message (extract) and
// puts one into them (pack), following the sections on data extraction
// and data packing of the standard.
type codedType struct {
	kind      string // the xsi:type
	base      DataType
	encoding  string // "" for the one the data type has by default
	highLow   bool   // the byte that counts most comes first
	bitLength int    // of the value (STANDARD-LENGTH-TYPE) or of the length in front of it (LEADING-LENGTH-INFO-TYPE)
	// BIT-MASK: the bits of the message that belong to the value. For a
	// number it is maskBits, for bytes mask (as long as the value).
	masked    bool
	maskBits  uint64
	mask      []byte
	condensed bool // the value is the masked bits pushed together
	// MIN-MAX-LENGTH-TYPE, in bytes
	minLength, maxLength int
	limited              bool   // there is a MAX-LENGTH
	termination          string // ZERO, HEX-FF or END-OF-PDU
	// PARAM-LENGTH-INFO-TYPE: the link to the parameter that holds the
	// length (LENGTH-KEY-REF)
	lengthKey *Element
}

// The kinds of coded type.
const (
	standardLength = "STANDARD-LENGTH-TYPE"
	leadingLength  = "LEADING-LENGTH-INFO-TYPE"
	minMaxLength   = "MIN-MAX-LENGTH-TYPE"
	paramLength    = "PARAM-LENGTH-INFO-TYPE"
)

// errShort says that a message ends before a value does.
var errShort = errors.New("the message ends before the value does")

// encodings are the codings a data type may have; the first one is its
// default.
var encodings = map[DataType][]string{
	Int32:         {"2C", "1C", "SM"},
	UInt32:        {"NONE", "BCD-P", "BCD-UP"},
	Float32:       {"NONE"},
	Float64:       {"NONE"},
	ASCIIString:   {"ISO-8859-1", "ISO-8859-2", "WINDOWS-1252"},
	UTF8String:    {"UTF-8"},
	UnicodeString: {"UCS-2"},
	ByteField:     {"NONE", "BCD-P", "BCD-UP"},
}

// newCodedType reads a DIAG-CODED-TYPE and refuses what the standard
// does not allow, so that extract and pack need not ask again.
func newCodedType(e *Element) (*codedType, error) {
	if e == nil {
		return nil, errors.New("no DIAG-CODED-TYPE")
	}
	c := &codedType{kind: e.Type(), base: DataType(e.Attr("BASE-DATA-TYPE")), encoding: e.Attr("BASE-TYPE-ENCODING"),
		highLow: e.Attr("IS-HIGHLOW-BYTE-ORDER") != "false", condensed: e.Attr("CONDENSED") == "true"}
	if !c.base.known() {
		return nil, fmt.Errorf("the data type %q is not known", c.base)
	}
	allowed := encodings[c.base]
	if c.encoding == "" || c.encoding == "NONE" || c.encoding == "IEEE754" {
		c.encoding = allowed[0]
	}
	fitsType := false
	for _, a := range allowed {
		fitsType = fitsType || a == c.encoding
	}
	if !fitsType {
		return nil, fmt.Errorf("the encoding %s is not one of %s", c.encoding, c.base)
	}
	unit := 8 // what the length of bytes and texts is a multiple of
	if c.base == UnicodeString {
		unit = 16
	}
	switch c.kind {
	case standardLength:
		n, ok := number(e.Child("BIT-LENGTH"))
		if !ok || n == 0 {
			return nil, errors.New("BIT-LENGTH is no number above 0")
		}
		c.bitLength = n
		value := n // the bits that make the value
		if m := e.Child("BIT-MASK"); m != nil {
			mask, err := parseHexDigits([]byte(m.Text))
			if err != nil {
				return nil, fmt.Errorf("BIT-MASK %q is no hexadecimal number", m.Text)
			}
			c.masked = true
			if c.base.isNumber() {
				if n > 64 {
					return nil, fmt.Errorf("a number of %d bits", n)
				}
				for _, b := range mask {
					if c.maskBits>>56 != 0 {
						return nil, fmt.Errorf("BIT-MASK %s is longer than 64 bits", m.Text)
					}
					c.maskBits = c.maskBits<<8 | uint64(b)
				}
				c.maskBits &= ones(n)
				if c.condensed {
					value = bits.OnesCount64(c.maskBits)
				}
			} else {
				// as long as the value, the last byte under the last byte
				c.mask = make([]byte, n/8)
				for i := 1; i <= len(c.mask) && i <= len(mask); i++ {
					c.mask[len(c.mask)-i] = mask[len(mask)-i]
				}
				if c.condensed {
					return nil, errors.New("a condensed BIT-MASK on a value that is no number")
				}
			}
		}
		switch {
		case c.base.isInt() && (value < 1 || value > 64):
			return nil, fmt.Errorf("%s with %d bits", c.base, value)
		case c.base == Float32 && value != 32, c.base == Float64 && value != 64:
			return nil, fmt.Errorf("%s with %d bits", c.base, value)
		case !c.base.isNumber() && n%unit != 0:
			return nil, fmt.Errorf("%s with %d bits, which is no multiple of %d", c.base, n, unit)
		}
	case leadingLength:
		n, ok := number(e.Child("BIT-LENGTH"))
		if !ok || n == 0 || n > 32 {
			return nil, errors.New("BIT-LENGTH is no number from 1 to 32")
		}
		c.bitLength = n
	case minMaxLength:
		var ok bool
		if c.minLength, ok = number(e.Child("MIN-LENGTH")); !ok {
			return nil, errors.New("MIN-LENGTH is no number")
		}
		if max := e.Child("MAX-LENGTH"); max != nil {
			// files write the largest number they know for "no limit"
			most, err := strconv.ParseUint(strings.TrimSpace(max.Text), 10, 64)
			if err != nil || most < uint64(c.minLength) {
				return nil, errors.New("MAX-LENGTH is no number or below MIN-LENGTH")
			}
			if c.maxLength, c.limited = math.MaxInt32, true; most < math.MaxInt32 {
				c.maxLength = int(most)
			}
		}
		switch c.termination = e.Attr("TERMINATION"); c.termination {
		case "ZERO", "HEX-FF", "END-OF-PDU":
		default:
			return nil, fmt.Errorf("TERMINATION %q is not known", c.termination)
		}
		if c.minLength*8%unit != 0 {
			return nil, fmt.Errorf("%s with a least length that is no multiple of %d bits", c.base, unit)
		}
	case paramLength:
		if c.lengthKey = e.Child("LENGTH-KEY-REF"); !IsLink(c.lengthKey) {
			return nil, errors.New("no LENGTH-KEY-REF")
		}
	default:
		return nil, fmt.Errorf("the kind %q of DIAG-CODED-TYPE is not known", c.kind)
	}
	if (c.kind == leadingLength || c.kind == minMaxLength) && c.base.isNumber() {
		return nil, fmt.Errorf("%s with %s; only bytes and texts have such a length", c.kind, c.base)
	}
	return c, nil
}

// ones returns a number with the n lowest bits set.
func ones(n int) uint64 {
	if n >= 64 {
		return math.MaxUint64
	}
	return 1<<uint(n) - 1
}

// byteCount is the number of bytes that hold bits from a bit position.
func byteCount(bitPos, bitLength int) int { return (bitPos + bitLength + 7) / 8 }

// extractBits takes bitLength bits out of a message. The bytes that
// hold them are read with the byte that counts most first (or last, for
// highLow false); the bit position counts from the bit that counts
// least.
func extractBits(pdu []byte, bytePos, bitPos, bitLength int, highLow bool) (uint64, error) {
	n := byteCount(bitPos, bitLength)
	if bytePos < 0 || bytePos+n > len(pdu) {
		return 0, errShort
	}
	var v uint64
	for k := 0; k < n; k++ { // k counts from the byte that counts least
		b := uint64(pdu[bytePos+k])
		if highLow {
			b = uint64(pdu[bytePos+n-1-k])
		}
		if k == 0 {
			v = b >> uint(bitPos)
		} else {
			v |= b << uint(8*k-bitPos)
		}
	}
	return v & ones(bitLength), nil
}

// mergeBits writes the bits of value that mask names into a message, at
// a bit position; the other bits of the message stay. The message has
// to be long enough.
func mergeBits(pdu []byte, bytePos, bitPos, bitLength int, highLow bool, value, mask uint64) {
	n := byteCount(bitPos, bitLength)
	value &= mask
	for k := 0; k < n; k++ {
		var v, m byte
		if k == 0 {
			v, m = byte(value<<uint(bitPos)), byte(mask<<uint(bitPos))
		} else {
			v, m = byte(value>>uint(8*k-bitPos)), byte(mask>>uint(8*k-bitPos))
		}
		i := bytePos + k
		if highLow {
			i = bytePos + n - 1 - k
		}
		pdu[i] = pdu[i]&^m | v
	}
}

// condense pushes the bits of v that mask names together; expand is the
// way back.
func condense(v, mask uint64) uint64 {
	var out uint64
	for i := uint(0); mask != 0; mask &= mask - 1 {
		if v&(mask&-mask) != 0 {
			out |= 1 << i
		}
		i++
	}
	return out
}

func expand(v, mask uint64) uint64 {
	var out uint64
	for i := uint(0); mask != 0; mask &= mask - 1 {
		if v&(1<<i) != 0 {
			out |= mask & -mask
		}
		i++
	}
	return out
}

// valueBits is the number of bits that make the value of a number.
func (c *codedType) valueBits(bitLength int) int {
	if c.condensed {
		return bits.OnesCount64(c.maskBits)
	}
	return bitLength
}

// extract takes the internal value out of a message. keyBits is the
// length that the parameter of a PARAM-LENGTH-INFO-TYPE gave, in bits.
// end is the byte behind the value and what ends it; length is the
// length of the value in bits.
func (c *codedType) extract(pdu []byte, bytePos, bitPos, keyBits int) (v Value, end, length int, err error) {
	if bytePos < 0 || bytePos > len(pdu) {
		return Value{}, 0, 0, errShort
	}
	if c.base.isNumber() {
		length = c.bitLength
		if c.kind == paramLength {
			length = keyBits
			if (c.base.isInt() && (length < 1 || length > 64)) || (c.base == Float32 && length != 32) || (c.base == Float64 && length != 64) {
				return Value{}, 0, 0, fmt.Errorf("%s with a length of %d bits", c.base, length)
			}
		}
		raw, err := extractBits(pdu, bytePos, bitPos, length, c.highLow)
		if err != nil {
			return Value{}, 0, 0, err
		}
		if c.masked {
			if raw &= c.maskBits; c.condensed {
				raw = condense(raw, c.maskBits)
			}
		}
		v, err = c.decodeNumber(raw, c.valueBits(length))
		return v, bytePos + byteCount(bitPos, length), length, err
	}

	// bytes and texts: whole bytes from a byte edge
	start, count, ended := bytePos, 0, 0 // ended: the bytes of what ends the value
	switch c.kind {
	case standardLength:
		count = c.bitLength / 8
	case paramLength:
		if keyBits < 0 || keyBits%8 != 0 || (c.base == UnicodeString && keyBits%16 != 0) {
			return Value{}, 0, 0, fmt.Errorf("%s with a length of %d bits", c.base, keyBits)
		}
		count = keyBits / 8
	case leadingLength:
		n, err := extractBits(pdu, bytePos, bitPos, c.bitLength, c.highLow)
		if err != nil {
			return Value{}, 0, 0, err
		}
		if n > uint64(len(pdu)) {
			return Value{}, 0, 0, errShort
		}
		start, count, bitPos = bytePos+byteCount(bitPos, c.bitLength), int(n), 0
	case minMaxLength:
		count, ended, err = c.findEnd(pdu[bytePos:])
		if err != nil {
			return Value{}, 0, 0, err
		}
	}
	if bitPos != 0 {
		return Value{}, 0, 0, fmt.Errorf("%s at bit %d; bytes and texts start at a byte", c.base, bitPos)
	}
	if start+count > len(pdu) {
		return Value{}, 0, 0, errShort
	}
	data := pdu[start : start+count]
	if c.masked {
		cut := make([]byte, count)
		for i := range cut {
			cut[i] = data[i] & c.mask[i]
		}
		data = cut
	}
	v, err = c.decodeBytes(data)
	return v, start + count + ended, count * 8, err
}

// findEnd finds how many bytes a value with a least and a greatest
// length takes from the rest of a message, and how many bytes end it.
func (c *codedType) findEnd(rest []byte) (count, ended int, err error) {
	if len(rest) < c.minLength {
		return 0, 0, errShort
	}
	most := len(rest)
	if c.limited && c.maxLength < most {
		most = c.maxLength
	}
	step := 1
	if c.base == UnicodeString {
		step = 2
		most -= most % 2
	}
	if c.termination == "END-OF-PDU" {
		return most, 0, nil
	}
	mark := byte(0x00)
	if c.termination == "HEX-FF" {
		mark = 0xFF
	}
	for i := c.minLength; i+step <= most; i += step {
		if rest[i] == mark && (step == 1 || rest[i+1] == mark) {
			return i, step, nil
		}
	}
	if c.limited && most == c.maxLength {
		return most, 0, nil // the greatest length is reached: nothing ends the value
	}
	// The message ends first. A mark right behind the greatest number of
	// whole characters is still read as the end.
	return most, 0, nil
}

// decodeNumber turns the bits of a number into its value.
func (c *codedType) decodeNumber(raw uint64, n int) (Value, error) {
	switch c.base {
	case UInt32:
		switch c.encoding {
		case "BCD-P", "BCD-UP":
			width := uint(4)
			if c.encoding == "BCD-UP" {
				width = 8
			}
			var value, place uint64 = 0, 1
			for ; raw != 0; raw >>= width {
				digit := raw & (1<<width - 1)
				if digit > 9 {
					return Value{}, fmt.Errorf("%s: %X is no decimal digit", c.encoding, digit)
				}
				value += digit * place
				place *= 10
			}
			return Value{Type: UInt32, Int: int64(value)}, nil
		}
		if raw > math.MaxInt64 {
			return Value{}, fmt.Errorf("the number %d has more than 63 bits", raw)
		}
		return Value{Type: UInt32, Int: int64(raw)}, nil
	case Int32:
		negative := raw>>uint(n-1)&1 == 1
		switch {
		case !negative:
			return Value{Type: Int32, Int: int64(raw)}, nil
		case c.encoding == "SM":
			return Value{Type: Int32, Int: -int64(raw &^ (1 << uint(n-1)))}, nil
		case c.encoding == "1C":
			return Value{Type: Int32, Int: -int64(^raw & ones(n))}, nil
		}
		if n == 64 {
			return Value{Type: Int32, Int: int64(raw)}, nil
		}
		return Value{Type: Int32, Int: int64(raw) - 1<<uint(n)}, nil
	case Float32:
		return Value{Type: Float32, Float: float64(math.Float32frombits(uint32(raw)))}, nil
	}
	return Value{Type: Float64, Float: math.Float64frombits(raw)}, nil
}

// encodeNumber turns a number into its n bits.
func (c *codedType) encodeNumber(v Value, n int) (uint64, error) {
	v, err := convert(v, c.base)
	if err != nil {
		return 0, err
	}
	tooLong := func() error { return fmt.Errorf("%s does not fit into %d bits (%s)", v, n, c.encoding) }
	switch c.base {
	case UInt32:
		switch c.encoding {
		case "BCD-P", "BCD-UP":
			width := 4
			if c.encoding == "BCD-UP" {
				width = 8
			}
			var raw uint64
			rest := uint64(v.Int)
			for shift := 0; rest != 0; shift += width {
				// the last digit may have fewer bits than the others, as
				// long as it fits into them: that is how it is read too
				digit := rest % 10
				if shift >= n || (shift+width > n && digit>>uint(n-shift) != 0) {
					return 0, tooLong()
				}
				raw |= digit << uint(shift)
				rest /= 10
			}
			return raw, nil
		}
		if uint64(v.Int) > ones(n) {
			return 0, tooLong()
		}
		return uint64(v.Int), nil
	case Int32:
		least, most := -int64(1)<<uint(n-1), int64(1)<<uint(n-1)-1
		if c.encoding != "2C" {
			least++ // the two zeros of these codings cost a value
		}
		if v.Int < least || v.Int > most {
			return 0, tooLong()
		}
		switch {
		case v.Int >= 0:
			return uint64(v.Int), nil
		case c.encoding == "SM":
			return uint64(-v.Int) | 1<<uint(n-1), nil
		case c.encoding == "1C":
			return ^uint64(-v.Int) & ones(n), nil
		}
		return uint64(v.Int) & ones(n), nil
	case Float32:
		return uint64(math.Float32bits(float32(v.Float))), nil
	}
	return math.Float64bits(v.Float), nil
}

// iso8859x2 are the characters of the bytes 0xA0 to 0xFF in ISO 8859-2.
var iso8859x2 = [96]rune{
	0x00A0, 0x0104, 0x02D8, 0x0141, 0x00A4, 0x013D, 0x015A, 0x00A7, 0x00A8, 0x0160, 0x015E, 0x0164, 0x0179, 0x00AD, 0x017D, 0x017B,
	0x00B0, 0x0105, 0x02DB, 0x0142, 0x00B4, 0x013E, 0x015B, 0x02C7, 0x00B8, 0x0161, 0x015F, 0x0165, 0x017A, 0x02DD, 0x017E, 0x017C,
	0x0154, 0x00C1, 0x00C2, 0x0102, 0x00C4, 0x0139, 0x0106, 0x00C7, 0x010C, 0x00C9, 0x0118, 0x00CB, 0x011A, 0x00CD, 0x00CE, 0x010E,
	0x0110, 0x0143, 0x0147, 0x00D3, 0x00D4, 0x0150, 0x00D6, 0x00D7, 0x0158, 0x016E, 0x00DA, 0x0170, 0x00DC, 0x00DD, 0x0162, 0x00DF,
	0x0155, 0x00E1, 0x00E2, 0x0103, 0x00E4, 0x013A, 0x0107, 0x00E7, 0x010D, 0x00E9, 0x0119, 0x00EB, 0x011B, 0x00ED, 0x00EE, 0x010F,
	0x0111, 0x0144, 0x0148, 0x00F3, 0x00F4, 0x0151, 0x00F6, 0x00F7, 0x0159, 0x016F, 0x00FA, 0x0171, 0x00FC, 0x00FD, 0x0163, 0x02D9,
}

// character returns the character of a byte in one of the codings with
// one byte for a character.
func character(b byte, encoding string) rune {
	switch {
	case encoding == "ISO-8859-2" && b >= 0xA0:
		return iso8859x2[b-0xA0]
	case encoding == "WINDOWS-1252" && b >= 0x80 && b <= 0x9F:
		return windows1252[b-0x80]
	}
	return rune(b)
}

// decodeBytes turns the bytes of a value into the internal value.
func (c *codedType) decodeBytes(data []byte) (Value, error) {
	switch c.base {
	case ByteField:
		if err := c.checkDigits(data); err != nil {
			return Value{}, err
		}
		return Value{Type: ByteField, Bytes: append([]byte(nil), data...)}, nil
	case UTF8String:
		if !utf8.Valid(data) {
			return Value{}, errors.New("the text is no UTF-8")
		}
		return Value{Type: UnicodeString, Text: string(data)}, nil
	case UnicodeString:
		if len(data)%2 != 0 {
			return Value{}, errors.New("a text of 16-bit characters with an odd number of bytes")
		}
		units := make([]uint16, len(data)/2)
		for i := range units {
			units[i] = uint16(data[2*i])<<8 | uint16(data[2*i+1])
			if !c.highLow {
				units[i] = uint16(data[2*i+1])<<8 | uint16(data[2*i])
			}
		}
		return Value{Type: UnicodeString, Text: string(utf16.Decode(units))}, nil
	}
	plain := true // characters below 0x80 are the same in every coding
	for _, b := range data {
		plain = plain && b < 0x80
	}
	if plain {
		return Value{Type: UnicodeString, Text: string(data)}, nil
	}
	text := make([]rune, len(data))
	for i, b := range data {
		text[i] = character(b, c.encoding)
	}
	return Value{Type: UnicodeString, Text: string(text)}, nil
}

// checkDigits refuses bytes that are no decimal digits where a byte
// field is said to hold some.
func (c *codedType) checkDigits(data []byte) error {
	for _, b := range data {
		if (c.encoding == "BCD-P" && (b>>4 > 9 || b&0xF > 9)) || (c.encoding == "BCD-UP" && b > 9) {
			return fmt.Errorf("%s: %02X is no decimal digit", c.encoding, b)
		}
	}
	return nil
}

// encodeBytes turns an internal value into the bytes of a message.
func (c *codedType) encodeBytes(v Value) ([]byte, error) {
	switch c.base {
	case ByteField:
		if v.Type != ByteField {
			return nil, fmt.Errorf("a value of the type %s is no %s", v.Type, ByteField)
		}
		return v.Bytes, c.checkDigits(v.Bytes)
	}
	if !v.Type.isText() {
		return nil, fmt.Errorf("a value of the type %s is no text", v.Type)
	}
	switch c.base {
	case UTF8String:
		if !utf8.ValidString(v.Text) {
			return nil, errors.New("the text is no UTF-8")
		}
		return []byte(v.Text), nil
	case UnicodeString:
		units := utf16.Encode([]rune(v.Text))
		out := make([]byte, 2*len(units))
		for i, u := range units {
			out[2*i], out[2*i+1] = byte(u>>8), byte(u)
			if !c.highLow {
				out[2*i], out[2*i+1] = byte(u), byte(u>>8)
			}
		}
		return out, nil
	}
	out := make([]byte, 0, len(v.Text))
	for _, r := range v.Text {
		b, ok := c.byteOf(r)
		if !ok {
			return nil, fmt.Errorf("%s has no character %q", c.encoding, r)
		}
		out = append(out, b)
	}
	return out, nil
}

// byteOf returns the byte of a character in a coding with one byte for
// a character.
func (c *codedType) byteOf(r rune) (byte, bool) {
	if r < 0x80 || (r < 0x100 && c.encoding == "ISO-8859-1") {
		return byte(r), true
	}
	for b := 0x80; b < 0x100; b++ {
		if character(byte(b), c.encoding) == r {
			return byte(b), true
		}
	}
	return 0, false
}

// grow makes a message at least n bytes long; new bytes are 0.
func grow(pdu []byte, n int) []byte {
	if n > len(pdu) {
		pdu = append(pdu, make([]byte, n-len(pdu))...)
	}
	return pdu
}

// pack puts an internal value into a message, which grows as needed and
// is returned. keyBits is the length that the parameter of a
// PARAM-LENGTH-INFO-TYPE names, -1 if it is not known yet; then the
// value decides, and length says what the parameter has to name.
func (c *codedType) pack(pdu []byte, bytePos, bitPos int, v Value, keyBits int) (out []byte, end, length int, err error) {
	if c.base.isNumber() {
		length = c.bitLength
		if c.kind == paramLength {
			if length = keyBits; (c.base.isInt() && (length < 1 || length > 64)) || (c.base == Float32 && length != 32) || (c.base == Float64 && length != 64) {
				return pdu, 0, 0, fmt.Errorf("%s with a length of %d bits", c.base, length)
			}
		}
		raw, err := c.encodeNumber(v, c.valueBits(length))
		if err != nil {
			return pdu, 0, 0, err
		}
		mask := ones(length)
		if c.masked {
			if mask = c.maskBits; c.condensed {
				raw = expand(raw, mask)
			}
		}
		end = bytePos + byteCount(bitPos, length)
		pdu = grow(pdu, end)
		mergeBits(pdu, bytePos, bitPos, length, c.highLow, raw, mask)
		return pdu, end, length, nil
	}

	data, err := c.encodeBytes(v)
	if err != nil {
		return pdu, 0, 0, err
	}
	start, mark := bytePos, []byte(nil)
	switch c.kind {
	case standardLength:
		if len(data)*8 != c.bitLength {
			return pdu, 0, 0, fmt.Errorf("the value has %d bytes, the parameter %d", len(data), c.bitLength/8)
		}
	case paramLength:
		if keyBits >= 0 && keyBits != len(data)*8 {
			return pdu, 0, 0, fmt.Errorf("the value has %d bits, its length is given as %d", len(data)*8, keyBits)
		}
	case leadingLength:
		if uint64(len(data)) > ones(c.bitLength) {
			return pdu, 0, 0, fmt.Errorf("a value of %d bytes, and %d bits for its length", len(data), c.bitLength)
		}
		start = bytePos + byteCount(bitPos, c.bitLength)
		pdu = grow(pdu, start)
		mergeBits(pdu, bytePos, bitPos, c.bitLength, c.highLow, uint64(len(data)), ones(c.bitLength))
		bitPos = 0
	case minMaxLength:
		if len(data) < c.minLength || (c.limited && len(data) > c.maxLength) {
			return pdu, 0, 0, fmt.Errorf("a value of %d bytes where %d to %d are allowed", len(data), c.minLength, c.maxLength)
		}
		// what ends the value is written unless the greatest length does
		if c.termination != "END-OF-PDU" && !(c.limited && len(data) == c.maxLength) {
			mark = []byte{0x00}
			if c.termination == "HEX-FF" {
				mark[0] = 0xFF
			}
			if c.base == UnicodeString {
				mark = append(mark, mark[0])
			}
		}
	}
	if bitPos != 0 {
		return pdu, 0, 0, fmt.Errorf("%s at bit %d; bytes and texts start at a byte", c.base, bitPos)
	}
	end = start + len(data) + len(mark)
	pdu = grow(pdu, end)
	if c.masked {
		for i, b := range data {
			pdu[start+i] = pdu[start+i]&^c.mask[i] | b&c.mask[i]
		}
	} else {
		copy(pdu[start:], data)
	}
	copy(pdu[start+len(data):], mark)
	return pdu, end, len(data) * 8, nil
}
