# odxReader

A Go library that reads diagnostic data in the ODX format (ASAM MCD-2 D, version 2.2.0 and the
versions before it): single ODX files and PDX archives. It depends on the standard library only.

It grew up as a package of [calibrationReader](https://github.com/asap2Go/calibrationReader) and
became a library of its own, because it shares no code with the reader for A2L and HEX files.

## Contents
- [What it does](#what-it-does)
- [Installation](#installation)
- [Example](#example)
- [How the data is resolved](#how-the-data-is-resolved)
- [Flash data](#flash-data)
- [Scope](#scope)
- [Tests](#tests)
- [Repository layout](#repository-layout)

## What it does
- **Read** PDX archives and single ODX files of every kind (`.odx-d`, `.odx-c`, `.odx-cs`,
  `.odx-f`, ...). Every file is kept as a tree of elements, so everything a file says can be read.
- **Resolve links** between elements, inside a file, into another diagnostic layer and into
  another file.
- **Diagnostic layers** (protocol, functional group, base variant, ECU variant, shared data) with
  what they inherit from their parents: services and jobs, data objects, tables, global negative
  responses and the other inherited classes.
- **Services** with their requests, responses and parameters, and the data object every parameter
  uses.
- **Flash data** (ODX-F): the sessions that can be programmed, their data blocks, and for every
  data block the bytes with the addresses they go to, from data in the Intel HEX format, in
  S-records or binary, written into the ODX file or in a file beside it.
- **Warnings** for what is wrong with the data without keeping it from being read.

## Installation
```
go get github.com/asap2Go/odxReader
```

## Example
```go
db, err := odxReader.ReadFile("ecu.pdx") // or odxReader.ReadFiles("PR_Demo.odx-d", "BV_Demo.odx-d", ...)
for _, l := range db.Layers {
    fmt.Println(l.Kind, l.ShortName, len(l.DiagComms())) // BASE-VARIANT BV_Demo 5 ...
}
ecu := db.Layer("EV_Demo_A")
for _, service := range ecu.DiagComms() {
    fmt.Println(service.ShortName, "from", service.Layer.ShortName) // ReadTemp from EV_Demo_A, ... ReadSpeed from PR_Demo
}
response := ecu.DiagComm("ReadSpeed").PosResponses()[0]
for _, p := range response.Params() {
    position, _ := p.BytePosition()
    fmt.Print(position, " ", p.ShortName, " ", p.Type) // 0 SID CODED-CONST / 1 DID MATCHING-REQUEST-PARAM / 3 Speed VALUE
    if dop, ok := p.DOP(); ok {
        unit := db.Target(dop.Element.Child("UNIT-REF"))
        fmt.Print(" ", dop.ShortName, " ", dop.Element.Child("COMPU-METHOD").Value("CATEGORY"), " ", unit.Value("DISPLAY-NAME"))
    } // DOP_Rpm LINEAR 1/min
    fmt.Println()
}
fmt.Println(db.Warnings())
```
Flash data:
```go
db, err := odxReader.ReadFiles("FL_Demo.odx-f", "BV_Flash.odx-d") // or one PDX archive
for _, connector := range db.MemConnectors() {
    for _, offered := range connector.SessionDescs() {
        fmt.Println(offered.Direction, offered.ShortName, offered.Session().ShortName, offered.DiagCommName())
    } // DOWNLOAD SD_Full S_Full FlashJob ...
}
session := db.ECUMem("EM_Demo").Session("S_Full")
for _, block := range session.DataBlocks() { // in the order in which they are programmed
    segments, err := block.Segments()
    fmt.Println(block.Type, block.ShortName, block.FlashData().Format) // CODE DB_Code INTEL-HEX
    for _, s := range segments {
        fmt.Printf("%08X: %d bytes, %d in the ECU\n", s.Address, len(s.Data), s.UncompressedSize)
    } // 08000000: 32 bytes, 32 in the ECU / 08000102: 4 bytes, 4 in the ECU
}
```
Both examples run as part of `go test` (`example_test.go`) with the files in `testdata`.

## How the data is resolved
A `Database` keeps every file as a tree of elements (`File.Root`, `Element`). On top of the tree
it resolves what connects the data:
- **Links.** `Database.Target` follows a link (an element with `ID-REF`) into its file, another
  layer or another file. A link without `DOCREF` whose target is not in its own file is followed
  when exactly one other file has the ID; the warnings name such links.
- **Inheritance.** `Layer.Objects(class)` returns what a layer sees: its own objects and those of
  its parents, the more special parent before the more general one, without the objects a
  `PARENT-REF` leaves out. The classes are services and jobs, data objects, tables, global
  negative responses, variables, functional classes, variable groups, audiences, state charts and
  unit groups.
- **Late binding.** A parameter that names its data object by `DOP-SNREF` gets the object of that
  name which the layer sees from which the service is looked at (`Param.DOP`).

`Database.Warnings` lists what is wrong with the data without keeping it from being read: links
that lead nowhere, two objects of one name inherited from layers of the same level, names that
are not unique. The library writes no log and prints nothing.

## Flash data
A flash file (`.odx-f`) says what can be programmed into an ECU. The library gives it as types:
- `Database.ECUMems` → `ECUMem.Sessions` → `Session.DataBlocks`: a session is what a user chooses
  to program, its data blocks are programmed in the order the session names them. A session also
  says what the ECU has to be (`ExpectedIdents`), which checksums a flash job can calculate over
  the result (`Checksums`) and how the data is signed (`Securities`).
- `DataBlock.Segments` returns what is programmed for a block: runs of bytes with the address in
  the ECU. The bytes come from the flash data of the block (`DataBlock.FlashData`):
  - **Formats.** `INTEL-HEX` and `MOTOROLA-S` carry addresses, and every record is checked
    against its checksum. `BINARY` is a plain stream of bytes: a file as it is, or pairs of
    hexadecimal digits when it is written into the ODX file. Data in a format of the user
    (`USER-DEFINED`) is handed out as it is (`FlashData.Source`) and has no segments.
  - **Filters** pick the part of the data a block uses: ranges of addresses for data with
    addresses, ranges of offsets for binary data.
  - **Segments.** A `SEGMENT` of the file takes the bytes of its range of addresses, which have
    to be one run without a gap that starts at its first address; fewer bytes than the range is
    long are compressed data. Without a `SEGMENT`, data with addresses gives one segment for every
    run of bytes, in the order of the addresses, and binary data one for every filter or a single
    one at address 0. For binary data the segments of the file take their bytes from the stream
    one after the other.
  - **Addresses.** `TARGET-ADDR-OFFSET` of the block is added to every address
    (`Segment.Address`; `Segment.SourceAddress` is the one of the data). Addresses have 32 bits.
  - **Errors.** Data that gives an address twice, a record with a wrong checksum, a segment over
    a gap or without a byte at its first address, a compressed size that is not the number of
    bytes, more bytes asked for than the data has: `Segments` returns an error that names the
    block and the segment, and no data.
- **Files beside the ODX file.** Flash data in a file of its own is looked for in the archive the
  ODX file came from, or in the folder of a single ODX file and below it; a name that leads out
  of that folder is refused. A name that is bound late may hold the wildcards `*` and `?` and has
  to fit exactly one file. The file is read when `Segments` or `Source` is called, not before.
- `Database.MemConnectors` connects the flash data with the diagnostic layers: the sessions on
  offer for programming or reading out (`SessionDescs`, with the name of the job that does it),
  the layers they are for (`Layers`), and which service reads an identification of the ECU
  (`IdentDescs`).

The library reads and cuts the data. It does not calculate the checksums of a session (their
algorithm is a name that only the flash job knows), does not decrypt or decompress, and talks
to no ECU.

## Scope
Not done yet:
- decoding a response into values and coding a request, with the conversions of the data objects
- the matching of ECU variants
- types for communication parameters, ECU configuration, vehicle information and the function
  dictionary; these files are read and their elements can be walked

## Tests
- The tests read the files of a made-up ECU (`testdata`, valid against the schema of the standard)
  and constructed cases (`odx_test.go`).
- `ODX_FILES` reads further archives and files and reports their layers, links and warnings:
  `ODX_FILES="a.pdx;b.odx-d,c.odx-d" go test -run TestExternalFiles -v`.
- The flash part has files of its own there (`FL_Demo.odx-f` with its two data files and
  `BV_Flash.odx-d`) and constructed cases for every rule and every refusal (`flash_test.go`).
- Fuzzing, one target at a time: `go test -run '^$' -fuzz='^FuzzRead$' -fuzztime=10m`. Targets:
  `FuzzRead` (any text as an ODX file), `FuzzSegments` (flash data written from records with
  right checksums gives exactly the bytes a filter lets pass), `FuzzFlashData` (any text as
  flash data in every format).

## Repository layout
```
doc.go         the package and which file holds what
element.go     the tree of elements and the XML reader
database.go    reading files and archives, links
layer.go       diagnostic layers and what they inherit
comm.go        services, messages, parameters
flash.go       flash files: ECU-MEM, sessions, the connector to the layers
flashdata.go   data blocks: the flash data, filters and segments
hexfile.go     Intel HEX, S-records and hexadecimal text
testdata/      the files of two made-up ECUs, written for the tests
```

## Disclaimer
This library is not affiliated with ASAM e.V. The standard, its schema and its example files are
not part of this repository.
