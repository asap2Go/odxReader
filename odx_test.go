package odxReader

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
)

// The test data is a made-up ECU in four files (see the comments at
// their tops): shared data, a protocol with a functional group, a base
// variant with two ECU variants, and the communication parameters.
const testDir = "testdata/"

var testFiles = []string{testDir + "BV_Demo.odx-d", testDir + "CPS_Demo.odx-c", testDir + "ES_Units.odx-d", testDir + "PR_Demo.odx-d"}

func demo(t testing.TB) *Database {
	t.Helper()
	db, err := ReadFiles(testFiles...)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// names returns the SHORT-NAMEs of objects with the layer that defines
// each, as "name@layer".
func names(objects []Object) []string {
	out := make([]string, len(objects))
	for i, o := range objects {
		out[i] = o.ShortName + "@" + o.Layer.ShortName
	}
	return out
}

func layer(t testing.TB, db *Database, name string) *Layer {
	t.Helper()
	l := db.Layer(name)
	if l == nil {
		t.Fatalf("no layer %s", name)
	}
	return l
}

func TestFilesAndLayers(t *testing.T) {
	db := demo(t)
	var files, layers []string
	for _, f := range db.Files {
		files = append(files, f.Name+" "+f.Category.Name+" "+f.ShortName()+" "+f.Version)
	}
	if want := []string{"BV_Demo.odx-d DIAG-LAYER-CONTAINER BV_Demo 2.2.0", "CPS_Demo.odx-c COMPARAM-SPEC CPS_Demo 2.2.0",
		"ES_Units.odx-d DIAG-LAYER-CONTAINER ES_Units 2.2.0", "PR_Demo.odx-d DIAG-LAYER-CONTAINER PR_Demo 2.2.0"}; !reflect.DeepEqual(files, want) {
		t.Errorf("files %q", files)
	}
	for _, l := range db.Layers() {
		layers = append(layers, l.Kind+" "+l.ShortName+" "+l.ID+" ("+l.LongName+")")
	}
	if want := []string{"BASE-VARIANT BV_Demo BV_Demo (Demo ECU)", "ECU-VARIANT EV_Demo_A EV_Demo_A (Demo ECU, hardware A)",
		"ECU-VARIANT EV_Demo_B EV_Demo_B (Demo ECU, hardware B)", "ECU-SHARED-DATA ES_Units ES_Units (Shared units and data objects)",
		"PROTOCOL PR_Demo PR_Demo (Demo protocol)", "FUNCTIONAL-GROUP FG_Demo FG_Demo (Demo functional group)"}; !reflect.DeepEqual(layers, want) {
		t.Errorf("layers %q", layers)
	}
	if w := db.Warnings(); len(w) != 0 {
		t.Errorf("warnings: %q", w)
	}
	if db.Layer("nothing") != nil {
		t.Error("a layer that does not exist is found")
	}
	// parents come the most special first, whatever the order of the file
	var parents []string
	for _, p := range layer(t, db, "BV_Demo").Parents() {
		parents = append(parents, p.ShortName)
	}
	if want := []string{"ES_Units", "FG_Demo", "PR_Demo"}; !reflect.DeepEqual(parents, want) {
		t.Errorf("parents of the base variant %q", parents)
	}
	if imports := layer(t, db, "PR_Demo").Imports(); len(imports) != 1 || imports[0].ShortName != "ES_Units" {
		t.Errorf("imports of the protocol: %d", len(imports))
	}
}

// What a layer sees: its own objects, those of its parents unless it
// has one of the same name or leaves them out, the more special parent
// before the more general one.
func TestInheritance(t *testing.T) {
	db := demo(t)
	for _, c := range []struct {
		layer string
		class Class
		want  []string
	}{
		{"ES_Units", DiagComms, []string{"SharedInfo@ES_Units"}},
		// importing shared data brings none of its objects
		{"PR_Demo", DiagComms, []string{"ReadSpeed@PR_Demo", "ReadState@PR_Demo", "Reset@PR_Demo", "TesterPresent@PR_Demo"}},
		{"PR_Demo", DOPs, []string{"DOP_State@PR_Demo"}},
		// the functional group replaces ReadState
		{"FG_Demo", DiagComms, []string{"ReadState@FG_Demo", "ReadVin@FG_Demo", "ReadSpeed@PR_Demo", "Reset@PR_Demo", "TesterPresent@PR_Demo"}},
		{"FG_Demo", DOPs, []string{"DOP_State@PR_Demo"}},
		// the base variant leaves Reset and ReadVin out; ReadState is the one of the group, which is
		// more special than the protocol; ReadSpeed comes on two ways and is one object
		{"BV_Demo", DiagComms, []string{"ReadTemp@BV_Demo", "SharedInfo@ES_Units", "ReadState@FG_Demo", "ReadSpeed@PR_Demo", "TesterPresent@PR_Demo"}},
		{"BV_Demo", DOPs, []string{"DOP_State@BV_Demo", "DOP_Rpm@ES_Units", "DOP_Temp@ES_Units", "DOP_Unused@ES_Units"}},
		{"BV_Demo", GlobalNegResponses, []string{"GNR_Demo@PR_Demo"}},
		{"BV_Demo", FunctClasses, []string{"FC_Read@PR_Demo"}},
		{"BV_Demo", Tables, nil},
		// variant A replaces ReadTemp, has a ReadVin of its own and leaves a data object out
		{"EV_Demo_A", DiagComms, []string{"ReadTemp@EV_Demo_A", "ReadVin@EV_Demo_A", "SharedInfo@ES_Units", "ReadState@FG_Demo", "ReadSpeed@PR_Demo", "TesterPresent@PR_Demo"}},
		{"EV_Demo_A", DOPs, []string{"DOP_State@BV_Demo", "DOP_Rpm@ES_Units", "DOP_Temp@ES_Units"}},
		// variant B takes ReadVin of variant A by a link in its list of services
		{"EV_Demo_B", DiagComms, []string{"ReadVin@EV_Demo_A", "ReadTemp@BV_Demo", "SharedInfo@ES_Units", "ReadState@FG_Demo", "ReadSpeed@PR_Demo", "TesterPresent@PR_Demo"}},
		{"EV_Demo_B", DOPs, []string{"DOP_State@BV_Demo", "DOP_Rpm@ES_Units", "DOP_Temp@ES_Units", "DOP_Unused@ES_Units"}},
	} {
		if got := names(layer(t, db, c.layer).Objects(c.class)); !reflect.DeepEqual(got, c.want) && (len(got) != 0 || len(c.want) != 0) {
			t.Errorf("%s of %s:\n got %q\nwant %q", c.class, c.layer, got, c.want)
		}
	}
	bv := layer(t, db, "BV_Demo")
	if o, ok := bv.Object(DiagComms, "ReadState"); !ok || o.Element.Attr("ID") != "DS_ReadState_FG" {
		t.Errorf("ReadState of the base variant: %v, %s", ok, o.Element.Attr("ID"))
	}
	if _, ok := bv.Object(DiagComms, "Reset"); ok {
		t.Error("the base variant sees Reset, which it leaves out")
	}
	if _, ok := bv.Object(Class(99), "Reset"); ok || bv.Objects(Class(-1)) != nil || Class(99).String() != "unknown class" || DOPs.String() != "DOP" {
		t.Error("a class that does not exist has objects or a name")
	}
}

// Services with their messages and parameters. A parameter that names
// its data object by SHORT-NAME gets the one the layer sees.
func TestServices(t *testing.T) {
	db := demo(t)
	pr, bv := layer(t, db, "PR_Demo"), layer(t, db, "BV_Demo")
	speed := bv.DiagComm("ReadSpeed")
	if speed == nil || !speed.IsService() || speed.Semantic() != "CURRENTDATA" || speed.LongName() != "Read the engine speed" || speed.Layer != pr || speed.View() != bv {
		t.Fatalf("ReadSpeed of the base variant: %+v", speed)
	}
	request := speed.Request()
	if request == nil || request.ShortName != "RQ_ReadSpeed" || request.Element.Name != "REQUEST" || request.View() != bv || request.Params()[0].View() != bv {
		t.Fatalf("its request: %+v", request)
	}
	var described []string
	for _, p := range request.Params() {
		position, given := p.BytePosition()
		described = append(described, p.ShortName+" "+p.Type+" "+p.Semantic()+" "+p.Element.Value("CODED-VALUE")+" "+
			p.Element.Child("DIAG-CODED-TYPE").Value("BIT-LENGTH")+" "+strings.Repeat("@", position)+map[bool]string{true: "", false: "?"}[given])
		if _, has := p.DOP(); has || p.BitPosition() != 0 {
			t.Errorf("%s has a data object or a bit position", p.ShortName)
		}
	}
	if want := []string{"SID CODED-CONST SERVICE-ID 34 8 ", "DID CODED-CONST ID 4660 16 @"}; !reflect.DeepEqual(described, want) {
		t.Errorf("parameters of the request %q", described)
	}
	responses, negative := speed.PosResponses(), speed.NegResponses()
	if len(responses) != 1 || responses[0].ShortName != "PR_ReadSpeed" || len(negative) != 1 || negative[0].ShortName != "NR_Demo" {
		t.Fatalf("responses %d, negative %d", len(responses), len(negative))
	}
	params := responses[0].Params()
	if len(params) != 3 || params[1].Type != "MATCHING-REQUEST-PARAM" || params[2].Type != "VALUE" {
		t.Fatalf("parameters of the response: %d", len(params))
	}
	// a link to a data object of the shared data
	if o, ok := params[2].DOP(); !ok || o.ShortName != "DOP_Rpm" || o.Layer.ShortName != "ES_Units" {
		t.Errorf("the data object of Speed: %v %+v", ok, o)
	}
	// by name: the state has two texts in the protocol and three in the base variant
	for _, c := range []struct {
		view  *Layer
		id    string
		texts int
	}{{pr, "DOP_State_PR", 2}, {layer(t, db, "FG_Demo"), "DOP_State_PR", 2}, {bv, "DOP_State_BV", 3}, {layer(t, db, "EV_Demo_A"), "DOP_State_BV", 3}} {
		state := c.view.DiagComm("ReadState").PosResponses()[0].Params()[2]
		o, ok := state.DOP()
		if !ok || o.Element.Attr("ID") != c.id {
			t.Errorf("ReadState seen from %s uses the data object %s, want %s", c.view.ShortName, o.Element.Attr("ID"), c.id)
			continue
		}
		if n := len(o.Element.Child("COMPU-METHOD").Child("COMPU-INTERNAL-TO-PHYS").Child("COMPU-SCALES").All("COMPU-SCALE")); n != c.texts {
			t.Errorf("%s has %d texts, want %d", c.id, n, c.texts)
		}
	}
	// a name the layer does not see
	if o, ok := bv.DiagComm("ReadTemp").PosResponses()[0].Params()[2].DOP(); !ok || o.Layer.ShortName != "ES_Units" {
		t.Errorf("DOP_Temp by name in the base variant: %v", ok)
	}
	if pr.DiagComm("ReadTemp") != nil || pr.DiagComm("Reset").PosResponses() != nil || len(pr.DiagComms()) != 4 {
		t.Error("the protocol sees ReadTemp, or Reset has responses")
	}
}

func TestLinksAndElements(t *testing.T) {
	db := demo(t)
	pr := layer(t, db, "PR_Demo")
	// a link into another kind of file
	spec := db.Target(pr.Element.Child("COMPARAM-SPEC-REF"))
	if spec == nil || spec.Name != "COMPARAM-SPEC" || db.FileOf(spec).Name != "CPS_Demo.odx-c" || db.LayerOf(spec) != nil {
		t.Errorf("the COMPARAM-SPEC of the protocol: %+v", spec)
	}
	// a link inside the file, and one to a container
	rpm, _ := layer(t, db, "ES_Units").Object(DOPs, "DOP_Rpm")
	if unit := db.Target(rpm.Element.Child("UNIT-REF")); unit == nil || unit.Value("DISPLAY-NAME") != "1/min" {
		t.Errorf("the unit of DOP_Rpm: %+v", unit)
	}
	if p := db.Target(layer(t, db, "BV_Demo").Element.Child("PARENT-REFS").Child("PARENT-REF")); p == nil || p.Name != "PROTOCOL" {
		t.Errorf("a parent named by its container: %+v", p)
	}
	if IsRef(rpm.Element) || !IsRef(rpm.Element.Child("UNIT-REF")) || IsRef(nil) || db.Target(rpm.Element) != nil {
		t.Error("IsRef")
	}
	// texts: paragraphs, and a character outside ASCII
	temp, _ := layer(t, db, "ES_Units").Object(DOPs, "DOP_Temp")
	if got := temp.Element.Child("DESC").PlainText(); got != "One degree per step, starting at 40 below zero." {
		t.Errorf("description %q", got)
	}
	if got := db.Files[2].ByID("U_degC").Value("DISPLAY-NAME"); got != "°C" {
		t.Errorf("unit %q", got)
	}
	if e := temp.Element; e.Parent().Name != "DATA-OBJECT-PROPS" || e.Type() != "" || e.Child("DIAG-CODED-TYPE").Type() != "STANDARD-LENGTH-TYPE" ||
		e.Child("nothing").Child("deeper") != nil || e.Value("nothing") != "" || len(e.Child("nothing").All("x")) != 0 || (*Element)(nil).PlainText() != "" || e.Child("nothing").Parent() != nil {
		t.Error("walking the elements")
	}
	// nothing of a file is lost: as many elements as the file has start tags
	for i, name := range testFiles {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		tags := 0
		for j := 0; j+1 < len(data); j++ {
			if c := data[j+1]; data[j] == '<' && (c >= 'A' && c <= 'Z' || c == 'p') {
				tags++
			}
		}
		elements := 0
		db.Files[i].Root.walk(func(*Element) { elements++ })
		if elements != tags || tags < 5 {
			t.Errorf("%s: %d elements for %d start tags", name, elements, tags)
		}
	}
}

// A PDX archive gives the same database as its files; what is no ODX
// file is named.
func TestArchive(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	add := func(name string, data []byte) {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Write(data)
	}
	add("index.xml", []byte("<CATALOG/>"))
	for _, name := range testFiles {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		add("odx/"+filepath.Base(name), data)
	}
	w.Create("odx/empty/")
	w.Close()
	path := filepath.Join(t.TempDir(), "demo.pdx")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(db.Files) != 4 || db.Files[0].Name != "odx/BV_Demo.odx-d" || !reflect.DeepEqual(db.Other, []string{"index.xml"}) || len(db.Warnings()) != 0 {
		t.Errorf("%d files, first %s, other %q, warnings %q", len(db.Files), db.Files[0].Name, db.Other, db.Warnings())
	}
	if got, want := names(layer(t, db, "EV_Demo_B").Objects(DiagComms)), names(layer(t, demo(t), "EV_Demo_B").Objects(DiagComms)); !reflect.DeepEqual(got, want) {
		t.Errorf("services of variant B from the archive %q", got)
	}
	// an archive without ODX files, and something that is no archive
	buf.Reset()
	w = zip.NewWriter(&buf)
	w.Create("readme.txt")
	w.Close()
	os.WriteFile(path, buf.Bytes(), 0o600)
	if _, err := ReadFile(path); err == nil || !strings.Contains(err.Error(), "demo.pdx: the archive holds no ODX file") {
		t.Errorf("an archive without ODX files: %v", err)
	}
	os.WriteFile(path, []byte("PK and nothing else"), 0o600)
	if _, err := ReadFile(path); err == nil {
		t.Error("a broken archive is read")
	}
	if _, err := ReadFile(filepath.Join(t.TempDir(), "missing.pdx")); err == nil {
		t.Error("a missing file is read")
	}
	if _, err := ReadFiles(); err == nil {
		t.Error("no file is read")
	}
}

// wrap puts layers into a file.
func wrap(container, layers string) []byte {
	return []byte(`<ODX MODEL-VERSION="2.2.0" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><DIAG-LAYER-CONTAINER ID="DLC_` + container + `"><SHORT-NAME>` + container + `</SHORT-NAME>` + layers + `</DIAG-LAYER-CONTAINER></ODX>`)
}

// group is a functional group with one service and a parent.
func group(name, service, parent string) string {
	s := `<FUNCTIONAL-GROUP ID="` + name + `"><SHORT-NAME>` + name + `</SHORT-NAME><DIAG-COMMS><DIAG-SERVICE ID="` + name + `.` + service + `"><SHORT-NAME>` + service + `</SHORT-NAME></DIAG-SERVICE></DIAG-COMMS>`
	if parent != "" {
		s += `<PARENT-REFS><PARENT-REF ID-REF="` + parent + `"/></PARENT-REFS>`
	}
	return s + `</FUNCTIONAL-GROUP>`
}

// texts returns warnings the way String writes them.
func texts(warnings []Warning) []string {
	out := make([]string, len(warnings))
	for i, w := range warnings {
		out[i] = w.String()
	}
	return out
}

// What is wrong with the data and does not keep it from being read is a
// warning, about the element where it is.
func TestWarnings(t *testing.T) {
	for name, c := range map[string]struct {
		layers string
		want   []string
		at     []string // the names of the elements of the warnings
	}{
		"two objects of one name from parents of the same level": {
			`<FUNCTIONAL-GROUPS>` + group("FG_A", "Read", "") + group("FG_B", "Read", "") + `</FUNCTIONAL-GROUPS>
			 <BASE-VARIANTS><BASE-VARIANT ID="BV"><SHORT-NAME>BV</SHORT-NAME><PARENT-REFS><PARENT-REF ID-REF="FG_A"/><PARENT-REF ID-REF="FG_B"/></PARENT-REFS></BASE-VARIANT></BASE-VARIANTS>`,
			[]string{"a.odx-d: BASE-VARIANT BV inherits two objects Read of the class DIAG-COMM from layers of the same level (FG_A and FG_B); the first one is used"},
			[]string{"PARENT-REF"}},
		"a layer that inherits from itself": {
			`<FUNCTIONAL-GROUPS>` + group("FG_A", "Read", "FG_B") + group("FG_B", "Write", "FG_A") + `</FUNCTIONAL-GROUPS>`,
			[]string{"a.odx-d: FUNCTIONAL-GROUP FG_A inherits from FUNCTIONAL-GROUP FG_B, which is not allowed for these kinds of layer; it is read as written",
				"a.odx-d: FUNCTIONAL-GROUP FG_B inherits from FUNCTIONAL-GROUP FG_A, which is not allowed for these kinds of layer; it is read as written",
				"a.odx-d: FUNCTIONAL-GROUP FG_A inherits from itself through its parents"},
			[]string{"PARENT-REF", "PARENT-REF", "FUNCTIONAL-GROUP"}},
		"links that lead nowhere": {
			`<FUNCTIONAL-GROUPS><FUNCTIONAL-GROUP ID="FG"><SHORT-NAME>FG</SHORT-NAME>
			   <DIAG-COMMS><DIAG-SERVICE ID="DS"><SHORT-NAME>Read</SHORT-NAME><REQUEST-REF ID-REF="RQ"/></DIAG-SERVICE><DIAG-COMM-REF ID-REF="DS_Other" DOCREF="Elsewhere" DOCTYPE="LAYER"/></DIAG-COMMS>
			   <IMPORT-REFS><IMPORT-REF ID-REF="FG"/></IMPORT-REFS>
			   <PARENT-REFS><PARENT-REF ID-REF="DS"/><PARENT-REF ID-REF="P" DOCREF="X" DOCTYPE="CONTAINER"/><PARENT-REF ID-REF="P" DOCREF="X" DOCTYPE="PAPER"/></PARENT-REFS>
			 </FUNCTIONAL-GROUP></FUNCTIONAL-GROUPS>`,
			[]string{"a.odx-d: REQUEST-REF in DIAG-LAYER-CONTAINER C / FUNCTIONAL-GROUP FG / DIAG-SERVICE Read leads nowhere: a.odx-d has no element with the ID RQ",
				"a.odx-d: DIAG-COMM-REF in DIAG-LAYER-CONTAINER C / FUNCTIONAL-GROUP FG / DIAG-COMMS leads nowhere: there is no diagnostic layer Elsewhere",
				"a.odx-d: PARENT-REF in DIAG-LAYER-CONTAINER C / FUNCTIONAL-GROUP FG / PARENT-REFS leads nowhere: there is no DIAG-LAYER-CONTAINER X",
				`a.odx-d: PARENT-REF in DIAG-LAYER-CONTAINER C / FUNCTIONAL-GROUP FG / PARENT-REFS leads nowhere: DOCTYPE "PAPER" is not known`,
				"a.odx-d: FUNCTIONAL-GROUP FG: a PARENT-REF leads to DIAG-SERVICE, which is no diagnostic layer",
				"a.odx-d: FUNCTIONAL-GROUP FG: an IMPORT-REF leads to FUNCTIONAL-GROUP FG; only shared data can be imported"},
			[]string{"REQUEST-REF", "DIAG-COMM-REF", "PARENT-REF", "PARENT-REF", "PARENT-REF", "IMPORT-REF"}},
		"an object twice in a layer, and two layers of one name": {
			`<FUNCTIONAL-GROUPS><FUNCTIONAL-GROUP ID="FG"><SHORT-NAME>FG</SHORT-NAME><DIAG-COMMS>
			   <DIAG-SERVICE ID="DS1"><SHORT-NAME>Read</SHORT-NAME></DIAG-SERVICE><SINGLE-ECU-JOB ID="DS2"><SHORT-NAME>Read</SHORT-NAME></SINGLE-ECU-JOB></DIAG-COMMS></FUNCTIONAL-GROUP>
			 <FUNCTIONAL-GROUP ID="FG2"><SHORT-NAME>FG</SHORT-NAME></FUNCTIONAL-GROUP></FUNCTIONAL-GROUPS>`,
			[]string{"a.odx-d: 2 diagnostic layers have the name FG; a link to it leads to the one in a.odx-d",
				"a.odx-d: FUNCTIONAL-GROUP FG defines the DIAG-COMM Read more than once; the first one is used"},
			[]string{"FUNCTIONAL-GROUP", "SINGLE-ECU-JOB"}},
	} {
		db, err := build([]document{{name: "a.odx-d", data: wrap("C", c.layers)}})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := texts(db.Warnings()); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", name, got, c.want)
		}
		var at []string
		for _, w := range db.Warnings() {
			if w.File != "a.odx-d" || db.FileOf(w.Element) != db.Files[0] || strings.HasPrefix(w.Message, "a.odx-d") {
				t.Errorf("%s: the warning %q is about %s in %s", name, w.Message, w.Element.Name, w.File)
			}
			at = append(at, w.Element.Name)
		}
		if !reflect.DeepEqual(at, c.at) {
			t.Errorf("%s: warnings about %q, want %q", name, at, c.at)
		}
	}
	if w := (Warning{Message: "about no file"}); w.String() != "about no file" {
		t.Errorf("a warning without a file: %s", w)
	}
	// the files of the demo without the one a link leads into
	db, err := ReadFiles(testFiles[0], testFiles[2], testFiles[3])
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"PR_Demo.odx-d: COMPARAM-SPEC-REF in DIAG-LAYER-CONTAINER PR_Demo / PROTOCOL PR_Demo leads nowhere: there is no COMPARAM-SPEC CPS_Demo"}; !reflect.DeepEqual(texts(db.Warnings()), want) {
		t.Errorf("without the communication parameters: %q", db.Warnings())
	}
	// more warnings than are kept
	var many strings.Builder
	for i := 0; i < maxWarnings+5; i++ {
		many.WriteString(`<X-REF ID-REF="nothing"/>`)
	}
	db, err = build([]document{{name: "a.odx-d", data: wrap("C", `<SDGS>`+many.String()+`</SDGS>`)}})
	if w := db.Warnings(); err != nil || len(w) != maxWarnings || db.SkippedWarnings() != 5 || w[maxWarnings-1].Element.Name != "X-REF" {
		t.Errorf("many warnings: %v, %d kept, %d skipped", err, len(w), db.SkippedWarnings())
	}
}

