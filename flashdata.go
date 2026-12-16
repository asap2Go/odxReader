package odxReader

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// DataBlock is a logical part of what is programmed (DATABLOCK): a
// flash driver, the code, a set of calibration data. It says which
// part of its flash data goes to which addresses.
type DataBlock struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	ShortName string
	LongName  string
	// Type classifies the block, for example BOOT, CODE or DATA. The
	// file is free in what it writes here.
	Type    string
	Element *Element
	db      *Database
}

func (db *Database) dataBlock(e *Element) *DataBlock {
	return &DataBlock{ShortName: e.ShortName(), LongName: e.Value("LONG-NAME"), Type: e.Attr("TYPE"), Element: e, db: db}
}

// LogicalBlockIndex returns the number by which the ECU knows the
// block, nil if the file gives none.
func (b *DataBlock) LogicalBlockIndex() ([]byte, error) {
	return hexBytes(b.Element.Child("LOGICAL-BLOCK-INDEX"))
}

// OwnIdents returns what tells whether the block is in the ECU
// already.
func (b *DataBlock) OwnIdents() []Ident {
	var out []Ident
	for _, e := range b.Element.Child("OWN-IDENTS").All("OWN-IDENT") {
		out = append(out, ident(e, e.All("IDENT-VALUE")))
	}
	return out
}

// Securities returns what a flash job needs to check that the data of
// the block is intact and authentic.
func (b *DataBlock) Securities() []Security { return securities(b.Element) }

// FlashData returns the flash data the block takes its bytes from, nil
// if the block names none or its link leads to none.
func (b *DataBlock) FlashData() *FlashData {
	e := b.db.Target(b.Element.Child("FLASHDATA-REF"))
	if e == nil || e.Name != "FLASHDATA" {
		return nil
	}
	f := &FlashData{ShortName: e.ShortName(), LongName: e.Value("LONG-NAME"), Element: e, db: b.db,
		Format: e.Child("DATAFORMAT").Attr("SELECTION"), Method: typedValue(e.Child("ENCRYPT-COMPRESS-METHOD"))}
	if f.Format == "USER-DEFINED" {
		f.UserFormat = e.Child("DATAFORMAT").Attr("USER-SELECTION")
	}
	if file := e.Child("DATAFILE"); file != nil {
		f.External = true
		f.FileName = strings.TrimSpace(file.Text)
		f.LateBound = file.Attr("LATEBOUND-DATAFILE") == "true"
	}
	return f
}

// FlashData is the source of the bytes of data blocks (FLASHDATA):
// written into the ODX file, or a file beside it.
type FlashData struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	ShortName string
	LongName  string
	// Format is how the data is written: INTEL-HEX, MOTOROLA-S, BINARY
	// or USER-DEFINED; UserFormat names a format of the last kind.
	Format     string
	UserFormat string
	// External tells that the data is in a file of its own, FileName
	// its name. The name of a file that is bound late may hold the
	// wildcards * and ?: the file is looked for when it is needed.
	External  bool
	FileName  string
	LateBound bool
	// Method says how the data is encrypted or compressed, as far as a
	// segment does not say it for itself.
	Method  TypedValue
	Element *Element
	db      *Database
}

// Source returns the data as it is written: the text inside the ODX
// file, or the content of the external file. An external file is
// looked for beside the ODX file, or in the archive the ODX file came
// from, and read at every call.
func (f *FlashData) Source() ([]byte, error) {
	if !f.External {
		return []byte(f.Element.Value("DATA")), nil
	}
	return f.db.FileOf(f.Element).beside(f.FileName, f.LateBound)
}

