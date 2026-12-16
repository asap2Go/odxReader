// Package odxReader reads diagnostic data in the ODX format (ASAM MCD-2 D,
// version 2.2.0 and the versions before it): single ODX files and PDX
// archives.
//
// A Database holds the files as trees of elements, so nothing a file
// says is lost, and resolves what connects them: the links between
// elements (Database.Target) and the inheritance between diagnostic
// layers (Layer.Objects). Services with their requests, responses and
// parameters have types of their own (DiagComm, Message, Param). A
// message is taken apart into the physical values of its parameters
// (DiagComm.DecodeResponse, Message.Decode) and put together from them
// (DiagComm.EncodeRequest, Message.Encode); a DataObject does the same
// for a single value.
// Flash files have types for what is programmed (ECUMem, Session,
// DataBlock) and give the bytes with their addresses
// (DataBlock.Segments).
//
// The package depends on the standard library only. It logs nothing
// unless SetLogger gives it a logger of log/slog; what is wrong with the
// data without keeping it from being read is in Database.Warnings. A Database is not changed after it was read and
// may be used from several goroutines; what decoding makes ready of a
// data object is kept for the next message.
//
//   - element.go   the tree of elements and the XML reader of the standard library
//   - fastxml.go   the fast XML reader for the plain shape of nearly every file
//   - database.go  reading files and archives, links
//   - layer.go     diagnostic layers and what they inherit
//   - comm.go      services, messages, parameters
//   - value.go     values and their data types
//   - codedtype.go how a value lies in a message (DIAG-CODED-TYPE)
//   - compu.go     the conversion between internal and physical values (COMPU-METHOD)
//   - dop.go       simple data objects, constraints, trouble codes
//   - decode.go    taking a message apart
//   - encode.go    putting a message together
//   - flash.go     flash files: ECU-MEM, sessions, the connector to the layers
//   - flashdata.go data blocks and the segments of their flash data
//   - hexfile.go   Intel HEX and S-records, the formats of flash data
package odxReader
