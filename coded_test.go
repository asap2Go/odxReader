package odxReader

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"math/bits"
	"strings"
	"testing"
)

// snippet reads a piece of XML as an element.
func snippet(t testing.TB, text string) *Element {
	t.Helper()
	root, err := parseElements([]byte(`<R xmlns:xsi="` + instanceNamespace + `">` + text + `</R>`))
	if err != nil || len(root.Children) != 1 {
		t.Fatalf("%s: %v", text, err)
	}
	return root.Children[0]
}

// unhex reads bytes written in hexadecimal digits, with spaces between
// them where that reads better.
func unhex(t testing.TB, text string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(text, " ", ""))
	if err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return b
}

// standard writes a STANDARD-LENGTH-TYPE; more are attributes like
// IS-HIGHLOW-BYTE-ORDER="false" and, as the last one, a BIT-MASK
// element.
func standard(base string, bits int, more ...string) string {
	attrs, inside := "", ""
	for _, m := range more {
		if strings.HasPrefix(m, "<") {
			inside += m
		} else {
			attrs += " " + m
		}
	}
	return fmt.Sprintf(`<DIAG-CODED-TYPE BASE-DATA-TYPE="%s"%s xsi:type="STANDARD-LENGTH-TYPE"><BIT-LENGTH>%d</BIT-LENGTH>%s</DIAG-CODED-TYPE>`, base, attrs, bits, inside)
}

const (
	lowHigh  = `IS-HIGHLOW-BYTE-ORDER="false"`
	lengthBy = `<DIAG-CODED-TYPE BASE-DATA-TYPE="%s" xsi:type="PARAM-LENGTH-INFO-TYPE"><LENGTH-KEY-REF ID-REF="K"/></DIAG-CODED-TYPE>`
)

func leading(base string, bits int, attrs string) string {
	return fmt.Sprintf(`<DIAG-CODED-TYPE BASE-DATA-TYPE="%s" %s xsi:type="LEADING-LENGTH-INFO-TYPE"><BIT-LENGTH>%d</BIT-LENGTH></DIAG-CODED-TYPE>`, base, attrs, bits)
}

// minMax writes a MIN-MAX-LENGTH-TYPE; max < 0 is none.
func minMax(base, termination string, min, max int) string {
	s := fmt.Sprintf(`<DIAG-CODED-TYPE BASE-DATA-TYPE="%s" TERMINATION="%s" xsi:type="MIN-MAX-LENGTH-TYPE">`, base, termination)
	if max >= 0 {
		s += fmt.Sprintf(`<MAX-LENGTH>%d</MAX-LENGTH>`, max)
	}
	return s + fmt.Sprintf(`<MIN-LENGTH>%d</MIN-LENGTH></DIAG-CODED-TYPE>`, min)
}

