package odxReader

import (
	"archive/zip"
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Conversions at their limits: calculations that leave the range of
// whole numbers, divisions by nothing, tables that are incomplete.
func TestCompuLimits(t *testing.T) {
	const most, least = "9223372036854775807", "-9223372036854775808"
	for _, c := range []struct {
		name               string
		method             string
		internal, physical DataType
		value              string
		back               bool
		want               string // the result, or the error
	}{
		{"a table of texts without a limit", method(textTable, scale("", constText("x")), ""), UInt32, UnicodeString, "1", false, "no COMPU-SCALE holds the value 1"},
		{"a table of texts with a formula", method(textTable, scale("1", coeffs("0 1")), ""), UInt32, UnicodeString, "1", false, "COMPU-SCALE 1 has no COMPU-CONST"},
		{"a sum beyond 64 bits", method(linear, scale("", coeffs("1 1")), ""), Int32, Int32, most, false, "the calculation for " + most + " leaves the range of whole numbers"},
		{"a sum below 64 bits", method(linear, scale("", coeffs("-1 1")), ""), Int32, Int32, least, false, "the calculation for " + least + " leaves the range of whole numbers"},
		{"a product beyond 64 bits", method(linear, scale("", coeffs("0 4")), ""), Int32, Int32, most, false, "the calculation for " + most + " leaves the range of whole numbers"},
		{"a quotient beyond 64 bits", method(linear, scale("", coeffs("0 1", "-1")), ""), Int32, Int32, least, false, "the calculation for " + least + " leaves the range of whole numbers"},
		{"the largest number", method(linear, scale("", coeffs("0 1")), ""), Int32, Int32, most, false, most},
		{"a division by 0", method(linear, scale("", coeffs("0 1", "0")), ""), UInt32, UInt32, "2", false, "the calculation for 2 divides by 0"},
		{"a division by 0 in floats", method(linear, scale("", coeffs("0 0.5", "0")), ""), UInt32, Float64, "2", false, "the calculation for 2 divides by 0"},
		{"back through a curve", method(scaleLinear, scale("[0,10]", coeffs("0 1 1")), ""), UInt32, UInt32, "2", true, "no COMPU-SCALE leads to the value 2"},
		{"back through a division by 0", method(linear, scale("", coeffs("0 1", "0")), ""), UInt32, UInt32, "2", true, "no COMPU-SCALE leads to the value 2"},
		{"back through a division by 0 in floats", method(linear, scale("", coeffs("0 0.5", "0")), ""), UInt32, Float64, "2", true, "no COMPU-SCALE leads to the value 2"},
		{"back beyond 64 bits", method(linear, scale("", coeffs("0 1", "4")), ""), Int32, Int32, "4611686018427387904", true, "no COMPU-SCALE leads to the value 4611686018427387904"},
		{"back above 64 bits", method(linear, scale("", coeffs("-4 1")), ""), Int32, Int32, most, true, "no COMPU-SCALE leads to the value " + most},
		{"back below 64 bits", method(linear, scale("", coeffs("4 1")), ""), Int32, Int32, least, true, "no COMPU-SCALE leads to the value " + least},
		{"back to the largest number", method(linear, scale("", coeffs("-4 1")), ""), Int32, Int32, "9223372036854775803", true, most},
	} {
		m, err := newCompuMethod(snippet(t, c.method), c.internal, c.physical)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		var got Value
		if c.back {
			v, _ := parseValue(c.value, c.physical)
			got, err = m.toInternal(v)
		} else {
			v, _ := parseValue(c.value, c.internal)
			got, err = m.toPhysical(v)
		}
		text := got.String()
		if err != nil {
			text = err.Error()
		}
		if text != c.want {
			t.Errorf("%s: %s, want %s", c.name, text, c.want)
		}
	}
	// a table that the file writes from the texts to the numbers
	m, err := newCompuMethod(snippet(t, method(textTable, "", scale("on", constNumber("1"))+scale("off", constNumber("0"))+scale("on", constNumber("2")))), UInt32, UnicodeString)
	if err != nil {
		t.Fatal(err)
	}
	if texts := m.texts(); len(texts) != 2 || texts[0] != "on" || texts[1] != "off" {
		t.Errorf("the texts of a table written backwards: %q", texts)
	}
	if v, err := m.toInternal(TextValue("off")); err != nil || v.Int != 0 {
		t.Errorf("off: %v, %v", v, err)
	}
	if n, ok := polyInt([]int64{math.MaxInt64, 1}, 1); ok {
		t.Errorf("a sum beyond 64 bits is %d", n)
	}
	// coded types
	for _, text := range []string{standard("A_UINT32", 32, `<BIT-MASK>FFFFFFFFFFFFFFFFFF</BIT-MASK>`), standard("A_UINT32", 64, `<BIT-MASK>01FFFFFFFFFFFFFFFF</BIT-MASK>`)} {
		if c, err := newCodedType(snippet(t, text)); err == nil || !strings.Contains(err.Error(), "is longer than 64 bits") {
			t.Errorf("a mask of nine bytes: %+v, %v", c, err)
		}
	}
	c, err := newCodedType(snippet(t, leading("A_UNICODE2STRING", 8, "")))
	if err != nil {
		t.Fatal(err)
	}
	if v, _, _, err := c.extract([]byte{3, 0, 0x41, 0}, 0, 0, 0); err == nil {
		t.Errorf("a text of 16-bit characters in three bytes is %q", v)
	}
}

// Data objects that are incomplete, and trouble codes that come by
// links.
func TestDataObjectLimits(t *testing.T) {
	dtc := func(name, code string) string {
		return part("DTC", name, "", "<TROUBLE-CODE>"+code+"</TROUBLE-CODE><TEXT>"+name+"</TEXT>")
	}
	codes := func(name, dtcs, links string) string {
		return part("DTC-DOP", name, "", standard("A_UINT32", 24)+`<PHYSICAL-TYPE BASE-DATA-TYPE="A_UINT32"/>`+method(identical, "", "")+"<DTCS>"+dtcs+"</DTCS><LINKED-DTC-DOPS>"+links+"</LINKED-DTC-DOPS>")
	}
	linked := func(to string, without ...string) string {
		s := "<LINKED-DTC-DOP><NOT-INHERITED-DTC-SNREFS>"
		for _, name := range without {
			s += `<NOT-INHERITED-DTC-SNREF SHORT-NAME="` + name + `"/>`
		}
		return s + `</NOT-INHERITED-DTC-SNREFS><DTC-DOP-REF ID-REF="` + to + `"/></LINKED-DTC-DOP>`
	}
	limited := func(name, constraint string) string {
		return part("DATA-OBJECT-PROP", name, "", method(identical, "", "")+standard("A_UINT32", 8)+`<PHYSICAL-TYPE BASE-DATA-TYPE="A_UINT32"/>`+constraint)
	}
	spec := "<DTC-DOPS>" +
		codes("Top", dtc("T1", "1")+`<DTC-REF ID-REF="L1"/><DTC-REF ID-REF="Nowhere"/>`+dtc("Twice", "1")+dtc("NoCode", "x"), linked("Middle", "M2")+linked("Nowhere")) +
		codes("Middle", dtc("M1", "11")+dtc("M2", "12"), linked("Bottom")+linked("Top")) +
		codes("Bottom", dtc("B1", "21")+strings.Replace(dtc("M2", "22"), `ID="M2"`, `ID="M2.Bottom"`, 1), "") +
		codes("Library", dtc("L1", "31"), "") +
		"</DTC-DOPS><DATA-OBJECT-PROPS>" +
		part("DATA-OBJECT-PROP", "NoCoded", "", method(identical, "", "")) +
		limited("BadInternal", "<INTERNAL-CONSTR><LOWER-LIMIT>x</LOWER-LIMIT></INTERNAL-CONSTR>") +
		limited("BadPhysical", "<PHYS-CONSTR><UPPER-LIMIT>y</UPPER-LIMIT></PHYS-CONSTR>") +
		limited("Named", `<UNIT-REF ID-REF="U"/>`) + limited("Shown", `<UNIT-REF ID-REF="V"/>`) + limited("Lost", `<UNIT-REF ID-REF="Nowhere"/>`) +
		simpleObject("Bin", method(identical, "", ""), standard("A_UINT32", 8), `A_UINT32" DISPLAY-RADIX="BIN`) +
		simpleObject("Oct", method(identical, "", ""), standard("A_UINT32", 8), `A_UINT32" DISPLAY-RADIX="OCT`) +
		simpleObject("Hex", method(identical, "", ""), standard("A_INT32", 8), `A_INT32" DISPLAY-RADIX="HEX`) +
		"</DATA-OBJECT-PROPS><UNIT-SPEC><UNITS>" + part("UNIT", "U", "", "") + part("UNIT", "V", "", "<DISPLAY-NAME>V</DISPLAY-NAME>") + "</UNITS></UNIT-SPEC>"
	service := oneService(t, spec, "", "")
	l := service.Layer
	object := func(name string) *DataObject {
		o, err := l.DataObject(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return o
	}
	for name, want := range map[string]string{"NoCoded": "DIAG-CODED-TYPE: no DIAG-CODED-TYPE", "BadInternal": `INTERNAL-CONSTR: LOWER-LIMIT: "x" is no A_UINT32`,
		"BadPhysical": `PHYS-CONSTR: UPPER-LIMIT: "y" is no A_UINT32`} {
		if o, err := l.DataObject(name); err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("%s: %+v, %v", name, o, err)
		}
	}
	for name, want := range map[string]string{"Named": "U", "Shown": "V", "Lost": ""} {
		if got := object(name).Unit(); got != want {
			t.Errorf("the unit of %s: %q, want %q", name, got, want)
		}
	}
	for name, want := range map[string]string{"Bin": "0b1100", "Oct": "0o14", "Hex": "0xC"} {
		if got := object(name).Format(UInt32Value(12)); got != want {
			t.Errorf("12 by %s: %s, want %s", name, got, want)
		}
	}
	if got := object("Hex").Format(Int32Value(-12)); got != "-12" {
		t.Errorf("-12 in hexadecimal digits: %s", got)
	}
	// Top has its own codes and one by a link; of Middle all but M2, also
	// below it, where Bottom has another code of that name; and a link
	// back to itself changes nothing
	var got []string
	for _, d := range object("Top").DTCs() {
		got = append(got, fmt.Sprintf("%s=%d", d.ShortName, d.TroubleCode))
	}
	if want := "T1=1 L1=31 M1=11 B1=21"; strings.Join(got, " ") != want {
		t.Errorf("the trouble codes of Top: %s, want %s", strings.Join(got, " "), want)
	}
}

// fieldSpec is a dictionary with a byte, a text for a byte, a data
// object that cannot be used, structures of one and two bytes, and the
// fields that are given.
func fieldSpec(fields ...string) string {
	spec := "<DATA-OBJECT-PROPS>" + byteObject("U8") +
		simpleObject("T", method(textTable, scale("1", constText("one")), ""), standard("A_UINT32", 8), "A_UNICODE2STRING") +
		simpleObject("Bad", method(linear, "", ""), standard("A_UINT32", 8), "A_UINT32") +
		simpleObject("Counted", method(identical, "", ""), leading("A_BYTEFIELD", 8, ""), "A_BYTEFIELD") +
		simpleObject("Sized", method(identical, "", ""), fmt.Sprintf(lengthBy, "A_BYTEFIELD"), "A_BYTEFIELD") +
		"</DATA-OBJECT-PROPS><STRUCTURES>" + structureOf("One", valueOf("X", "U8")) + structureOf("Two", valueOf("X", "U8")+valueOf("Y", "U8")) +
		part("STRUCTURE", "Tight", "", "<BYTE-SIZE>1</BYTE-SIZE><PARAMS>"+valueOf("X", "U8")+valueOf("Y", "U8")+"</PARAMS>") + "</STRUCTURES>"
	groups := map[string]string{}
	var order []string
	for _, f := range fields {
		name := f[1:strings.IndexAny(f, " >")] + "S"
		if _, known := groups[name]; !known {
			order = append(order, name)
		}
		groups[name] += f
	}
	for _, name := range order {
		spec += "<" + name + ">" + groups[name] + "</" + name + ">"
	}
	return spec
}

// counted writes a DYNAMIC-LENGTH-FIELD F of structures One.
func counted(offset, at int, object string) string {
	return part("DYNAMIC-LENGTH-FIELD", "F", "", fmt.Sprintf(`<BASIC-STRUCTURE-REF ID-REF="One"/><OFFSET>%d</OFFSET><DETERMINE-NUMBER-OF-ITEMS><BYTE-POSITION>%d</BYTE-POSITION><DATA-OBJECT-PROP-REF ID-REF="%s"/></DETERMINE-NUMBER-OF-ITEMS>`, offset, at, object))
}

// marked writes a DYNAMIC-ENDMARKER-FIELD F of structures One.
func marked(object, end string) string {
	return part("DYNAMIC-ENDMARKER-FIELD", "F", "", `<BASIC-STRUCTURE-REF ID-REF="One"/><DATA-OBJECT-PROP-REF ID-REF="`+object+`"><TERMINATION-VALUE>`+end+`</TERMINATION-VALUE></DATA-OBJECT-PROP-REF>`)
}

// repeated writes a STATIC-FIELD F.
func repeated(item string, n, size int) string {
	return part("STATIC-FIELD", "F", "", fmt.Sprintf(`<BASIC-STRUCTURE-REF ID-REF="%s"/><FIXED-NUMBER-OF-ITEMS>%d</FIXED-NUMBER-OF-ITEMS><ITEM-BYTE-SIZE>%d</ITEM-BYTE-SIZE>`, item, n, size))
}

// at writes a parameter at a byte of the message.
func at(pos int, kind, name, body string) string {
	return parameter(kind, name, fmt.Sprintf("<BYTE-POSITION>%d</BYTE-POSITION>", pos)+body)
}

// Messages and descriptions at the limits of fields, tables and
// lengths: what is read, and what is written for values.
func TestFieldAndTableLimits(t *testing.T) {
	type values = map[string]interface{}
	items := func(xs ...int) values {
		list := make([]values, len(xs))
		for i, x := range xs {
			list[i] = values{"X": x}
		}
		return values{"A": list}
	}
	const short = "the message ends before the value does"
	const tooLong = "the message would be longer than 16777216 bytes"
	key := `<PARAM xsi:type="LENGTH-KEY" ID="K"><SHORT-NAME>L</SHORT-NAME><DOP-REF ID-REF="%s"/></PARAM>`
	table := func(keyObject string, rows ...string) string {
		body := strings.Join(rows, "")
		if keyObject != "" {
			body = `<KEY-DOP-REF ID-REF="` + keyObject + `"/>` + body
		}
		return part("TABLE", "TB", "", body)
	}
	row := func(name, key, data string) string { return part("TABLE-ROW", name, "", "<KEY>"+key+"</KEY>"+data) }
	for _, c := range []struct {
		name    string
		spec    string
		params  string // of the response that is read and of the request that is written
		pdu     string
		read    string // what is read, or the error; "" reads nothing
		values  values
		written string // the bytes, or the error; "" writes nothing
	}{
		{"items that start behind the message", fieldSpec(counted(5, 0, "U8")), valueOf("A", "F"), "01", "parameter A: " + short, items(9), "01 00 00 00 00 09"},
		{"a number of items behind the items", fieldSpec(counted(0, 1, "U8")), valueOf("A", "F") + valueOf("B", "U8"), "07 01 05", "A = 1\n  [0]\n    X = 7\nB = 5",
			values{"A": []interface{}{values{"X": 7}}, "B": 5}, "07 01 05"},
		{"a number of items that is a text", fieldSpec(counted(1, 0, "T")), valueOf("A", "F"), "01 05", "parameter A: the number of items is no number ()", items(5),
			"parameter A: the number of items: a value of the type A_INT32 is no A_UNICODE2STRING"},
		{"a number of items without a data object", fieldSpec(counted(1, 0, "Nowhere")), valueOf("A", "F"), "01 05", "parameter A: the number of items: its data object is not found", items(5),
			"parameter A: the data object of its number of items is not found"},
		{"a number of items with a data object that cannot be used", fieldSpec(counted(1, 0, "Bad")), valueOf("A", "F"), "", "", items(5),
			"parameter A: DATA-OBJECT-PROP Bad: COMPU-METHOD: LINEAR without COMPU-INTERNAL-TO-PHYS and COMPU-PHYS-TO-INTERNAL"},
		{"items far behind their number", fieldSpec(counted(20000000, 0, "U8")), valueOf("A", "F"), "", "", items(5), "parameter A: " + tooLong},
		{"items larger than their size", fieldSpec(repeated("Two", 2, 1)), valueOf("A", "F"), "01 02", "parameter A: item 2: parameter Y: " + short,
			values{"A": []values{{"X": 1, "Y": 2}, {"X": 3, "Y": 4}}}, "parameter A: item 1: it takes 2 bytes, ITEM-BYTE-SIZE is 1"},
		{"items of a fixed number", fieldSpec(repeated("Two", 2, 3)), valueOf("A", "F"), "01 02 00 03 04 00", "A\n  [0]\n    X = 1\n    Y = 2\n  [1]\n    X = 3\n    Y = 4",
			values{"A": []values{{"X": 1, "Y": 2}, {"X": 3, "Y": 4}}}, "01 02 00 03 04 00"},
		{"another number of items than the fixed one", fieldSpec(repeated("One", 2, 1)), valueOf("A", "F"), "", "", items(5), "parameter A: it has 2 items, not 1"},
		{"a fixed field at the end of what a message may hold", fieldSpec(repeated("One", 1, 1)), at(maxMessage, "VALUE", "A", `<DOP-REF ID-REF="F"/>`), "", "", items(5), "parameter A: " + tooLong},
		{"a parameter behind what a message may hold", fieldSpec(), at(maxMessage+1, "VALUE", "A", `<DOP-REF ID-REF="U8"/>`), "", "", values{"A": 1}, "parameter A: " + tooLong},
		{"bytes of run time behind what a message may hold", "", at(maxMessage, "DYNAMIC", "D", ""), "", "", values{"D": []byte{1}}, "parameter D: " + tooLong},
		{"a length behind what a message may hold", fieldSpec(), fmt.Sprintf(strings.Replace(key, "</SHORT-NAME>", "</SHORT-NAME><BYTE-POSITION>%d</BYTE-POSITION>", 1), maxMessage, "U8"), "", "", nil,
			"parameter L: " + tooLong},
		{"an end marker without a data object", fieldSpec(marked("Nowhere", "255")), valueOf("A", "F"), "01 FF", "parameter A: the data object of its end marker is not found", nil,
			"parameter A: the data object of its end marker is not found"},
		{"an end marker with a data object that cannot be used", fieldSpec(marked("Bad", "255")), valueOf("A", "F"), "01 FF",
			"parameter A: DATA-OBJECT-PROP Bad: COMPU-METHOD: LINEAR without COMPU-INTERNAL-TO-PHYS and COMPU-PHYS-TO-INTERNAL", nil,
			"parameter A: DATA-OBJECT-PROP Bad: COMPU-METHOD: LINEAR without COMPU-INTERNAL-TO-PHYS and COMPU-PHYS-TO-INTERNAL"},
		{"an end marker that is no value", fieldSpec(marked("U8", "x")), valueOf("A", "F"), "01 FF", `parameter A: TERMINATION-VALUE: "x" is no A_UINT32`, nil,
			`parameter A: its end marker: "x" is no A_UINT32`},
		{"items up to an end marker", fieldSpec(marked("U8", "255")), valueOf("A", "F") + valueOf("B", "U8"), "01 02 FF", "A\n  [0]\n    X = 1\n  [1]\n    X = 2\nB = 255", values{"A": items(1, 2)["A"], "B": 255}, "01 02 FF"},
		{"a structure larger than its size", fieldSpec(), valueOf("A", "Tight"), "", "", values{"A": values{"X": 1, "Y": 2}}, "parameter A: its parameters take 2 bytes, its BYTE-SIZE is 1"},
		{"a fixed value the message does not have, where the conversion has none", fieldSpec(), parameter("PHYS-CONST", "P", `<PHYS-CONSTANT-VALUE>one</PHYS-CONSTANT-VALUE><DOP-REF ID-REF="T"/>`), "02",
			"the parameter P is no COMPU-SCALE holds the value 2, not one", values{"P": "two"}, "parameter P: its value is fixed to one"},
		{"a fixed value without a value", "", "", "", "", nil, ""},
		{"a fixed value that is left out", "", parameter("CODED-CONST", "C", standard("A_UINT32", 8)), "", "", nil, "parameter C: it has no CODED-VALUE"},
		{"something that is no data object", "", valueOf("A", "RQ"), "01", "parameter A: a REQUEST is no data object that can be read", values{"A": 1}, "parameter A: a REQUEST cannot be put into a message"},
		{"a length whose own length is not fixed", fieldSpec(), fmt.Sprintf(key, "Counted"), "", "", nil, "parameter L: a LENGTH-KEY whose own length is not fixed"},
		{"a length that is a text", fieldSpec(), fmt.Sprintf(key, "T"), "", "", values{"L": "one"}, "parameter L: a length is a whole number"},
		{"a value whose length no parameter names", fieldSpec(), valueOf("A", "Sized"), "", "", values{"A": []byte{1}}, "parameter A: the parameter that names its length (LENGTH-KEY) is not found"},
		{"the key of a row whose table has no data object for keys", fieldSpec(table("", row("R1", "5", ""))), parameter("TABLE-ENTRY", "K", `<TARGET>KEY</TARGET><TABLE-ROW-REF ID-REF="R1"/>`), "", "", nil,
			"parameter K: the TABLE has no data object for its keys (KEY-DOP-REF)"},
		{"the key of a row that is no value", fieldSpec(table("U8", row("R1", "x", ""))), parameter("TABLE-ENTRY", "K", `<TARGET>KEY</TARGET><TABLE-ROW-REF ID-REF="R1"/>`), "", "", nil,
			`parameter K: "x" is no A_UINT32`},
		{"another key than the one of the row", fieldSpec(table("U8", row("R1", "5", ""))), parameter("TABLE-ENTRY", "K", `<TARGET>KEY</TARGET><TABLE-ROW-REF ID-REF="R1"/>`), "", "", values{"K": 6},
			"parameter K: its value is fixed to 5"},
		{"a fixed row whose key is no value", fieldSpec(table("U8", row("R1", "x", ""))), parameter("TABLE-KEY", "K", `<TABLE-ROW-REF ID-REF="R1"/>`), "", "", nil, `parameter K: KEY: "x" is no A_UINT32`},
		{"a fixed row whose key the conversion does not know", fieldSpec(table("T", row("R1", "one", ""))), parameter("TABLE-KEY", "K", `<TABLE-ROW-REF ID-REF="R1"/>`), "02", "the parameter K is 2, not one",
			values{"K": "R1"}, "01"},
		{"rows whose keys are no values", fieldSpec(table("U8", row("R1", "x", ""), row("R2", "6", ""))), parameter("TABLE-KEY", "K", `<TABLE-REF ID-REF="TB"/>`), "06", "K = 6 -> R2", values{"K": 6}, "06"},
		{"a row with a data object that cannot be used", fieldSpec(table("U8", row("R1", "5", `<DATA-OBJECT-PROP-REF ID-REF="Bad"/>`))),
			parameter("TABLE-KEY", "K", `<TABLE-REF ID-REF="TB"/>`) + parameter("TABLE-STRUCT", "D", `<TABLE-KEY-SNREF SHORT-NAME="K"/>`), "", "", values{"K": 5, "D": 1},
			"parameter D: DATA-OBJECT-PROP Bad: COMPU-METHOD: LINEAR without COMPU-INTERNAL-TO-PHYS and COMPU-PHYS-TO-INTERNAL"},
	} {
		c := c
		if c.params == "" {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			response := c.params
			if c.read == "" {
				response = "" // an ID is given once
			}
			service := oneService(t, c.spec, c.params, response)
			if c.read != "" {
				d, err := service.PosResponses()[0].Decode(unhex(t, c.pdu), nil)
				got := strings.TrimSuffix(d.String(), "\n")
				if err != nil {
					got = err.Error()
				}
				if got != c.read {
					t.Errorf("read: %s\nwant: %s", got, c.read)
				}
			}
			if c.written == "" {
				return
			}
			written, err := service.EncodeRequest(c.values)
			got := strings.ToUpper(fmt.Sprintf("% x", written))
			if err != nil {
				got = err.Error()
			}
			if got != c.written {
				t.Errorf("written: %s\nwant: %s", got, c.written)
			}
		})
	}
}