// beside reads a file that an ODX file names. The name stays inside
// the folder of the ODX file or the archive: a name that leads out of
// it is refused. With wildcards exactly one file has to match.
func (f *File) beside(name string, wildcards bool) ([]byte, error) {
	name = strings.ReplaceAll(name, `\`, "/")
	clean := path.Clean(name)
	switch {
	case name == "":
		return nil, fmt.Errorf("no file name is given")
	case f.origin.dir == "" && f.origin.archive == "":
		return nil, fmt.Errorf("the file %s is not known: the ODX file was not read from a folder or an archive", name)
	case path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, ":"):
		return nil, fmt.Errorf("the file name %s leads out of the folder of the ODX file", name)
	}
	matches := func(candidate string) bool {
		if wildcards {
			return wildcard(strings.ToLower(clean), strings.ToLower(candidate))
		}
		return strings.EqualFold(clean, candidate)
	}
	if f.origin.archive != "" {
		archive, err := zip.OpenReader(f.origin.archive)
		if err != nil {
			return nil, err
		}
		defer archive.Close()
		// a name is taken as written, from the top of the archive or from
		// the folder of the ODX file inside it
		folder := path.Dir(f.Name)
		var found []*zip.File
		for _, entry := range archive.File {
			if entry.FileInfo().IsDir() {
				continue
			}
			inFolder := strings.TrimPrefix(entry.Name, folder+"/")
			if matches(entry.Name) || (folder != "." && inFolder != entry.Name && matches(inFolder)) {
				found = append(found, entry)
			}
		}
		if len(found) != 1 {
			names := make([]string, len(found))
			for i, entry := range found {
				names[i] = entry.Name
			}
			return nil, notOne(name, names)
		}
		r, err := found[0].Open()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", found[0].Name, err)
		}
		defer r.Close()
		return readLimited(r, found[0].Name)
	}
	folder := filepath.Join(f.origin.dir, filepath.FromSlash(path.Dir(clean)))
	entries, err := os.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, notOne(name, nil)
	}
	if err != nil {
		return nil, err
	}
	var found []string
	for _, entry := range entries {
		if !entry.IsDir() && matches(path.Join(path.Dir(clean), entry.Name())) {
			found = append(found, entry.Name())
		}
	}
	if len(found) != 1 {
		return nil, notOne(name, found)
	}
	file, err := os.Open(filepath.Join(folder, found[0]))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readLimited(file, found[0])
}

func notOne(name string, found []string) error {
	if len(found) == 0 {
		return fmt.Errorf("the file %s is not there", name)
	}
	sort.Strings(found)
	return fmt.Errorf("the file name %s fits %d files: %s", name, len(found), strings.Join(found, ", "))
}

func readLimited(r io.Reader, name string) ([]byte, error) {
	content, err := io.ReadAll(io.LimitReader(r, maxFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if len(content) > maxFileSize {
		return nil, fmt.Errorf("%s: larger than %d bytes", name, maxFileSize)
	}
	return content, nil
}

// wildcard reports whether a name fits a pattern in which * stands for
// any characters and ? for one.
func wildcard(pattern, name string) bool {
	p, n := 0, 0
	star, mark := -1, 0 // the last * of the pattern and what it covers so far
	for n < len(name) {
		switch {
		case p < len(pattern) && (pattern[p] == '?' || pattern[p] == name[n]) && pattern[p] != '*':
			p++
			n++
		case p < len(pattern) && pattern[p] == '*':
			star, mark = p, n
			p++
		case star >= 0:
			// let the last * cover one character more
			mark++
			p, n = star+1, mark
		default:
			return false
		}
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}

// Segment is a run of bytes that is programmed in one piece, with the
// address it goes to.
type Segment struct {
	// ShortName is the name of the SEGMENT of the file, empty for a
	// segment the file does not define (see DataBlock.Segments).
	ShortName string
	// SourceAddress is the address in the flash data; Address the one in
	// the ECU, which differs by the offset of the data block.
	SourceAddress uint64
	Address       uint64
	// UncompressedSize is the number of bytes the segment takes in the
	// ECU. Data is what is transferred: fewer bytes if it is compressed.
	UncompressedSize uint64
	Data             []byte
	// Method says how Data is encrypted or compressed: what the segment
	// says, otherwise what its flash data says.
	Method  TypedValue
	Element *Element
}

// AddressRange is a range of addresses, or of offsets into binary
// data. End is the last one that belongs to it, so that a range can
// reach the last address of 64 bits.
type AddressRange struct{ Start, End uint64 }

// Filters returns the parts of the flash data the block uses, as the
// file gives them: ranges of addresses for data with addresses, of
// offsets for binary data. Without filters a block uses all of it.
func (b *DataBlock) Filters() ([]AddressRange, error) {
	var out []AddressRange
	for i, e := range b.Element.Child("FILTERS").All("FILTER") {
		start, end, err := addressRange(e, "FILTER-START", "FILTER-END", "FILTER-SIZE")
		if err != nil {
			return nil, fmt.Errorf("FILTER %d: %w", i+1, err)
		}
		out = append(out, AddressRange{start, end})
	}
	return out, nil
}

// TargetOffset returns what is added to the addresses of the flash
// data to get the addresses in the ECU; it is negative if they are
// lower there. An offset needs a bit for its sign, so it has at most 63
// bits of its own.
func (b *DataBlock) TargetOffset() (int64, error) {
	e := b.Element.Child("TARGET-ADDR-OFFSET")
	if e == nil {
		return 0, nil
	}
	offset, sign := e.Child("POSITIVE-OFFSET"), int64(1)
	if offset == nil {
		if offset, sign = e.Child("NEGATIVE-OFFSET"), -1; offset == nil {
			return 0, fmt.Errorf("TARGET-ADDR-OFFSET gives no offset")
		}
	}
	n, err := hexNumber(offset)
	if err != nil {
		return 0, err
	}
	if n > math.MaxInt64 {
		return 0, fmt.Errorf("%s %s is larger than 63 bits", offset.Name, strings.TrimSpace(offset.Text))
	}
	return sign * int64(n), nil
}

// Segments returns what is programmed for the block, in the order in
// which it is programmed: the bytes of its flash data that pass its
// filters, cut into the segments the file defines. Where the file
// defines none, data with addresses gives one segment for every run of
// bytes without a gap, in the order of the addresses; binary data gives
// one segment for every filter, or a single one at address 0.
//
// The flash data is read at every call. Data in a format the standard
// does not define (USER-DEFINED) has no segments: see FlashData.Source.
func (b *DataBlock) Segments() ([]Segment, error) {
	segments, err := b.segments()
	if err != nil {
		return nil, fmt.Errorf("DATABLOCK %s: %w", b.ShortName, err)
	}
	return segments, nil
}

func (b *DataBlock) segments() ([]Segment, error) {
	flash := b.FlashData()
	if flash == nil {
		if b.Element.Child("FLASHDATA-REF") == nil {
			return nil, fmt.Errorf("it names no flash data")
		}
		return nil, fmt.Errorf("its FLASHDATA-REF leads to no flash data")
	}
	filters, err := b.Filters()
	if err != nil {
		return nil, err
	}
	offset, err := b.TargetOffset()
	if err != nil {
		return nil, err
	}
	source, err := flash.Source()
	if err != nil {
		return nil, fmt.Errorf("FLASHDATA %s: %w", flash.ShortName, err)
	}
	defined := b.Element.Child("SEGMENTS").All("SEGMENT")
	var segments []Segment
	switch flash.Format {
	case "INTEL-HEX", "MOTOROLA-S":
		parse := parseIntelHex
		if flash.Format == "MOTOROLA-S" {
			parse = parseSRecords
		}
		pieces, err := parse(source)
		if err != nil {
			return nil, fmt.Errorf("FLASHDATA %s: %w", flash.ShortName, err)
		}
		runs, err := joined(filtered(pieces, filters))
		if err != nil {
			return nil, fmt.Errorf("FLASHDATA %s: %w", flash.ShortName, err)
		}
		if segments, err = addressed(runs, defined); err != nil {
			return nil, err
		}
	case "BINARY":
		stream := source
		if !flash.External {
			if stream, err = parseHexDigits(source); err != nil {
				return nil, fmt.Errorf("FLASHDATA %s: %w", flash.ShortName, err)
			}
		}
		if segments, err = streamed(stream, filters, defined); err != nil {
			return nil, err
		}
	case "USER-DEFINED":
		return nil, fmt.Errorf("FLASHDATA %s: the format %q is not one of the standard", flash.ShortName, flash.UserFormat)
	default:
		return nil, fmt.Errorf("FLASHDATA %s: the format %q is not known", flash.ShortName, flash.Format)
	}
	for i := range segments {
		s := &segments[i]
		if s.Element != nil {
			s.Method = typedValue(s.Element.Child("ENCRYPT-COMPRESS-METHOD"))
		}
		if s.Method == (TypedValue{}) {
			s.Method = flash.Method
		}
		first, ok := shift(s.SourceAddress, offset)
		if !ok || s.UncompressedSize-1 > math.MaxUint64-first {
			return nil, fmt.Errorf("%s: with the offset of the block it lies outside the addresses of 64 bits", s.label(i))
		}
		s.Address = first
	}
	return segments, nil
}

// shift adds an offset to an address; ok is false if the result is below
// address 0 or beyond the last address of 64 bits.
func shift(address uint64, offset int64) (shifted uint64, ok bool) {
	if offset < 0 {
		by := uint64(-offset) // an offset has at most 63 bits, see TargetOffset
		return address - by, address >= by
	}
	return address + uint64(offset), address <= math.MaxUint64-uint64(offset)
}

// label names a segment in an error.
func (s *Segment) label(index int) string {
	if s.ShortName != "" {
		return "SEGMENT " + s.ShortName
	}
	return fmt.Sprintf("segment %d at %X", index+1, s.SourceAddress)
}

// filtered returns the parts of the pieces that lie in one of the
// ranges; all pieces if there is no range.
func filtered(pieces []piece, ranges []AddressRange) []piece {
	if len(ranges) == 0 {
		return pieces
	}
	var out []piece
	for _, p := range pieces {
		for _, r := range ranges {
			if part, ok := cut(p, r); ok {
				out = append(out, part)
			}
		}
	}
	return out
}

// cut returns the part of a piece inside a range.
func cut(p piece, r AddressRange) (piece, bool) {
	last := p.address + uint64(len(p.data)) - 1
	if len(p.data) == 0 || last < r.Start || p.address > r.End {
		return piece{}, false
	}
	from, to := p.address, last
	if from < r.Start {
		from = r.Start
	}
	if to > r.End {
		to = r.End
	}
	return piece{from, p.data[from-p.address : to-p.address+1]}, true
}

// joined orders pieces by their addresses and joins those that touch.
// Pieces that overlap are an error: the data would say two things
// about one address.
func joined(pieces []piece) ([]piece, error) {
	if len(pieces) == 0 {
		return nil, nil
	}
	sorted := append([]piece(nil), pieces...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].address < sorted[j].address })
	// count first, so that every run is allocated once
	var out []piece
	start := 0
	for i := 1; i <= len(sorted); i++ {
		if i < len(sorted) {
			end := sorted[i-1].address + uint64(len(sorted[i-1].data))
			if sorted[i].address < end {
				return nil, fmt.Errorf("the data gives the address %X more than once", sorted[i].address)
			}
			if sorted[i].address == end {
				continue
			}
		}
		if i-start == 1 {
			out = append(out, sorted[start])
		} else {
			total := 0
			for _, p := range sorted[start:i] {
				total += len(p.data)
			}
			data := make([]byte, 0, total)
			for _, p := range sorted[start:i] {
				data = append(data, p.data...)
			}
			out = append(out, piece{sorted[start].address, data})
		}
		start = i
	}
	return out, nil
}

// segmentRange reads the range of addresses of a SEGMENT. The number of
// its bytes has to fit into 64 bits, which it does not for a range over
// every address of 64 bits.
func segmentRange(e *Element) (start, end uint64, err error) {
	start, end, err = addressRange(e, "SOURCE-START-ADDRESS", "SOURCE-END-ADDRESS", "UNCOMPRESSED-SIZE")
	if err == nil && end-start == math.MaxUint64 {
		err = fmt.Errorf("from %X to %X are more bytes than 64 bits can count", start, end)
	}
	return start, end, err
}

// addressed cuts data with addresses into segments. Every defined
// segment takes the bytes of its range of addresses, which have to be
// one run that starts at the first address of the segment.
func addressed(runs []piece, defined []*Element) ([]Segment, error) {
	var out []Segment
	if len(defined) == 0 {
		for _, r := range runs {
			out = append(out, Segment{SourceAddress: r.address, UncompressedSize: uint64(len(r.data)), Data: r.data})
		}
		return out, nil
	}
	for _, e := range defined {
		name := "SEGMENT " + e.ShortName()
		start, end, err := segmentRange(e)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		var parts []piece
		for _, r := range runs {
			if part, ok := cut(r, AddressRange{start, end}); ok {
				parts = append(parts, part)
			}
		}
		switch {
		case len(parts) == 0:
			return nil, fmt.Errorf("%s: the data has no byte from %X to %X", name, start, end)
		case len(parts) > 1:
			return nil, fmt.Errorf("%s: the data from %X to %X has a gap behind %X", name, start, end, parts[0].address+uint64(len(parts[0].data))-1)
		case parts[0].address != start:
			return nil, fmt.Errorf("%s: the data has no byte at its first address %X", name, start)
		}
		if compressed := e.Child("COMPRESSED-SIZE"); compressed != nil {
			declared, ok := size(compressed)
			if !ok {
				return nil, fmt.Errorf("%s: COMPRESSED-SIZE %q is no size", name, compressed.Text)
			}
			if declared != uint64(len(parts[0].data)) {
				return nil, fmt.Errorf("%s: COMPRESSED-SIZE is %d, the data from %X to %X has %d bytes", name, declared, start, end, len(parts[0].data))
			}
		}
		out = append(out, Segment{ShortName: e.ShortName(), SourceAddress: start, UncompressedSize: end - start + 1, Data: parts[0].data, Element: e})
	}
	return out, nil
}

// streamed cuts binary data into segments. The filters pick parts of
// the data by their offsets, in the order of the file. Where the file
// defines segments, what the filters pick is one stream, and the
// segments take their bytes from it one after the other; otherwise
// every filter is a segment at its offset. (The standard lets those
// segments take their bytes from the stream too, which gives the same
// while no filter reaches past the data, and an error when one does.)
func streamed(data []byte, filters []AddressRange, defined []*Element) ([]Segment, error) {
	var out []Segment
	if len(defined) == 0 {
		if len(filters) == 0 {
			if len(data) > 0 {
				out = append(out, Segment{UncompressedSize: uint64(len(data)), Data: data})
			}
			return out, nil
		}
		for i, f := range filters {
			if f.End >= uint64(len(data)) {
				return nil, fmt.Errorf("FILTER %d: it reaches to the offset %X, the data has %d bytes", i+1, f.End, len(data))
			}
			part := data[f.Start : f.End+1 : f.End+1]
			out = append(out, Segment{SourceAddress: f.Start, UncompressedSize: uint64(len(part)), Data: part})
		}
		return out, nil
	}
	stream := data
	if len(filters) > 0 {
		stream = nil
		for _, f := range filters {
			if part, ok := cut(piece{0, data}, f); ok {
				stream = append(stream, part.data...)
			}
		}
	}
	for _, e := range defined {
		name := "SEGMENT " + e.ShortName()
		start, end, err := segmentRange(e)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		count := end - start + 1
		if compressed := e.Child("COMPRESSED-SIZE"); compressed != nil {
			declared, ok := size(compressed)
			if !ok {
				return nil, fmt.Errorf("%s: COMPRESSED-SIZE %q is no size", name, compressed.Text)
			}
			count = declared
		}
		if count > uint64(len(stream)) {
			return nil, fmt.Errorf("%s: it takes %d bytes, the data has %d left", name, count, len(stream))
		}
		out = append(out, Segment{ShortName: e.ShortName(), SourceAddress: start, UncompressedSize: end - start + 1, Data: stream[:count:count], Element: e})
		stream = stream[count:]
	}
	return out, nil
}
