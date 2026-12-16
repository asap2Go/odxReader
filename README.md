[![Codacy Badge](https://app.codacy.com/project/badge/Grade/96885a52a99a4e86811f3b8272e70477)](https://app.codacy.com/gh/asap2Go/odxReader/dashboard?utm_source=gh&utm_medium=referral&utm_content=&utm_campaign=Badge_grade)
[![Codacy Badge](https://app.codacy.com/project/badge/Coverage/96885a52a99a4e86811f3b8272e70477)](https://app.codacy.com/gh/asap2Go/odxReader/dashboard?utm_source=gh&utm_medium=referral&utm_content=&utm_campaign=Badge_coverage)
[![Build and Test](https://github.com/asap2Go/odxReader/actions/workflows/test.yml/badge.svg)](https://github.com/asap2Go/odxReader/actions/workflows/test.yml)
[![CodeQL](https://github.com/asap2Go/odxReader/actions/workflows/github-code-scanning/codeql/badge.svg)](https://github.com/asap2Go/odxReader/actions/workflows/github-code-scanning/codeql)
[![Go Reference](https://pkg.go.dev/badge/github.com/asap2Go/odxReader/v2.svg)](https://pkg.go.dev/github.com/asap2Go/odxReader/v2)

# odxReader

A Go library that reads diagnostic data in the ODX format (ASAM MCD-2 D, version 2.2.0 and the
versions before it): single ODX files and PDX archives. It depends on the standard library only
and needs Go 1.27.5 or newer.

It grew up as a package of [calibrationReader](https://github.com/asap2Go/calibrationReader) and
became a library of its own, because it shares no code with the reader for A2L and HEX files.

## Contents
- [What it does](#what-it-does)
- [Installation](#installation)
- [Example](#example)
- [How the data is resolved](#how-the-data-is-resolved)
- [Decoding and encoding](#decoding-and-encoding)
- [Flash data](#flash-data)
- [Speed](#speed)
- [Scope](#scope)
- [Tests](#tests)
- [Repository layout](#repository-layout)
- [Versioning](#versioning)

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
- **Decode** a response into the physical values of its parameters and **encode** a request from
  them, with the coded types, conversions, constraints, structures, fields, multiplexers, tables,
  trouble codes and environment data of the standard.
- **Flash data** (ODX-F): the sessions that can be programmed, their data blocks, and for every
  data block the bytes with the addresses they go to, from data in the Intel HEX format, in
  S-records or binary, written into the ODX file or in a file beside it.
- **Warnings** for what is wrong with the data without keeping it from being read.

## Installation
```
go get github.com/asap2Go/odxReader/v2
```
```go
import "github.com/asap2Go/odxReader/v2" // the package is odxReader
```

## Example
```go
db, err := odxReader.ReadFile("ecu.pdx") // or odxReader.ReadFiles("PR_Demo.odx-d", "BV_Demo.odx-d", ...)
for _, l := range db.Layers() {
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
are not unique. A `Warning` names the file and the element it is about (the link, the
`PARENT-REF`, the layer), so that a program can show the place; `String` writes it in one line.
The first 200 are kept, and `Database.SkippedWarnings` says how many more there were.

The library prints nothing and logs nothing by default. `SetLogger` takes a logger of `log/slog`:
```go
handler := slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})
odxReader.SetLogger(slog.New(handler)) // at any time, also while files are read; nil switches it off
```
It gets the warnings at warn level when they are found, files that cannot be read at error level
(they are the error of `ReadFiles` as well) and what was read at debug level. A message that
cannot be decoded or coded is the error of that call and is not logged.

## Decoding and encoding
```go
ecu := db.Layer("BV_Decode")
read := ecu.DiagComm("ReadData")

request, err := read.EncodeRequest(map[string]any{"Id": "Electric"}) // 22 10 03
response, err := read.DecodeResponse([]byte{0x62, 0x10, 0x03, 0x7D, 0x05}, request)
fmt.Print(response)
// SID = 98
// Id = 0x1003 -> Electric
// Data -> Electric
//   Voltage = 12.5 V
//   State = running
voltage := response.Param("Data").Child("Voltage")
fmt.Println(voltage.Value.Float, voltage.Unit, voltage.Internal.Int) // 12.5 V 125
```
- **Responses.** `DiagComm.DecodeResponse` tries the positive responses of the service, its
  negative ones and the global negative responses of the layer, and takes the first whose fixed
  values the message holds; `Decoding.Message` says which one it was. `Message.Decode` reads a
  message with one description.
- **What a parameter gives.** A `Decoded` has the internal value as it lies in the message, the
  physical value after the conversion, the unit, the place in the message, the trouble code of a
  `DTC-DOP`, and its parts: the parameters of a structure, the items of a field, the case of a
  multiplexer, the row of a table, the environment data of a trouble code.
- **Values without a physical value.** A value that the data object does not allow
  (`INTERNAL-CONSTR`, `PHYS-CONSTR`) or cannot convert is no error: its `Decoded` has a `Problem`
  and, where the file says so, a `Validity` such as `NOT-AVAILABLE`.
- **Errors.** A fixed value that the message does not hold gives a `*MismatchError`. A message
  that is shorter than its description, or a description that cannot be followed, gives an error
  that names the parameter; what was read before it is returned with it.
- **Requests.** `Encode` takes the physical values by the names of the parameters: a number, a
  text, bytes, a map for a structure, a slice of maps for the items of a field. Parameters that
  are left out get the default of the file, fixed values need none, a `LENGTH-KEY` is filled in,
  and the key of a table is given as the key or as the name of its row. `Decoding.Values`
  returns a message in this form; a parameter that had no physical value is not among them, so
  written again it gets the default of the file.
- **Single values.** `Layer.DataObject` and `Param.DataObject` give a simple data object:
  `ToPhysical`, `ToInternal`, `Unit`, `Texts` (the choices of a text table), `DTCs`, `Format`.

How the standard is read where it leaves room:
- A calculation between two whole-number types is one in whole numbers; its division drops the
  fraction. Every other calculation is in floats, and a result that has to be a whole number is
  rounded to the nearest one.
- The way back through a `LINEAR` or `SCALE-LINEAR` conversion is calculated; `RAT-FUNC` and
  `SCALE-RAT-FUNC` have a way back only if the file gives both directions. A text of a
  `TEXTTABLE` is sent as its `COMPU-INVERSE-VALUE`, or as the lower limit of its range.
- Whole numbers have up to 64 bits, although the standard gives `A_INT32` and `A_UINT32` 32:
  files have longer ones under these names. An unsigned number from 2^63 on has a `Problem`.
- `COMPUCODE` (a conversion by a program) is not run; such a value has a `Problem`.
- A number in decimal digits (`BCD-P`, `BCD-UP`) whose length is no multiple of a digit has a
  last digit of fewer bits; it is read and written as long as the digit fits into them.
- Bytes at the end of a message that no parameter covers are no error; they are in
  `Decoding.Rest`, and `DecodeResponse` prefers a response without them.
- A `DYNAMIC` parameter (data defined at run time) gives the rest of the message as bytes.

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
    (`Segment.Address`; `Segment.SourceAddress` is the one of the data). Addresses, sizes and
    the ranges of filters, segments, checksums and the memory have up to 64 bits, and the offset
    up to 63 and a sign. The records of Intel HEX and S-records have addresses of 32 bits; the
    offset of a block can move their data beyond.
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

## Speed
Files are read by a reader of their own for the plain shape nearly all XML of this kind has
(`fastxml.go`). Whatever it does not know for certain it hands to the decoder of the standard
library, which reads the file instead and words the errors; tests and a fuzz target hold the two
to the same result. What a service needs for a message (its parameters, their data objects,
coded types and fixed values) is prepared once and kept.

Measured with `go test -bench . -benchtime=1s` on two cores of a cloud machine, the median of
three runs in turns with the version before:

| | before | now |
|---|---|---|
| read a file of 10 MB (200 base variants) | 522 ms, 20 MB/s | 122 ms, 85 MB/s |
| decode a response with 15 parameters | 9.2 µs, 33 allocations | 6.8 µs, 17 allocations |
| decode a response with 50 trouble codes | 140 µs, 624 allocations | 92 µs, 134 allocations |
| decode a negative response | 3.4 µs, 34 allocations | 2.5 µs, 15 allocations |
| encode a request with 11 parameters | 11.6 µs, 72 allocations | 3.3 µs, 7 allocations |

The benchmarks are in `bench_test.go`; the numbers of another machine differ.

## Scope
Not done yet:
- the matching of ECU variants
- writing a multiplexer or environment data into a message (they are read)
- types for communication parameters, ECU configuration, vehicle information and the function
  dictionary; these files are read and their elements can be walked

## Tests
- The tests read the files of a made-up ECU (`testdata`, valid against the schema of the standard)
  and constructed cases (`odx_test.go`).
- `ODX_FILES` reads further archives and files and reports their layers, links and warnings:
  `ODX_FILES="a.pdx;b.odx-d,c.odx-d" go test -run TestExternalFiles -v`.
- Decoding and encoding have a file of their own (`BV_Decode.odx-d`, a made-up ECU whose services
  use every way a value can lie in a message) and constructed cases for coded types
  (`coded_test.go`), conversions (`compu_test.go`) and messages (`decode_test.go`).
- The flash part has files of its own there (`FL_Demo.odx-f` with its two data files and
  `BV_Flash.odx-d`) and constructed cases for every rule and every refusal (`flash_test.go`).
- Limits and refusals of conversions, fields, tables, flash descriptions and archives that
  cannot be read have constructed cases of their own (`edges_test.go`, `value_test.go`). The
  tests reach 99.9 % of the statements (`go test -cover`); what is left are two checks against
  files of more than 1 GiB.
- The fast reader is held against the decoder of the standard library with the test files and a
  list of shapes it reads or hands over (`fastxml_test.go`).
- Files are read in goroutines of their own. A panic there could not be caught by the program
  that uses the library, so it is returned as the error of that file.
- On GitHub every pushed commit is built, vetted and tested with the race detector on Linux and
  Windows, the licences of what the module is built from are checked, and the API is compared
  with the last release (`test.yml`, see [Versioning](#versioning)). For
  `main` the coverage of the tests is measured and shown in the summary of the run
  (`codacy-coverage.yml`), and the code is scanned by DevSkim and Codacy, next to the CodeQL scan
  that GitHub runs by itself (its default setup; a CodeQL workflow of the repository cannot be
  used next to it). The two Codacy workflows send their results only where the repository has the
  secret `CODACY_PROJECT_TOKEN`.
- Fuzzing, one target at a time: `go test -run '^$' -fuzz='^FuzzRead$' -fuzztime=10m`. `tools/fuzz.sh` and
  `tools/fuzz.ps1` run all targets one after the other, each for one minute or for the time given
  (`tools/fuzz.sh 10s`). With `-keep` (`-Keep`) the inputs a run collects are written to
  `testdata/fuzz` of the packages instead of the build cache of Go, to be committed now and then. No input
  may end the program, and what is read has to hold together:
  - `FuzzRead`: any text as an ODX file; what is read is asked for its layers, services and
    decodings.
  - `FuzzFastReader`: any text gives the same tree and the same refusal with the fast reader as
    with the decoder of the standard library.
  - `FuzzDecode`: any bytes as every message of the test file; what is read with a physical
    value for every parameter gives, written and read again, the same values. (A parameter
    without one is not among the values, and the default of the file is written for it.)
  - `FuzzDescription`: any description of a parameter with any message.
  - `FuzzCodedType`: any coded type takes a value out of any bytes; what is read can be
    written, and what was written is read as the same value. (It found that a number in decimal
    digits whose last digit has fewer than four bits was read and could not be written.)
  - `FuzzCompuMethod`: any conversion with any value, in both directions.
  - `FuzzSegments`: flash data written from records with right checksums gives exactly the
    bytes a filter lets pass.
  - `FuzzFlashData`: any text as flash data in every format.

## Repository layout
```
doc.go         the package and which file holds what
element.go     the tree of elements, and reading a file with the decoder of the standard library
fastxml.go     the reader for the plain shape of XML that nearly every file has
database.go    reading files and archives, links
layer.go       diagnostic layers and what they inherit
comm.go        services, messages, parameters
value.go       values and their data types
codedtype.go   how a value lies in a message (DIAG-CODED-TYPE)
compu.go       the conversion between internal and physical values (COMPU-METHOD)
dop.go         simple data objects, constraints, trouble codes
decode.go      taking a message apart
encode.go      putting a message together
flash.go       flash files: ECU-MEM, sessions, the connector to the layers
flashdata.go   data blocks: the flash data, filters and segments
hexfile.go     Intel HEX, S-records and hexadecimal text
testdata/      the files of three made-up ECUs, written for the tests
```

## Versioning
The module follows [semantic versioning](https://semver.org) from v2 on. An API that breaks
programs built on it changes only in a new major version, under a new module path
(`github.com/asap2Go/odxReader/v3`, ...); a minor version adds to the API, a patch version
changes none of it. The job `api` of `test.yml` holds every commit to this:
[gorelease](https://pkg.go.dev/golang.org/x/exp/cmd/gorelease) compares the API with the last
release and fails on a change that does not fit the version.

What is said in the documentation of a type is part of its API. Among it: the types that are
handed out as pointers cannot be compared with `==`, so that fields of any kind can be added to
them; the small value types `Attr`, `Object`, `AddressRange`, `TypedValue`, `Security` and
`Warning` can, and stay so.

### Changes from v1
v1 (`github.com/asap2Go/odxReader`, v1.0.0 and v1.0.1) stays as it is. To move a program to v2:
- Import `github.com/asap2Go/odxReader/v2`; the package is still `odxReader`.
- `IsLink` is `IsRef`.
- `Database.Layers` is a method: `db.Layers()`.
- `Database.Warnings` returns `[]Warning` instead of `[]string`. `Warning.String` gives the line
  of v1, now with the name of the file in front of every warning, also of those about layers and
  flash connectors; `Warning.File`, `Warning.Element` and `Warning.Message` give its parts. The
  last line `N more warnings` is gone: `Database.SkippedWarnings` returns N.
- Flash addresses and sizes are `uint64`: `AddressRange.Start` and `End`, `Checksum.Start` and
  `End`, `PhysSegment.Start`, `End` and `BlockSize`, `Segment.SourceAddress`, `Address` and
  `UncompressedSize`. Addresses beyond 32 bits are read instead of refused.
- `TypedValue.Type` is a `DataType` instead of a `string`.
- `DiagComm`, `Message`, `Param`, `DTC`, `MismatchError`, `ECUMem`, `Session`, `DataBlock`,
  `FlashData`, `MemConnector` and `SessionDesc` can no longer be compared with `==` as structs:
  compare their pointers, or their `Element`.

New, without changing what was there: `DiagComm.View`, `Message.View` and `Param.View` (the layer
they are seen from), `Kind.String`, `SetLogger` may be called while files are read, and
`Element.Parent` may be called on nil.

## Disclaimer
This library is not affiliated with ASAM e.V. The standard, its schema and its example files are
not part of this repository.