// The values the tests take out of messages. A value that is read is
// also written back: into the message it came from, which has to stay
// what it was, and into a message of other bits, from which it has to
// be read again.
func TestExtractAndPack(t *testing.T) {
	for _, c := range []struct {
		coded     string
		pdu       string
		byte, bit int
		keyBits   int
		want      string // the internal value as Value.String writes it
		end       int
		oneWay    bool // written back, the message is not what it was
	}{
		// whole numbers
		{standard("A_UINT32", 8), "12 34 56", 1, 0, 0, "52", 2, false},
		{standard("A_UINT32", 16), "12 34", 0, 0, 0, "4660", 2, false},
		{standard("A_UINT32", 16, lowHigh), "12 34", 0, 0, 0, "13330", 2, false},
		{standard("A_UINT32", 5), "B5", 0, 3, 0, "22", 1, false},
		{standard("A_UINT32", 1), "08", 0, 3, 0, "1", 1, false},
		{standard("A_UINT32", 12), "AB CD", 0, 4, 0, "2748", 2, false},
		{standard("A_UINT32", 12, lowHigh), "AB CD", 0, 4, 0, "3290", 2, false},
		{standard("A_UINT32", 3), "01 C0", 0, 6, 0, "7", 2, false},
		{standard("A_UINT32", 32), "00 FF FF FF FF", 1, 0, 0, "4294967295", 5, false},
		{standard("A_UINT32", 32), "01 23 45 67 89", 0, 7, 0, "38177487", 5, false}, // five bytes hold the 32 bits
		{standard("A_UINT32", 24, lowHigh), "56 34 12", 0, 0, 0, "1193046", 3, false},
		{standard("A_INT32", 8), "FB", 0, 0, 0, "-5", 1, false},
		{standard("A_INT32", 12), "0F FB", 0, 0, 0, "-5", 2, false},
		{standard("A_INT32", 8, `BASE-TYPE-ENCODING="1C"`), "FA", 0, 0, 0, "-5", 1, false},
		{standard("A_INT32", 8, `BASE-TYPE-ENCODING="SM"`), "85", 0, 0, 0, "-5", 1, false},
		{standard("A_INT32", 8, `BASE-TYPE-ENCODING="SM"`), "05", 0, 0, 0, "5", 1, false},
		{standard("A_INT32", 32), "80 00 00 00", 0, 0, 0, "-2147483648", 4, false},
		{standard("A_INT32", 32), "7F FF FF FF", 0, 0, 0, "2147483647", 4, false},
		// files have whole numbers of more than the 32 bits of the standard
		{standard("A_UINT32", 40), "01 00 00 00 00", 0, 0, 0, "4294967296", 5, false},
		{standard("A_UINT32", 64), "7F FF FF FF FF FF FF FF", 0, 0, 0, "9223372036854775807", 8, false},
		{standard("A_INT32", 64), "FF FF FF FF FF FF FF FE", 0, 0, 0, "-2", 8, false},
		{standard("A_INT32", 64, lowHigh), "00 00 00 00 00 00 00 80", 0, 0, 0, "-9223372036854775808", 8, false},
		{standard("A_INT32", 64, `BASE-TYPE-ENCODING="SM"`), "80 00 00 00 00 00 00 03", 0, 0, 0, "-3", 8, false},
		{standard("A_UINT32", 60), "0F ED CB A9 87 65 43 21", 0, 4, 0, "71737338064426034", 8, false},
		{standard("A_INT32", 64), "0F FF FF FF FF FF FF FF D0", 0, 4, 0, "-3", 9, false}, // nine bytes hold the 64 bits
		{standard("A_UINT32", 64, `BASE-TYPE-ENCODING="BCD-P"`), "12 34 56 78 90 12 34 56", 0, 0, 0, "1234567890123456", 8, false},
		{minMax("A_BYTEFIELD", "END-OF-PDU", 0, -1), "01", 1, 0, 0, "", 1, false},
		{standard("A_UINT32", 16, `BASE-TYPE-ENCODING="BCD-P"`), "20 24", 0, 0, 0, "2024", 2, false},
		{standard("A_UINT32", 16, `BASE-TYPE-ENCODING="BCD-UP"`), "02 07", 0, 0, 0, "27", 2, false},
		// a last digit of two bits: read, and written again, while it fits
		{standard("A_UINT32", 10, `BASE-TYPE-ENCODING="BCD-P"`), "02 30", 0, 0, 0, "230", 2, false},
		{standard("A_UINT32", 16, `<BIT-MASK>0FF0</BIT-MASK>`), "AB CD", 0, 0, 0, "3008", 2, false},
		{standard("A_UINT32", 16, `CONDENSED="true"`, `<BIT-MASK>0F0F</BIT-MASK>`), "A5 C3", 0, 0, 0, "83", 2, false},
		{standard("A_INT32", 8, `CONDENSED="true"`, `<BIT-MASK>F0</BIT-MASK>`), "F7", 0, 0, 0, "-1", 1, false},
		{fmt.Sprintf(lengthBy, "A_UINT32"), "AB CD", 0, 0, 12, "3021", 2, false},
		// floats
		{standard("A_FLOAT32", 32), "41 20 00 00", 0, 0, 0, "10", 4, false},
		{standard("A_FLOAT32", 32, lowHigh), "00 00 20 41", 0, 0, 0, "10", 4, false},
		{standard("A_FLOAT64", 64), "40 09 21 FB 54 44 2D 18", 0, 0, 0, "3.141592653589793", 8, false},
		{standard("A_FLOAT32", 32), "0C 14 00 00 00", 0, 4, 0, "-12", 5, false},
		// bytes
		{standard("A_BYTEFIELD", 24), "00 DE AD BE", 1, 0, 0, "DEADBE", 4, false},
		{standard("A_BYTEFIELD", 16, `<BIT-MASK>F00F</BIT-MASK>`), "AB CD", 0, 0, 0, "A00D", 2, false},
		{standard("A_BYTEFIELD", 16, `BASE-TYPE-ENCODING="BCD-P"`), "19 99", 0, 0, 0, "1999", 2, false},
		{fmt.Sprintf(lengthBy, "A_BYTEFIELD"), "AA BB CC", 0, 0, 16, "AABB", 2, false},
		{leading("A_BYTEFIELD", 8, ""), "02 AA BB CC", 0, 0, 0, "AABB", 3, false},
		{leading("A_BYTEFIELD", 16, lowHigh), "01 00 AA BB", 0, 0, 0, "AA", 3, false},
		{leading("A_BYTEFIELD", 4, ""), "2F AA BB CC", 0, 4, 0, "AABB", 3, false},
		{leading("A_BYTEFIELD", 8, ""), "00", 0, 0, 0, "", 1, false},
		{minMax("A_BYTEFIELD", "END-OF-PDU", 0, -1), "01 02 03", 1, 0, 0, "0203", 3, false},
		{minMax("A_BYTEFIELD", "END-OF-PDU", 0, 1), "01 02 03", 1, 0, 0, "02", 2, false},
		{minMax("A_BYTEFIELD", "HEX-FF", 1, 8), "01 02 FF 03", 0, 0, 0, "0102", 3, false},
		// texts
		{standard("A_ASCIISTRING", 24), "41 E4 62", 0, 0, 0, "Aäb", 3, false},
		{standard("A_ASCIISTRING", 16, `BASE-TYPE-ENCODING="ISO-8859-2"`), "A1 E8", 0, 0, 0, "Ąč", 2, false},
		{standard("A_ASCIISTRING", 16, `BASE-TYPE-ENCODING="WINDOWS-1252"`), "80 E4", 0, 0, 0, "€ä", 2, false},
		{standard("A_UTF8STRING", 32), "E2 82 AC 21", 0, 0, 0, "€!", 4, false},
		{standard("A_UNICODE2STRING", 32), "00 41 20 AC", 0, 0, 0, "A€", 4, false},
		{standard("A_UNICODE2STRING", 32, lowHigh), "41 00 AC 20", 0, 0, 0, "A€", 4, false},
		{standard("A_UNICODE2STRING", 32), "D8 3D DE 00", 0, 0, 0, "😀", 4, false}, // a pair of surrogates
		{leading("A_ASCIISTRING", 8, ""), "03 61 62 63 99", 0, 0, 0, "abc", 4, false},
		{leading("A_UNICODE2STRING", 8, ""), "02 00 E4 00", 0, 0, 0, "ä", 3, false},
		{minMax("A_ASCIISTRING", "ZERO", 1, 5), "61 62 00 63", 0, 0, 0, "ab", 3, false},
		{minMax("A_ASCIISTRING", "ZERO", 1, 5), "61 62 63 64 65 66", 0, 0, 0, "abcde", 5, false}, // the greatest length ends it
		{minMax("A_ASCIISTRING", "ZERO", 3, 8), "61 00 62 00", 0, 0, 0, "a\x00b", 4, false},      // no end before the least length
		{minMax("A_ASCIISTRING", "ZERO", 0, -1), "61 62", 0, 0, 0, "ab", 2, true},                // the message ends it
		{minMax("A_ASCIISTRING", "ZERO", 0, 8), "00 61", 0, 0, 0, "", 1, false},
		{minMax("A_UTF8STRING", "HEX-FF", 1, -1), "61 FF 62", 0, 0, 0, "a", 2, false},
		{minMax("A_UNICODE2STRING", "ZERO", 2, 8), "00 61 00 00 00 62", 0, 0, 0, "a", 4, false},
		{minMax("A_UNICODE2STRING", "HEX-FF", 0, -1), "00 61 FF 00 00 62 FF FF", 0, 0, 0, "a＀b", 8, false},
		{minMax("A_UNICODE2STRING", "END-OF-PDU", 0, -1), "00 61 00 62 00", 0, 0, 0, "ab", 4, false}, // half a character is left
	} {
		name := c.coded[strings.Index(c.coded, `BASE-DATA-TYPE="`)+16:]
		name = fmt.Sprintf("%s %s at %d.%d", name[:strings.Index(name, `"`)], c.pdu, c.byte, c.bit)
		coded, err := newCodedType(snippet(t, c.coded))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		pdu := unhex(t, c.pdu)
		v, end, _, err := coded.extract(pdu, c.byte, c.bit, c.keyBits)
		if err != nil || v.String() != c.want || end != c.end || v.Type != internalType(coded.base) {
			t.Errorf("%s: read %s %q to %d (%v), want %q to %d", name, v.Type, v, end, err, c.want, c.end)
			continue
		}
		// written back into its message, the message is what it was
		again, packedEnd, _, err := coded.pack(append([]byte(nil), pdu...), c.byte, c.bit, v, c.keyBits)
		if err != nil || (!bytes.Equal(again, pdu) || packedEnd != c.end) != c.oneWay {
			t.Errorf("%s: written back %X to %d (%v)", name, again, packedEnd, err)
		}
		// written into other bits it is read again, and the bits that are
		// not its own stay: they are what differs between a message of
		// zeros and one of ones after the value was written into both
		var packed [2][]byte
		for i, fill := range []byte{0x00, 0xFF} {
			packed[i], _, _, err = coded.pack(bytes.Repeat([]byte{fill}, c.end), c.byte, c.bit, v, c.keyBits)
			if err != nil {
				t.Errorf("%s: written into %02X: %v", name, fill, err)
				continue
			}
			if got, _, _, err := coded.extract(packed[i], c.byte, c.bit, c.keyBits); err != nil || !equal(got, v) || got.String() != c.want {
				t.Errorf("%s: written into %02X and read again: %q (%v)", name, fill, got, err)
			}
		}
		if coded.base.isNumber() && len(packed[0]) == c.end && len(packed[1]) == c.end {
			own := coded.span(c.keyBits)
			if coded.masked {
				own = bits.OnesCount64(coded.maskBits)
			}
			same := 8 * c.end
			for i := range packed[0] {
				same -= bits.OnesCount8(packed[0][i] ^ packed[1][i])
			}
			if same != own {
				t.Errorf("%s: %d bits were written, the value has %d (%X, %X)", name, same, own, packed[0], packed[1])
			}
		}
	}
}