// A description that makes a message of a few thousand bytes into more
// parameters than any real message has: reading stops.
func TestTooManyParameters(t *testing.T) {
	var many strings.Builder
	for i := 0; i < 200; i++ {
		many.WriteString(at(0, "VALUE", fmt.Sprintf("P%d", i), `<DOP-REF ID-REF="U8"/>`))
	}
	service := oneService(t, "<DATA-OBJECT-PROPS>"+byteObject("U8")+"</DATA-OBJECT-PROPS><STRUCTURES>"+structureOf("Many", many.String())+"</STRUCTURES><END-OF-PDU-FIELDS>"+
		part("END-OF-PDU-FIELD", "F", "", `<BASIC-STRUCTURE-REF ID-REF="Many"/>`)+"</END-OF-PDU-FIELDS>", "", valueOf("A", "F"))
	_, err := service.PosResponses()[0].Decode(make([]byte, 2000), nil)
	if err == nil || !strings.HasSuffix(err.Error(), fmt.Sprintf("the message has more than %d parameters and items", maxNodes)) {
		t.Errorf("400000 parameters: %v", err)
	}
}

// The parts of a flash description that are no numbers or missing.
func TestFlashLimits(t *testing.T) {
	mem := func(segment string) *ECUMem {
		return &ECUMem{Element: snippet(t, "<ECU-MEM><PHYS-MEM><PHYS-SEGMENTS>"+part("PHYS-SEGMENT", "P", "", segment)+"</PHYS-SEGMENTS></PHYS-MEM></ECU-MEM>")}
	}
	for segment, want := range map[string]string{
		"<END-ADDRESS>10</END-ADDRESS>":                                         "PHYS-SEGMENT P: START-ADDRESS is missing",
		"<START-ADDRESS/><SIZE>4</SIZE>":                                        "PHYS-SEGMENT P: START-ADDRESS is empty",
		"<START-ADDRESS>10</START-ADDRESS><END-ADDRESS>1G</END-ADDRESS>":        `PHYS-SEGMENT P: END-ADDRESS "1G" is no hexadecimal number`,
		"<START-ADDRESS>10</START-ADDRESS><SIZE>four</SIZE>":                    `PHYS-SEGMENT P: SIZE "four" is no size`,
		"<FILLBYTE>F</FILLBYTE><START-ADDRESS>10</START-ADDRESS><SIZE>4</SIZE>": `PHYS-SEGMENT P: FILLBYTE: "F" is not made of pairs of hexadecimal digits`,
	} {
		if got, err := mem(segment).PhysSegments(); err == nil || err.Error() != want {
			t.Errorf("%s: %+v, %v", segment, got, err)
		}
	}
	session := func(checksum string) *Session {
		return &Session{Element: snippet(t, "<SESSION><CHECKSUMS>"+part("CHECKSUM", "C", "", checksum)+"</CHECKSUMS></SESSION>")}
	}
	for checksum, want := range map[string]string{
		"<SOURCE-START-ADDRESS>1G</SOURCE-START-ADDRESS>":                                                                  `CHECKSUM C: SOURCE-START-ADDRESS "1G" is no hexadecimal number`,
		"<FILLBYTE>0</FILLBYTE><SOURCE-START-ADDRESS>10</SOURCE-START-ADDRESS><SOURCE-END-ADDRESS>1F</SOURCE-END-ADDRESS>": `CHECKSUM C: FILLBYTE: "0" is not made of pairs of hexadecimal digits`,
	} {
		if got, err := session(checksum).Checksums(); err == nil || err.Error() != want {
			t.Errorf("%s: %+v, %v", checksum, got, err)
		}
	}
	// the data of a block
	bin := "000102030405060708090A0B0C0D0E0F"
	one := hexRecord(0, 0x200, 0x10, 0x11, 0x12, 0x13) + "\n" + hexRecord(1, 0)
	segments := func(s ...string) string { return `<SEGMENTS>` + strings.Join(s, "") + `</SEGMENTS>` }
	for name, c := range map[string]struct{ format, data, block, want string }{
		"a compressed size that is no number":              {"INTEL-HEX", one, segments(segment("S", "0200", "+4", "x")), `DATABLOCK B: SEGMENT S: COMPRESSED-SIZE "x" is no size`},
		"a compressed size that is no number, of a stream": {"BINARY", bin, segments(segment("S", "0", "+4", "x")), `DATABLOCK B: SEGMENT S: COMPRESSED-SIZE "x" is no size`},
		"a segment of a stream without its end":            {"BINARY", bin, segments(segment("S", "0", "", "")), "DATABLOCK B: SEGMENT S: neither SOURCE-END-ADDRESS nor UNCOMPRESSED-SIZE is given"},
		"an offset without a direction":                    {"BINARY", bin, `<TARGET-ADDR-OFFSET/>`, "DATABLOCK B: TARGET-ADDR-OFFSET gives no offset"},
		"an offset without a number":                       {"BINARY", bin, `<TARGET-ADDR-OFFSET><POSITIVE-OFFSET/></TARGET-ADDR-OFFSET>`, "DATABLOCK B: POSITIVE-OFFSET is empty"},
		"an offset of more than 63 bits":                   {"INTEL-HEX", one, `<TARGET-ADDR-OFFSET><POSITIVE-OFFSET>8000000000000000</POSITIVE-OFFSET></TARGET-ADDR-OFFSET>`, "DATABLOCK B: POSITIVE-OFFSET 8000000000000000 is larger than 63 bits"},
		"an offset that is no number":                      {"INTEL-HEX", one, `<TARGET-ADDR-OFFSET><NEGATIVE-OFFSET>-1</NEGATIVE-OFFSET></TARGET-ADDR-OFFSET>`, `DATABLOCK B: NEGATIVE-OFFSET "-1" is no hexadecimal number`},
		"an offset that leads out of the addresses, by name": {"INTEL-HEX", one, segments(segment("S", "0200", "+4", "")) + `<TARGET-ADDR-OFFSET><NEGATIVE-OFFSET>201</NEGATIVE-OFFSET></TARGET-ADDR-OFFSET>`,
			"DATABLOCK B: SEGMENT S: with the offset of the block it lies outside the addresses of 64 bits"},
		"a format that the standard does not have": {"OTHER", bin, "", `DATABLOCK B: FLASHDATA D: the format "OTHER" is not known`},
	} {
		data := flashFile(c.format, c.data, c.block)
		if c.format == "OTHER" {
			data = bytes.Replace(flashFile("BINARY", c.data, c.block), []byte(`SELECTION="BINARY"`), []byte(`SELECTION="OTHER"`), 1)
		}
		db, err := build([]document{{name: "a.odx-f", data: data}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, err := db.ECUMem("M").DataBlock("B").Segments(); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, %v\nwant %s", name, describe(got), err, c.want)
		}
	}
	if pieces, err := parseSRecords([]byte(sRecord(4, 0x10, 1))); err == nil || !strings.Contains(err.Error(), "record type S4 is not known") {
		t.Errorf("a record S4: %v, %v", pieces, err)
	}
}

// rawArchive is an archive with one entry whose data and declared size
// are taken as they are given, and whose checksum is wrong.
func rawArchive(t testing.TB, name string, method uint16, size uint64, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	if _, err := w.Create("folder/"); err != nil {
		t.Fatal(err)
	}
	f, err := w.CreateRaw(&zip.FileHeader{Name: name, Method: method, UncompressedSize64: size, CompressedSize64: uint64(len(data)), CRC32: 0xDEADBEEF})
	if err != nil {
		t.Fatal(err)
	}
	f.Write(data)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Archives and folders that cannot be read: an error, with the name of
// what could not be read.
func TestUnreadableArchives(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		name = filepath.Join(dir, name)
		if err := os.WriteFile(name, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"no archive":               {[]byte("PK is how an archive starts"), "broken.pdx: zip: not a valid zip file"},
		"an entry too large":       {rawArchive(t, "a.odx-d", zip.Store, maxFileSize+1, []byte("<ODX/>")), "a.odx-d: larger than 1073741824 bytes"},
		"an unknown compression":   {rawArchive(t, "a.odx-d", 99, 6, []byte("<ODX/>")), "a.odx-d: zip: unsupported compression algorithm"},
		"data that does not fit":   {rawArchive(t, "a.odx-d", zip.Deflate, 600, []byte("no deflated data")), "a.odx-d: "},
		"a checksum that is wrong": {rawArchive(t, "a.odx-d", zip.Store, 6, []byte("<ODX/>")), "a.odx-d: zip: checksum error"},
	} {
		if db, err := ReadFiles(write("broken.pdx", c.data)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %+v, %v", name, db, err)
		}
	}
	if db, err := ReadFiles(filepath.Join(dir, "gone.odx-d")); err == nil {
		t.Errorf("a file that is gone: %+v", db)
	}
	// the decoder of the standard library reads what the fast reader hands
	// over, in the encodings that need no conversion too
	slow := `<?xml version="1.0" encoding="US-ASCII"?><!DOCTYPE ODX><ODX><FLASH ID="F"><SHORT-NAME>F</SHORT-NAME></FLASH></ODX>`
	if db, err := build([]document{{name: "a.odx-f", data: []byte(slow)}}); err != nil || db.Files[0].ShortName() != "F" {
		t.Errorf("a file with a document type: %v", err)
	}
	// the files an ODX file names, in an archive
	inArchive := func(archive string) *File { return &File{Name: "x.odx-f", origin: origin{archive: archive}} }
	if _, err := inArchive(filepath.Join(dir, "gone.pdx")).beside("a.bin", false); err == nil {
		t.Error("a file of an archive that is gone was read")
	}
	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"an unknown compression":   {rawArchive(t, "a.bin", 99, 6, []byte("123456")), "a.bin: zip: unsupported compression algorithm"},
		"a checksum that is wrong": {rawArchive(t, "a.bin", zip.Store, 6, []byte("123456")), "a.bin: zip: checksum error"},
	} {
		if data, err := inArchive(write("data.pdx", c.data)).beside("a.bin", false); err == nil || err.Error() != c.want {
			t.Errorf("%s: %q, %v", name, data, err)
		}
	}
	// and in a folder that is none: Linux says it is not a folder, Windows
	// that the path does not exist, which is reported as a missing file
	inFolder := &File{Name: "x.odx-f", origin: origin{dir: write("file", nil)}}
	if data, err := inFolder.beside("a.bin", false); err == nil || (runtime.GOOS != "windows" && strings.Contains(err.Error(), "is not there")) {
		t.Errorf("a file inside a file: %q, %v", data, err)
	}
	// a link to a file that is gone is listed and cannot be opened; where
	// links cannot be made there is nothing to try
	if os.Symlink(filepath.Join(dir, "gone.bin"), filepath.Join(dir, "a.bin")) == nil {
		if data, err := (&File{Name: "x.odx-f", origin: origin{dir: dir}}).beside("a.bin", false); err == nil {
			t.Errorf("a link to nothing: %q", data)
		}
	}
}

// Links and elements that belong to no file.
func TestElementsOfNoFile(t *testing.T) {
	db := demo(t)
	if db.FileOf(nil) != nil {
		t.Error("no element is part of a file")
	}
	free := &Element{Name: "DOP-REF", Attrs: []Attr{{Name: "ID-REF", Value: "x"}}}
	if db.Target(free) != nil || db.FileOf(free) != nil {
		t.Error("a link of no file has a target")
	}
	// a service whose request is not there
	text := `<BASE-VARIANTS><BASE-VARIANT ID="B"><SHORT-NAME>B</SHORT-NAME><DIAG-COMMS><DIAG-SERVICE ID="S"><SHORT-NAME>S</SHORT-NAME><REQUEST-REF ID-REF="Nowhere"/></DIAG-SERVICE></DIAG-COMMS></BASE-VARIANT></BASE-VARIANTS>`
	one, err := build([]document{{name: "one.odx-d", data: wrap("One", text)}})
	if err != nil {
		t.Fatal(err)
	}
	service := comm(t, layer(t, one, "B"), "S")
	if service.Request() != nil {
		t.Error("a request that is not there")
	}
	if _, err := service.EncodeRequest(nil); err == nil || err.Error() != "S has no request" {
		t.Errorf("writing a request that is not there: %v", err)
	}
}

// A panic while a file is read becomes an error of that file.
func TestGuarded(t *testing.T) {
	if err := guarded(func() error { return nil }); err != nil {
		t.Error(err)
	}
	var list []int
	if err := guarded(func() error { return fmt.Errorf("%d", list[3]) }); err == nil || !strings.Contains(err.Error(), "index out of range") {
		t.Errorf("a panic: %v", err)
	}
}