// A link that names no file and has no target in its own is followed if
// one other file has the ID, and said in a warning. The example files of
// the standard have such links.
func TestLinkWithoutFile(t *testing.T) {
	library := func(name, id string) []byte {
		return wrap(name, `<ECU-SHARED-DATAS><ECU-SHARED-DATA ID="`+name+`"><SHORT-NAME>`+name+`</SHORT-NAME><SDGS><SDG ID="`+id+`"/></SDGS></ECU-SHARED-DATA></ECU-SHARED-DATAS>`)
	}
	user := wrap("User", `<PROTOCOLS><PROTOCOL ID="P"><SHORT-NAME>P</SHORT-NAME><SDGS><A-REF ID-REF="one"/><B-REF ID-REF="two"/><C-REF ID-REF="none"/><D-REF ID-REF="one" DOCREF="User" DOCTYPE="CONTAINER"/></SDGS></PROTOCOL></PROTOCOLS>`)
	db, err := build([]document{{name: "user.odx-d", data: user}, {name: "lib1.odx-d", data: library("Lib1", "one")}, {name: "lib2.odx-d", data: library("Lib2", "two")}, {name: "lib3.odx-d", data: library("Lib3", "two")}})
	if err != nil {
		t.Fatal(err)
	}
	links := db.Layer("P").Element.Child("SDGS").Children
	if target := db.Target(links[0]); target == nil || db.FileOf(target).Name != "lib1.odx-d" {
		t.Errorf("the ID that one other file has: %+v", target)
	}
	for _, link := range links[1:] {
		if db.Target(link) != nil {
			t.Errorf("%s has a target", link.Name)
		}
	}
	if want := []string{
		"user.odx-d: A-REF in DIAG-LAYER-CONTAINER User / PROTOCOL P / SDGS names no file (DOCREF) and user.odx-d has no element with the ID one; the one in lib1.odx-d is used",
		"user.odx-d: B-REF in DIAG-LAYER-CONTAINER User / PROTOCOL P / SDGS leads nowhere: user.odx-d has no element with the ID two",
		"user.odx-d: C-REF in DIAG-LAYER-CONTAINER User / PROTOCOL P / SDGS leads nowhere: user.odx-d has no element with the ID none",
		"user.odx-d: D-REF in DIAG-LAYER-CONTAINER User / PROTOCOL P / SDGS leads nowhere: user.odx-d has no element with the ID one",
	}; !reflect.DeepEqual(texts(db.Warnings()), want) {
		t.Errorf("warnings %q", db.Warnings())
	}
}