// span is the number of bits a number takes in a message.
func (c *codedType) span(keyBits int) int {
	if c.kind == paramLength {
		return keyBits
	}
	return c.bitLength
}

// A message into which a text or bytes of no fixed length are written
// gets what ends them.
func TestPackLengths(t *testing.T) {
	for _, c := range []struct {
		coded string
		value Value
		want  string
	}{
		{minMax("A_ASCIISTRING", "ZERO", 1, 5), TextValue("ab"), "61 62 00"},
		{minMax("A_ASCIISTRING", "ZERO", 1, 5), TextValue("abcde"), "61 62 63 64 65"}, // full: nothing ends it
		{minMax("A_ASCIISTRING", "HEX-FF", 0, -1), TextValue(""), "FF"},
		{minMax("A_UNICODE2STRING", "ZERO", 0, 8), TextValue("a"), "00 61 00 00"},
		{minMax("A_UNICODE2STRING", "HEX-FF", 0, 8), TextValue("ab"), "00 61 00 62 FF FF"},
		{minMax("A_BYTEFIELD", "END-OF-PDU", 0, -1), BytesValue([]byte{1, 2}), "01 02"},
		{leading("A_UTF8STRING", 8, ""), TextValue("€"), "03 E2 82 AC"},
		{leading("A_BYTEFIELD", 12, ""), BytesValue([]byte{9}), "00 01 09"},
		{leading("A_UNICODE2STRING", 8, lowHigh), TextValue("ä"), "02 E4 00"},
		{fmt.Sprintf(lengthBy, "A_BYTEFIELD"), BytesValue([]byte{1, 2, 3}), "01 02 03"},
	} {
		coded, err := newCodedType(snippet(t, c.coded))
		if err != nil {
			t.Errorf("%s: %v", c.coded, err)
			continue
		}
		packed, end, length, err := coded.pack(nil, 0, 0, c.value, -1)
		if want := unhex(t, c.want); err != nil || !bytes.Equal(packed, want) || end != len(want) || length != 8*len(mustBytes(coded, c.value)) {
			t.Errorf("%s %q: %X to %d, %d bits (%v), want %X", c.coded, c.value, packed, end, length, err, want)
		}
	}
}

