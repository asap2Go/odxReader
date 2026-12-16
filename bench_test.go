package odxReader

import (
	"bytes"
	"fmt"
	"os"
	"testing"
)

// largeODX builds one file with the base variant of the decoding test
// data many times over, each copy with names and IDs of its own: about
// 50 kB a copy.
func largeODX(tb testing.TB, copies int) []byte {
	tb.Helper()
	data, err := os.ReadFile(decodeFile)
	if err != nil {
		tb.Fatal(err)
	}
	start := bytes.Index(data, []byte("<BASE-VARIANT "))
	end := bytes.LastIndex(data, []byte("</BASE-VARIANTS>"))
	var b bytes.Buffer
	b.Write(data[:start])
	for i := 0; i < copies; i++ {
		suffix := fmt.Sprintf(`.%d"`, i)
		one := bytes.ReplaceAll(data[start:end], []byte("<SHORT-NAME>BV_Decode</SHORT-NAME>"), []byte(fmt.Sprintf("<SHORT-NAME>BV_Decode%d</SHORT-NAME>", i)))
		// every ID and every link to one gets the number of the copy
		var out bytes.Buffer
		for {
			k := bytes.Index(one, []byte(`ID="`))
			if k < 0 {
				break
			}
			q := k + 4 + bytes.IndexByte(one[k+4:], '"')
			out.Write(one[:q])
			out.WriteString(suffix)
			one = one[q+1:]
		}
		out.Write(one)
		b.Write(out.Bytes())
	}
	b.Write(data[end:])
	return b.Bytes()
}

// The file reader: the fast one, and the decoder of the standard
// library it stands in for.
func BenchmarkParse(b *testing.B) {
	data := largeODX(b, 200)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok := fastParse(data); !ok {
			b.Fatal("not read by the fast reader")
		}
	}
}

func BenchmarkParseStandard(b *testing.B) {
	data := largeODX(b, 200)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := slowParse(data); err != nil {
			b.Fatal(err)
		}
	}
}

// Reading a file with everything: the tree, the IDs, the layers.
func BenchmarkRead(b *testing.B) {
	data := largeODX(b, 200)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		db, err := build([]document{{name: "large.odx-d", data: data}})
		if err != nil || len(db.Layers()) != 200 {
			b.Fatal(err)
		}
	}
}

func benchLayer(b *testing.B) *Layer {
	db, err := ReadFiles(decodeFile)
	if err != nil {
		b.Fatal(err)
	}
	return db.Layer("BV_Decode")
}

// A response with twelve values of many kinds.
func BenchmarkDecodeValues(b *testing.B) {
	c := benchLayer(b).DiagComm("ReadValues")
	pdu := []byte{0x62, 0x40, 0x00, 0x10, 0x27, 0x7D, 0x03, 0x0F, 0x96, 0x0C, 0xFF, 0xF3, 0x85, 0x00, 0x00, 0x20, 0x41, 0xA5, 0xC3, 0x05, 0x0F}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if d, err := c.DecodeResponse(pdu, nil); err != nil || len(d.Params) != 15 {
			b.Fatal(err)
		}
	}
}

// A response with fifty trouble codes, each with its bits of status.
func BenchmarkDecodeCodes(b *testing.B) {
	c := benchLayer(b).DiagComm("ReadCodes")
	pdu := []byte{0x59, 0x02, 0xFF}
	for i := 0; i < 50; i++ {
		pdu = append(pdu, 0x01, 0x15, byte(i), 0x09)
	}
	b.SetBytes(int64(len(pdu)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if d, err := c.DecodeResponse(pdu, nil); err != nil || len(d.Param("Records").Children) != 50 {
			b.Fatal(err)
		}
	}
}

// A negative response: the positive ones are tried first.
func BenchmarkDecodeNegative(b *testing.B) {
	c := benchLayer(b).DiagComm("ReadValues")
	pdu, request := []byte{0x7F, 0x22, 0x31}, []byte{0x22, 0x40, 0x00}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if d, err := c.DecodeResponse(pdu, request); err != nil || !d.Message.Negative() {
			b.Fatal(err)
		}
	}
}

// A request with eleven values.
func BenchmarkEncodeValues(b *testing.B) {
	c := benchLayer(b).DiagComm("WriteValues")
	values := map[string]interface{}{"Speed": 2500, "Pedal": 200, "Scaled": 23, "Offset": -0.25, "Magnitude": -5, "Ratio": 10.0, "Channels": 83, "Tester": 0xF1}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if pdu, err := c.EncodeRequest(values); err != nil || len(pdu) != 19 {
			b.Fatal(err)
		}
	}
}

// The services of a layer with what they inherit.
func BenchmarkServices(b *testing.B) {
	db := demo(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, l := range db.Layers() {
			for _, c := range l.DiagComms() {
				c.Request()
				c.PosResponses()
			}
		}
	}
}
