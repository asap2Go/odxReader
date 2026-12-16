package odxReader

import (
	"archive/zip"
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The flash test data: FL_Demo.odx-f describes what can be programmed
// into a made-up ECU, BV_Flash.odx-d the layers it is for. Two data
// blocks take their bytes from the files FL_Demo_data.s19 and
// FL_Demo_patch_01.bin beside them.
var flashFiles = []string{testDir + "BV_Flash.odx-d", testDir + "FL_Demo.odx-f"}

func flashDemo(t testing.TB) *Database {
	t.Helper()
	db, err := ReadFiles(flashFiles...)
	if err != nil {
		t.Fatal(err)
	}
	if w := db.Warnings(); len(w) != 0 {
		t.Errorf("warnings: %q", w)
	}
	return db
}

// The bytes of the test data: byte i of the code is at 0x08000000+i,
// byte i of the calibration data at 0x08008000+i.
func demoCode(from, to int) []byte {
	var out []byte
	for i := from; i < to; i++ {
		out = append(out, byte(7*i+3))
	}
	return out
}

func demoCal(from, to int) []byte {
	var out []byte
	for i := from; i < to; i++ {
		out = append(out, byte(i*i+1))
	}
	return out
}

// hexRecord writes an Intel HEX record with its checksum.
func hexRecord(kind byte, offset uint16, data ...byte) string {
	record := append([]byte{byte(len(data)), byte(offset >> 8), byte(offset), kind}, data...)
	var sum byte
	for _, b := range record {
		sum += b
	}
	return fmt.Sprintf(":%X", append(record, -sum))
}

// sRecord writes an S-record of a kind from 0 to 9 with its checksum.
func sRecord(kind int, address uint32, data ...byte) string {
	width := map[int]int{0: 2, 1: 2, 2: 3, 3: 4, 5: 2, 7: 4, 8: 3, 9: 2}[kind]
	body := make([]byte, 0, width+len(data))
	for i := width - 1; i >= 0; i-- {
		body = append(body, byte(address>>(8*i)))
	}
	body = append(body, data...)
	record := append([]byte{byte(len(body) + 1)}, body...)
	var sum byte
	for _, b := range record {
		sum += b
	}
	return fmt.Sprintf("S%d%X", kind, append(record, ^sum))
}

// spoiled changes the last digit of a record, which is part of its
// checksum.
func spoiled(record string) string {
	last := "0"
	if strings.HasSuffix(record, "0") {
		last = "1"
	}
	return record[:len(record)-1] + last
}

// describe writes segments as lines: name, source address, address in
// the ECU, size in the ECU, bytes, method.
func describe(segments []Segment) []string {
	var out []string
	for _, s := range segments {
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %X>%X %d %X %s %s", s.ShortName, s.SourceAddress, s.Address, s.UncompressedSize, s.Data, s.Method.Type, s.Method.Text)))
	}
	return out
}

func TestFlashModel(t *testing.T) {
	db := flashDemo(t)
	mems := db.ECUMems()
	if len(mems) != 1 || mems[0].ShortName != "EM_Demo" || mems[0].LongName != "Memory of the demo ECU" || filepath.Base(mems[0].File.Name) != "FL_Demo.odx-f" ||
		db.ECUMem("EM_Demo") == nil || db.ECUMem("nothing") != nil {
		t.Fatalf("ECU-MEMs: %+v", mems)
	}
	mem := mems[0]
	var sessions []string
	for _, s := range mem.Sessions() {
		line := s.ShortName + ":"
		for _, b := range s.DataBlocks() {
			line += " " + b.ShortName + "/" + b.Type
		}
		sessions = append(sessions, line)
	}
	if want := []string{"S_Full: DB_Driver/BOOT DB_Code/CODE DB_Data/DATA", "S_Data: DB_Data/DATA", "S_Patch: DB_Patch/DATA"}; !reflect.DeepEqual(sessions, want) {
		t.Errorf("sessions %q", sessions)
	}
	if len(mem.DataBlocks()) != 4 || mem.DataBlock("DB_Code").LongName != "Program code" || mem.DataBlock("nothing") != nil || mem.Session("nothing") != nil {
		t.Errorf("data blocks: %d", len(mem.DataBlocks()))
	}

	full := mem.Session("S_Full")
	idents := full.ExpectedIdents()
	if len(idents) != 1 || idents[0].ShortName != "HardwareVersion" || idents[0].LongName != "Hardware the code runs on" ||
		!reflect.DeepEqual(idents[0].Values, []TypedValue{{"A_ASCIISTRING", "H1"}, {"A_ASCIISTRING", "H2"}}) {
		t.Errorf("expected idents %+v", idents)
	}
	checksums, err := full.Checksums()
	if err != nil || len(checksums) != 2 {
		t.Fatalf("checksums: %v, %d", err, len(checksums))
	}
	if c := checksums[0]; c.ShortName != "CS_Code" || c.Algorithm != "CRC32" || c.Start != 0x08000000 || c.End != 0x0800001F ||
		!bytes.Equal(c.FillByte, []byte{0xFF}) || c.Result != (TypedValue{"A_BYTEFIELD", "A10E8695"}) {
		t.Errorf("checksum of the code %+v", c)
	}
	// a range that is given by its size
	if c := checksums[1]; c.Start != 0x08008000 || c.End != 0x0800801F || c.FillByte != nil || c.Result != (TypedValue{"A_UINT32", "3024"}) {
		t.Errorf("checksum of the data %+v", c)
	}
	if s := full.Securities(); len(s) != 1 || s[0].Method != (TypedValue{"A_ASCIISTRING", "DemoSign"}) ||
		s[0].Signature != (TypedValue{"A_BYTEFIELD", "0A0B0C0D"}) || s[0].Checksum != (TypedValue{}) {
		t.Errorf("security of the session %+v", s)
	}
	if s := mem.Session("S_Data"); len(s.ExpectedIdents()) != 0 || len(s.Securities()) != 0 {
		t.Error("a session without idents has some")
	} else if c, err := s.Checksums(); err != nil || len(c) != 0 {
		t.Errorf("a session without checksums: %v, %d", err, len(c))
	}

	data := mem.DataBlock("DB_Data")
	if index, err := data.LogicalBlockIndex(); err != nil || !bytes.Equal(index, []byte{2}) {
		t.Errorf("logical block index %X, %v", index, err)
	}
	if index, err := mem.DataBlock("DB_Driver").LogicalBlockIndex(); err != nil || index != nil {
		t.Errorf("a block without logical block index: %X, %v", index, err)
	}
	if own := data.OwnIdents(); len(own) != 1 || own[0].ShortName != "DataVersion" || !reflect.DeepEqual(own[0].Values, []TypedValue{{"A_UINT32", "7"}}) {
		t.Errorf("own idents %+v", own)
	}
	if s := data.Securities(); len(s) != 1 || s[0].Checksum != (TypedValue{"A_UINT32", "3024"}) || s[0].ValidityFor.Text != "Demo ECU" {
		t.Errorf("security of the block %+v", s)
	}
	if offset, err := data.TargetOffset(); err != nil || offset != -0x08000000 {
		t.Errorf("offset %X, %v", offset, err)
	}
	if offset, err := mem.DataBlock("DB_Patch").TargetOffset(); err != nil || offset != 0x08009000 {
		t.Errorf("offset %X, %v", offset, err)
	}
	if offset, err := mem.DataBlock("DB_Code").TargetOffset(); err != nil || offset != 0 {
		t.Errorf("no offset: %X, %v", offset, err)
	}
	if filters, err := mem.DataBlock("DB_Code").Filters(); err != nil || !reflect.DeepEqual(filters, []AddressRange{{0x08000000, 0x0800001F}, {0x08000102, 0x08000105}}) {
		t.Errorf("filters %X, %v", filters, err)
	}
	flash := data.FlashData()
	if flash == nil || flash.ShortName != "FD_Data" || flash.Format != "MOTOROLA-S" || !flash.External || flash.FileName != "FL_Demo_data.s19" || flash.LateBound {
		t.Errorf("flash data of the block %+v", flash)
	}
	if f := mem.DataBlock("DB_Patch").FlashData(); !f.LateBound || f.FileName != "FL_Demo_patch_??.bin" {
		t.Errorf("flash data that is bound late %+v", f)
	}
	if f := mem.DataBlock("DB_Code").FlashData(); f.External || f.Format != "INTEL-HEX" || f.Method != (TypedValue{"A_UINT32", "0"}) || f.Element.Value("ADDRESS-LENGTH") != "4" {
		t.Errorf("flash data inside the file %+v", f)
	}
	// the text of the file, as it is written
	if source, err := mem.DataBlock("DB_Driver").FlashData().Source(); err != nil || !strings.HasPrefix(string(source), "4041424344454647\n") {
		t.Errorf("source of the driver: %q, %v", source, err)
	}

	physical, err := mem.PhysSegments()
	if err != nil || len(physical) != 2 {
		t.Fatalf("physical segments: %v, %d", err, len(physical))
	}
	if p := physical[0]; p.ShortName != "PS_Flash" || p.Start != 0x08000000 || p.End != 0x0800FFFF || p.BlockSize != 256 || !bytes.Equal(p.FillByte, []byte{0xFF}) {
		t.Errorf("flash segment %+v", p)
	}
	if p := physical[1]; p.Start != 0x20000000 || p.End != 0x20000FFF || p.BlockSize != 0 || p.FillByte != nil {
		t.Errorf("RAM segment %+v", p)
	}
}

func TestMemConnector(t *testing.T) {
	db := flashDemo(t)
	connectors := db.MemConnectors()
	if len(connectors) != 1 || connectors[0].ShortName != "EMC_Demo" || connectors[0].ECUMem().ShortName != "EM_Demo" {
		t.Fatalf("connectors: %d", len(connectors))
	}
	c := connectors[0]
	// the base variant by itself, and its ECU variants because all variants are named
	var layers []string
	for _, l := range c.Layers() {
		layers = append(layers, l.ShortName)
	}
	if want := []string{"BV_Flash", "EV_Flash_A", "EV_Flash_B"}; !reflect.DeepEqual(layers, want) {
		t.Errorf("layers %q", layers)
	}
	var offered []string
	for _, d := range c.SessionDescs() {
		line := fmt.Sprintf("%s %s %d %q %s job=%s", d.ShortName, d.Direction, d.Priority, d.PartNumber, d.Session().ShortName, d.DiagCommName())
		if own, ok := d.OwnIdent(); ok {
			line += " " + own.ShortName + "=" + own.Values[0].Text
		}
		offered = append(offered, line)
	}
	if want := []string{`SD_Full DOWNLOAD 10 "DEMO-0001-A" S_Full job=FlashJob SoftwareVersion=2.1`,
		`SD_Data DOWNLOAD 100 "" S_Data job=FlashJob`, `SD_Read UPLOAD 100 "" S_Data job=`}; !reflect.DeepEqual(offered, want) {
		t.Errorf("session descriptions %q", offered)
	}
	// the job is found in every layer of the connector: the variants inherit it
	for _, l := range c.Layers() {
		if job := l.DiagComm(c.SessionDescs()[0].DiagCommName()); job == nil || job.IsService() {
			t.Errorf("the flash job in %s: %+v", l.ShortName, job)
		}
	}
	want := []IdentDesc{{Ident: "HardwareVersion", DiagComm: "ReadHardwareVersion", OutParam: []string{"Version"}},
		{Ident: "SoftwareVersion", DiagComm: "ReadSoftwareVersion", OutParam: []string{"Versions", "Software"}}}
	got := c.IdentDescs()
	for i := range got {
		got[i].Element = nil
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ident descriptions %+v", got)
	}
}

// What is programmed for every data block of the test data, read from
// a folder and from an archive.
func TestSegments(t *testing.T) {
	want := map[string][]string{
		// binary data in the file; the segment says that it is compressed: 16 bytes for 24 in the ECU
		"DB_Driver": {"SEG_Driver 20000000>20000000 24 404142434445464748494A4B4C4D4E4F A_BYTEFIELD 10"},
		// Intel HEX in the file, its lines not in the order of the addresses; two filters and no
		// segment: one segment for every run of bytes; the method is the one of the flash data
		"DB_Code": {fmt.Sprintf("8000000>8000000 32 %X A_UINT32 0", demoCode(0, 32)), "8000102>8000102 4 A2A3A4A5 A_UINT32 0"},
		// S-records in a file beside the ODX file; the segments in the order of the file, not of
		// the addresses; in the ECU the data lies lower
		"DB_Data": {fmt.Sprintf("SEG_Cal_B 8008010>8010 16 %X", demoCal(16, 32)), fmt.Sprintf("SEG_Cal_A 8008000>8000 8 %X", demoCal(0, 8))},
		// a binary file found by wildcards; the filters pick bytes by their offsets and each is a
		// segment at its offset, in their order; in the ECU the data lies higher
		"DB_Patch": {"4>8009004 4 01020304", "0>8009000 2 DEAD"},
	}
	check := func(db *Database, from string) {
		t.Helper()
		for _, b := range db.ECUMem("EM_Demo").DataBlocks() {
			segments, err := b.Segments()
			if err != nil {
				t.Errorf("%s from %s: %v", b.ShortName, from, err)
				continue
			}
			if got := describe(segments); !reflect.DeepEqual(got, want[b.ShortName]) {
				t.Errorf("%s from %s:\n got %q\nwant %q", b.ShortName, from, got, want[b.ShortName])
			}
		}
	}
	check(flashDemo(t), "the folder")

	// the same from an archive: the ODX files in a folder of the archive, one data file beside
	// them and one at the top, its name in capitals
	dir := t.TempDir()
	pack := func(name string, entries map[string]string) string {
		t.Helper()
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		for entry, file := range entries {
			data, err := os.ReadFile(testDir + file)
			if err != nil {
				t.Fatal(err)
			}
			f, err := w.Create(entry)
			if err != nil {
				t.Fatal(err)
			}
			f.Write(data)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		archive := filepath.Join(dir, name)
		if err := os.WriteFile(archive, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		return archive
	}
	entries := map[string]string{"odx/FL_Demo.odx-f": "FL_Demo.odx-f", "odx/BV_Flash.odx-d": "BV_Flash.odx-d",
		"odx/FL_Demo_data.s19": "FL_Demo_data.s19", "FL_DEMO_PATCH_07.BIN": "FL_Demo_patch_01.bin"}
	db, err := ReadFile(pack("demo.pdx", entries))
	if err != nil {
		t.Fatal(err)
	}
	if w := db.Warnings(); len(w) != 0 {
		t.Errorf("warnings of the archive: %q", w)
	}
	check(db, "the archive")

	// two files that fit the wildcards
	entries["odx/FL_Demo_patch_02.bin"] = "FL_Demo_patch_01.bin"
	if db, err = ReadFile(pack("two.pdx", entries)); err != nil {
		t.Fatal(err)
	}
	_, err = db.ECUMem("EM_Demo").DataBlock("DB_Patch").Segments()
	if want := "DATABLOCK DB_Patch: FLASHDATA FD_Patch: the file name FL_Demo_patch_??.bin fits 2 files: FL_DEMO_PATCH_07.BIN, odx/FL_Demo_patch_02.bin"; err == nil || err.Error() != want {
		t.Errorf("two files for a name with wildcards: %v", err)
	}
	// and none
	entries = map[string]string{"odx/FL_Demo.odx-f": "FL_Demo.odx-f", "odx/BV_Flash.odx-d": "BV_Flash.odx-d"}
	if db, err = ReadFile(pack("none.pdx", entries)); err != nil {
		t.Fatal(err)
	}
	for block, want := range map[string]string{"DB_Patch": "DATABLOCK DB_Patch: FLASHDATA FD_Patch: the file FL_Demo_patch_??.bin is not there",
		"DB_Data": "DATABLOCK DB_Data: FLASHDATA FD_Data: the file FL_Demo_data.s19 is not there"} {
		if _, err = db.ECUMem("EM_Demo").DataBlock(block).Segments(); err == nil || err.Error() != want {
			t.Errorf("%s without its file: %v", block, err)
		}
	}
	// the blocks whose data is in the ODX file do not need the files
	if segments, err := db.ECUMem("EM_Demo").DataBlock("DB_Code").Segments(); err != nil || len(segments) != 2 {
		t.Errorf("DB_Code without the data files: %v", err)
	}
}

// flashFile is a flash file with one data block B in a session S,
// whose flash data D is written into the file.
func flashFile(format, data, block string) []byte {
	kind := `SELECTION="` + format + `"`
	if format != "INTEL-HEX" && format != "MOTOROLA-S" && format != "BINARY" {
		kind = `SELECTION="USER-DEFINED" USER-SELECTION="` + format + `"`
	}
	return []byte(`<ODX xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><FLASH ID="F"><SHORT-NAME>F</SHORT-NAME><ECU-MEMS><ECU-MEM ID="M"><SHORT-NAME>M</SHORT-NAME><MEM>
		<SESSIONS><SESSION ID="S"><SHORT-NAME>S</SHORT-NAME><DATABLOCK-REFS><DATABLOCK-REF ID-REF="B"/></DATABLOCK-REFS></SESSION></SESSIONS>
		<DATABLOCKS><DATABLOCK ID="B" TYPE="DATA"><SHORT-NAME>B</SHORT-NAME><FLASHDATA-REF ID-REF="D"/>` + block + `</DATABLOCK></DATABLOCKS>
		<FLASHDATAS><FLASHDATA ID="D" xsi:type="INTERN-FLASHDATA"><SHORT-NAME>D</SHORT-NAME><DATAFORMAT ` + kind + `/><DATA>` + data + `</DATA></FLASHDATA></FLASHDATAS>
		</MEM></ECU-MEM></ECU-MEMS></FLASH></ODX>`)
}

// filter writes a FILTER: its first address, then its last address or,
// behind a plus, its size.
func filter(start, end string) string {
	if strings.HasPrefix(end, "+") {
		return `<FILTER xsi:type="SIZEDEF-FILTER"><FILTER-START>` + start + `</FILTER-START><FILTER-SIZE>` + end[1:] + `</FILTER-SIZE></FILTER>`
	}
	return `<FILTER xsi:type="ADDRDEF-FILTER"><FILTER-START>` + start + `</FILTER-START><FILTER-END>` + end + `</FILTER-END></FILTER>`
}

// segment writes a SEGMENT: its first address, then its last address
// or, behind a plus, its size, and its compressed size if not empty.
func segment(name, start, end, compressed string) string {
	s := `<SEGMENT ID="SEG.` + name + `"><SHORT-NAME>` + name + `</SHORT-NAME><SOURCE-START-ADDRESS>` + start + `</SOURCE-START-ADDRESS>`
	if compressed != "" {
		s += `<COMPRESSED-SIZE>` + compressed + `</COMPRESSED-SIZE>`
	}
	if strings.HasPrefix(end, "+") {
		s += `<UNCOMPRESSED-SIZE>` + end[1:] + `</UNCOMPRESSED-SIZE>`
	} else if end != "" {
		s += `<SOURCE-END-ADDRESS>` + end + `</SOURCE-END-ADDRESS>`
	}
	return s + `</SEGMENT>`
}

// Twelve bytes 10 to 1B at 0x200, four bytes 30 to 33 at 0x20E and
// four bytes 40 to 43 at 0x1FC, in this order: two runs of bytes, the
// first one written in two pieces with the later piece first.
var (
	someHex = strings.Join([]string{hexRecord(0, 0x200, 0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18, 0x19, 0x1A, 0x1B),
		hexRecord(0, 0x20E, 0x30, 0x31, 0x32, 0x33), "", "  " + hexRecord(0, 0x1FC, 0x40, 0x41, 0x42, 0x43) + "  ", hexRecord(1, 0)}, "\n")
	someS19 = strings.Join([]string{sRecord(0, 0, 'H', 'D', 'R'), sRecord(1, 0x200, 0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18, 0x19, 0x1A, 0x1B),
		sRecord(1, 0x20E, 0x30, 0x31, 0x32, 0x33), sRecord(1, 0x1FC, 0x40, 0x41, 0x42, 0x43), sRecord(9, 0)}, "\n")
)

// Addresses, sizes and offsets of up to 64 bits: in the layout of the
// memory, in checksums, filters and segments, and in the addresses the
// offset of a block gives data of 32 bits. What leaves 64 bits is
// refused.
func TestAddressesOf64Bits(t *testing.T) {
	mem := &ECUMem{Element: snippet(t, "<ECU-MEM><PHYS-MEM><PHYS-SEGMENTS>"+
		part("PHYS-SEGMENT", "High", "", "<START-ADDRESS>FFFF000000000000</START-ADDRESS><SIZE>281474976710656</SIZE><BLOCK-SIZE>4294967296</BLOCK-SIZE>")+
		part("PHYS-SEGMENT", "Top", "", "<START-ADDRESS>100000000</START-ADDRESS><END-ADDRESS>FFFFFFFFFFFFFFFF</END-ADDRESS>")+
		"</PHYS-SEGMENTS></PHYS-MEM></ECU-MEM>")}
	physical, err := mem.PhysSegments()
	if err != nil || len(physical) != 2 || physical[0].Start != 0xFFFF000000000000 || physical[0].End != 0xFFFFFFFFFFFFFFFF || physical[0].BlockSize != 1<<32 ||
		physical[1].Start != 1<<32 || physical[1].End != math.MaxUint64 {
		t.Errorf("physical segments of 64 bits: %+v, %v", physical, err)
	}
	session := &Session{Element: snippet(t, "<SESSION><CHECKSUMS>"+
		part("CHECKSUM", "C", "", "<SOURCE-START-ADDRESS>0000000123456789AB</SOURCE-START-ADDRESS><UNCOMPRESSED-SIZE>16</UNCOMPRESSED-SIZE>")+"</CHECKSUMS></SESSION>")}
	if c, err := session.Checksums(); err != nil || len(c) != 1 || c[0].Start != 0x123456789AB || c[0].End != 0x123456789BA {
		t.Errorf("a checksum of 64 bits: %+v, %v", c, err)
	}

	filters := func(f ...string) string { return `<FILTERS>` + strings.Join(f, "") + `</FILTERS>` }
	segments := func(s ...string) string { return `<SEGMENTS>` + strings.Join(s, "") + `</SEGMENTS>` }
	offset := func(kind, n string) string {
		return `<TARGET-ADDR-OFFSET><` + kind + `-OFFSET>` + n + `</` + kind + `-OFFSET></TARGET-ADDR-OFFSET>`
	}
	bin := "000102030405060708090A0B0C0D0E0F"
	for name, c := range map[string]struct {
		format, data, block string
		want                []string
		err                 string
	}{
		"data of 32 bits moved beyond them": {"INTEL-HEX", someHex, filters(filter("0200", "0203")) + offset("POSITIVE", "7FFFFFFF00000000"),
			[]string{"200>7FFFFFFF00000200 4 10111213"}, ""},
		"data of 32 bits moved down from beyond them": {"MOTOROLA-S", someS19, filters(filter("020E", "+2")) + offset("NEGATIVE", "0000000000000200"),
			[]string{"20E>E 2 3031"}, ""},
		"a filter beyond 32 bits lets nothing of 32 bits pass": {"INTEL-HEX", someHex, filters(filter("100000000", "FFFFFFFFFFFFFFFF")), nil, ""},
		"segments of a stream at addresses of 64 bits": {"BINARY", bin, segments(segment("A", "FFFFFFFFFFFFFFF0", "+4", ""), segment("B", "FFFFFFFFFFFFFFFC", "FFFFFFFFFFFFFFFF", "")),
			[]string{"A FFFFFFFFFFFFFFF0>FFFFFFFFFFFFFFF0 4 00010203", "B FFFFFFFFFFFFFFFC>FFFFFFFFFFFFFFFC 4 04050607"}, ""},
		"up to the last address": {"BINARY", bin, segments(segment("A", "FFFFFFFFFFFFFFF0", "+4", "")) + offset("POSITIVE", "C"),
			[]string{"A FFFFFFFFFFFFFFF0>FFFFFFFFFFFFFFFC 4 00010203"}, ""},
		"an offset that leads past the last address": {"BINARY", bin, segments(segment("A", "FFFFFFFFFFFFFFF0", "+4", "")) + offset("POSITIVE", "D"), nil,
			"DATABLOCK B: SEGMENT A: with the offset of the block it lies outside the addresses of 64 bits"},
		"an offset whose first address is past the last one": {"BINARY", bin, segments(segment("A", "FFFFFFFFFFFFFFF0", "+4", "")) + offset("POSITIVE", "10"), nil,
			"DATABLOCK B: SEGMENT A: with the offset of the block it lies outside the addresses of 64 bits"},
		"a segment over every address": {"BINARY", bin, segments(segment("A", "0", "FFFFFFFFFFFFFFFF", "4")), nil,
			"DATABLOCK B: SEGMENT A: from 0 to FFFFFFFFFFFFFFFF are more bytes than 64 bits can count"},
		"a segment over every address, of data with addresses": {"INTEL-HEX", someHex, segments(segment("A", "0", "FFFFFFFFFFFFFFFF", "")), nil,
			"DATABLOCK B: SEGMENT A: from 0 to FFFFFFFFFFFFFFFF are more bytes than 64 bits can count"},
		"a size of more than 64 bits": {"BINARY", bin, segments(segment("A", "0", "+18446744073709551616", "")), nil,
			`DATABLOCK B: SEGMENT A: UNCOMPRESSED-SIZE "18446744073709551616" is no size`},
	} {
		db, err := build([]document{{name: "a.odx-f", data: flashFile(c.format, c.data, c.block)}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := db.ECUMem("M").DataBlock("B").Segments()
		switch {
		case c.err != "":
			if err == nil || err.Error() != c.err {
				t.Errorf("%s:\n got %v\nwant %s", name, err, c.err)
			}
		case err != nil:
			t.Errorf("%s: %v", name, err)
		case !reflect.DeepEqual(describe(got), c.want):
			t.Errorf("%s:\n got %q\nwant %q", name, describe(got), c.want)
		}
	}
	db, err := build([]document{{name: "a.odx-f", data: flashFile("BINARY", bin, filters(filter("FFFFFFFFFFFFFFFF", "FFFFFFFFFFFFFFFF"))+offset("NEGATIVE", "7FFFFFFFFFFFFFFF"))}})
	if err != nil {
		t.Fatal(err)
	}
	b := db.ECUMem("M").DataBlock("B")
	if f, err := b.Filters(); err != nil || !reflect.DeepEqual(f, []AddressRange{{math.MaxUint64, math.MaxUint64}}) {
		t.Errorf("a filter at the last address: %v, %v", f, err)
	}
	if n, err := b.TargetOffset(); err != nil || n != -math.MaxInt64 {
		t.Errorf("the largest offset down: %d, %v", n, err)
	}
}

// How filters and segments cut the data, and what is refused.
func TestSegmentRules(t *testing.T) {
	filters := func(f ...string) string { return `<FILTERS>` + strings.Join(f, "") + `</FILTERS>` }
	segments := func(s ...string) string { return `<SEGMENTS>` + strings.Join(s, "") + `</SEGMENTS>` }
	positive := func(offset string) string {
		return `<TARGET-ADDR-OFFSET xsi:type="POS-OFFSET"><POSITIVE-OFFSET>` + offset + `</POSITIVE-OFFSET></TARGET-ADDR-OFFSET>`
	}
	negative := func(offset string) string {
		return `<TARGET-ADDR-OFFSET xsi:type="NEG-OFFSET"><NEGATIVE-OFFSET>` + offset + `</NEGATIVE-OFFSET></TARGET-ADDR-OFFSET>`
	}
	// the bytes 00 to 1F
	bin := "000102030405060708090A0B0C0D0E0F\n 101112131415161718191A1B1C1D1E1F "
	for name, c := range map[string]struct {
		format, data, block string
		want                []string
		err                 string
	}{
		"data with addresses: runs in the order of the addresses, touching pieces joined": {"INTEL-HEX", someHex, "",
			[]string{"1FC>1FC 16 40414243101112131415161718191A1B", "20E>20E 4 30313233"}, ""},
		"the same as S-records": {"MOTOROLA-S", someS19, "",
			[]string{"1FC>1FC 16 40414243101112131415161718191A1B", "20E>20E 4 30313233"}, ""},
		"filters cut, and may split a run": {"INTEL-HEX", someHex, filters(filter("0208", "0210"), filter("01FE", "+4"), filter("9000", "9FFF")),
			[]string{"1FE>1FE 4 42431011", "208>208 4 18191A1B", "20E>20E 3 303132"}, ""},
		"a filter that lets nothing pass": {"INTEL-HEX", someHex, filters(filter("9000", "9FFF")), nil, ""},
		"filters that overlap give an address twice": {"INTEL-HEX", someHex, filters(filter("0200", "0205"), filter("0204", "0208")), nil,
			"DATABLOCK B: FLASHDATA D: the data gives the address 204 more than once"},
		"data that gives an address twice": {"INTEL-HEX", hexRecord(0, 0x10, 1, 2, 3) + "\n" + hexRecord(0, 0x12, 4), "", nil,
			"DATABLOCK B: FLASHDATA D: the data gives the address 12 more than once"},
		"segments take their range, in their order": {"INTEL-HEX", someHex,
			segments(segment("Late", "020E", "0211", ""), segment("Early", "01FE", "+6", "6")) + positive("1000"),
			[]string{"Late 20E>120E 4 30313233", "Early 1FE>11FE 6 424310111213"}, ""},
		"a segment larger than its data is compressed data": {"INTEL-HEX", someHex, segments(segment("S", "0208", "+6", "")),
			[]string{"S 208>208 6 18191A1B"}, ""},
		"a segment over a gap": {"INTEL-HEX", someHex, segments(segment("S", "0208", "+8", "")), nil,
			"DATABLOCK B: SEGMENT S: the data from 208 to 20F has a gap behind 20B"},
		"a segment that starts before its data": {"INTEL-HEX", someHex, segments(segment("S", "01F8", "+8", "")), nil,
			"DATABLOCK B: SEGMENT S: the data has no byte at its first address 1F8"},
		"a segment without data": {"INTEL-HEX", someHex, segments(segment("S", "0300", "+8", "")), nil,
			"DATABLOCK B: SEGMENT S: the data has no byte from 300 to 307"},
		"a compressed size that is not the number of bytes": {"INTEL-HEX", someHex, segments(segment("S", "0208", "+6", "6")), nil,
			"DATABLOCK B: SEGMENT S: COMPRESSED-SIZE is 6, the data from 208 to 20D has 4 bytes"},
		"a segment sees only what passed the filters": {"INTEL-HEX", someHex, filters(filter("0200", "0203")) + segments(segment("S", "0200", "+8", "")),
			[]string{"S 200>200 8 10111213"}, ""},
		"a segment without end": {"INTEL-HEX", someHex, segments(segment("S", "0200", "", "")), nil,
			"DATABLOCK B: SEGMENT S: neither SOURCE-END-ADDRESS nor UNCOMPRESSED-SIZE is given"},
		"an end before the start": {"INTEL-HEX", someHex, segments(segment("S", "0200", "01FF", "")), nil,
			"DATABLOCK B: SEGMENT S: SOURCE-END-ADDRESS 1FF lies before SOURCE-START-ADDRESS 200"},
		"a size that runs past the last address": {"INTEL-HEX", someHex, segments(segment("S", "FFFFFFFFFFFFFFF0", "+17", "")), nil,
			"DATABLOCK B: SEGMENT S: FFFFFFFFFFFFFFF0 with UNCOMPRESSED-SIZE 17 runs past the last address"},
		"an address of more than 64 bits": {"INTEL-HEX", someHex, segments(segment("S", "010000000000000000", "+1", "")), nil,
			"DATABLOCK B: SEGMENT S: SOURCE-START-ADDRESS 010000000000000000 is larger than 64 bits"},
		"an address with zeros in front": {"INTEL-HEX", someHex, segments(segment("S", "000000000000000000000208", "+4", "")),
			[]string{"S 208>208 4 18191A1B"}, ""},
		"an address that is no number": {"INTEL-HEX", someHex, filters(filter("0x200", "+1")), nil,
			`DATABLOCK B: FILTER 1: FILTER-START "0x200" is no hexadecimal number`},
		"a filter of no bytes": {"INTEL-HEX", someHex, filters(filter("0200", "+0")), nil, "DATABLOCK B: FILTER 1: FILTER-SIZE is 0"},
		"an offset that leads below address 0": {"INTEL-HEX", someHex, negative("0200"), nil,
			"DATABLOCK B: segment 1 at 1FC: with the offset of the block it lies outside the addresses of 64 bits"},
		"an offset that leads past 32 bits": {"INTEL-HEX", someHex, positive("FFFFFDF0"),
			[]string{"1FC>FFFFFFEC 16 40414243101112131415161718191A1B", "20E>FFFFFFFE 4 30313233"}, ""},
		"an offset to the last address": {"INTEL-HEX", someHex, filters(filter("020E", "0211")) + positive("FFFFFDEE"),
			[]string{"20E>FFFFFFFC 4 30313233"}, ""},

		"binary data: one segment at address 0": {"BINARY", bin, "", []string{"0>0 32 000102030405060708090A0B0C0D0E0F101112131415161718191A1B1C1D1E1F"}, ""},
		"binary data, none":                     {"BINARY", "", "", nil, ""},
		"binary data: every filter is a segment at its offset, in their order": {"BINARY", bin, filters(filter("18", "1B"), filter("04", "+2")),
			[]string{"18>18 4 18191A1B", "4>4 2 0405"}, ""},
		"binary data: a filter that reaches past the data": {"BINARY", bin, filters(filter("18", "1B"), filter("1C", "+8")), nil,
			"DATABLOCK B: FILTER 2: it reaches to the offset 23, the data has 32 bytes"},
		"binary data: segments take what the filters pick, one after the other": {"BINARY", bin, filters(filter("18", "1B"), filter("04", "+6"), filter("40", "4F")) +
			segments(segment("A", "8000", "+3", ""), segment("B", "9000", "+20", "5"), segment("C", "A000", "A000", "")),
			[]string{"A 8000>8000 3 18191A", "B 9000>9000 20 1B04050607", "C A000>A000 1 08"}, ""},
		"binary data: a segment that takes more than is left": {"BINARY", bin, segments(segment("A", "8000", "+30", ""), segment("B", "9000", "+3", "")), nil,
			"DATABLOCK B: SEGMENT B: it takes 3 bytes, the data has 2 left"},
		"binary data that is no hexadecimal text": {"BINARY", "0001\n0G", "", nil, "DATABLOCK B: FLASHDATA D: line 2: the line is not made of hexadecimal digits"},
		"binary data with half a byte":            {"BINARY", "000", "", nil, "DATABLOCK B: FLASHDATA D: line 1: an odd number of hexadecimal digits"},

		"a wrong checksum":                  {"INTEL-HEX", spoiled(hexRecord(0, 0x200, 0x10)), "", nil, "DATABLOCK B: FLASHDATA D: line 1: the checksum of the record is wrong"},
		"S-records in a block of Intel HEX": {"INTEL-HEX", someS19, "", nil, "DATABLOCK B: FLASHDATA D: line 1: an Intel HEX record starts with a colon"},
		"a format of the user":              {"ELF", "7F454C46", "", nil, `DATABLOCK B: FLASHDATA D: the format "ELF" is not one of the standard`},
	} {
		db, err := build([]document{{name: "a.odx-f", data: flashFile(c.format, c.data, c.block)}})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if w := db.Warnings(); len(w) != 0 {
			t.Errorf("%s: warnings %q", name, w)
		}
		got, err := db.ECUMem("M").Session("S").DataBlocks()[0].Segments()
		switch {
		case c.err != "":
			if err == nil || err.Error() != c.err {
				t.Errorf("%s:\n got %v\nwant %s", name, err, c.err)
			}
		case err != nil:
			t.Errorf("%s: %v", name, err)
		case !reflect.DeepEqual(describe(got), c.want):
			t.Errorf("%s:\n got %q\nwant %q", name, describe(got), c.want)
		}
	}
	// a block without flash data, and one whose link leads to something else
	for block, want := range map[string]string{
		`<DATABLOCK ID="B" TYPE="DATA"><SHORT-NAME>B</SHORT-NAME></DATABLOCK>`:                            "DATABLOCK B: it names no flash data",
		`<DATABLOCK ID="B" TYPE="DATA"><SHORT-NAME>B</SHORT-NAME><FLASHDATA-REF ID-REF="B"/></DATABLOCK>`: "DATABLOCK B: its FLASHDATA-REF leads to no flash data",
	} {
		db, err := build([]document{{name: "a.odx-f", data: []byte(`<ODX><FLASH ID="F"><SHORT-NAME>F</SHORT-NAME><ECU-MEMS><ECU-MEM ID="M"><SHORT-NAME>M</SHORT-NAME><MEM><DATABLOCKS>` + block + `</DATABLOCKS></MEM></ECU-MEM></ECU-MEMS></FLASH></ODX>`)}})
		if err != nil {
			t.Fatal(err)
		}
		b := db.ECUMem("M").DataBlock("B")
		if _, err := b.Segments(); err == nil || err.Error() != want || b.FlashData() != nil {
			t.Errorf("%v, want %s", err, want)
		}
	}
	// data inside the file needs no folder; a file beside it does
	db, err := build([]document{{name: "a.odx-f", data: bytes.Replace(flashFile("BINARY", "", ""), []byte(`<DATA></DATA>`), []byte(`<DATAFILE LATEBOUND-DATAFILE="false">a.bin</DATAFILE>`), 1)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ECUMem("M").DataBlock("B").Segments(); err == nil || !strings.Contains(err.Error(), "the file a.bin is not known") {
		t.Errorf("a data file without a folder: %v", err)
	}
}

// The records of the two formats: what is data, what is passed over,
// what is refused.
func TestDataRecords(t *testing.T) {
	list := func(pieces []piece) string {
		var out []string
		for _, p := range pieces {
			out = append(out, fmt.Sprintf("%X:%X", p.address, p.data))
		}
		return strings.Join(out, " ")
	}
	type result struct{ text, want, err string }
	check := func(format string, parse func([]byte) ([]piece, error), cases map[string]result) {
		for name, c := range cases {
			pieces, err := parse([]byte(c.text))
			if got := list(pieces); (err == nil) != (c.err == "") || (err != nil && err.Error() != c.err) || (err == nil && got != c.want) {
				t.Errorf("%s, %s: %q, %v", format, name, got, err)
			}
		}
	}
	data := hexRecord(0, 0x10, 0xAA, 0xBB)
	check("Intel HEX", parseIntelHex, map[string]result{
		// an extended linear address, an extended segment address, a start address, a record without
		// data, the end of the file of DOS
		"address records": {strings.Join([]string{hexRecord(4, 0, 0x08, 0x00), data, hexRecord(2, 0, 0x10, 0x00), hexRecord(0, 0x10, 0xCC, 0xDD),
			hexRecord(5, 0, 8, 0, 0, 0), hexRecord(0, 0x20), hexRecord(1, 0), "\x1a"}, "\r\n"), "8000010:AABB 10010:CCDD", ""},
		"lower case and blanks":      {"  " + strings.ToLower(data) + "\t\r\n", "10:AABB", ""},
		"a record after the end":     {hexRecord(1, 0) + "\n" + data, "", "line 2: a record behind the end record"},
		"a record that is too short": {":0200", "", "line 1: the record does not have the length it declares"},
		"a record that is too long":  {data + "00", "", "line 1: the record does not have the length it declares"},
		"half a byte":                {data[:len(data)-1], "", "line 1: the record is not made of pairs of hexadecimal digits"},
		"a wrong checksum":           {"\n\n" + spoiled(data), "", "line 3: the checksum of the record is wrong"},
		"a type that is not known":   {hexRecord(0x0A, 0), "", "line 1: record type 0A is not known"},
		"an address record of one":   {hexRecord(4, 0, 0x08), "", "line 1: an address record with 1 bytes"},
		"past the last address":      {hexRecord(4, 0, 0xFF, 0xFF) + "\n" + hexRecord(0, 0xFFFF, 0xAA, 0xBB), "", "line 2: the record runs past the last address"},
		"up to the last address":     {hexRecord(4, 0, 0xFF, 0xFF) + "\n" + hexRecord(0, 0xFFFE, 0xAA, 0xBB), "FFFFFFFE:AABB", ""},
	})
	data = sRecord(1, 0x10, 0xAA, 0xBB)
	check("S-records", parseSRecords, map[string]result{
		// addresses of two, three and four bytes; header, count and start address are no data
		"the three widths": {strings.Join([]string{sRecord(0, 0, 'H', 'D', 'R'), data, sRecord(2, 0x012345, 0xAA, 0xBB), sRecord(3, 0x08000010, 0xAA, 0xBB),
			sRecord(5, 3), sRecord(7, 0x08000000)}, "\n"), "10:AABB 12345:AABB 8000010:AABB", ""},
		"lower case":               {strings.ToLower(data), "10:AABB", ""},
		"a record without data":    {sRecord(1, 0x10), "", ""},
		"a wrong checksum":         {spoiled(data), "", "line 1: the checksum of the record is wrong"},
		"a wrong length":           {data[:2] + "06" + data[4:], "", "line 1: the record does not have the length it declares"},
		"no S-record":              {hexRecord(1, 0), "", "line 1: an S-record starts with S and a digit"},
		"too short for an address": {"S3" + sRecord(1, 0)[2:], "", "line 1: the record is too short for its address"},
		"half a byte":              {data[:len(data)-1], "", "line 1: the record is not made of pairs of hexadecimal digits"},
		"past the last address":    {sRecord(3, 0xFFFFFFFF, 0xAA, 0xBB), "", "line 1: the record runs past the last address"},
	})
}

// A file that flash data names is looked for beside the ODX file and
// nowhere else.
func TestFilesBesideTheODXFile(t *testing.T) {
	dir := t.TempDir()
	inside := filepath.Join(dir, "project")
	if err := os.MkdirAll(filepath.Join(inside, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"secret.bin": "outside", "project/a.bin": "beside", "project/data/b_1.bin": "below", "project/data/b_2.bin": "below too"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := &File{Name: "x.odx-f", origin: origin{dir: inside}}
	const out = " leads out of the folder of the ODX file"
	// "wild:" in front: the name is bound late and may hold wildcards
	for name, want := range map[string]string{
		"a.bin": "beside", "A.BIN": "beside", "data/b_1.bin": "below", `data\b_2.bin`: "below too", "./a.bin": "beside", "data/../a.bin": "beside",
		"../secret.bin":         "error: the file name ../secret.bin" + out,
		"data/../../secret.bin": "error: the file name data/../../secret.bin" + out,
		"/etc/passwd":           "error: the file name /etc/passwd" + out,
		`C:\Windows\win.ini`:    "error: the file name C:/Windows/win.ini" + out,
		"..":                    "error: the file name .." + out,
		"":                      "error: no file name is given",
		"missing.bin":           "error: the file missing.bin is not there",
		"nowhere/a.bin":         "error: the file nowhere/a.bin is not there",
		"data":                  "error: the file data is not there",
		"*.bin":                 "error: the file *.bin is not there",
		"wild:a.bin":            "beside",
		"wild:?.bin":            "beside",
		"wild:data/b_1*":        "below",
		"wild:data/b_?.bin":     "error: the file name data/b_?.bin fits 2 files: b_1.bin, b_2.bin",
		"wild:data/*.txt":       "error: the file data/*.txt is not there",
		"wild:../*.bin":         "error: the file name ../*.bin" + out,
	} {
		data, err := f.beside(strings.TrimPrefix(name, "wild:"), strings.HasPrefix(name, "wild:"))
		got := string(data)
		if err != nil {
			got = "error: " + err.Error()
		}
		if got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
	for pattern, c := range map[string]struct{ fits, others []string }{
		"":        {[]string{""}, []string{"a"}},
		"*":       {[]string{"", "a", "abc"}, nil},
		"?":       {[]string{"a"}, []string{"", "ab"}},
		"a*c":     {[]string{"ac", "abc", "abcbc"}, []string{"a", "ab", "acb"}},
		"a?c*":    {[]string{"abc", "abcd"}, []string{"ac", "abd"}},
		"*.b?n":   {[]string{"x.bin", ".ban"}, []string{"x.bn", "x.bins"}},
		"**a**":   {[]string{"a", "bab"}, []string{"b", ""}},
		"a*b*c*d": {[]string{"abcd", "aXbXbXcXd"}, []string{"abdc", "abc"}},
	} {
		for _, name := range c.fits {
			if !wildcard(pattern, name) {
				t.Errorf("%q does not fit %q", name, pattern)
			}
		}
		for _, name := range c.others {
			if wildcard(pattern, name) {
				t.Errorf("%q fits %q", name, pattern)
			}
		}
	}
}

// Names in a flash file that lead nowhere are warnings, and the rest
// of the file can still be used.
func TestFlashWarnings(t *testing.T) {
	flash, err := os.ReadFile(testDir + "FL_Demo.odx-f")
	if err != nil {
		t.Fatal(err)
	}
	layers, err := os.ReadFile(testDir + "BV_Flash.odx-d")
	if err != nil {
		t.Fatal(err)
	}
	change := func(text []byte, old, new string) []byte {
		if !bytes.Contains(text, []byte(old)) {
			t.Fatalf("the test data has no %s", old)
		}
		return bytes.Replace(text, []byte(old), []byte(new), 1)
	}
	for name, c := range map[string]struct {
		flash []byte
		want  []string
	}{
		"a session that is not there": {change(flash, `<SESSION-SNREF SHORT-NAME="S_Full"/>`, `<SESSION-SNREF SHORT-NAME="S_Gone"/>`),
			[]string{"FL_Demo.odx-f: ECU-MEM-CONNECTOR EMC_Demo: SESSION-DESC SD_Full names the session S_Gone, which ECU-MEM EM_Demo does not have"}},
		"a job and a service that are not there": {change(change(flash, `<DIAG-COMM-SNREF SHORT-NAME="FlashJob"/>`, `<DIAG-COMM-SNREF SHORT-NAME="OtherJob"/>`),
			`"ReadHardwareVersion"`, `"ReadNothing"`),
			[]string{"FL_Demo.odx-f: ECU-MEM-CONNECTOR EMC_Demo: SESSION-DESC SD_Full names the service or job OtherJob, which none of its layers has",
				"FL_Demo.odx-f: ECU-MEM-CONNECTOR EMC_Demo: the IDENT-DESC for HardwareVersion names the service or job ReadNothing, which none of its layers has"}},
		"a connector to something that is no ECU-MEM": {change(flash, `<ECU-MEM-REF ID-REF="EM_Demo"/>`, `<ECU-MEM-REF ID-REF="S_Full"/>`),
			[]string{"FL_Demo.odx-f: ECU-MEM-CONNECTOR EMC_Demo: its ECU-MEM-REF leads to SESSION, which is no ECU-MEM"}},
		"a data block that is not there": {change(flash, `<DATABLOCK-REF ID-REF="DB_Code"/>`, `<DATABLOCK-REF ID-REF="DB_Gone"/>`),
			[]string{"DATABLOCK-REF"}},
	} {
		db, err := build([]document{{name: "BV_Flash.odx-d", data: layers}, {name: "FL_Demo.odx-f", data: c.flash}})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		got := texts(db.Warnings())
		same := len(got) == len(c.want)
		for i := 0; same && i < len(got); i++ {
			// the warning about a link is the one of all links: only its subject is checked here
			same = got[i] == c.want[i] || (c.want[i] == "DATABLOCK-REF" && strings.Contains(got[i], "DATABLOCK-REF") && strings.Contains(got[i], "DB_Gone"))
		}
		if !same {
			t.Errorf("%s:\n got %q\nwant %q", name, got, c.want)
		}
		for _, connector := range db.MemConnectors() {
			connector.Layers()
			connector.IdentDescs()
			for _, d := range connector.SessionDescs() {
				if s := d.Session(); s != nil {
					for _, b := range s.DataBlocks() {
						if _, err := b.Segments(); err != nil && !strings.Contains(err.Error(), "is not known") {
							t.Errorf("%s: %v", name, err)
						}
					}
				}
			}
		}
	}
	// a session leaves out the data block its link does not find
	db, err := build([]document{{name: "FL_Demo.odx-f", data: change(flash, `<DATABLOCK-REF ID-REF="DB_Code"/>`, `<DATABLOCK-REF ID-REF="DB_Gone"/>`)}})
	if err != nil {
		t.Fatal(err)
	}
	if blocks := db.ECUMem("EM_Demo").Session("S_Full").DataBlocks(); len(blocks) != 2 || blocks[1].ShortName != "DB_Data" {
		t.Errorf("the data blocks of a session with a dead link: %d", len(blocks))
	}
	// without the layers the names of services cannot be checked: only the two links to them are reported
	if db, err = build([]document{{name: "FL_Demo.odx-f", data: flash}}); err != nil {
		t.Fatal(err)
	}
	if w := db.Warnings(); len(w) != 2 || w[0].Element.Name != "LAYER-REF" || w[1].Element.Name != "ALL-VARIANT-REF" || len(db.MemConnectors()[0].Layers()) != 0 {
		t.Errorf("the flash file alone: %q", w)
	}
}