func mustBytes(c *codedType, v Value) []byte {
	b, _ := c.encodeBytes(v)
	return b
}

// Coded types that the standard does not allow are refused when they
// are read, not when a message is.
func TestRefusedCodedTypes(t *testing.T) {
	for _, text := range []string{
		standard("A_INT64", 8),
		standard("A_UINT32", 0),
		standard("A_UINT32", 65),
		standard("A_INT32", 72, `<BIT-MASK>FF</BIT-MASK>`),
		standard("A_FLOAT32", 16),
		standard("A_FLOAT64", 32),
		standard("A_BYTEFIELD", 12),
		standard("A_UNICODE2STRING", 24),
		standard("A_INT32", 8, `BASE-TYPE-ENCODING="BCD-P"`),
		standard("A_ASCIISTRING", 8, `BASE-TYPE-ENCODING="UTF-8"`),
		standard("A_UINT32", 8, `<BIT-MASK>0G</BIT-MASK>`),
		standard("A_UINT32", 70, `CONDENSED="true"`, `<BIT-MASK>0F</BIT-MASK>`),
		standard("A_BYTEFIELD", 16, `CONDENSED="true"`, `<BIT-MASK>0F0F</BIT-MASK>`),
		leading("A_UINT32", 8, ""),
		leading("A_BYTEFIELD", 0, ""),
		leading("A_BYTEFIELD", 40, ""),
		minMax("A_FLOAT32", "ZERO", 0, 4),
		minMax("A_ASCIISTRING", "NONE", 0, 4),
		minMax("A_ASCIISTRING", "ZERO", 5, 4),
		minMax("A_UNICODE2STRING", "ZERO", 1, 4),
		strings.Replace(minMax("A_BYTEFIELD", "ZERO", 1, 4), "<MAX-LENGTH>4<", "<MAX-LENGTH>x<", 1),
		`<DIAG-CODED-TYPE BASE-DATA-TYPE="A_BYTEFIELD" xsi:type="PARAM-LENGTH-INFO-TYPE"/>`,
		`<DIAG-CODED-TYPE BASE-DATA-TYPE="A_BYTEFIELD" xsi:type="MIN-MAX-LENGTH-TYPE" TERMINATION="ZERO"/>`,
		`<DIAG-CODED-TYPE BASE-DATA-TYPE="A_BYTEFIELD" xsi:type="OTHER-TYPE"/>`,
		`<DIAG-CODED-TYPE BASE-DATA-TYPE="A_UINT32"><BIT-LENGTH>8</BIT-LENGTH></DIAG-CODED-TYPE>`,
	} {
		if c, err := newCodedType(snippet(t, text)); err == nil {
			t.Errorf("%s: accepted as %+v", text, c)
		}
	}
	if _, err := newCodedType(nil); err == nil {
		t.Error("no element: accepted")
	}
}