// What is no ODX file is refused, with the name of the file.
func TestRefusedFiles(t *testing.T) {
	deep := strings.Repeat("<A>", maxDepth+1) + strings.Repeat("</A>", maxDepth+1)
	for name, c := range map[string]struct{ text, want string }{
		"empty":                 {"", "a.odx-d: no element in the file"},
		"not XML":               {"ODX", "a.odx-d: no element in the file"},
		"broken XML":            {"<ODX><A></ODX>", "a.odx-d: XML syntax error"},
		"another root":          {"<CATALOG/>", "a.odx-d: the root element is CATALOG, not ODX"},
		"no category":           {"<ODX/>", "a.odx-d: the element ODX holds 0 elements, not one category"},
		"an ID twice":           {`<ODX><FLASH ID="x"><A ID="x"/></FLASH></ODX>`, "a.odx-d: the ID x is given to more than one element"},
		"nested too deep":       {"<ODX>" + deep + "</ODX>", "a.odx-d: elements are nested deeper than 256 levels"},
		"an encoding not known": {`<?xml version="1.0" encoding="EBCDIC"?><ODX><FLASH/></ODX>`, `the encoding "EBCDIC" is not supported`},
		"UTF-16 with a half":    {"\xFF\xFE<\x00O", "a.odx-d: a UTF-16 file with an odd number of bytes"},
		"text behind the root":  {"<ODX><FLASH/></ODX><ODX/>", "a.odx-d: more than one root element"},
	} {
		if _, err := build([]document{{name: "a.odx-d", data: []byte(c.text)}}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// Files in the encodings an XML declaration may name read alike.
func TestEncodings(t *testing.T) {
	const body = `<ODX><FLASH ID="F"><SHORT-NAME>F</SHORT-NAME><LONG-NAME>Größe 20 € – fertig</LONG-NAME></FLASH></ODX>`
	utf16le := []byte{0xFF, 0xFE}
	utf16be := []byte{0xFE, 0xFF}
	for _, u := range utf16.Encode([]rune(`<?xml version="1.0" encoding="UTF-16"?>` + body)) {
		utf16le = append(utf16le, byte(u), byte(u>>8))
		utf16be = append(utf16be, byte(u>>8), byte(u))
	}
	latin := func(s string, euro, dash byte) []byte {
		var out []byte
		for _, r := range s {
			switch {
			case r == '€':
				out = append(out, euro)
			case r == '–':
				out = append(out, dash)
			default:
				out = append(out, byte(r))
			}
		}
		return out
	}
	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"UTF-8":           {[]byte(body), "Größe 20 € – fertig"},
		"UTF-8 with mark": {append([]byte{0xEF, 0xBB, 0xBF}, `<?xml version="1.0" encoding="UTF-8"?>`+body...), "Größe 20 € – fertig"},
		"UTF-16 LE":       {utf16le, "Größe 20 € – fertig"},
		"UTF-16 BE":       {utf16be, "Größe 20 € – fertig"},
		"Windows-1252":    {latin(`<?xml version="1.0" encoding="windows-1252"?>`+body, 0x80, 0x96), "Größe 20 € – fertig"},
		// the two characters do not exist in ISO 8859-1: their bytes are control characters there
		"ISO-8859-1": {latin(`<?xml version="1.0" encoding="ISO-8859-1"?>`+body, 'E', '-'), "Größe 20 E - fertig"},
	} {
		db, err := build([]document{{name: "a.odx-f", data: c.data}})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := db.Files[0].Category.Value("LONG-NAME"); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// The files named by ODX_FILES (PDX archives or ODX files, separated by
// semicolons; files that belong together separated by commas) are read
// and described. They are not part of the repository.
func TestExternalFiles(t *testing.T) {
	sets := os.Getenv("ODX_FILES")
	if sets == "" {
		t.Skip("ODX_FILES is not set")
	}
	for _, set := range strings.Split(sets, ";") {
		db, err := ReadFiles(strings.Split(set, ",")...)
		if err != nil {
			t.Errorf("%s: %v", set, err)
			continue
		}
		elements, links, dead := 0, 0, 0
		for _, f := range db.Files {
			f.Root.walk(func(e *Element) {
				elements++
				if IsRef(e) {
					links++
					if db.Target(e) == nil {
						dead++
					}
				}
			})
		}
		t.Logf("%s: %d files, %d elements, %d links (%d lead nowhere), %d warnings", filepath.Base(set), len(db.Files), elements, links, dead, len(db.Warnings()))
		for _, l := range db.Layers() {
			services, byName, unresolved := 0, 0, 0
			for _, c := range l.DiagComms() {
				if !c.IsService() {
					continue
				}
				services++
				messages := append(c.PosResponses(), c.NegResponses()...)
				if request := c.Request(); request != nil {
					messages = append(messages, request)
				}
				for _, m := range messages {
					for _, p := range m.Params() {
						if p.Element.Child("DOP-SNREF") != nil {
							byName++
							if _, ok := p.DOP(); !ok {
								unresolved++
							}
						}
					}
				}
			}
			t.Logf("  %-16s %-28s %d parents: %d services and jobs (%d services), %d data objects, %d tables; %d data objects named by parameters, %d of them not found",
				l.Kind, l.ShortName, len(l.Parents()), len(l.DiagComms()), services, len(l.Objects(DOPs)), len(l.Objects(Tables)), byName, unresolved)
		}
		// data objects are made ready, requests are written with the
		// defaults of the file and read again
		objects, unusable, requests, written, reasons := 0, 0, 0, 0, map[string]int{}
		for _, l := range db.Layers() {
			for _, o := range l.Objects(DOPs) {
				if o.Layer != l || !isSimple(o.Element) {
					continue
				}
				objects++
				if _, err := db.dataObject(o.Element); err != nil {
					unusable++
					t.Logf("  %v", err)
				}
			}
			for _, c := range l.DiagComms() {
				request := c.Request()
				if request == nil {
					continue
				}
				requests++
				pdu, err := c.EncodeRequest(nil)
				if err != nil {
					reason := err.Error()
					reasons[reason[strings.LastIndex(reason, ": ")+1:]]++
					continue
				}
				written++
				if d, err := c.DecodeRequest(pdu); err != nil || len(d.Rest) != 0 {
					t.Errorf("  %s %s: written as %X and read as %v, rest %X", l.ShortName, c.ShortName, pdu, err, d.Rest)
				}
				for _, m := range append(c.PosResponses(), c.NegResponses()...) {
					m.Decode(pdu, pdu) // anything, as long as it returns
				}
			}
		}
		t.Logf("  %d simple data objects (%d cannot be used); %d requests, %d written without values and read again; the others: %v", objects, unusable, requests, written, reasons)
		for i, w := range db.Warnings() {
			if i == 20 {
				t.Logf("  ...")
				break
			}
			t.Logf("  warning: %s", w)
		}
	}
}
