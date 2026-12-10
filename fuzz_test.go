package odxReader

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"reflect"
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
	for _, name := range append(append([]string{}, testFiles...), flashFiles...) {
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
		for _, l := range db.Layers {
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
		if len(first) != len(second) {
			t.Fatalf("%d warnings, then %d", len(first), len(second))
		}
		for i := range first {
			if first[i] != second[i] {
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
		if last > maxAddress {
			last = maxAddress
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
				if address > maxAddress {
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
			if len(s.Data) == 0 || uint32(len(s.Data)) != s.UncompressedSize || s.Address != s.SourceAddress || s.ShortName != "" {
				t.Fatalf("segment %d: %+v", i, s)
			}
			if i > 0 && uint64(s.Address) <= end {
				t.Fatalf("segment %d at %X follows one that ends before %X\n%s", i, s.Address, end, text)
			}
			for j, b := range s.Data {
				got[uint64(s.Address)+uint64(j)] = b
			}
			end = uint64(s.Address) + uint64(len(s.Data))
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
			if uint64(len(s.Data)) > uint64(s.UncompressedSize) || uint64(s.Address)+uint64(s.UncompressedSize)-1 > maxAddress {
				t.Fatalf("segment %d: %s", i, describe(segments)[i])
			}
		}
		if total > len(text)/2 {
			t.Fatalf("%d bytes from a text of %d characters", total, len(text))
		}
	})
}
