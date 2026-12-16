package odxReader

import (
	"bytes"
	"encoding/hex"
	"fmt"
)

// piece is a run of bytes at an address, as a record of a data file
// gives it.
type piece struct {
	address uint64
	data    []byte
}

// maxRecordAddress is the last address the records of Intel HEX and
// S-records can give: their addresses have 32 bits. A record that runs
// past it is refused rather than wrapped around to address 0. With the
// offset of a data block the data can still lie beyond 32 bits.
const maxRecordAddress = 1<<32 - 1

// lines calls f for every line of a text that is not empty, without
// the blanks around it. A final Ctrl-Z of DOS is no line.
func lines(text []byte, f func(number int, line []byte) error) error {
	number := 0
	for len(text) > 0 {
		number++
		line := text
		if i := bytes.IndexByte(text, '\n'); i >= 0 {
			line, text = text[:i], text[i+1:]
		} else {
			text = nil
		}
		line = bytes.Trim(line, " \t\r\x1a")
		if len(line) == 0 {
			continue
		}
		if err := f(number, line); err != nil {
			return fmt.Errorf("line %d: %w", number, err)
		}
	}
	return nil
}

// parseIntelHex reads data in the Intel HEX format: the data records
// with their addresses, in the order of the text. Every record is
// checked against its checksum.
func parseIntelHex(text []byte) ([]piece, error) {
	var pieces []piece
	var base uint64
	ended := false
	err := lines(text, func(_ int, line []byte) error {
		if ended {
			return fmt.Errorf("a record behind the end record")
		}
		if line[0] != ':' {
			return fmt.Errorf("an Intel HEX record starts with a colon")
		}
		record := make([]byte, hex.DecodedLen(len(line)-1))
		if _, err := hex.Decode(record, line[1:]); err != nil || len(line)%2 == 0 {
			return fmt.Errorf("the record is not made of pairs of hexadecimal digits")
		}
		if len(record) < 5 || len(record) != int(record[0])+5 {
			return fmt.Errorf("the record does not have the length it declares")
		}
		var sum byte
		for _, b := range record {
			sum += b
		}
		if sum != 0 {
			return fmt.Errorf("the checksum of the record is wrong")
		}
		data := record[4 : len(record)-1]
		offset := uint64(record[1])<<8 | uint64(record[2])
		switch record[3] {
		case 0x00:
			if len(data) == 0 {
				return nil
			}
			address := base + offset
			if address+uint64(len(data))-1 > maxRecordAddress {
				return fmt.Errorf("the record runs past the last address")
			}
			pieces = append(pieces, piece{address, data})
		case 0x01:
			ended = true
		case 0x02, 0x04:
			if len(data) != 2 {
				return fmt.Errorf("an address record with %d bytes", len(data))
			}
			base = uint64(data[0])<<8 | uint64(data[1])
			if record[3] == 0x02 {
				base <<= 4
			} else {
				base <<= 16
			}
		case 0x03, 0x05:
			// the start address of a program is no data
		default:
			return fmt.Errorf("record type %02X is not known", record[3])
		}
		return nil
	})
	return pieces, err
}

// parseSRecords reads data in the Motorola S-record format: the data
// records (S1, S2, S3) with their addresses, in the order of the text.
// Every record is checked against its checksum.
func parseSRecords(text []byte) ([]piece, error) {
	var pieces []piece
	err := lines(text, func(_ int, line []byte) error {
		if len(line) < 4 || (line[0] != 'S' && line[0] != 's') || line[1] < '0' || line[1] > '9' {
			return fmt.Errorf("an S-record starts with S and a digit")
		}
		record := make([]byte, hex.DecodedLen(len(line)-2))
		if _, err := hex.Decode(record, line[2:]); err != nil || len(line)%2 != 0 {
			return fmt.Errorf("the record is not made of pairs of hexadecimal digits")
		}
		if len(record) != int(record[0])+1 {
			return fmt.Errorf("the record does not have the length it declares")
		}
		var sum byte
		for _, b := range record {
			sum += b
		}
		if sum != 0xFF {
			return fmt.Errorf("the checksum of the record is wrong")
		}
		width := 0
		switch line[1] {
		case '1':
			width = 2
		case '2':
			width = 3
		case '3':
			width = 4
		case '0', '5', '6', '7', '8', '9':
			// header, record counts and start addresses are no data
			return nil
		default:
			return fmt.Errorf("record type S%c is not known", line[1])
		}
		if len(record) < width+2 {
			return fmt.Errorf("the record is too short for its address")
		}
		var address uint64
		for _, b := range record[1 : 1+width] {
			address = address<<8 | uint64(b)
		}
		data := record[1+width : len(record)-1]
		if len(data) == 0 {
			return nil
		}
		if address+uint64(len(data))-1 > maxRecordAddress {
			return fmt.Errorf("the record runs past the last address")
		}
		pieces = append(pieces, piece{address, data})
		return nil
	})
	return pieces, err
}

// parseHexDigits reads binary data that is written as hexadecimal
// digits, two for a byte, on any number of lines.
func parseHexDigits(text []byte) ([]byte, error) {
	var out []byte
	err := lines(text, func(_ int, line []byte) error {
		if len(line)%2 != 0 {
			return fmt.Errorf("an odd number of hexadecimal digits")
		}
		start := len(out)
		out = append(out, make([]byte, len(line)/2)...)
		if _, err := hex.Decode(out[start:], line); err != nil {
			return fmt.Errorf("the line is not made of hexadecimal digits")
		}
		return nil
	})
	return out, err
}