// Messages that do not hold what a coded type describes, and values
// that it cannot hold.
func TestExtractAndPackErrors(t *testing.T) {
	for _, c := range []struct {
		coded     string
		pdu       string
		byte, bit int
		keyBits   int
		short     bool // the error says that the message is too short
		fine      bool // no error at all
	}{
		{standard("A_UINT32", 16), "12", 0, 0, 0, true, false},
		{standard("A_UINT32", 8), "12", 1, 0, 0, true, false},
		{standard("A_UINT32", 8), "12", 5, 0, 0, true, false},
		{standard("A_UINT32", 8), "12", -1, 0, 0, true, false},
		{standard("A_UINT32", 8), "12 34", 0, 1, 0, false, true}, // two bytes hold the bits
		{standard("A_UINT32", 8), "12", 0, 1, 0, true, false},
		{standard("A_BYTEFIELD", 24), "12 34", 0, 0, 0, true, false},
		{standard("A_BYTEFIELD", 8), "12 34", 0, 3, 0, false, false},
		{leading("A_BYTEFIELD", 8, ""), "05 01 02", 0, 0, 0, true, false},
		{leading("A_BYTEFIELD", 32, ""), "FF FF FF FF 01", 0, 0, 0, true, false},
		{leading("A_BYTEFIELD", 8, ""), "", 0, 0, 0, true, false},
		{minMax("A_BYTEFIELD", "ZERO", 3, 8), "01 02", 0, 0, 0, true, false},
		{fmt.Sprintf(lengthBy, "A_BYTEFIELD"), "01 02", 0, 0, 24, true, false},
		{fmt.Sprintf(lengthBy, "A_BYTEFIELD"), "01 02", 0, 0, 12, false, false},
		{fmt.Sprintf(lengthBy, "A_BYTEFIELD"), "01 02", 0, 0, -8, false, false},
		{fmt.Sprintf(lengthBy, "A_UNICODE2STRING"), "01 02", 0, 0, 8, false, false},
		{fmt.Sprintf(lengthBy, "A_UINT32"), "01 02 03 04 05 06 07 08 09", 0, 0, 72, false, false},
		{standard("A_UINT32", 64), "80 00 00 00 00 00 00 00", 0, 0, 0, false, false}, // 64 bits without a sign are more than a number holds
		{fmt.Sprintf(lengthBy, "A_UINT32"), "01 02", 0, 0, 0, false, false},
		{fmt.Sprintf(lengthBy, "A_FLOAT32"), "01 02 03 04", 0, 0, 16, false, false},
		{standard("A_UINT32", 8, `BASE-TYPE-ENCODING="BCD-P"`), "1A", 0, 0, 0, false, false},
		{standard("A_UINT32", 16, `BASE-TYPE-ENCODING="BCD-UP"`), "01 0A", 0, 0, 0, false, false},
		{standard("A_BYTEFIELD", 8, `BASE-TYPE-ENCODING="BCD-UP"`), "10", 0, 0, 0, false, false},
		{standard("A_UTF8STRING", 16), "C3 28", 0, 0, 0, false, false},
	} {
		coded, err := newCodedType(snippet(t, c.coded))
		if err != nil {
			t.Fatalf("%s: %v", c.coded, err)
		}
		v, _, _, err := coded.extract(unhex(t, c.pdu), c.byte, c.bit, c.keyBits)
		switch {
		case c.fine && err != nil:
			t.Errorf("%s from %q: %v", c.coded, c.pdu, err)
		case !c.fine && err == nil:
			t.Errorf("%s from %q at %d.%d: read %q", c.coded, c.pdu, c.byte, c.bit, v)
		case !c.fine && errors.Is(err, errShort) != c.short:
			t.Errorf("%s from %q: %v", c.coded, c.pdu, err)
		}
	}
	for _, c := range []struct {
		coded string
		value Value
		bit   int
	}{
		{standard("A_UINT32", 8), UInt32Value(256), 0},
		{standard("A_UINT32", 8), TextValue("1"), 0},
		{standard("A_UINT32", 8), Float64Value(-1), 0},
		{standard("A_INT32", 8), Int32Value(128), 0},
		{standard("A_INT32", 8), Int32Value(-129), 0},
		{standard("A_INT32", 8, `BASE-TYPE-ENCODING="SM"`), Int32Value(-128), 0},
		{standard("A_INT32", 8, `BASE-TYPE-ENCODING="1C"`), Int32Value(-128), 0},
		{standard("A_UINT32", 8, `BASE-TYPE-ENCODING="BCD-P"`), UInt32Value(100), 0},
		{standard("A_UINT32", 10, `BASE-TYPE-ENCODING="BCD-P"`), UInt32Value(430), 0},
		{standard("A_UINT32", 8, `BASE-TYPE-ENCODING="BCD-P"`), UInt32Value(1000), 0},
		{standard("A_UINT32", 16, `CONDENSED="true"`, `<BIT-MASK>0F0F</BIT-MASK>`), UInt32Value(256), 0},
		{standard("A_BYTEFIELD", 16), BytesValue([]byte{1}), 0},
		{standard("A_BYTEFIELD", 16), TextValue("0102"), 0},
		{standard("A_BYTEFIELD", 8), BytesValue([]byte{1}), 2},
		{standard("A_BYTEFIELD", 8, `BASE-TYPE-ENCODING="BCD-P"`), BytesValue([]byte{0x1A}), 0},
		{standard("A_ASCIISTRING", 8), TextValue("€"), 0},
		{standard("A_ASCIISTRING", 8), BytesValue([]byte{0x41}), 0},
		{standard("A_ASCIISTRING", 8, `BASE-TYPE-ENCODING="ISO-8859-2"`), TextValue("ñ"), 0},
		{standard("A_UTF8STRING", 8), TextValue("\xff"), 0},
		{leading("A_BYTEFIELD", 2, ""), BytesValue([]byte{1, 2, 3, 4}), 0},
		{minMax("A_ASCIISTRING", "ZERO", 2, 3), TextValue("a"), 0},
		{minMax("A_ASCIISTRING", "ZERO", 2, 3), TextValue("abcd"), 0},
		{fmt.Sprintf(lengthBy, "A_UINT32"), UInt32Value(1), 0}, // no length is named
	} {
		coded, err := newCodedType(snippet(t, c.coded))
		if err != nil {
			t.Fatalf("%s: %v", c.coded, err)
		}
		if packed, _, _, err := coded.pack(nil, 0, c.bit, c.value, -1); err == nil {
			t.Errorf("%s: %s %q written as %X", c.coded, c.value.Type, c.value, packed)
		}
	}
	// a length that is named has to be the length of the value
	coded, _ := newCodedType(snippet(t, fmt.Sprintf(lengthBy, "A_BYTEFIELD")))
	if _, _, _, err := coded.pack(nil, 0, 0, BytesValue([]byte{1, 2}), 8); err == nil {
		t.Error("two bytes written where one is named")
	}
	if packed, end, _, err := coded.pack([]byte{9}, 3, 0, BytesValue([]byte{1, 2}), 16); err != nil || !bytes.Equal(packed, []byte{9, 0, 0, 1, 2}) || end != 5 {
		t.Errorf("written behind the end of a message: %X to %d (%v)", packed, end, err)
	}
}

