package odxReader_test

import (
	"fmt"

	"github.com/asap2Go/odxReader/v2"
)

// The files of a made-up ECU: a protocol, a base variant that inherits
// its services, and shared data.
func ExampleReadFiles() {
	db, err := odxReader.ReadFiles("testdata/PR_Demo.odx-d", "testdata/BV_Demo.odx-d",
		"testdata/ES_Units.odx-d", "testdata/CPS_Demo.odx-c")
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, l := range db.Layers() {
		fmt.Println(l.Kind, l.ShortName, len(l.DiagComms()))
	}
	ecu := db.Layer("EV_Demo_A")
	for _, service := range ecu.DiagComms() {
		fmt.Println(service.ShortName, "from", service.Layer.ShortName)
	}
	response := ecu.DiagComm("ReadSpeed").PosResponses()[0]
	for _, p := range response.Params() {
		position, _ := p.BytePosition()
		fmt.Print(position, " ", p.ShortName, " ", p.Type)
		if dop, ok := p.DOP(); ok {
			unit := db.Target(dop.Element.Child("UNIT-REF"))
			fmt.Print(" ", dop.ShortName, " ", dop.Element.Child("COMPU-METHOD").Value("CATEGORY"), " ", unit.Value("DISPLAY-NAME"))
		}
		fmt.Println()
	}
	fmt.Println(len(db.Warnings()), "warnings")
	// Output:
	// BASE-VARIANT BV_Demo 5
	// ECU-VARIANT EV_Demo_A 6
	// ECU-VARIANT EV_Demo_B 6
	// ECU-SHARED-DATA ES_Units 1
	// PROTOCOL PR_Demo 4
	// FUNCTIONAL-GROUP FG_Demo 5
	// ReadTemp from EV_Demo_A
	// ReadVin from EV_Demo_A
	// SharedInfo from ES_Units
	// ReadState from FG_Demo
	// ReadSpeed from PR_Demo
	// TesterPresent from PR_Demo
	// 0 SID CODED-CONST
	// 1 DID MATCHING-REQUEST-PARAM
	// 3 Speed VALUE DOP_Rpm LINEAR 1/min
	// 0 warnings
}

// What can be programmed into a made-up ECU: the sessions on offer,
// and for one of them the data blocks in their order with the bytes
// and the addresses they go to.
func ExampleDataBlock_Segments() {
	db, err := odxReader.ReadFiles("testdata/FL_Demo.odx-f", "testdata/BV_Flash.odx-d")
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, connector := range db.MemConnectors() {
		for _, offered := range connector.SessionDescs() {
			fmt.Printf("%s %s: session %s, job %q\n", offered.Direction, offered.ShortName, offered.Session().ShortName, offered.DiagCommName())
		}
	}
	session := db.ECUMem("EM_Demo").Session("S_Full")
	for _, block := range session.DataBlocks() {
		segments, err := block.Segments()
		if err != nil {
			fmt.Println(err)
			return
		}
		fmt.Println(block.Type, block.ShortName, block.FlashData().Format)
		for _, s := range segments {
			fmt.Printf("  %08X: %d bytes, %d in the ECU, first byte %02X\n", s.Address, len(s.Data), s.UncompressedSize, s.Data[0])
		}
	}
	// Output:
	// DOWNLOAD SD_Full: session S_Full, job "FlashJob"
	// DOWNLOAD SD_Data: session S_Data, job "FlashJob"
	// UPLOAD SD_Read: session S_Data, job ""
	// BOOT DB_Driver BINARY
	//   20000000: 16 bytes, 24 in the ECU, first byte 40
	// CODE DB_Code INTEL-HEX
	//   08000000: 32 bytes, 32 in the ECU, first byte 03
	//   08000102: 4 bytes, 4 in the ECU, first byte A2
	// DATA DB_Data MOTOROLA-S
	//   00008010: 16 bytes, 16 in the ECU, first byte 01
	//   00008000: 8 bytes, 8 in the ECU, first byte 01
}

// A request is put together from physical values and the response of
// the control unit is taken apart into them.
func ExampleDiagComm_DecodeResponse() {
	db, err := odxReader.ReadFiles("testdata/BV_Decode.odx-d")
	if err != nil {
		fmt.Println(err)
		return
	}
	ecu := db.Layer("BV_Decode")

	// a table says what an identifier holds; the key is named by its row
	read := ecu.DiagComm("ReadData")
	request, err := read.EncodeRequest(map[string]interface{}{"Id": "Electric"})
	fmt.Printf("% X %v\n", request, err)
	response, err := read.DecodeResponse([]byte{0x62, 0x10, 0x03, 0x7D, 0x05}, request)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Print(response)
	voltage := response.Param("Data").Child("Voltage")
	fmt.Println(voltage.Value.Float, voltage.Unit, "from byte", voltage.BytePosition, "internal", voltage.Internal.Int)

	// the control unit refuses: a negative response
	response, _ = read.DecodeResponse([]byte{0x7F, 0x22, 0x31}, request)
	fmt.Println(response.Message.ShortName, response.Message.Negative(), response.Param("Reason").Value.Text)

	// trouble codes, as many as the message holds
	codes, _ := ecu.DiagComm("ReadCodes").DecodeResponse([]byte{0x59, 0x02, 0xFF, 0x05, 0x62, 0x00, 0x09}, nil)
	for _, record := range codes.Param("Records").Children {
		code := record.Child("Code")
		fmt.Println(code.DTC.DisplayCode, code.DTC.Text, "- confirmed:", record.Child("Status").Child("Confirmed").Value.Text)
	}

	// a data object by itself: what a value may be and how it is converted
	state, _ := ecu.DataObject("DOP_State")
	internal, _ := state.ToInternal("running")
	fmt.Println(state.Texts(), internal.Int)
	// Output:
	// 22 10 03 <nil>
	// SID = 98
	// Id = 0x1003 -> Electric
	// Data -> Electric
	//   Voltage = 12.5 V
	//   State = running
	// 12.5 V from byte 3 internal 125
	// NR_Refused true request out of range
	// P0562 System voltage low - confirmed: yes
	// [off starting running] 5
}
