package odxReader

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"
)

// askFlash asks a database for everything its flash files hold.
func askFlash(db *Database) {
	for _, m := range db.ECUMems() {
		m.PhysSegments()
		for _, s := range m.Sessions() {
			s.DataBlocks()
			s.ExpectedIdents()
			s.Checksums()
			s.Securities()
		}
		for _, b := range m.DataBlocks() {
			b.LogicalBlockIndex()
			b.OwnIdents()
			b.Securities()
			b.Filters()
			b.TargetOffset()
			b.Segments()
			if f := b.FlashData(); f != nil {
				f.Source()
			}
		}
	}
	for _, c := range db.MemConnectors() {
		c.ECUMem()
		c.Layers()
		c.IdentDescs()
		for _, d := range c.SessionDescs() {
			d.Session()
			d.DiagCommName()
			d.OwnIdent()
		}
	}
}

// FuzzRead reads any text as an ODX file: it is refused or gives a
// database whose layers and flash data can be asked for everything,
// and reading the same text again gives the same warnings.
func FuzzRead(f *testing.F) {
	for _, name := range append(append([]string{decodeFile}, testFiles...), flashFiles...) {
		data, err := os.ReadFile(name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	f.Add([]byte(`<ODX><FLASH ID="a"/></ODX>`))
	f.Add(flashFile("INTEL-HEX", someHex, `<FILTERS>`+filter("0200", "+4")+`</FILTERS><SEGMENTS>`+segment("X", "0200", "0203", "4")+`</SEGMENTS>`))
	f.Add(wrap("C", `<FUNCTIONAL-GROUPS>`+group("FG_A", "Read", "FG_B")+group("FG_B", "Read", "FG_A")+`</FUNCTIONAL-GROUPS>`))
	f.Add(wrap("C", `<BASE-VARIANTS><BASE-VARIANT ID="B"><SHORT-NAME>B</SHORT-NAME><DIAG-COMMS><DIAG-COMM-REF ID-REF="B"/><DIAG-SERVICE ID="S"><SHORT-NAME>S</SHORT-NAME><REQUEST-REF ID-REF="S"/></DIAG-SERVICE></DIAG-COMMS>
		<REQUESTS><REQUEST ID="R"><SHORT-NAME>R</SHORT-NAME><PARAMS><PARAM xsi:type="VALUE"><SHORT-NAME>P</SHORT-NAME><BYTE-POSITION>1</BYTE-POSITION><DOP-SNREF SHORT-NAME="D"/></PARAM></PARAMS></REQUEST></REQUESTS>
		<PARENT-REFS><PARENT-REF ID-REF="B" DOCREF="C" DOCTYPE="CONTAINER"><NOT-INHERITED-DIAG-COMMS><NOT-INHERITED-DIAG-COMM><DIAG-COMM-SNREF SHORT-NAME="S"/></NOT-INHERITED-DIAG-COMM></NOT-INHERITED-DIAG-COMMS></PARENT-REF></PARENT-REFS></BASE-VARIANT></BASE-VARIANTS>`))
	f.Fuzz(func(t *testing.T, data []byte) {
		db, err := build([]document{{name: "a.odx-d", data: data}})
		if err != nil {
			return
		}
		for _, l := range db.Layers() {
			l.Parents()
			l.Imports()
			for c := Class(0); c < classCount; c++ {
				for _, o := range l.Objects(c) {
					if got, ok := l.Object(c, o.ShortName); !ok || got.Element != o.Element {
						t.Fatalf("%s %s: the %s %s is listed and not found by its name", l.Kind, l.ShortName, c, o.ShortName)
					}
				}
			}
			for _, c := range l.DiagComms() {
				messages := append(c.PosResponses(), c.NegResponses()...)
				if request := c.Request(); request != nil {
					messages = append(messages, request)
				}
				for _, m := range messages {
					for _, p := range m.Params() {
						p.DOP()
						p.BytePosition()
						p.BitPosition()
					}
				}
			}
		}
		askDecode(db, []byte{0x62, 0x10, 0x01, 0x8C, 0x00, 0xFF, 0x7F, 0x80, 0x01, 0x02, 0x03, 0x04})
		askFlash(db)
		for _, f := range db.Files {
			f.Root.walk(func(e *Element) {
				db.Target(e)
				db.LayerOf(e)
				e.PlainText()
			})
		}
		again, err := build([]document{{name: "a.odx-d", data: data}})
		if err != nil {
			t.Fatalf("read once and refused the second time: %v", err)
		}
		first, second := db.Warnings(), again.Warnings()
		if len(first) != len(second) || db.SkippedWarnings() != again.SkippedWarnings() {
			t.Fatalf("%d warnings, then %d", len(first)+db.SkippedWarnings(), len(second)+again.SkippedWarnings())
		}
		for i := range first {
			// the elements are those of two readings: their places are compared
			if first[i].String() != second[i].String() || first[i].Element.path() != second[i].Element.path() {
				t.Fatalf("warning %d: %q, then %q", i, first[i], second[i])
			}
		}
	})
}

// FuzzSegments writes flash data from records with right checksums,
// as Intel HEX or as S-records, and a filter: the segments of the data
// block hold exactly the bytes of the records that the filter lets
// pass, in runs without a gap in the order of the addresses. Data that
// gives an address twice or runs past the last address is refused.
func FuzzSegments(f *testing.F) {
	f.Add([]byte{0, 0x10, 3, 1, 2, 3, 0, 0x13, 2, 4, 5, 0, 0x20, 1, 6}, uint8(0), uint32(0x11), uint16(0x10))
	f.Add([]byte{0, 0x10, 3, 1, 2, 3, 0, 0x12, 2, 4, 5}, uint8(1), uint32(0), uint16(0xFFFF))
	f.Add([]byte{0xFF, 0xFC, 7, 1, 2, 3, 4, 5, 6, 7}, uint8(2), uint32(0xFFFFFF00), uint16(0xFFFF))
	f.Add([]byte{0xFF, 0xF0, 4, 1, 2, 3, 4, 0xFF, 0xF4, 2, 5, 6}, uint8(3), uint32(0xFFFFFFF2), uint16(3))
	f.Fuzz(func(t *testing.T, raw []byte, kind uint8, first uint32, length uint16) {
		last := uint64(first) + uint64(length)
		if last > maxRecordAddress {
			last = maxRecordAddress
		}
		// bit 0 of the kind: S-records; bit 1: at the top of the addresses
		base := uint32(0)
		if kind&2 != 0 {
			base = 0xFFFF0000
		}
		format, text := "INTEL-HEX", hexRecord(4, 0, byte(base>>24), byte(base>>16))+"\n"
		if kind&1 != 0 {
			format, text = "MOTOROLA-S", ""
		}
		want := map[uint64]byte{}
		refused := false
		for len(raw) >= 3 {
			offset, count := uint16(raw[0])<<8|uint16(raw[1]), int(raw[2]&7)
			if raw = raw[3:]; count > len(raw) {
				count = len(raw)
			}
			data := raw[:count]
			raw = raw[count:]
			if kind&1 != 0 {
				text += sRecord(3, base+uint32(offset), data...) + "\n"
			} else {
				text += hexRecord(0, offset, data...) + "\n"
			}
			for i, b := range data {
				address := uint64(base) + uint64(offset) + uint64(i)
				if address > maxRecordAddress {
					refused = true
				} else if address >= uint64(first) && address <= last {
					if _, twice := want[address]; twice {
						refused = true
					}
					want[address] = b
				}
			}
		}
		db, err := build([]document{{name: "a.odx-f", data: flashFile(format, text, `<FILTERS>`+filter(fmt.Sprintf("%X", first), fmt.Sprintf("%X", last))+`</FILTERS>`)}})
		if err != nil {
			t.Fatal(err)
		}
		segments, err := db.ECUMem("M").DataBlock("B").Segments()
		if refused != (err != nil) {
			t.Fatalf("refused: %v, want %v (%v)\n%s", err != nil, refused, err, text)
		}
		got := map[uint64]byte{}
		end := uint64(0)
		for i, s := range segments {
			if len(s.Data) == 0 || uint64(len(s.Data)) != s.UncompressedSize || s.Address != s.SourceAddress || s.ShortName != "" {
				t.Fatalf("segment %d: %+v", i, s)
			}
			if i > 0 && s.Address <= end {
				t.Fatalf("segment %d at %X follows one that ends before %X\n%s", i, s.Address, end, text)
			}
			for j, b := range s.Data {
				got[s.Address+uint64(j)] = b
			}
			end = s.Address + uint64(len(s.Data))
		}
		if err == nil && !reflect.DeepEqual(got, want) {
			t.Fatalf("%d bytes in the segments, %d in the records\n%s", len(got), len(want), text)
		}
	})
}

// FuzzFlashData reads any text as the flash data of a data block, in
// each of the three formats, with a filter and with a segment: it is
// refused or gives segments, the same ones at every call, that hold no
// more bytes than the text can give.
func FuzzFlashData(f *testing.F) {
	f.Add(someHex, uint8(0), uint32(0x1FE), uint16(8))
	f.Add(someS19, uint8(1), uint32(0), uint16(0xFFFF))
	f.Add("0001 02\n0304", uint8(2), uint32(1), uint16(2))
	f.Add(someHex, uint8(4), uint32(0x200), uint16(3))
	f.Add("000102030405", uint8(6), uint32(0x8000), uint16(3))
	f.Fuzz(func(t *testing.T, text string, kind uint8, first uint32, length uint16) {
		var escaped bytes.Buffer
		if err := xml.EscapeText(&escaped, []byte(text)); err != nil {
			t.Skip()
		}
		format := []string{"INTEL-HEX", "MOTOROLA-S", "BINARY", "OTHER"}[kind&3]
		block := `<FILTERS>` + filter(fmt.Sprintf("%X", first), fmt.Sprintf("+%d", length)) + `</FILTERS>`
		if kind&4 != 0 {
			block = `<SEGMENTS>` + segment("X", fmt.Sprintf("%X", first), fmt.Sprintf("+%d", length), "") + `</SEGMENTS>`
		}
		db, err := build([]document{{name: "a.odx-f", data: flashFile(format, escaped.String(), block)}})
		if err != nil {
			t.Skip() // characters that XML does not allow
		}
		b := db.ECUMem("M").DataBlock("B")
		segments, err := b.Segments()
		again, errAgain := b.Segments()
		if (err == nil) != (errAgain == nil) || !reflect.DeepEqual(describe(segments), describe(again)) {
			t.Fatalf("two calls: %q, %v and %q, %v", describe(segments), err, describe(again), errAgain)
		}
		total := 0
		for i, s := range segments {
			total += len(s.Data)
			if uint64(len(s.Data)) > s.UncompressedSize || s.UncompressedSize == 0 || s.UncompressedSize-1 > math.MaxUint64-s.Address {
				t.Fatalf("segment %d: %s", i, describe(segments)[i])
			}
		}
		if total > len(text)/2 {
			t.Fatalf("%d bytes from a text of %d characters", total, len(text))
		}
	})
}

// askDecode makes every simple data object of a database ready and has
// it convert some values, and reads and writes every message.
func askDecode(db *Database, pdu []byte) {
	for _, l := range db.Layers() {
		for _, o := range l.Objects(DOPs) {
			object, err := l.DataObject(o.ShortName)
			if err != nil {
				continue
			}
			object.Unit()
			object.Texts()
			object.DTCs()
			object.DTC(1)
			object.Category()
			for _, v := range []Value{UInt32Value(0), UInt32Value(255), Int32Value(-1), Float64Value(1.5), TextValue("x"), BytesValue([]byte{1, 2}), {}} {
				if physical, err := object.ToPhysical(v); err == nil {
					object.Format(physical)
					object.ToInternal(physical)
				}
				object.ToInternal(v)
			}
		}
		for _, c := range l.DiagComms() {
			c.DecodeRequest(pdu)
			c.EncodeRequest(nil)
			d, err := c.DecodeResponse(pdu, pdu)
			if err != nil {
				continue
			}
			_ = d.String()
			for _, p := range d.Params {
				p.ByteLength()
			}
			// what a message says can be written, or it cannot. A description
			// whose parameters lie over one another may not read what it wrote.
			if again, err := d.Message.Encode(d.Values()); err == nil {
				d.Message.Decode(again, pdu)
			}
		}
	}
}

// complete reports whether every parameter that was read has its
// physical value: none has a Problem instead.
func complete(list []*Decoded) bool {
	for _, d := range list {
		if d.Problem != "" || !complete(d.Children) {
			return false
		}
	}
	return true
}

// FuzzDecode reads any bytes as every message of the test ECU: a
// message is read or refused, and never stops the program. The values
// of a message that was read with a physical value for every parameter
// give, written and read again, the same values.
func FuzzDecode(f *testing.F) {
	db, err := ReadFiles(decodeFile)
	if err != nil {
		f.Fatal(err)
	}
	var messages []*Message
	l := db.Layer("BV_Decode")
	for _, c := range l.DiagComms() {
		messages = append(append(append(messages, c.Request()), c.PosResponses()...), c.NegResponses()...)
	}
	for _, o := range l.Objects(GlobalNegResponses) {
		messages = append(messages, &Message{Element: o.Element, ShortName: o.ShortName, view: l})
	}
	for _, x := range exchanges {
		f.Add(unhex(f, x.response), unhex(f, x.request))
		f.Add(unhex(f, x.request), []byte(nil))
	}
	f.Add([]byte{0x2E, 0x30, 0x00, 0x03, 0x01, 0x02, 0x03, 0x02, 0x00, 0xE4, 0x09}, []byte(nil))
	f.Add([]byte{0x2E, 0x40, 0x00, 0x10, 0x27, 0x7D, 0x00, 0x96, 0x0C, 0xFF, 0xF0, 0x85, 0x00, 0x00, 0x20, 0x41, 0x05, 0x03, 0xF1}, []byte(nil))
	f.Fuzz(func(t *testing.T, pdu, request []byte) {
		for _, m := range messages {
			d, err := m.Decode(pdu, request)
			if d == nil || d.Message != m {
				t.Fatalf("%s: no decoding beside the error %v", m.ShortName, err)
			}
			_ = d.String()
			if err != nil {
				continue
			}
			if len(d.Rest) > len(pdu) {
				t.Fatalf("%s: a rest of %d bytes of a message of %d", m.ShortName, len(d.Rest), len(pdu))
			}
			values := d.Values()
			written, err := m.Encode(values)
			if err != nil || !complete(d.Params) {
				// values without a way back (a text for many numbers, a
				// multiplexer), or a parameter without a value, for which
				// the default of the file is written
				continue
			}
			again, err := m.Decode(written, nil)
			if err != nil {
				t.Fatalf("%s: %X read, written as %X and not read again: %v", m.ShortName, pdu, written, err)
			}
			// a float that is no number is not equal to itself, but it is
			// the same value read again: the texts of the values say so
			if got := again.Values(); !reflect.DeepEqual(got, values) && fmt.Sprint(got) != fmt.Sprint(values) {
				t.Fatalf("%s: %X read as %v, written as %X and read as %v", m.ShortName, pdu, values, written, got)
			}
		}
	})
}

// FuzzDescription reads any text as the data dictionary and the
// parameters of a service, and any bytes as its messages: a
// description is refused, or it reads and writes messages or says why
// not, and never stops the program.
func FuzzDescription(f *testing.F) {
	u8 := byteObject("U8")
	f.Add("<DATA-OBJECT-PROPS>"+u8+"</DATA-OBJECT-PROPS>", valueOf("A", "U8")+parameter("RESERVED", "R", "<BIT-LENGTH>4</BIT-LENGTH>"), []byte{1, 2})
	f.Add("<DATA-OBJECT-PROPS>"+u8+simpleObject("T", method(textTable, scale("[1,4]", constText("one"))+fallback("other", "9"), ""), standard("A_UINT32", 8), "A_UNICODE2STRING")+
		simpleObject("L", method(scaleLinear, pedal, ""), standard("A_INT32", 12, lowHigh), "A_FLOAT64")+"</DATA-OBJECT-PROPS><STRUCTURES>"+structureOf("S", valueOf("X", "T")+valueOf("Y", "L"))+
		"</STRUCTURES><END-OF-PDU-FIELDS>"+part("END-OF-PDU-FIELD", "F", "", `<BASIC-STRUCTURE-REF ID-REF="S"/>`)+"</END-OF-PDU-FIELDS>", valueOf("A", "F"), []byte{1, 2, 3, 4, 5, 6})
	f.Add("<DATA-OBJECT-PROPS>"+u8+simpleObject("Sized", method(identical, "", ""), fmt.Sprintf(lengthBy, "A_BYTEFIELD"), "A_BYTEFIELD")+simpleObject("N", method(identical, "", ""), minMax("A_UTF8STRING", "ZERO", 1, 5), "A_UNICODE2STRING")+
		simpleObject("LL", method(identical, "", ""), leading("A_UNICODE2STRING", 8, ""), "A_UNICODE2STRING")+"</DATA-OBJECT-PROPS>",
		`<PARAM xsi:type="LENGTH-KEY" ID="K"><SHORT-NAME>L</SHORT-NAME><DOP-REF ID-REF="U8"/></PARAM>`+valueOf("A", "Sized")+valueOf("B", "N")+valueOf("C", "LL"), []byte{16, 1, 2, 0x61, 0, 2, 0, 0x62})
	f.Add("<DATA-OBJECT-PROPS>"+u8+"</DATA-OBJECT-PROPS><STRUCTURES>"+structureOf("Two", valueOf("X", "U8")+valueOf("Y", "U8"))+"</STRUCTURES><MUXS>"+part("MUX", "M", "",
		`<BYTE-POSITION>1</BYTE-POSITION><SWITCH-KEY><BYTE-POSITION>0</BYTE-POSITION><DATA-OBJECT-PROP-REF ID-REF="U8"/></SWITCH-KEY><DEFAULT-CASE><SHORT-NAME>D</SHORT-NAME></DEFAULT-CASE>`+
			`<CASES><CASE><SHORT-NAME>One</SHORT-NAME><STRUCTURE-REF ID-REF="Two"/><LOWER-LIMIT>1</LOWER-LIMIT><UPPER-LIMIT>3</UPPER-LIMIT></CASE></CASES>`)+"</MUXS><TABLES>"+
		part("TABLE", "T", "", `<KEY-DOP-REF ID-REF="U8"/>`+part("TABLE-ROW", "R1", "", `<KEY>5</KEY><STRUCTURE-REF ID-REF="Two"/>`))+"</TABLES>",
		valueOf("A", "M")+parameter("TABLE-KEY", "K", `<TABLE-REF ID-REF="T"/>`)+parameter("TABLE-STRUCT", "D", `<TABLE-KEY-SNREF SHORT-NAME="K"/>`), []byte{1, 2, 3, 5, 6, 7})
	f.Add("<DTC-DOPS>"+part("DTC-DOP", "Codes", "", standard("A_UINT32", 24)+`<PHYSICAL-TYPE BASE-DATA-TYPE="A_UINT32"/>`+method(identical, "", "")+"<DTCS>"+
		part("DTC", "C1", "", "<TROUBLE-CODE>258</TROUBLE-CODE><TEXT>one</TEXT>")+`</DTCS><LINKED-DTC-DOPS><LINKED-DTC-DOP><DTC-DOP-REF ID-REF="Codes"/></LINKED-DTC-DOP></LINKED-DTC-DOPS>`)+"</DTC-DOPS><ENV-DATA-DESCS>"+
		part("ENV-DATA-DESC", "Env", "", `<PARAM-SNREF SHORT-NAME="Code"/><ENV-DATA-REFS><ENV-DATA-REF ID-REF="E"/></ENV-DATA-REFS>`)+"</ENV-DATA-DESCS><DATA-OBJECT-PROPS>"+u8+"</DATA-OBJECT-PROPS><ENV-DATAS>"+
		part("ENV-DATA", "E", "", "<PARAMS>"+valueOf("X", "U8")+"</PARAMS><DTC-VALUES><DTC-VALUE>258</DTC-VALUE></DTC-VALUES>")+"</ENV-DATAS>", valueOf("Code", "Codes")+valueOf("Data", "Env"), []byte{0, 1, 2, 9})
	f.Add("<DATA-OBJECT-PROPS>"+u8+"</DATA-OBJECT-PROPS><STRUCTURES>"+structureOf("One", valueOf("X", "U8"))+"</STRUCTURES><STATIC-FIELDS>"+part("STATIC-FIELD", "SF", "",
		`<BASIC-STRUCTURE-REF ID-REF="One"/><FIXED-NUMBER-OF-ITEMS>2</FIXED-NUMBER-OF-ITEMS><ITEM-BYTE-SIZE>2</ITEM-BYTE-SIZE>`)+"</STATIC-FIELDS><DYNAMIC-LENGTH-FIELDS>"+part("DYNAMIC-LENGTH-FIELD", "DF", "",
		`<BASIC-STRUCTURE-REF ID-REF="One"/><OFFSET>1</OFFSET><DETERMINE-NUMBER-OF-ITEMS><BYTE-POSITION>0</BYTE-POSITION><DATA-OBJECT-PROP-REF ID-REF="U8"/></DETERMINE-NUMBER-OF-ITEMS>`)+
		"</DYNAMIC-LENGTH-FIELDS><DYNAMIC-ENDMARKER-FIELDS>"+part("DYNAMIC-ENDMARKER-FIELD", "EF", "", `<BASIC-STRUCTURE-REF ID-REF="One"/><DATA-OBJECT-PROP-REF ID-REF="U8"><TERMINATION-VALUE>255</TERMINATION-VALUE></DATA-OBJECT-PROP-REF>`)+
		"</DYNAMIC-ENDMARKER-FIELDS>", valueOf("A", "SF")+valueOf("B", "DF")+valueOf("C", "EF")+parameter("CODED-CONST", "End", "<CODED-VALUE>255</CODED-VALUE>"+standard("A_UINT32", 8)),
		[]byte{1, 0, 2, 0, 2, 3, 4, 5, 6, 255})
	f.Fuzz(func(t *testing.T, spec, params string, pdu []byte) {
		text := `<BASE-VARIANTS><BASE-VARIANT ID="B"><SHORT-NAME>B</SHORT-NAME><DIAG-DATA-DICTIONARY-SPEC>` + spec + `</DIAG-DATA-DICTIONARY-SPEC>` +
			`<DIAG-COMMS><DIAG-SERVICE ID="S"><SHORT-NAME>S</SHORT-NAME><REQUEST-REF ID-REF="RQ"/><POS-RESPONSE-REFS><POS-RESPONSE-REF ID-REF="PR"/></POS-RESPONSE-REFS></DIAG-SERVICE></DIAG-COMMS>` +
			`<REQUESTS>` + part("REQUEST", "RQ", "", "<PARAMS>"+params+"</PARAMS>") + `</REQUESTS><POS-RESPONSES>` + part("POS-RESPONSE", "PR", "", "<PARAMS>"+strings.ReplaceAll(params, `ID="`, `ID="r.`)+"</PARAMS>") +
			`</POS-RESPONSES></BASE-VARIANT></BASE-VARIANTS>`
		db, err := build([]document{{name: "one.odx-d", data: wrap("One", text)}})
		if err != nil {
			return
		}
		askDecode(db, pdu)
	})
}

// FuzzCodedType reads any text as a DIAG-CODED-TYPE and takes a value
// out of any bytes with it: what is read can be written, and what was
// written is read as the same value.
func FuzzCodedType(f *testing.F) {
	for _, text := range []string{standard("A_UINT32", 12, lowHigh), standard("A_INT32", 8, `BASE-TYPE-ENCODING="SM"`), standard("A_UINT32", 16, `BASE-TYPE-ENCODING="BCD-P"`), standard("A_FLOAT32", 32),
		standard("A_FLOAT64", 64, lowHigh), standard("A_UINT32", 16, `CONDENSED="true"`, `<BIT-MASK>0F0F</BIT-MASK>`), standard("A_BYTEFIELD", 16, `<BIT-MASK>F00F</BIT-MASK>`),
		standard("A_ASCIISTRING", 16, `BASE-TYPE-ENCODING="ISO-8859-2"`), standard("A_UNICODE2STRING", 32, lowHigh), leading("A_UTF8STRING", 8, ""), leading("A_BYTEFIELD", 12, lowHigh),
		minMax("A_ASCIISTRING", "ZERO", 1, 5), minMax("A_UNICODE2STRING", "HEX-FF", 0, -1), minMax("A_BYTEFIELD", "END-OF-PDU", 0, 3), fmt.Sprintf(lengthBy, "A_BYTEFIELD"), fmt.Sprintf(lengthBy, "A_INT32")} {
		f.Add(text, []byte{0x12, 0x34, 0x56, 0x78, 0x9A, 0xBC, 0xDE, 0xF0, 0x00, 0xFF}, 1, 0, 16)
		f.Add(text, []byte{0x02, 0x61, 0x00, 0x62, 0x00}, 0, 3, 8)
	}
	f.Fuzz(func(t *testing.T, text string, pdu []byte, bytePos, bitPos, keyBits int) {
		root, err := parseElements([]byte(`<R xmlns:xsi="` + instanceNamespace + `">` + text + `</R>`))
		if err != nil || len(root.Children) != 1 {
			return
		}
		coded, err := newCodedType(root.Children[0])
		if err != nil || bitPos < 0 || bitPos > 7 {
			return
		}
		v, end, length, err := coded.extract(pdu, bytePos, bitPos, keyBits)
		if err != nil {
			return
		}
		if end < bytePos || end > len(pdu) || length < 0 || v.Type != internalType(coded.base) {
			t.Fatalf("%s from %X at %d.%d: %s %q to %d, %d bits", text, pdu, bytePos, bitPos, v.Type, v, end, length)
		}
		packed, packedEnd, _, err := coded.pack(append([]byte(nil), pdu...), bytePos, bitPos, v, keyBits)
		if err != nil {
			t.Fatalf("%s from %X at %d.%d: %q is read and not written: %v", text, pdu, bytePos, bitPos, v, err)
		}
		if again, _, _, err := coded.extract(packed[:max(packedEnd, len(pdu))], bytePos, bitPos, keyBits); err != nil || again.String() != v.String() {
			t.Fatalf("%s from %X at %d.%d: %q written as %X and read as %q (%v)", text, pdu, bytePos, bitPos, v, packed, again, err)
		}
	})
}

// FuzzCompuMethod reads any text as a COMPU-METHOD between any two
// types and converts values with it in both directions: a conversion
// has a result or an error.
func FuzzCompuMethod(f *testing.F) {
	for i, text := range []string{method(identical, "", ""), method(linear, scale("[0,200]", coeffs("-40 0.5")), ""), method(linear, scale("", coeffs("0 1", "4")), ""), method(scaleLinear, pedal, ""),
		method(textTable, scale("[0,0]", constText("off"))+scale("[1,4]", inverseOf("2"), constText("starting"))+fallback("unknown", "9"), ""), method(textTable, "", scale("on", constNumber("1"))),
		method(tabIntp, scale("0", constNumber("0"))+scale("10", constNumber("50"))+scale("20", constNumber("50")), ""), method(ratFunc, scale("", coeffs("10 3", "2")), scale("", coeffs("-10 2", "3"))),
		method(scaleRatFunc, scale("[0,10)", coeffs("0 0 1", "-5 1"))+scale("[10,inf)", coeffs("1e308 1e308")), ""), method(compuCode, "x", "x"),
		method(textTable, scale("[0A0B,0A0B]", constText("first")), "")} {
		f.Add(text, uint8(i), uint8(i/3), int64(12), 1.5, "starting")
	}
	types := []DataType{UInt32, Int32, Float32, Float64, ASCIIString, UTF8String, UnicodeString, ByteField}
	f.Fuzz(func(t *testing.T, text string, internal, physical uint8, n int64, x float64, s string) {
		root, err := parseElements([]byte("<R>" + text + "</R>"))
		if err != nil || len(root.Children) != 1 {
			return
		}
		m, err := newCompuMethod(root.Children[0], types[int(internal)%len(types)], types[int(physical)%len(types)])
		if err != nil {
			return
		}
		m.texts()
		for _, v := range []Value{{Type: Int32, Int: n}, {Type: UInt32, Int: n & math.MaxInt64}, {Type: Float64, Float: x}, {Type: Float32, Float: x}, TextValue(s), BytesValue([]byte(s))} {
			if p, err := m.toPhysical(v); err == nil {
				if p.IsZero() {
					t.Fatalf("%s: %s %q becomes no value", text, v.Type, v)
				}
				m.toInternal(p)
			}
			if i, err := m.toInternal(v); err == nil && i.IsZero() {
				t.Fatalf("%s: %s %q is sent as no value", text, v.Type, v)
			}
		}
	})
}
