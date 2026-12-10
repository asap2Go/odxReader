// Package odxReader reads diagnostic data in the ODX format (ASAM MCD-2 D,
// version 2.2.0 and the versions before it): single ODX files and PDX
// archives.
//
// A Database holds the files as trees of elements, so nothing a file
// says is lost, and resolves what connects them: the links between
// elements (Database.Target) and the inheritance between diagnostic
// layers (Layer.Objects). Services with their requests, responses and
// parameters have types of their own (DiagComm, Message, Param).
// Flash files have types for what is programmed (ECUMem, Session,
// DataBlock) and give the bytes with their addresses
// (DataBlock.Segments).
//
// The package depends on the standard library only. It writes no log;
// what is wrong with the data without keeping it from being read is in
// Database.Warnings. A Database is not changed after it was read and
// may be used from several goroutines.
//
//   - element.go   the tree of elements and the XML reader
//   - database.go  reading files and archives, links
//   - layer.go     diagnostic layers and what they inherit
//   - comm.go      services, messages, parameters
//   - flash.go     flash files: ECU-MEM, sessions, the connector to the layers
//   - flashdata.go data blocks and the segments of their flash data
//   - hexfile.go   Intel HEX and S-records, the formats of flash data
package odxReader