// The single-byte codings: every character that a coding has is read
// and written, and the others are refused.
func TestSingleByteCodings(t *testing.T) {
	for _, encoding := range []string{"ISO-8859-1", "ISO-8859-2", "WINDOWS-1252"} {
		coded, err := newCodedType(snippet(t, standard("A_ASCIISTRING", 8, `BASE-TYPE-ENCODING="`+encoding+`"`)))
		if err != nil {
			t.Fatal(err)
		}
		for b := 0; b < 256; b++ {
			v, _, _, err := coded.extract([]byte{byte(b)}, 0, 0, 0)
			if err != nil || len([]rune(v.Text)) != 1 {
				t.Fatalf("%s %02X: %q (%v)", encoding, b, v.Text, err)
			}
			if packed, _, _, err := coded.pack(nil, 0, 0, v, 0); err != nil || len(packed) != 1 || packed[0] != byte(b) {
				t.Errorf("%s %02X: %q written as %X (%v)", encoding, b, v.Text, packed, err)
			}
		}
	}
	if character(0xA1, "ISO-8859-2") != 'Ą' || character(0xFF, "ISO-8859-2") != '˙' || character(0x80, "WINDOWS-1252") != '€' || character(0x80, "ISO-8859-1") != 0x80 {
		t.Error("the tables of characters are not the ones of the codings")
	}
}
