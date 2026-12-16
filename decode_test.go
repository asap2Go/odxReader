package odxReader

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// decodeFile is a made-up ECU whose services use every way a value can
// lie in a message (see the comment at its top).
const decodeFile = testDir + "BV_Decode.odx-d"

func decodeLayer(t testing.TB) *Layer {
	t.Helper()
	db, err := ReadFiles(decodeFile)
	if err != nil {
		t.Fatal(err)
	}
	if w := db.Warnings(); len(w) > 0 {
		t.Fatalf("warnings: %q", w)
	}
	return layer(t, db, "BV_Decode")
}

func comm(t testing.TB, l *Layer, name string) *DiagComm {
	t.Helper()
	c := l.DiagComm(name)
	if c == nil {
		t.Fatalf("no service %s", name)
	}
	return c
}

// unindent takes the indentation of the test file off a text.
func unindent(text string) string {
	text = strings.TrimPrefix(text, "\n")
	indent := len(text) - len(strings.TrimLeft(text, "\t"))
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimRight(text, "\t\n"), "\n") {
		if len(line) >= indent {
			line = line[indent:]
		}
		b.WriteString(line + "\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// exchanges are requests with responses of the control unit and what
// the responses say. again is what the values of the response give
// when they are put together again: "=" for the response itself, ""
// for nothing, because the response holds what cannot be written.
var exchanges = []struct {
	service, request, response string
	message                    string // the response it is
	again                      string
	want                       string
}{
	{"ReadTemp", "22 10 01", "62 10 01 8C", "PR_ReadTemp", "=", `
		SID = 98
		DID = 4097
		Coolant = 30.0 °C
		`},
	// the sensor has no value: the data object says so
	{"ReadTemp", "22 10 01", "62 10 01 FF", "PR_ReadTemp", "", `
		SID = 98
		DID = 4097
		Coolant ? 255 (the internal value 255 is NOT-AVAILABLE (no signal))
		`},
	{"ReadTemp", "22 10 01", "7F 22 31", "NR_Refused", "=", `
		SID = 127
		Service = 22
		Code = 49
		Reason = request out of range
		`},
	// a reason the service does not name: the response of the layer
	{"ReadTemp", "22 10 01", "7F 22 11", "GNR_Any", "=", `
		SID = 127
		Service = 34
		Reason = service not supported
		`},
	// a text of fixed length, a field of fixed size whose items have a
	// byte to spare, digits, a text that a zero ends, a text with its
	// length before it
	{"ReadIdent", "22 F1 90", "62 F1 90 57 30 4C 30 30 30 30 35 31 54 32 31 32 33 34 35 36 01 02 00 03 04 00 20 24 44 65 6D 6F 00 02 00 E4", "PR_ReadIdent", "=", `
		SID = 98
		DID = 61840
		VIN = W0L000051T2123456
		Versions
		  [0]
		    Major = 1
		    Minor = 2
		  [1]
		    Major = 3
		    Minor = 4
		Built = 2024
		Name = Demo
		Note = ä
		`},
	// a table: the key says which row the data is of
	{"ReadData", "22 10 01", "62 10 01 8C 90", "PR_ReadData", "=", `
		SID = 98
		Id = 0x1001 -> Temperatures
		Data -> Temperatures
		  Coolant = 30.0 °C
		  Oil = 32.0 °C
		`},
	{"ReadData", "22 10 02", "62 10 02 10 27", "PR_ReadData", "=", `
		SID = 98
		Id = 0x1002 -> Speed
		Data = 2500 1/min -> Speed
		`},
	{"ReadData", "22 10 03", "62 10 03 7D 05", "PR_ReadData", "=", `
		SID = 98
		Id = 0x1003 -> Electric
		Data -> Electric
		  Voltage = 12.5 V
		  State = running
		`},
	{"ReadData", "22 10 04", "62 10 04", "PR_ReadData", "=", `
		SID = 98
		Id = 0x1004 -> Reset
		Data -> Reset
		`},
	// trouble codes to the end of the message, each with bits of status;
	// the last code is one the file does not know
	{"ReadCodes", "19 02 FF", "59 02 FF 01 15 00 09 C1 00 00 80 C1 01 00 01", "PR_ReadCodes", "=", `
		SID = 89
		Kind = 2
		Available = 255
		Records
		  [0]
		    Code = 0x11500 P0115 Coolant temperature sensor: circuit
		    Status
		      TestFailed = yes
		      Confirmed = yes
		      Lamp = no
		      Other
		  [1]
		    Code = 0xC10000 U0100 Lost communication with the engine control unit
		    Status
		      TestFailed = no
		      Confirmed = no
		      Lamp = yes
		      Other
		  [2]
		    Code = 0xC10100
		    Status
		      TestFailed = yes
		      Confirmed = no
		      Lamp = no
		      Other
		`},
	// data that depends on the trouble code: a part for every code, then
	// the part of the code, if it has one
	{"ReadSnapshots", "19 04", "59 04 01 15 00 00 30 39 8C 05 62 00 00 30 3A 7D 05 12 34 56 00 00 01", "PR_ReadSnapshots", "", `
		SID = 89
		Kind = 4
		Snapshots
		  [0]
		    Code = 0x11500 P0115 Coolant temperature sensor: circuit
		    Data -> EV_Temp
		      Odometer = 12345
		      Coolant = 30.0 °C
		  [1]
		    Code = 0x56200 P0562 System voltage low
		    Data -> EV_Volt
		      Odometer = 12346
		      Voltage = 12.5 V
		      State = running
		  [2]
		    Code = 0x123456
		    Data
		      Odometer = 1
		`},
	// a multiplexer: a key chooses what follows
	{"ReadSensor", "22 20 00", "62 20 00 01 8C 90", "PR_ReadSensor", "", `
		SID = 98
		DID = 8192
		Sensor = 1 -> Temperatures
		  Coolant = 30.0 °C
		  Oil = 32.0 °C
		`},
	{"ReadSensor", "22 20 00", "62 20 00 03 7D 00", "PR_ReadSensor", "", `
		SID = 98
		DID = 8192
		Sensor = 3 -> Electric
		  Voltage = 12.5 V
		  State = off
		`},
	{"ReadSensor", "22 20 00", "62 20 00 09", "PR_ReadSensor", "", `
		SID = 98
		DID = 8192
		Sensor = 9 -> Nothing
		`},
	{"ReadSensor", "22 20 00", "62 20 00 07", "PR_ReadSensor", "", `
		SID = 98
		DID = 8192
		Sensor = 7 -> Other
		`},
	// a field whose number of items the message names, one that a mark
	// ends, and the parameters behind them
	{"ReadPairs", "22 20 01", "62 20 01 02 12 05 34 06 56 07 FF AA", "PR_ReadPairs", "=", `
		SID = 98
		DID = 8193
		Counted = 2
		  [0]
		    Channel = 1
		    Gain = 2
		    Level = 5
		  [1]
		    Channel = 3
		    Gain = 4
		    Level = 6
		Marked
		  [0]
		    Channel = 5
		    Gain = 6
		    Level = 7
		Mark
		Checksum = 170
		`},
	{"ReadPairs", "22 20 01", "62 20 01 00 FF 00", "PR_ReadPairs", "=", `
		SID = 98
		DID = 8193
		Counted = 0
		Marked
		Mark
		Checksum = 0
		`},
	// numbers of many kinds; the state is sent as 3 and written as 1, the
	// first of the values that mean "starting", and of the channels only
	// the bits of the mask are written
	{"ReadValues", "22 40 00", "62 40 00 10 27 7D 03 0F 96 0C FF F3 85 00 00 20 41 A5 C3 05 0F", "PR_ReadValues", "", `
		SID = 98
		DID = 16384
		Speed = 2500 1/min
		Voltage = 12.5 V
		State = starting
		Curve = 60
		Pedal = 200
		Scaled = 23
		Offset = -0.25
		Mode = 3
		Magnitude = -5
		Ratio = 10.00
		Channels = 83
		Fixed = running
		Square = 225
		`},
	// two positive responses: the fixed values tell them apart
	{"Unlock", "27 02 01 02 03 04", "67 02", "PR_Unlock", "=", `
		SID = 103
		Level = 2
		`},
	{"Unlock", "27 02 01 02 03 04", "67 01 DE AD BE EF", "PR_Unlock_2", "=", `
		SID = 103
		Level = 1
		Seed = DEADBEEF
		`},
	{"WriteElectric", "2E 10 03 7D 05", "6E 10 03", "PR_WriteElectric", "=", `
		SID = 110
		Id = 1003
		`},
}

func TestDecodeResponses(t *testing.T) {
	l := decodeLayer(t)
	for _, x := range exchanges {
		name := x.service + " " + x.response
		c := comm(t, l, x.service)
		response := unhex(t, x.response)
		d, err := c.DecodeResponse(response, unhex(t, x.request))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got, want := strings.TrimSuffix(d.String(), "\n"), unindent(x.want); got != want || d.Message.ShortName != x.message || len(d.Rest) != 0 {
			t.Errorf("%s is %s, rest %X:\n%s\nwant %s:\n%s", name, d.Message.ShortName, d.Rest, got, x.message, want)
		}
		if d.Message.Negative() != (response[0] == 0x7F) {
			t.Errorf("%s: negative is %v", name, d.Message.Negative())
		}
		// the request of the exchange is one the service describes
		if _, err := c.DecodeRequest(unhex(t, x.request)); err != nil {
			t.Errorf("%s: the request: %v", name, err)
		}
		// the values of the response give the response again
		again, err := d.Message.Encode(d.Values())
		switch {
		case x.again == "" && err == nil:
			t.Errorf("%s: put together again as %X", name, again)
		case x.again == "=" && (err != nil || !bytes.Equal(again, response)):
			t.Errorf("%s: put together again as %X (%v)", name, again, err)
		}
	}
}

// What a decoded parameter says beside its value.
func TestDecodedDetails(t *testing.T) {
	l := decodeLayer(t)
	d, err := comm(t, l, "ReadValues").DecodeResponse(unhex(t, "62 40 00 10 27 7D 03 0F 96 0C FF F3 85 00 00 20 41 A5 C3 05 0F 99 98"), nil)
	if err != nil || !bytes.Equal(d.Rest, []byte{0x99, 0x98}) {
		t.Fatalf("%v, rest %X", err, d.Rest)
	}
	var places []string
	for _, p := range d.Params {
		places = append(places, fmt.Sprintf("%s %d.%d %d/%d %s", p.Name, p.BytePosition, p.BitPosition, p.BitLength, p.ByteLength(), p.Internal))
	}
	if want := []string{"SID 0.0 8/1 98", "DID 1.0 16/2 16384", "Speed 3.0 16/2 10000", "Voltage 5.0 8/1 125", "State 6.0 8/1 3", "Curve 7.0 8/1 15", "Pedal 8.0 8/1 150",
		"Scaled 9.0 8/1 12", "Offset 10.4 12/2 -1", "Mode 11.0 4/1 3", "Magnitude 12.0 8/1 -5", "Ratio 13.0 32/4 10", "Channels 17.0 16/2 83", "Fixed 19.0 8/1 5", "Square 20.0 8/1 15"}; !reflect.DeepEqual(places, want) {
		t.Errorf("places %q", places)
	}
	speed := d.Param("Speed")
	if speed.Unit != "1/min" || speed.DataObject.ShortName != "DOP_Speed" || speed.Kind != Single || speed.Param.Type != "VALUE" || speed.Value.Type != UInt32 || d.Param("Nothing") != nil {
		t.Errorf("speed %+v", speed)
	}

	d, err = comm(t, l, "ReadCodes").DecodeResponse(unhex(t, "59 02 FF 01 15 00 09 C1 01 00 01"), nil)
	if err != nil {
		t.Fatal(err)
	}
	records := d.Param("Records")
	if records.Kind != List || len(records.Children) != 2 || records.BytePosition != 3 || records.ByteLength() != 8 {
		t.Fatalf("records %+v", records)
	}
	if names := fmt.Sprint(Single, Group, List, Kind(3), Kind(-1)); names != "single group list unknown kind unknown kind" {
		t.Errorf("the names of the kinds: %s", names)
	}
	item := records.Children[0]
	code := item.Child("Code")
	if item.Kind != Group || item.Name != "" || item.Param != nil || item.BytePosition != 3 || item.ByteLength() != 4 || code.DTC == nil || code.DTC.ShortName != "DTC_P0115" ||
		code.DTC.TroubleCode != 0x011500 || code.DTC.DisplayCode != "P0115" || code.DTC.Level != 2 || code.DTC.Element.Name != "DTC" || item.Child("Status").Kind != Group ||
		item.Child("Status").Child("Confirmed").BitPosition != 3 || item.Child("Nothing") != nil {
		t.Errorf("item %+v, code %+v", item, code)
	}
	if unknown := records.Children[1].Child("Code"); unknown.DTC != nil || unknown.Value.Int != 0xC10100 {
		t.Errorf("a code the file does not know: %+v", unknown)
	}
	want := map[string]interface{}{"SID": int64(0x59), "Kind": int64(2), "Available": int64(255), "Records": []map[string]interface{}{
		{"Code": int64(0x011500), "Status": map[string]interface{}{"TestFailed": "yes", "Confirmed": "yes", "Lamp": "no"}},
		{"Code": int64(0xC10100), "Status": map[string]interface{}{"TestFailed": "yes", "Confirmed": "no", "Lamp": "no"}}}}
	if got := d.Values(); !reflect.DeepEqual(got, want) {
		t.Errorf("values %v", got)
	}

	d, _ = comm(t, l, "ReadTemp").DecodeResponse(unhex(t, "62 10 01 FF"), nil)
	if p := d.Param("Coolant"); p.Validity != "NOT-AVAILABLE" || !p.Value.IsZero() || p.Internal.Int != 255 || p.Problem == "" || len(d.Values()) != 2 {
		t.Errorf("a value that is not available: %+v", p)
	}
	d, _ = comm(t, l, "ReadSensor").DecodeResponse(unhex(t, "62 20 00 02 BE 09"), nil)
	sensor := d.Param("Sensor")
	if sensor.Kind != Group || sensor.Selected != "Electric" || sensor.Value.Int != 2 || sensor.ByteLength() != 3 || sensor.Child("Voltage").Validity != "NOT-VALID" ||
		sensor.Child("State").Value.Text != "unknown" || sensor.Child("State").BytePosition != 5 {
		t.Errorf("sensor %+v", sensor)
	}
	d, _ = comm(t, l, "ReadData").DecodeResponse(unhex(t, "62 10 02 10 27"), nil)
	if id, data := d.Param("Id"), d.Param("Data"); id.Selected != "Speed" || data.Selected != "Speed" || data.Kind != Single || data.Value.Int != 2500 || data.Unit != "1/min" ||
		!reflect.DeepEqual(d.Values(), map[string]interface{}{"SID": int64(0x62), "Id": int64(0x1002), "Data": int64(2500)}) {
		t.Errorf("id %+v, data %+v", id, data)
	}
	if (Value{}).Interface() != nil || !bytes.Equal(BytesValue([]byte{1}).Interface().([]byte), []byte{1}) || Float64Value(1.5).Interface() != 1.5 {
		t.Error("values as plain values of Go")
	}
}

// Messages that are not what a description says.
func TestDecodeErrors(t *testing.T) {
	l := decodeLayer(t)
	// no message that ends early is read as a whole one, whatever its
	// kind, and none stops the program
	for _, x := range exchanges {
		c := comm(t, l, x.service)
		full := unhex(t, x.response)
		var m *Message
		for _, candidate := range append(append(c.PosResponses(), c.NegResponses()...), &Message{Element: l.Objects(GlobalNegResponses)[0].Element, ShortName: "GNR_Any", view: l}) {
			if candidate.ShortName == x.message {
				m = candidate
			}
		}
		whole, _ := m.Decode(full, nil)
		for n := 0; n < len(full); n++ {
			d, err := m.Decode(full[:n], nil)
			if d == nil || d.Message != m {
				t.Fatalf("%s cut to %d bytes: no decoding beside the error", x.service, n)
			}
			if err == nil && strings.Count(d.String(), "\n") >= strings.Count(whole.String(), "\n") && n < 3 {
				t.Errorf("%s cut to %d bytes is read as\n%s", x.service, n, d)
			}
			c.DecodeResponse(full[:n], unhex(t, x.request))
		}
	}
	temp := comm(t, l, "ReadTemp").PosResponses()[0]
	d, err := temp.Decode(unhex(t, "62 10 01"), nil)
	if !errors.Is(err, errShort) || err.Error() != "parameter Coolant: the message ends before the value does" || len(d.Params) != 3 || d.Param("DID").Value.Int != 0x1001 {
		t.Errorf("a message that ends early: %v, %v", err, d)
	}
	var mismatch *MismatchError
	if _, err := temp.Decode(unhex(t, "62 10 02 8C"), nil); !errors.As(err, &mismatch) || mismatch.Param != "DID" || mismatch.Want != "4097" || mismatch.Got != "4098" ||
		err.Error() != "the parameter DID is 4098, not 4097" {
		t.Errorf("another identifier: %v", err)
	}
	// a part of the request that the response repeats
	write := comm(t, l, "WriteElectric")
	for request, fits := range map[string]bool{"2E 10 03 7D 05": true, "2E 10 04 7D 05": false, "2E 10": false, "": false} {
		_, err := write.PosResponses()[0].Decode(unhex(t, "6E 10 03"), unhex(t, request))
		if fits != (err == nil) || (!fits && !errors.As(err, &mismatch)) {
			t.Errorf("the response to the request %q: %v", request, err)
		}
	}
	if _, err := write.DecodeResponse(unhex(t, "6E 10"), nil); err == nil {
		t.Error("a part of the request that is cut is read")
	}
	// a negative response to another service is not one to this
	if d, err := write.DecodeResponse(unhex(t, "7F 22 31"), unhex(t, "2E 10 03 7D 05")); err != nil || d.Message.ShortName != "GNR_Any" {
		t.Errorf("a negative response to another service: %v, %v", d, err)
	}
	// a fixed physical value
	values := comm(t, l, "ReadValues")
	_, err = values.DecodeResponse(unhex(t, "62 40 00 10 27 7D 03 0F 96 0C FF F3 85 00 00 20 41 A5 C3 00 0F"), nil)
	if err == nil || !strings.Contains(err.Error(), "PR_ReadValues: the parameter Fixed is off, not running") || !strings.Contains(err.Error(), "NR_Refused: the parameter SID is 98, not 127") {
		t.Errorf("a fixed physical value that is another one: %v", err)
	}
	// a key that no row of the table has
	d, err = comm(t, l, "ReadData").PosResponses()[0].Decode(unhex(t, "62 10 09 00"), nil)
	if err == nil || !strings.Contains(err.Error(), "parameter Data: no TABLE-ROW has the key") || d.Param("Id").Problem != "no TABLE-ROW has the key 4105" || d.Param("Id").Value.Int != 0x1009 {
		t.Errorf("a key without a row: %v\n%s", err, d)
	}
	// a field of fixed size that the message does not hold, a count that
	// promises more items than there are
	if _, err := comm(t, l, "ReadIdent").DecodeResponse(unhex(t, "62 F1 90 57 30 4C 30 30 30 30 35 31 54 32 31 32 33 34 35 36 01 02 00 03 04"), nil); err == nil || !strings.Contains(err.Error(), "parameter Versions: the message ends") {
		t.Errorf("a field that is cut: %v", err)
	}
	if _, err := comm(t, l, "ReadPairs").DecodeResponse(unhex(t, "62 20 01 FF 12 05"), nil); err == nil || !strings.Contains(err.Error(), "parameter Counted: item 2: ") {
		t.Errorf("a count without its items: %v", err)
	}
	// services without what is asked for
	empty := &DiagComm{Object: Object{ShortName: "Job", Element: &Element{Name: "SINGLE-ECU-JOB"}}, view: l}
	if _, err := empty.DecodeRequest(nil); err == nil {
		t.Error("a request is read for a job")
	}
	if _, err := empty.EncodeRequest(nil); err == nil {
		t.Error("a request is written for a job")
	}
	bare := &DiagComm{Object: Object{ShortName: "Bare", Element: &Element{Name: "DIAG-SERVICE"}}, view: db0(t).Layers()[0]}
	if _, err := bare.DecodeResponse([]byte{1}, nil); err == nil || err.Error() != "Bare has no responses" {
		t.Errorf("a service without responses: %v", err)
	}
}

// db0 is a database with one layer that has nothing.
func db0(t testing.TB) *Database {
	t.Helper()
	db, err := build([]document{{name: "empty.odx-d", data: wrap("E", `<BASE-VARIANTS><BASE-VARIANT ID="E"><SHORT-NAME>E</SHORT-NAME></BASE-VARIANT></BASE-VARIANTS>`)}})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestEncodeRequests(t *testing.T) {
	l := decodeLayer(t)
	type values = map[string]interface{}
	pairs := func(n int) []values {
		list := make([]values, n)
		for i := range list {
			list[i] = values{"Channel": i + 1, "Gain": uint8(2 * i), "Level": 5 + i}
		}
		return list
	}
	all := values{"Speed": 2500, "Pedal": 200, "Scaled": 23, "Offset": -0.25, "Magnitude": -5, "Ratio": float32(10), "Channels": 83, "Tester": 0xF1}
	with := func(changes values) values {
		out := values{}
		for k, v := range all {
			out[k] = v
		}
		for k, v := range changes {
			if v == nil {
				delete(out, k)
			} else {
				out[k] = v
			}
		}
		return out
	}
	for _, c := range []struct {
		service string
		values  values
		want    string // the bytes, or the reason why there are none
	}{
		{"ReadTemp", nil, "22 10 01"},
		{"ReadTemp", values{"SID": 0x22, "DID": "4097"}, "22 10 01"},
		{"ReadTemp", values{"SID": 0x23}, "parameter SID: its value is fixed to 34"},
		{"ReadTemp", values{"Did": 1, "Coolant": 2}, "there is no parameter Coolant, Did"},
		// the key of a table: the key itself or the name of its row
		{"ReadData", values{"Id": "Speed"}, "22 10 02"},
		{"ReadData", values{"Id": 0x1003}, "22 10 03"},
		{"ReadData", values{"Id": 0x1009}, "parameter Id: the TABLE has no row with the key or the SHORT-NAME 4105"},
		{"ReadData", values{"Id": "Torque"}, "parameter Id: the TABLE has no row with the key or the SHORT-NAME Torque"},
		{"ReadData", nil, "parameter Id: no value; it takes the key or the SHORT-NAME of a row of the TABLE"},
		// the row is fixed, its structure is the data
		{"WriteElectric", values{"Data": values{"Voltage": 12.5, "State": "running"}}, "2E 10 03 7D 05"},
		{"WriteElectric", values{"Id": "Electric", "Data": values{"Voltage": "12.5", "State": "starting"}}, "2E 10 03 7D 01"},
		{"WriteElectric", values{"Id": 0x1003, "Data": values{"Voltage": 6, "State": "off"}}, "2E 10 03 3C 00"},
		{"WriteElectric", values{"Id": 0x1001, "Data": values{"Voltage": 6, "State": "off"}}, "parameter Id: its value is fixed to 4099"},
		{"WriteElectric", values{"Data": values{"Voltage": 20, "State": "off"}}, "parameter Data: parameter Voltage: the physical value 20 is NOT-VALID"},
		{"WriteElectric", values{"Data": values{"Voltage": 12, "State": "flying"}}, "parameter Data: parameter State: no COMPU-SCALE leads to the value flying"},
		{"WriteElectric", values{"Data": values{"Voltage": 12}}, "parameter Data: parameter State: no value, and the file gives no default"},
		{"WriteElectric", values{"Data": 5}, "parameter Data: it takes a map of its parameters, not a int"},
		{"WriteElectric", nil, "parameter Data: parameter Voltage: no value, and the file gives no default"},
		// a default of the file
		{"ReadCodes", nil, "19 02 FF"},
		{"ReadCodes", values{"Mask": 9}, "19 02 09"},
		{"ReadCodes", values{"Mask": 256}, "parameter Mask: 256 does not fit into 8 bits (NONE)"},
		{"ReadCodes", values{"Mask": "all"}, `parameter Mask: "all" is no A_UINT32`},
		// items to the end of the message, of which there may be one to three
		{"WritePairs", values{"Pairs": pairs(2)}, "2E 20 01 10 05 22 06"},
		{"WritePairs", values{"Pairs": []interface{}{values{"Channel": 15, "Gain": 15, "Level": 255}}}, "2E 20 01 FF FF"},
		{"WritePairs", nil, "parameter Pairs: it has 0 items, and at least 1 are needed"},
		{"WritePairs", values{"Pairs": pairs(4)}, "parameter Pairs: it has 4 items, and at most 3 are allowed"},
		{"WritePairs", values{"Pairs": []values{{"Channel": 16, "Gain": 0, "Level": 0}}}, "parameter Pairs: item 1: parameter Channel: 16 does not fit into 4 bits (NONE)"},
		{"WritePairs", values{"Pairs": []values{{"Channel": 1, "Gain": 0, "Level": 0, "Extra": 1}}}, "parameter Pairs: item 1: there is no parameter Extra"},
		{"WritePairs", values{"Pairs": values{}}, "parameter Pairs: it takes a slice of maps, one for every item, not a map[string]interface {}"},
		{"WritePairs", values{"Pairs": []interface{}{1}}, "parameter Pairs: item 1: it takes a map of its parameters, not a int"},
		// the length of the block is filled in: 24 bits, which the message
		// names as 3 bytes
		{"WriteBlock", values{"Block": []byte{1, 2, 3}, "Note": "ä", "Rest": []byte{9}}, "2E 30 00 03 01 02 03 02 00 E4 09"},
		{"WriteBlock", values{"Length": 24, "Block": []byte{1, 2, 3}, "Note": "", "Rest": []byte{}}, "2E 30 00 03 01 02 03 00"},
		{"WriteBlock", values{"Block": []byte{}, "Note": "ab", "Rest": []byte{}}, "2E 30 00 00 04 00 61 00 62"},
		{"WriteBlock", values{"Length": 16, "Block": []byte{1, 2, 3}, "Note": "", "Rest": []byte{}}, "parameter Block: the value has 24 bits, its length is given as 16"},
		{"WriteBlock", values{"Block": make([]byte, 300), "Note": "", "Rest": []byte{}}, "parameter Block: its length of 2400 bits for the parameter Length: 300 does not fit into 8 bits (NONE)"},
		{"WriteBlock", values{"Note": "", "Rest": []byte{}}, "parameter Block: no value, and the file gives no default"},
		{"WriteBlock", values{"Block": "0102", "Note": "", "Rest": []byte{}}, "2E 30 00 02 01 02 00"},
		{"WriteBlock", values{"Block": []byte{1}, "Note": strings.Repeat("x", 200), "Rest": []byte{}}, "parameter Note: a value of 400 bytes, and 8 bits for its length"},
		// numbers of many kinds, two of them with a default of the file,
		// two that share a byte with their neighbour
		{"WriteValues", all, "2E 40 00 10 27 7D 00 96 0C FF F0 85 00 00 20 41 05 03 F1"},
		{"WriteValues", with(values{"Voltage": 6.04, "State": "running", "Mode": 15, "Offset": 511.75, "Magnitude": 127}), "2E 40 00 10 27 3C 05 96 0C 7F FF 7F 00 00 20 41 05 03 F1"},
		{"WriteValues", with(values{"Offset": -512, "Mode": int8(1), "Ratio": "-0.5", "Channels": uint16(255), "Speed": 16383.4}), "2E 40 00 FC FF 7D 00 96 0C 80 01 85 00 00 00 BF 0F 0F F1"},
		{"WriteValues", with(values{"Tester": nil}), "parameter Tester: no value; it is one the program has to supply (TESTERID)"},
		{"WriteValues", with(values{"Speed": 16384}), "parameter Speed: 65536 does not fit into 16 bits (NONE)"},
		{"WriteValues", with(values{"Speed": -1}), "parameter Speed: -1 is out of the range of A_UINT32"},
		{"WriteValues", with(values{"Offset": 512}), "parameter Offset: 2048 does not fit into 12 bits (2C)"},
		{"WriteValues", with(values{"Magnitude": -128}), "parameter Magnitude: -128 does not fit into 8 bits (SM)"},
		{"WriteValues", with(values{"Pedal": 301}), "parameter Pedal: no COMPU-SCALE leads to the value 301"},
		{"WriteValues", with(values{"Channels": 256}), "parameter Channels: 256 does not fit into 8 bits (NONE)"},
		{"WriteValues", with(values{"Ratio": []byte{1}}), "parameter Ratio: a value of the type A_BYTEFIELD is no A_FLOAT32"},
		{"Unlock", values{"Key": []byte{1, 2, 3, 4}}, "27 02 01 02 03 04"},
		{"Unlock", values{"Key": BytesValue([]byte{0xDE, 0xAD, 0xBE, 0xEF}), "Level": int64(2)}, "27 02 DE AD BE EF"},
		{"Unlock", values{"Key": []byte{1, 2, 3}}, "parameter Key: the value has 3 bytes, the parameter 4"},
	} {
		got, err := comm(t, l, c.service).EncodeRequest(c.values)
		if err != nil {
			if err.Error() != c.want {
				t.Errorf("%s %v: %v\nwant %s", c.service, c.values, err, c.want)
			}
			continue
		}
		if want, wantErr := hexOrNil(c.want); wantErr != nil || !bytes.Equal(got, want) {
			t.Errorf("%s %v: %X, want %s", c.service, c.values, got, c.want)
			continue
		}
		// what was written is read as what was given
		d, err := comm(t, l, c.service).DecodeRequest(got)
		if err != nil || len(d.Rest) != 0 {
			t.Errorf("%s %v: read again: %v, rest %X", c.service, c.values, err, d.Rest)
			continue
		}
		if again, err := d.Message.Encode(d.Values()); err != nil || !bytes.Equal(again, got) {
			t.Errorf("%s %v: read and written again: %X (%v)", c.service, c.values, again, err)
		}
	}
}

func hexOrNil(text string) ([]byte, error) {
	var b []byte
	_, err := fmt.Sscanf(strings.ReplaceAll(text, " ", ""), "%x", &b)
	return b, err
}

// Responses are written too, as a control unit would: the values that
// only it knows are given.
func TestEncodeResponses(t *testing.T) {
	l := decodeLayer(t)
	type values = map[string]interface{}
	message := func(service, name string) *Message {
		c := comm(t, l, service)
		for _, m := range append(c.PosResponses(), c.NegResponses()...) {
			if m.ShortName == name {
				return m
			}
		}
		t.Fatalf("no response %s", name)
		return nil
	}
	for _, c := range []struct {
		service, message string
		values           values
		want             string
	}{
		{"ReadTemp", "NR_Refused", values{"Service": []byte{0x22}, "Reason": "wrong length"}, "7F 22 13"},
		{"ReadTemp", "NR_Refused", values{"Service": []byte{0x22}, "Code": 49, "Reason": "request out of range"}, "7F 22 31"},
		{"ReadTemp", "NR_Refused", values{"Service": []byte{0x22}, "Code": 50, "Reason": "wrong length"}, "parameter Code: its value is fixed to 19"},
		{"ReadTemp", "NR_Refused", values{"Service": []byte{0x22, 0x10}, "Reason": "wrong length"}, "parameter Service: it takes 1 bytes, not 2"},
		{"ReadTemp", "NR_Refused", values{"Reason": "wrong length"}, "parameter Service: it takes its bytes as the value"},
		{"ReadIdent", "PR_ReadIdent", values{"VIN": "W0L000051T2123456", "Versions": []values{{"Major": 1, "Minor": 2}, {"Major": 3, "Minor": 4}}, "Built": 2024, "Name": "Demo", "Note": "ä"},
			"62 F1 90 57 30 4C 30 30 30 30 35 31 54 32 31 32 33 34 35 36 01 02 00 03 04 00 20 24 44 65 6D 6F 00 02 00 E4"},
		{"ReadIdent", "PR_ReadIdent", values{"VIN": "W0L000051T2123456", "Versions": []values{{"Major": 1, "Minor": 2}}, "Built": 2024, "Name": "Demo", "Note": "ä"},
			"parameter Versions: it has 2 items, not 1"},
		{"ReadIdent", "PR_ReadIdent", values{"VIN": "W0L", "Built": 2024, "Name": "Demo", "Note": "ä"}, "parameter VIN: the value has 3 bytes, the parameter 17"},
		{"ReadIdent", "PR_ReadIdent", values{"VIN": "W0L000051T2123456", "Built": 2024, "Name": "A name too long", "Note": ""}, "parameter Versions: item 1: parameter Major: no value, and the file gives no default"},
		{"ReadPairs", "PR_ReadPairs", values{"Counted": []values{{"Channel": 1, "Gain": 2, "Level": 3}}, "Checksum": 4}, "62 20 01 01 12 03 FF 04"},
		{"ReadData", "PR_ReadData", values{"Id": "Speed", "Data": 2500}, "62 10 02 10 27"},
		{"ReadData", "PR_ReadData", values{"Id": "Reset"}, "62 10 04"},
		{"ReadData", "PR_ReadData", values{"Id": "Reset", "Data": values{"x": 1}}, "parameter Data: the row Reset has no data"},
		{"ReadData", "PR_ReadData", values{"Id": "Speed"}, "parameter Data: no value"},
		{"ReadSensor", "PR_ReadSensor", values{"Sensor": values{}}, "parameter Sensor: a MUX cannot be put into a message"},
		{"ReadValues", "PR_ReadValues", values{"Speed": 0, "Voltage": 12, "State": "off", "Curve": 60, "Pedal": 0, "Scaled": 5, "Offset": 0, "Mode": 0, "Magnitude": 0, "Ratio": 0, "Channels": 0, "Square": 4},
			"parameter Square: RAT-FUNC has no inverse, and the file gives only one direction"},
	} {
		got, err := message(c.service, c.message).Encode(c.values)
		if err != nil {
			if err.Error() != c.want {
				t.Errorf("%s %v: %v\nwant %s", c.message, c.values, err, c.want)
			}
			continue
		}
		if want, wantErr := hexOrNil(c.want); wantErr != nil || !bytes.Equal(got, want) {
			t.Errorf("%s %v: %X, want %s", c.message, c.values, got, c.want)
		}
	}
}

// The simple data objects of the test file.
func TestDataObjects(t *testing.T) {
	l := decodeLayer(t)
	object := func(name string) *DataObject {
		o, err := l.DataObject(name)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	temp := object("DOP_Temp")
	if temp.ShortName != "DOP_Temp" || temp.Layer != l || temp.CodedType() != UInt32 || temp.PhysicalType() != Float32 || temp.Category() != "LINEAR" || temp.Unit() != "°C" || len(temp.Texts()) != 0 ||
		len(temp.DTCs()) != 0 || temp.DTC(1) != nil {
		t.Errorf("DOP_Temp: %+v", temp)
	}
	if v, err := temp.ToPhysical(UInt32Value(140)); err != nil || v.Float != 30 || temp.Format(v) != "30.0" {
		t.Errorf("140 is %s (%v)", v, err)
	}
	if v, err := temp.ToPhysical(Int32Value(140)); err != nil || v.Float != 30 {
		t.Errorf("140 as a signed number is %s (%v)", v, err)
	}
	if _, err := temp.ToPhysical(UInt32Value(255)); err == nil || err.Error() != "the internal value 255 is NOT-AVAILABLE (no signal)" {
		t.Errorf("255: %v", err)
	}
	if _, err := temp.ToPhysical(TextValue("x")); err == nil {
		t.Error("a text is converted by a line")
	}
	for _, c := range []struct {
		physical interface{}
		want     int64
	}{{30.0, 140}, {"30", 140}, {30, 140}, {float32(-40), 0}, {Float64Value(87), 254}} {
		if v, err := temp.ToInternal(c.physical); err != nil || v.Int != c.want || v.Type != UInt32 {
			t.Errorf("%v is sent as %s (%v), want %d", c.physical, v, err, c.want)
		}
	}
	for _, physical := range []interface{}{87.5, -41, "warm", nil, []byte{1}} { // 87.5 would be sent as 255, which says "no signal"
		if v, err := temp.ToInternal(physical); err == nil {
			t.Errorf("%v is sent as %s", physical, v)
		}
	}
	// limits on the physical value
	voltage := object("DOP_Voltage")
	if _, err := voltage.ToPhysical(UInt32Value(190)); err == nil || err.Error() != "the physical value 19 is NOT-VALID" {
		t.Errorf("19 V: %v", err)
	}
	if _, err := voltage.ToInternal(5.9); err == nil {
		t.Error("5.9 V is sent")
	}
	if v, err := voltage.ToInternal(18); err != nil || v.Int != 180 {
		t.Errorf("18 V is sent as %s (%v)", v, err)
	}
	state := object("DOP_State")
	if got := state.Texts(); !reflect.DeepEqual(got, []string{"off", "starting", "running"}) || state.Category() != "TEXTTABLE" || state.PhysicalType() != UnicodeString {
		t.Errorf("the texts of DOP_State: %q", got)
	}
	// how values are shown
	for name, shown := range map[string]string{"DOP_U16": "0x1001", "DOP_U8": "4097", "DOP_Float": "4097.00", "DOP_Temp": "4097.0"} {
		v := Value{Type: object(name).PhysicalType(), Int: 4097, Float: 4097}
		if got := object(name).Format(v); got != shown {
			t.Errorf("%s shows 4097 as %s, want %s", name, got, shown)
		}
	}
	if got := object("DOP_U16").Format(Int32Value(-1)); got != "-1" {
		t.Errorf("-1 in hexadecimal: %s", got)
	}
	if got := object("DOP_State").Format(TextValue("off")); got != "off" {
		t.Errorf("a text: %s", got)
	}
	// trouble codes: its own, those of the DTC-DOP it is linked to less
	// the one the link leaves out, and none that is only a draft
	codes := object("DTC_Codes")
	var names []string
	for _, d := range codes.DTCs() {
		names = append(names, fmt.Sprintf("%s %06X %s", d.ShortName, d.TroubleCode, d.DisplayCode))
	}
	if want := []string{"DTC_P0115 011500 P0115", "DTC_P0562 056200 P0562", "DTC_C0300 C10000 U0100"}; !reflect.DeepEqual(names, want) || codes.DTC(0x056200).Text != "System voltage low" ||
		codes.DTC(0x999900) != nil || codes.Category() != "IDENTICAL" || codes.CodedType() != UInt32 {
		t.Errorf("the trouble codes: %q", names)
	}
	if common := object("DTC_Common"); len(common.DTCs()) != 2 || common.DTC(0xC10100) == nil {
		t.Errorf("the trouble codes of DTC_Common: %v", common.DTCs())
	}
	// what is no simple data object, and parameters
	for _, name := range []string{"ST_Status", "PF_Records", "MX_Sensor", "DOP_Nothing"} {
		if o, err := l.DataObject(name); err == nil {
			t.Errorf("%s is a simple data object: %+v", name, o)
		}
	}
	response := comm(t, l, "ReadCodes").PosResponses()[0]
	for _, p := range response.Params() {
		o, err := p.DataObject()
		if (err == nil) != (p.ShortName == "Available") || (err == nil && o.ShortName != "DOP_U8") {
			t.Errorf("the data object of %s: %+v, %v", p.ShortName, o, err)
		}
	}
}

// part writes an element with a SHORT-NAME, and with an ID that is the
// same.
func part(element, name, attrs, body string) string {
	return fmt.Sprintf(`<%s ID="%s"%s><SHORT-NAME>%s</SHORT-NAME>%s</%s>`, element, name, attrs, name, body, element)
}

// simpleObject writes a DATA-OBJECT-PROP.
func simpleObject(name, method, coded, physical string) string {
	return part("DATA-OBJECT-PROP", name, "", method+coded+`<PHYSICAL-TYPE BASE-DATA-TYPE="`+physical+`"/>`)
}

// byteObject writes a DATA-OBJECT-PROP for a byte that is a number.
func byteObject(name string) string {
	return simpleObject(name, method(identical, "", ""), standard("A_UINT32", 8), "A_UINT32")
}

// parameter writes a PARAM of a kind; body is what follows its
// SHORT-NAME.
func parameter(kind, name, body string) string {
	return `<PARAM xsi:type="` + kind + `"><SHORT-NAME>` + name + `</SHORT-NAME>` + body + `</PARAM>`
}

// valueOf writes a VALUE parameter for a data object.
func valueOf(name, object string) string {
	return parameter("VALUE", name, `<DOP-REF ID-REF="`+object+`"/>`)
}

func structureOf(name, params string) string {
	return part("STRUCTURE", name, "", "<PARAMS>"+params+"</PARAMS>")
}

// oneService reads a made-up base variant B with a service S: spec is
// the content of its DIAG-DATA-DICTIONARY-SPEC, request and response
// are the parameters of its two messages. more are layers beside it.
func oneService(t testing.TB, spec, request, response string, more ...string) *DiagComm {
	t.Helper()
	text := `<BASE-VARIANTS><BASE-VARIANT ID="B"><SHORT-NAME>B</SHORT-NAME><DIAG-DATA-DICTIONARY-SPEC>` + spec + `</DIAG-DATA-DICTIONARY-SPEC>` +
		`<DIAG-COMMS><DIAG-SERVICE ID="S"><SHORT-NAME>S</SHORT-NAME><REQUEST-REF ID-REF="RQ"/><POS-RESPONSE-REFS><POS-RESPONSE-REF ID-REF="PR"/></POS-RESPONSE-REFS></DIAG-SERVICE></DIAG-COMMS>` +
		`<REQUESTS>` + part("REQUEST", "RQ", "", "<PARAMS>"+request+"</PARAMS>") + `</REQUESTS><POS-RESPONSES>` + part("POS-RESPONSE", "PR", "", "<PARAMS>"+response+"</PARAMS>") + `</POS-RESPONSES>` +
		`</BASE-VARIANT></BASE-VARIANTS>` + strings.Join(more, "")
	db, err := build([]document{{name: "one.odx-d", data: wrap("One", text)}})
	if err != nil {
		t.Fatal(err)
	}
	return comm(t, layer(t, db, "B"), "S")
}

// Descriptions that are unusual, incomplete or wrong: a message is read
// as far as the description leads, and the error says where it ends.
func TestUnusualDescriptions(t *testing.T) {
	u8 := byteObject("U8")
	sections := func(structures, rest string) string {
		return "<DATA-OBJECT-PROPS>" + u8 + "</DATA-OBJECT-PROPS><STRUCTURES>" + structures + "</STRUCTURES>" + rest
	}
	for _, c := range []struct {
		name     string
		spec     string
		response string // the parameters of the response
		pdu      string
		want     string // what is read, or the error
		request  string // the parameters of the request, if it is to be written
		written  string // what Encode gives for no values: the bytes or the error
	}{
		{"a link that leads nowhere", "", valueOf("A", "Nowhere"), "01", "parameter A: its data object is not found", valueOf("A", "Nowhere"), "parameter A: its data object is not found"},
		{"a name that the layer does not see", "", parameter("VALUE", "A", `<DOP-SNREF SHORT-NAME="Nowhere"/>`), "01", "parameter A: its data object is not found", "", ""},
		{"a kind of parameter that does not exist", "", parameter("FUTURE", "A", ""), "01", `parameter A: the kind "FUTURE" of parameter is not known`,
			parameter("FUTURE", "A", ""), `parameter A: the kind "FUTURE" of parameter is not known`},
		{"a data object that cannot be used", "<DATA-OBJECT-PROPS>" + simpleObject("Bad", method(linear, "", ""), standard("A_UINT32", 8), "A_UINT32") + "</DATA-OBJECT-PROPS>", valueOf("A", "Bad"), "01",
			"parameter A: DATA-OBJECT-PROP Bad: COMPU-METHOD: LINEAR without COMPU-INTERNAL-TO-PHYS and COMPU-PHYS-TO-INTERNAL", valueOf("A", "Bad"),
			"parameter A: DATA-OBJECT-PROP Bad: COMPU-METHOD: LINEAR without COMPU-INTERNAL-TO-PHYS and COMPU-PHYS-TO-INTERNAL"},
		{"a data object of an unknown type", "<DATA-OBJECT-PROPS>" + simpleObject("Bad", method(identical, "", ""), standard("A_UINT32", 8), "A_COMPLEX") + "</DATA-OBJECT-PROPS>", valueOf("A", "Bad"), "01",
			`parameter A: DATA-OBJECT-PROP Bad: the physical data type "A_COMPLEX" is not known`, "", ""},
		{"a data object without a physical type", "<DATA-OBJECT-PROPS>" + part("DATA-OBJECT-PROP", "T", "", method(textTable, scale("1", constText("one")), "")+standard("A_UINT32", 8)) +
			part("DATA-OBJECT-PROP", "N", "", standard("A_UINT32", 8)) + "</DATA-OBJECT-PROPS>", valueOf("A", "T") + valueOf("B", "N"), "01 02", "A = one\nB = 2", "", ""},
		{"a structure inside itself", sections(structureOf("Loop", valueOf("Head", "U8")+valueOf("Tail", "Loop")), ""), valueOf("A", "Loop"), strings.Repeat("01", 100),
			"nested", valueOf("A", "Loop"), "parameter A: parameter Head: no value, and the file gives no default"},
		{"a structure of nothing but itself", sections(structureOf("Deep", valueOf("Tail", "Deep")), ""), valueOf("A", "Deep"), "01", "nested", valueOf("A", "Deep"), "nested"},
		{"items that take no bytes", sections(part("STRUCTURE", "Empty", "", ""), "<END-OF-PDU-FIELDS>"+part("END-OF-PDU-FIELD", "F", "", `<BASIC-STRUCTURE-REF ID-REF="Empty"/>`)+"</END-OF-PDU-FIELDS>"),
			valueOf("A", "F"), "01", "parameter A: its items take no bytes, so it would never end", "", ""},
		{"a field without a structure", sections("", "<END-OF-PDU-FIELDS>"+part("END-OF-PDU-FIELD", "F", "", `<BASIC-STRUCTURE-REF ID-REF="Nowhere"/>`)+"</END-OF-PDU-FIELDS>"),
			valueOf("A", "F"), "01", "parameter A: the structure of its items is not found", valueOf("A", "F"), "parameter A: the structure of its items is not found"},
		{"more items than a message can hold", sections(part("STRUCTURE", "Empty", "", ""), "<DYNAMIC-LENGTH-FIELDS>"+part("DYNAMIC-LENGTH-FIELD", "F", "",
			`<BASIC-STRUCTURE-REF ID-REF="Empty"/><OFFSET>1</OFFSET><DETERMINE-NUMBER-OF-ITEMS><BYTE-POSITION>0</BYTE-POSITION><DATA-OBJECT-PROP-REF ID-REF="U32"/></DETERMINE-NUMBER-OF-ITEMS>`)+"</DYNAMIC-LENGTH-FIELDS>") +
			"", valueOf("A", "F"), "FF FF FF FF", "parameter A: the number of items: its data object is not found", "", ""},
		{"a fixed field that is larger than any message", sections(structureOf("One", valueOf("X", "U8")), "<STATIC-FIELDS>"+part("STATIC-FIELD", "F", "",
			`<BASIC-STRUCTURE-REF ID-REF="One"/><FIXED-NUMBER-OF-ITEMS>2000000000</FIXED-NUMBER-OF-ITEMS><ITEM-BYTE-SIZE>2000000000</ITEM-BYTE-SIZE>`)+"</STATIC-FIELDS>"),
			valueOf("A", "F"), "01 02", "parameter A: the message ends before the value does", valueOf("A", "F"), "parameter A: FIXED-NUMBER-OF-ITEMS or ITEM-BYTE-SIZE is no number that can be used"},
		{"a fixed field without its numbers", sections(structureOf("One", valueOf("X", "U8")), "<STATIC-FIELDS>"+part("STATIC-FIELD", "F", "", `<BASIC-STRUCTURE-REF ID-REF="One"/>`)+"</STATIC-FIELDS>"),
			valueOf("A", "F"), "01 02", "parameter A: FIXED-NUMBER-OF-ITEMS or ITEM-BYTE-SIZE is no number", "", ""},
		{"a structure with a size the message does not have", sections(part("STRUCTURE", "Wide", "", "<BYTE-SIZE>4</BYTE-SIZE><PARAMS>"+valueOf("X", "U8")+"</PARAMS>"), ""), valueOf("A", "Wide") + valueOf("B", "U8"),
			"01 02 03", "parameter A: the message ends before the value does", "", ""},
		{"a structure with a size", sections(part("STRUCTURE", "Wide", "", "<BYTE-SIZE>2</BYTE-SIZE><PARAMS>"+valueOf("X", "U8")+"</PARAMS>"), ""), valueOf("A", "Wide") + valueOf("B", "U8"),
			"01 02 03", "A\n  X = 1\nB = 3", "", ""},
		{"a structure larger than its size", sections(part("STRUCTURE", "Tight", "", "<BYTE-SIZE>1</BYTE-SIZE><PARAMS>"+valueOf("X", "U8")+valueOf("Y", "U8")+"</PARAMS>"), ""), valueOf("A", "Tight"),
			"01 02", "A\n  X = 1\n  Y = 2", parameter("VALUE", "A", `<PHYSICAL-DEFAULT-VALUE/><DOP-REF ID-REF="Tight"/>`), "parameter A: parameter X: no value, and the file gives no default"},
		{"a multiplexer without a case for the key", sections("", "<MUXS>"+part("MUX", "M", "", `<BYTE-POSITION>1</BYTE-POSITION><SWITCH-KEY><BYTE-POSITION>0</BYTE-POSITION><DATA-OBJECT-PROP-REF ID-REF="U8"/></SWITCH-KEY>`+
			`<CASES><CASE><SHORT-NAME>One</SHORT-NAME><LOWER-LIMIT>1</LOWER-LIMIT><UPPER-LIMIT>1</UPPER-LIMIT></CASE></CASES>`)+"</MUXS>"),
			valueOf("A", "M"), "02", "parameter A: no CASE is for the key 2, and there is no DEFAULT-CASE", "", ""},
		{"a multiplexer without a key", sections("", "<MUXS>"+part("MUX", "M", "", `<BYTE-POSITION>1</BYTE-POSITION>`)+"</MUXS>"), valueOf("A", "M"), "02",
			"parameter A: SWITCH-KEY: its data object is not found", "", ""},
		{"a length that comes too late", "<DATA-OBJECT-PROPS>" + u8 + simpleObject("Sized", method(identical, "", ""), fmt.Sprintf(lengthBy, "A_BYTEFIELD"), "A_BYTEFIELD") + "</DATA-OBJECT-PROPS>",
			valueOf("A", "Sized") + `<PARAM xsi:type="LENGTH-KEY" ID="K"><SHORT-NAME>L</SHORT-NAME><DOP-REF ID-REF="U8"/></PARAM>`, "01 08",
			"parameter A: the parameter that gives its length (LENGTH-KEY) was not read before it", "", ""},
		{"a length that comes too late to be filled in", "<DATA-OBJECT-PROPS>" + u8 + simpleObject("Sized", method(identical, "", ""), fmt.Sprintf(lengthBy, "A_BYTEFIELD"), "A_BYTEFIELD") + "</DATA-OBJECT-PROPS>", "", "", "",
			parameter("PHYS-CONST", "A", `<PHYS-CONSTANT-VALUE>0102</PHYS-CONSTANT-VALUE><DOP-REF ID-REF="Sized"/>`) + `<PARAM xsi:type="LENGTH-KEY" ID="K"><SHORT-NAME>L</SHORT-NAME><DOP-REF ID-REF="U8"/></PARAM>`,
			"parameter A: the parameter that names its length (LENGTH-KEY) does not come before it"},
		{"a length of nothing", "<DATA-OBJECT-PROPS>" + u8 + "</DATA-OBJECT-PROPS>", `<PARAM xsi:type="LENGTH-KEY" ID="K"><SHORT-NAME>L</SHORT-NAME><DOP-REF ID-REF="U8"/></PARAM>`, "10", "L = 16", "", ""},
		{"a length of nothing to be filled in", "<DATA-OBJECT-PROPS>" + u8 + "</DATA-OBJECT-PROPS>", "", "", "", `<PARAM xsi:type="LENGTH-KEY" ID="K"><SHORT-NAME>L</SHORT-NAME><DOP-REF ID-REF="U8"/></PARAM>`, "parameter L: no value, and no parameter whose length it names"},
		{"a length that is a number of no bits", "<DATA-OBJECT-PROPS>" + u8 + simpleObject("Sized", method(identical, "", ""), fmt.Sprintf(lengthBy, "A_UINT32"), "A_UINT32") + "</DATA-OBJECT-PROPS>",
			`<PARAM xsi:type="LENGTH-KEY" ID="K"><SHORT-NAME>L</SHORT-NAME><DOP-REF ID-REF="U8"/></PARAM>` + valueOf("A", "Sized"), "00 01", "parameter A: A_UINT32 with a length of 0 bits", "", ""},
		{"a number whose length nothing names", "<DATA-OBJECT-PROPS>" + u8 + simpleObject("Sized", method(identical, "", ""), fmt.Sprintf(lengthBy, "A_UINT32"), "A_UINT32") + "</DATA-OBJECT-PROPS>", "", "", "",
			`<PARAM xsi:type="LENGTH-KEY" ID="K"><SHORT-NAME>L</SHORT-NAME><DOP-REF ID-REF="U8"/></PARAM>` + parameter("PHYS-CONST", "A", `<PHYS-CONSTANT-VALUE>5</PHYS-CONSTANT-VALUE><DOP-REF ID-REF="Sized"/>`),
			"parameter A: its length is not known; the parameter that names it (LENGTH-KEY) needs a value"},
		{"a number whose length the message names", "<DATA-OBJECT-PROPS>" + u8 + simpleObject("Sized", method(identical, "", ""), fmt.Sprintf(lengthBy, "A_UINT32"), "A_UINT32") + "</DATA-OBJECT-PROPS>",
			`<PARAM xsi:type="LENGTH-KEY" ID="K"><SHORT-NAME>L</SHORT-NAME><DOP-REF ID-REF="U8"/></PARAM>` + valueOf("A", "Sized") + valueOf("B", "U8"), "0C AB CD EF", "L = 12\nA = 3021\nB = 239", "", ""},
		{"the data of a table before its key", sections("", "<TABLES>"+part("TABLE", "T", "", `<KEY-DOP-REF ID-REF="U8"/>`)+"</TABLES>"),
			parameter("TABLE-STRUCT", "D", `<TABLE-KEY-SNREF SHORT-NAME="K"/>`) + parameter("TABLE-KEY", "K", `<TABLE-REF ID-REF="T"/>`), "01",
			"parameter D: its TABLE-KEY was not read before it", parameter("TABLE-STRUCT", "D", `<TABLE-KEY-REF ID-REF="Nowhere"/>`), "parameter D: its TABLE-KEY does not come before it"},
		{"a table without a data object for its keys", sections("", "<TABLES>"+part("TABLE", "T", "", "")+"</TABLES>"), parameter("TABLE-KEY", "K", `<TABLE-REF ID-REF="T"/>`), "01",
			"parameter K: the key of the TABLE: its data object is not found", parameter("TABLE-KEY", "K", `<TABLE-REF ID-REF="T"/>`), "parameter K: the TABLE has no data object for its keys (KEY-DOP-REF)"},
		{"a key without a table", "", parameter("TABLE-KEY", "K", `<TABLE-SNREF SHORT-NAME="T"/>`), "01", "parameter K: its TABLE is not found", parameter("TABLE-KEY", "K", `<TABLE-ROW-REF ID-REF="Nowhere"/>`),
			"parameter K: its TABLE-ROW is not found"},
		{"data that was defined at run time", "<DATA-OBJECT-PROPS>" + u8 + "</DATA-OBJECT-PROPS>", valueOf("A", "U8") + parameter("DYNAMIC", "D", ""), "01 02 03",
			"A = 1\nD ? 0203 (the data was defined at run time (DYNAMIC); the file does not describe it)", parameter("DYNAMIC", "D", ""), "parameter D: it takes its bytes as the value"},
		{"data of run time that is not there", "", parameter("DYNAMIC", "D", "<BYTE-POSITION>5</BYTE-POSITION>"), "01", "D ?  (the data was defined at run time (DYNAMIC); the file does not describe it)", "", ""},
		{"reserved bits the message does not have", "", parameter("RESERVED", "R", "<BIT-LENGTH>12</BIT-LENGTH>"), "01", "parameter R: the message ends before the value does",
			parameter("RESERVED", "R", "<BIT-LENGTH>12</BIT-LENGTH>") + parameter("RESERVED", "Q", ""), "parameter Q: BIT-LENGTH is no number"},
		{"reserved bits without a number", "", parameter("RESERVED", "R", ""), "01", "parameter R: BIT-LENGTH is no number", parameter("RESERVED", "R", "<BIT-LENGTH>12</BIT-LENGTH>"), "00 00"},
		{"a fixed value without a type", "", parameter("CODED-CONST", "C", "<CODED-VALUE>1</CODED-VALUE>"), "01", "parameter C: DIAG-CODED-TYPE: no DIAG-CODED-TYPE",
			parameter("CODED-CONST", "C", "<CODED-VALUE>1</CODED-VALUE>"), "parameter C: DIAG-CODED-TYPE: no DIAG-CODED-TYPE"},
		{"a fixed value that is no value", "", parameter("CODED-CONST", "C", "<CODED-VALUE>x</CODED-VALUE>"+standard("A_UINT32", 8)), "01", "the parameter C is 1, not x",
			parameter("CODED-CONST", "C", "<CODED-VALUE>x</CODED-VALUE>"+standard("A_UINT32", 8)), `parameter C: CODED-VALUE: "x" is no A_UINT32`},
		{"a fixed value that is not given", "", parameter("CODED-CONST", "C", standard("A_UINT32", 8)), "01", "the parameter C is 1, not ",
			parameter("NRC-CONST", "C", standard("A_UINT32", 8)), "parameter C: it has no CODED-VALUE"},
		{"a fixed text", "", parameter("CODED-CONST", "C", "<CODED-VALUE>OK</CODED-VALUE>"+standard("A_ASCIISTRING", 16)), "4F 4B", "C = OK",
			parameter("CODED-CONST", "C", "<CODED-VALUE>OK</CODED-VALUE>"+standard("A_ASCIISTRING", 16)), "4F 4B"},
		{"a part of the request without its numbers", "", parameter("MATCHING-REQUEST-PARAM", "M", ""), "01", "parameter M: REQUEST-BYTE-POS or BYTE-LENGTH is no number", "", ""},
		{"a part of the request between bytes", "", parameter("MATCHING-REQUEST-PARAM", "M", "<BIT-POSITION>1</BIT-POSITION><REQUEST-BYTE-POS>0</REQUEST-BYTE-POS><BYTE-LENGTH>1</BYTE-LENGTH>"), "01",
			"parameter M: a part of the request at a bit position", "", ""},
		{"a fixed physical value that is no value", "<DATA-OBJECT-PROPS>" + u8 + "</DATA-OBJECT-PROPS>", parameter("PHYS-CONST", "P", `<PHYS-CONSTANT-VALUE>x</PHYS-CONSTANT-VALUE><DOP-REF ID-REF="U8"/>`), "01",
			"the parameter P is 1, not x", parameter("PHYS-CONST", "P", `<PHYS-CONSTANT-VALUE>x</PHYS-CONSTANT-VALUE><DOP-REF ID-REF="U8"/>`), `parameter P: PHYS-CONSTANT-VALUE: "x" is no A_UINT32`},
		{"a length that is a text", "<DATA-OBJECT-PROPS>" + simpleObject("T", method(textTable, scale("1", constText("one")), ""), standard("A_UINT32", 8), "A_UNICODE2STRING") + "</DATA-OBJECT-PROPS>",
			`<PARAM xsi:type="LENGTH-KEY" ID="K"><SHORT-NAME>L</SHORT-NAME><DOP-REF ID-REF="T"/></PARAM>`, "01", "parameter L: it gives no length ()",
			parameter("LENGTH-KEY", "L", `<PHYSICAL-DEFAULT-VALUE>one</PHYSICAL-DEFAULT-VALUE><DOP-REF ID-REF="T"/>`), "parameter L: no value, and no parameter whose length it names"},
		{"a default of the file", "<DATA-OBJECT-PROPS>" + u8 + "</DATA-OBJECT-PROPS>", valueOf("A", "U8"), "07", "A = 7",
			parameter("VALUE", "A", `<PHYSICAL-DEFAULT-VALUE>7</PHYSICAL-DEFAULT-VALUE><DOP-REF ID-REF="U8"/>`) + parameter("SYSTEM", "B", `<PHYSICAL-DEFAULT-VALUE>8</PHYSICAL-DEFAULT-VALUE><DOP-REF ID-REF="U8"/>`), "07 08"},
		{"an entry of a table", sections(structureOf("Two", valueOf("X", "U8")+valueOf("Y", "U8")), "<TABLES>"+part("TABLE", "T", "", `<KEY-DOP-REF ID-REF="U8"/>`+
			part("TABLE-ROW", "R1", "", `<KEY>5</KEY><STRUCTURE-REF ID-REF="Two"/>`)+part("TABLE-ROW", "R2", "", `<KEY>6</KEY><DATA-OBJECT-PROP-SNREF SHORT-NAME="U8"/>`)+part("TABLE-ROW", "R3", "", `<KEY>7</KEY>`))+"</TABLES>"),
			parameter("TABLE-ENTRY", "K", `<TARGET>KEY</TARGET><TABLE-ROW-REF ID-REF="R1"/>`) + parameter("TABLE-ENTRY", "D", `<TARGET>STRUCT</TARGET><TABLE-ROW-REF ID-REF="R1"/>`) +
				parameter("TABLE-ENTRY", "E", `<TARGET>STRUCT</TARGET><TABLE-ROW-REF ID-REF="R2"/>`) + parameter("TABLE-ENTRY", "F", `<TARGET>STRUCT</TARGET><TABLE-ROW-REF ID-REF="R3"/>`),
			"05 01 02 03", "K = 5 -> R1\nD -> R1\n  X = 1\n  Y = 2\nE = 3 -> R2\nF -> R3",
			parameter("TABLE-ENTRY", "K", `<TARGET>KEY</TARGET><TABLE-ROW-REF ID-REF="R2"/>`) + parameter("TABLE-ENTRY", "F", `<TARGET>STRUCT</TARGET><TABLE-ROW-REF ID-REF="R3"/>`), "06"},
		{"an entry of a table that is not there", "", parameter("TABLE-ENTRY", "K", `<TARGET>KEY</TARGET><TABLE-ROW-REF ID-REF="Nowhere"/>`), "05", "parameter K: its TABLE-ROW is not found",
			parameter("TABLE-ENTRY", "K", `<TARGET>KEY</TARGET><TABLE-ROW-REF ID-REF="Nowhere"/>`), "parameter K: its TABLE-ROW is not found"},
		{"a row that is fixed by its name, and rows of another table", sections(structureOf("Two", valueOf("X", "U8")+valueOf("Y", "U8")), "<TABLES>"+part("TABLE", "Own", "", `<KEY-DOP-REF ID-REF="U8"/>`+
			part("TABLE-ROW", "R1", "", `<KEY>5</KEY><STRUCTURE-SNREF SHORT-NAME="Two"/>`))+part("TABLE", "T", "", `<KEY-DOP-REF ID-REF="U8"/><TABLE-ROW-REF ID-REF="R1"/><TABLE-ROW-REF ID-REF="Nowhere"/>`+
			part("TABLE-ROW", "R2", "", `<KEY>6</KEY>`))+"</TABLES>"),
			parameter("TABLE-KEY", "K", `<TABLE-SNREF SHORT-NAME="T"/><TABLE-ROW-SNREF SHORT-NAME="R1"/>`) + parameter("TABLE-STRUCT", "D", `<TABLE-KEY-SNREF SHORT-NAME="K"/>`), "05 01 02",
			"K = 5 -> R1\nD -> R1\n  X = 1\n  Y = 2",
			parameter("TABLE-KEY", "K", `<TABLE-SNREF SHORT-NAME="T"/><TABLE-ROW-SNREF SHORT-NAME="R2"/>`) + parameter("TABLE-STRUCT", "D", `<TABLE-KEY-SNREF SHORT-NAME="K"/>`), "06"},
		{"a row that the table does not have", sections("", "<TABLES>"+part("TABLE", "T", "", `<KEY-DOP-REF ID-REF="U8"/>`)+"</TABLES>"),
			parameter("TABLE-KEY", "K", `<TABLE-REF ID-REF="T"/><TABLE-ROW-SNREF SHORT-NAME="R9"/>`), "05", "parameter K: the TABLE has no TABLE-ROW R9", "", ""},
		{"another key than the row has", sections("", "<TABLES>"+part("TABLE", "T", "", `<KEY-DOP-REF ID-REF="U8"/>`+part("TABLE-ROW", "R1", "", `<KEY>5</KEY>`))+"</TABLES>"),
			parameter("TABLE-KEY", "K", `<TABLE-ROW-REF ID-REF="R1"/>`), "06", "the parameter K is 6, not 5", parameter("TABLE-KEY", "K", `<TABLE-ROW-REF ID-REF="R1"/>`), "05"},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			service := oneService(t, c.spec, c.request, c.response)
			d, err := service.PosResponses()[0].Decode(unhex(t, c.pdu), nil)
			got := strings.TrimSuffix(d.String(), "\n")
			if err != nil {
				got = err.Error()
			}
			if c.response != "" && got != c.want && !(c.want == "nested" && strings.HasSuffix(got, "data objects are nested more than 64 deep")) {
				t.Errorf("read: %s\nwant: %s", got, c.want)
			}
			if c.request == "" {
				return
			}
			written, err := service.EncodeRequest(nil)
			got = strings.ToUpper(fmt.Sprintf("% x", written))
			if err != nil {
				got = err.Error()
			}
			if got != c.written && !(c.written == "nested" && strings.HasSuffix(got, "data objects are nested more than 64 deep")) {
				t.Errorf("written: %s\nwant: %s", got, c.written)
			}
		})
	}
}

// A message with more items than any real one has: reading stops.
func TestTooManyItems(t *testing.T) {
	u32 := simpleObject("U32", method(identical, "", ""), standard("A_UINT32", 32), "A_UINT32")
	service := oneService(t, "<DATA-OBJECT-PROPS>"+u32+"</DATA-OBJECT-PROPS><STRUCTURES>"+part("STRUCTURE", "Empty", "", "")+"</STRUCTURES><DYNAMIC-LENGTH-FIELDS>"+part("DYNAMIC-LENGTH-FIELD", "F", "",
		`<BASIC-STRUCTURE-REF ID-REF="Empty"/><OFFSET>4</OFFSET><DETERMINE-NUMBER-OF-ITEMS><BYTE-POSITION>0</BYTE-POSITION><DATA-OBJECT-PROP-REF ID-REF="U32"/></DETERMINE-NUMBER-OF-ITEMS>`)+
		"</DYNAMIC-LENGTH-FIELDS>", "", valueOf("A", "F"))
	d, err := service.DecodeResponse(unhex(t, "FF FF FF FF"), nil)
	if err == nil || !strings.Contains(err.Error(), "more than 262144 parameters and items") {
		t.Errorf("four thousand million items: %v, %v", d, err)
	}
	if d, err := service.DecodeResponse(unhex(t, "00 00 00 03"), nil); err != nil || len(d.Param("A").Children) != 3 || d.Param("A").Value.Int != 3 {
		t.Errorf("three items of nothing: %v, %v", d, err)
	}
}

// The data objects a message is read with are those the layer sees
// under their names: an ECU variant that replaces a data object of its
// base variant reads the same service differently.
func TestDecodingInVariants(t *testing.T) {
	double := simpleObject("EV.Named", method(linear, scale("", coeffs("0 2")), ""), standard("A_UINT32", 8), "A_UINT32")
	double = strings.Replace(double, "<SHORT-NAME>EV.Named</SHORT-NAME>", "<SHORT-NAME>Named</SHORT-NAME>", 1)
	variant := `<ECU-VARIANTS><ECU-VARIANT ID="EV"><SHORT-NAME>EV</SHORT-NAME><DIAG-DATA-DICTIONARY-SPEC><DATA-OBJECT-PROPS>` + double +
		`</DATA-OBJECT-PROPS></DIAG-DATA-DICTIONARY-SPEC><PARENT-REFS><PARENT-REF ID-REF="B" xsi:type="BASE-VARIANT-REF"/></PARENT-REFS></ECU-VARIANT></ECU-VARIANTS>`
	inBase := oneService(t, "<DATA-OBJECT-PROPS>"+byteObject("Named")+"</DATA-OBJECT-PROPS><STRUCTURES>"+structureOf("Pair", parameter("VALUE", "X", `<DOP-SNREF SHORT-NAME="Named"/>`)+valueOf("Y", "Named"))+"</STRUCTURES>",
		parameter("VALUE", "A", `<DOP-SNREF SHORT-NAME="Named"/>`), parameter("VALUE", "A", `<DOP-SNREF SHORT-NAME="Named"/>`)+valueOf("P", "Pair"), variant)
	inVariant := comm(t, layer(t, inBase.view.db, "EV"), "S")
	for service, want := range map[*DiagComm]string{inBase: "A = 10\nP\n  X = 20\n  Y = 30", inVariant: "A = 20\nP\n  X = 40\n  Y = 30"} {
		for i := 0; i < 2; i++ { // the second time from what the first made ready
			d, err := service.DecodeResponse([]byte{10, 20, 30}, nil)
			if got := strings.TrimSuffix(d.String(), "\n"); err != nil || got != want {
				t.Errorf("in %s: %s (%v), want %s", service.view.ShortName, got, err, want)
			}
		}
	}
	if b, err := inBase.EncodeRequest(map[string]interface{}{"A": 10}); err != nil || !bytes.Equal(b, []byte{10}) {
		t.Errorf("written in the base variant: %X (%v)", b, err)
	}
	if b, err := inVariant.EncodeRequest(map[string]interface{}{"A": 10}); err != nil || !bytes.Equal(b, []byte{5}) {
		t.Errorf("written in the ECU variant: %X (%v)", b, err)
	}
}

// Environment data in the forms files have it: named by a path, kept
// inside its description as older files do, as the items of a field,
// and for a code that no parameter gives.
func TestEnvironmentData(t *testing.T) {
	u8 := byteObject("U8")
	data := func(name, which, params string) string {
		return part("ENV-DATA", name, "", "<PARAMS>"+params+"</PARAMS>"+which)
	}
	spec := "<ENV-DATA-DESCS>" +
		part("ENV-DATA-DESC", "ByPath", "", `<PARAM-SNPATHREF SHORT-NAME-PATH="Records.Code"/><ENV-DATA-REFS><ENV-DATA-REF ID-REF="E5"/><ENV-DATA-REF ID-REF="Nowhere"/></ENV-DATA-REFS>`) +
		part("ENV-DATA-DESC", "Old", "", `<PARAM-SNREF SHORT-NAME="Code"/><ENV-DATAS>`+data("In5", "<DTC-VALUES><DTC-VALUE>5</DTC-VALUE></DTC-VALUES>", valueOf("Inner", "U8"))+`</ENV-DATAS>`) +
		part("ENV-DATA-DESC", "Lost", "", `<PARAM-SNREF SHORT-NAME="Nothing"/><ENV-DATA-REFS><ENV-DATA-REF ID-REF="E5"/></ENV-DATA-REFS>`) +
		"</ENV-DATA-DESCS><DATA-OBJECT-PROPS>" + u8 + "</DATA-OBJECT-PROPS><END-OF-PDU-FIELDS>" + part("END-OF-PDU-FIELD", "Datas", "", `<ENV-DATA-DESC-SNREF SHORT-NAME="Old"/>`) +
		"</END-OF-PDU-FIELDS><ENV-DATAS>" + data("E5", "<DTC-VALUES><DTC-VALUE>4</DTC-VALUE><DTC-VALUE>5</DTC-VALUE></DTC-VALUES>", valueOf("First", "U8")+valueOf("Second", "U8")) + "</ENV-DATAS>"
	for response, want := range map[string]string{
		valueOf("Code", "U8") + valueOf("Data", "ByPath") + valueOf("After", "U8"): "Code = 5\nData -> E5\n  First = 1\n  Second = 2\nAfter = 3",
		valueOf("Code", "U8") + valueOf("Data", "Old") + valueOf("After", "U8"):    "Code = 5\nData -> In5\n  Inner = 1\nAfter = 2",
		valueOf("Code", "U8") + valueOf("Data", "Datas"):                           "Code = 5\nData\n  [0] -> In5\n    Inner = 1\n  [1] -> In5\n    Inner = 2\n  [2] -> In5\n    Inner = 3",
		valueOf("Code", "U8") + valueOf("Data", "Lost") + valueOf("After", "U8"):   "Code = 5\nData ?  (the parameter Nothing with the trouble code has no value)\nAfter = 1",
		valueOf("Code", "U8") + valueOf("Data", "E5"):                              "Code = 5\nData\n  First = 1\n  Second = 2",
	} {
		d, err := oneService(t, spec, "", response).DecodeResponse(unhex(t, "05 01 02 03"), nil)
		if got := strings.TrimSuffix(d.String(), "\n"); err != nil || got != want {
			t.Errorf("%s (%v)\nwant %s", got, err, want)
		}
	}
	// a code without data of its own, where no data is for all codes
	d, err := oneService(t, spec, "", valueOf("Code", "U8")+valueOf("Data", "ByPath")+valueOf("After", "U8")).DecodeResponse(unhex(t, "06 01"), nil)
	if got := strings.TrimSuffix(d.String(), "\n"); err != nil || got != "Code = 6\nData ?  (no ENV-DATA is for the trouble code)\nAfter = 1" {
		t.Errorf("%s (%v)", got, err)
	}
	// such data as the items of a field takes no bytes, which would never end
	if _, err := oneService(t, spec, "", valueOf("Code", "U8")+valueOf("Data", "Datas")).DecodeResponse(unhex(t, "06 01"), nil); err == nil {
		t.Error("items without data are read to no end")
	}
}

// A database is read by many at once.
func TestDecodingAtOnce(t *testing.T) {
	l := decodeLayer(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, x := range exchanges {
				c := l.DiagComm(x.service)
				d, err := c.DecodeResponse(unhex(t, x.response), unhex(t, x.request))
				if err != nil || strings.TrimSuffix(d.String(), "\n") != unindent(x.want) {
					t.Errorf("%s: %v", x.service, err)
				}
				c.EncodeRequest(d.Values())
			}
		}()
	}
	wg.Wait()
}
