package odxReader

import (
	"errors"
	"strings"
	"testing"
)

// scale writes a COMPU-SCALE. The interval is written the way
// mathematics does: "[0,100)" is from 0 to below 100, "[5,inf)" has no
// upper end, "7" is a LOWER-LIMIT alone and "" no limit at all. What
// holds in the interval follows.
func scale(interval string, parts ...string) string {
	return "<COMPU-SCALE>" + limitsOf(interval) + strings.Join(parts, "") + "</COMPU-SCALE>"
}

func limitsOf(interval string) string {
	if interval == "" {
		return ""
	}
	if !strings.ContainsAny(interval[:1], "[(") {
		return "<LOWER-LIMIT>" + interval + "</LOWER-LIMIT>"
	}
	comma := strings.IndexByte(interval, ',')
	one := func(name, value string, open bool) string {
		switch {
		case value == "inf":
			return "<" + name + ` INTERVAL-TYPE="INFINITE"/>`
		case open:
			return "<" + name + ` INTERVAL-TYPE="OPEN">` + value + "</" + name + ">"
		}
		return "<" + name + ">" + value + "</" + name + ">"
	}
	return one("LOWER-LIMIT", interval[1:comma], interval[0] == '(') + one("UPPER-LIMIT", interval[comma+1:len(interval)-1], interval[len(interval)-1] == ')')
}

// coeffs writes COMPU-RATIONAL-COEFFS from the coefficients of the
// numerator and, if there is one, of the denominator, each a list with
// spaces between the numbers.
func coeffs(numerator string, denominator ...string) string {
	list := func(name, values string) string {
		return "<" + name + "><V>" + strings.Join(strings.Fields(values), "</V><V>") + "</V></" + name + ">"
	}
	s := "<COMPU-RATIONAL-COEFFS>" + list("COMPU-NUMERATOR", numerator)
	if len(denominator) > 0 {
		s += list("COMPU-DENOMINATOR", denominator[0])
	}
	return s + "</COMPU-RATIONAL-COEFFS>"
}

func constText(text string) string { return "<COMPU-CONST><VT>" + text + "</VT></COMPU-CONST>" }
func constNumber(v string) string  { return "<COMPU-CONST><V>" + v + "</V></COMPU-CONST>" }
func inverseOf(v string) string {
	return "<COMPU-INVERSE-VALUE><V>" + v + "</V></COMPU-INVERSE-VALUE>"
}

// fallback writes a COMPU-DEFAULT-VALUE, with its inverse value if one
// is given.
func fallback(text string, inverse ...string) string {
	s := "<COMPU-DEFAULT-VALUE><VT>" + text + "</VT>"
	if len(inverse) > 0 {
		s += inverseOf(inverse[0])
	}
	return s + "</COMPU-DEFAULT-VALUE>"
}

// method writes a COMPU-METHOD. toPhys and toInternal are the scales
// of the two directions, with a default value behind them if there is
// one; "" leaves a direction out.
func method(category, toPhys, toInternal string) string {
	direction := func(name, content string) string {
		if content == "" {
			return ""
		}
		scales, rest := content, ""
		if i := strings.Index(content, "<COMPU-DEFAULT-VALUE"); i >= 0 {
			scales, rest = content[:i], content[i:]
		}
		if category == compuCode {
			return "<" + name + "><PROG-CODE><CODE-FILE>x.jar</CODE-FILE><SYNTAX>JAR</SYNTAX><REVISION>1</REVISION></PROG-CODE></" + name + ">"
		}
		return "<" + name + "><COMPU-SCALES>" + scales + "</COMPU-SCALES>" + rest + "</" + name + ">"
	}
	return "<COMPU-METHOD><CATEGORY>" + category + "</CATEGORY>" + direction("COMPU-INTERNAL-TO-PHYS", toPhys) + direction("COMPU-PHYS-TO-INTERNAL", toInternal) + "</COMPU-METHOD>"
}

// pedal is a function of three pieces: a line, a steeper line, and a
// constant whose way back the file names.
var pedal = scale("[0,100)", coeffs("0 1")) + scale("[100,200)", coeffs("-100 2")) + scale("[200,255]", inverseOf("200"), coeffs("300 0"))

// Every category of COMPU-METHOD, in both directions. A pair is a value
// and what it becomes; "!" says that it becomes nothing.
func TestCompuMethods(t *testing.T) {
	type pairs [][2]string
	for _, c := range []struct {
		name               string
		method             string
		internal, physical DataType
		toPhysical         pairs
		toInternal         pairs
	}{
		{"identical", method(identical, "", ""), UInt32, UInt32, pairs{{"7", "7"}}, pairs{{"7", "7"}}},
		{"identical texts", method(identical, "", ""), ASCIIString, UnicodeString, pairs{{"x", "x"}}, pairs{{"x", "x"}}},
		{"identical, other type", method(identical, "", ""), UInt32, Int32, pairs{{"7", "7"}, {"4000000000", "4000000000"}}, pairs{{"7", "7"}, {"-1", "!"}}},
		{"line in floats", method(linear, scale("", coeffs("-40 0.5")), ""), UInt32, Float64,
			pairs{{"140", "30"}, {"0", "-40"}}, pairs{{"30", "140"}, {"30.2", "140"}, {"-40.3", "!"}}},
		// between whole numbers the division drops the fraction
		{"line in whole numbers", method(linear, scale("", coeffs("0 1", "4")), ""), UInt32, UInt32,
			pairs{{"10001", "2500"}, {"3", "0"}}, pairs{{"2500", "10000"}}},
		{"line with limits", method(linear, scale("[0,200]", coeffs("0 0.1")), ""), UInt32, Float64,
			pairs{{"200", "20"}, {"201", "!"}}, pairs{{"20", "200"}, {"20.1", "!"}}},
		{"line with one limit", method(linear, scale("10", coeffs("0 2")), ""), UInt32, UInt32,
			pairs{{"10", "20"}, {"500", "1000"}, {"9", "!"}}, pairs{{"20", "10"}, {"18", "!"}}},
		{"constant", method(linear, scale("", inverseOf("7"), coeffs("5 0")), ""), UInt32, UInt32,
			pairs{{"1", "5"}, {"99", "5"}}, pairs{{"5", "7"}, {"6", "!"}}},
		{"constant in floats", method(linear, scale("", inverseOf("7"), coeffs("2.5 0")), ""), UInt32, Float64,
			pairs{{"1", "2.5"}}, pairs{{"2.5", "7"}, {"2.6", "!"}}},
		{"constant without a way back", method(linear, scale("", coeffs("5 0")), ""), UInt32, UInt32, pairs{{"1", "5"}}, pairs{{"5", "!"}}},
		{"falling line", method(linear, scale("", coeffs("100 -1")), ""), UInt32, Int32,
			pairs{{"30", "70"}, {"130", "-30"}}, pairs{{"70", "30"}, {"-30", "130"}, {"101", "!"}}},
		{"result out of its type", method(linear, scale("", coeffs("-40 1")), ""), UInt32, UInt32, pairs{{"50", "10"}, {"10", "!"}}, nil},
		{"line of floats", method(linear, scale("", coeffs("0 2")), ""), Float32, Float64, pairs{{"1.5", "3"}}, pairs{{"3", "1.5"}}},
		{"line of negative numbers", method(linear, scale("", coeffs("0 0.25")), ""), Int32, Float64, pairs{{"-1", "-0.25"}}, pairs{{"-0.25", "-1"}}},
		// a factor that is no whole number makes it a calculation in floats,
		// whose result is rounded
		{"half steps", method(linear, scale("", coeffs("0 0.5")), ""), UInt32, UInt32, pairs{{"5", "3"}, {"4", "2"}}, pairs{{"3", "6"}}},
		{"line given the other way", method(linear, "", scale("", coeffs("80 2"))), UInt32, Float64,
			pairs{{"140", "30"}}, pairs{{"30", "140"}, {"30.4", "141"}}},
		{"pieces", method(scaleLinear, pedal, ""), UInt32, UInt32,
			pairs{{"50", "50"}, {"100", "100"}, {"150", "200"}, {"200", "300"}, {"255", "300"}},
			pairs{{"50", "50"}, {"100", "100"}, {"200", "150"}, {"300", "200"}, {"301", "!"}}},
		{"pieces with a default", method(scaleLinear, scale("[0,10]", coeffs("0 2"))+"<COMPU-DEFAULT-VALUE><V>999</V>"+inverseOf("255")+"</COMPU-DEFAULT-VALUE>", ""), UInt32, UInt32,
			pairs{{"5", "10"}, {"11", "999"}}, pairs{{"10", "5"}, {"999", "255"}, {"23", "!"}}},
		{"piece of one value", method(scaleLinear, scale("5", coeffs("1 1"))+scale("[6,inf)", coeffs("0 1")), ""), UInt32, UInt32,
			pairs{{"5", "6"}, {"6", "6"}, {"1000", "1000"}, {"4", "!"}}, pairs{{"6", "5"}, {"7", "7"}}},
		{"texts", method(textTable, scale("[0,0]", constText("off"))+scale("[1,4]", inverseOf("2"), constText("starting"))+scale("[5,5]", constText("running"))+
			scale("[3,9]", constText("late"))+fallback("unknown"), ""), UInt32, UnicodeString,
			pairs{{"0", "off"}, {"3", "starting"}, {"5", "running"}, {"7", "late"}, {"200", "unknown"}},
			pairs{{"off", "0"}, {"starting", "2"}, {"running", "5"}, {"late", "3"}, {"unknown", "!"}, {"nonsense", "!"}}},
		{"texts with a default that has a way back", method(textTable, scale("1", constText("one"))+fallback("other", "255"), ""), UInt32, UnicodeString,
			pairs{{"1", "one"}, {"2", "other"}}, pairs{{"one", "1"}, {"other", "255"}}},
		{"texts without a default", method(textTable, scale("(0,2)", constText("one")), ""), UInt32, UnicodeString,
			pairs{{"1", "one"}, {"0", "!"}, {"2", "!"}}, pairs{{"one", "!"}}},
		{"texts given the other way", method(textTable, "", scale("on", constNumber("1"))+scale("off", constNumber("0"))), UInt32, UnicodeString,
			pairs{{"1", "on"}, {"0", "off"}, {"5", "!"}}, pairs{{"on", "1"}, {"off", "0"}, {"x", "!"}}},
		{"texts for texts", method(textTable, scale("[A,A]", constText("alpha"))+scale("B", constText("beta")), ""), ASCIIString, UnicodeString,
			pairs{{"A", "alpha"}, {"B", "beta"}, {"C", "!"}}, pairs{{"alpha", "A"}, {"beta", "B"}}},
		{"texts for bytes", method(textTable, scale("[0A0B,0A0B]", constText("first"))+scale("[10,FFFF]", constText("more")), ""), ByteField, UnicodeString,
			pairs{{"0A0B", "first"}, {"000011", "more"}, {"01", "!"}}, pairs{{"first", "0A0B"}}},
		{"points", method(tabIntp, scale("0", constNumber("0"))+scale("10", constNumber("50"))+scale("20", constNumber("70"))+scale("40", constNumber("80")), ""), UInt32, Float64,
			pairs{{"0", "0"}, {"5", "25"}, {"10", "50"}, {"15", "60"}, {"30", "75"}, {"40", "80"}, {"41", "!"}},
			pairs{{"0", "0"}, {"60", "15"}, {"62", "16"}, {"80", "40"}, {"81", "!"}}},
		{"points on a level", method(tabIntp, scale("0", constNumber("10"))+scale("10", constNumber("10"))+scale("20", constNumber("30")), ""), UInt32, UInt32,
			pairs{{"5", "10"}, {"15", "20"}}, pairs{{"10", "0"}, {"20", "15"}}},
		{"points and whole numbers", method(tabIntp, scale("0", constNumber("0"))+scale("10", constNumber("5")), ""), UInt32, UInt32, pairs{{"5", "3"}, {"4", "2"}}, nil},
		{"square", method(ratFunc, scale("[0,15]", coeffs("0 0 1")), ""), UInt32, UInt32, pairs{{"12", "144"}, {"16", "!"}}, pairs{{"144", "!"}}},
		{"both directions given", method(ratFunc, scale("", coeffs("10 3", "2")), scale("", coeffs("-10 2", "3"))), UInt32, UInt32, pairs{{"12", "23"}}, pairs{{"23", "12"}}},
		{"quotient in floats", method(ratFunc, scale("", coeffs("1", "-5 1")), ""), UInt32, Float64, pairs{{"6", "1"}, {"3", "-0.5"}, {"5", "!"}}, nil},
		{"quotient in whole numbers", method(ratFunc, scale("", coeffs("1", "-5 1")), ""), UInt32, Int32, pairs{{"7", "0"}, {"6", "1"}, {"4", "-1"}, {"5", "!"}}, nil},
		{"pieces of curves", method(scaleRatFunc, scale("[0,10)", coeffs("0 0 1"))+scale("[10,20]", coeffs("100 1")), ""), UInt32, UInt32,
			pairs{{"3", "9"}, {"10", "110"}, {"21", "!"}}, pairs{{"9", "!"}}},
		{"numbers too large", method(ratFunc, scale("", coeffs("0 0 0 0 0 0 0 1")), ""), UInt32, UInt32, pairs{{"2", "128"}, {"4000000000", "!"}}, nil},
		{"numbers too large in floats", method(ratFunc, scale("", coeffs("0 1e308 1e308")), ""), UInt32, Float64, pairs{{"0", "0"}, {"4000000000", "!"}}, nil},
		{"program code", method(compuCode, "x", "x"), UInt32, UInt32, pairs{{"1", "!"}}, pairs{{"1", "!"}}},
	} {
		m, err := newCompuMethod(snippet(t, c.method), c.internal, c.physical)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		run := func(direction string, list pairs, from DataType, convert func(Value) (Value, error)) {
			for _, p := range list {
				in, err := readValue(p[0], internalType(from))
				if err != nil {
					t.Fatalf("%s: %q: %v", c.name, p[0], err)
				}
				out, err := convert(in)
				got := out.String()
				if err != nil {
					got = "!"
				}
				if got != p[1] {
					t.Errorf("%s: %s of %s is %s (%v), want %s", c.name, direction, p[0], got, err, p[1])
				}
			}
		}
		run("the physical value", c.toPhysical, c.internal, m.toPhysical)
		run("the internal value", c.toInternal, c.physical, m.toInternal)
	}
	// program code is told apart from a value that has no result
	m, _ := newCompuMethod(snippet(t, method(compuCode, "x", "")), UInt32, UInt32)
	if _, err := m.toPhysical(UInt32Value(1)); !errors.Is(err, errCode) {
		t.Errorf("program code: %v", err)
	}
	if _, err := m.toInternal(UInt32Value(1)); !errors.Is(err, errCode) {
		t.Errorf("program code, back: %v", err)
	}
	// no COMPU-METHOD at all is the identity
	if m, err := newCompuMethod(nil, UInt32, UInt32); err != nil || m.category != identical {
		t.Errorf("no COMPU-METHOD: %+v, %v", m, err)
	}
}

func TestRefusedCompuMethods(t *testing.T) {
	for _, c := range []struct {
		method             string
		internal, physical DataType
	}{
		{method("POLYNOMIAL", scale("", coeffs("0 1")), ""), UInt32, UInt32},
		{method(linear, scale("", coeffs("0 1")), ""), UInt32, UnicodeString},
		{method(tabIntp, scale("0", constNumber("1"))+scale("1", constNumber("2")), ""), ByteField, UInt32},
		{method(linear, "", ""), UInt32, UInt32},
		{method(textTable, "", ""), UInt32, UnicodeString},
		{"<COMPU-METHOD><CATEGORY>LINEAR</CATEGORY><COMPU-INTERNAL-TO-PHYS/></COMPU-METHOD>", UInt32, UInt32},
		{method(tabIntp, scale("0", constNumber("1")), ""), UInt32, UInt32},
		{method(tabIntp, scale("0", constNumber("1"))+scale("", constNumber("2")), ""), UInt32, UInt32},
		{method(tabIntp, scale("0", constNumber("1"))+scale("1"), ""), UInt32, UInt32},
		{method(linear, scale("[0,1]"), ""), UInt32, UInt32},
		{method(linear, scale("", coeffs("0 x")), ""), UInt32, UInt32},
		{method(linear, scale("", coeffs("0 1", "y")), ""), UInt32, UInt32},
		{method(linear, scale("", coeffs("0 NaN")), ""), UInt32, Float64},
		{method(linear, scale("", "<COMPU-RATIONAL-COEFFS><COMPU-NUMERATOR/></COMPU-RATIONAL-COEFFS>"), ""), UInt32, UInt32},
		{method(linear, scale("[a,5]", coeffs("0 1")), ""), UInt32, UInt32},
		{method(linear, scale("[0,b]", coeffs("0 1")), ""), UInt32, UInt32},
		{method(linear, scale("", inverseOf("c"), coeffs("0 1")), ""), UInt32, UInt32},
		{method(linear, scale("", "<COMPU-INVERSE-VALUE/>", coeffs("0 1")), ""), UInt32, UInt32},
		{method(textTable, scale("1", constNumber("x")), ""), UInt32, UInt32},
		{method(textTable, scale("1", constText("x"))+"<COMPU-DEFAULT-VALUE/>", ""), UInt32, UnicodeString},
		{method(textTable, scale("1", constText("x"))+fallback("y", "z"), ""), UInt32, UnicodeString},
		{method(linear, "", scale("", coeffs("0 x"))), UInt32, UInt32},
	} {
		if m, err := newCompuMethod(snippet(t, c.method), c.internal, c.physical); err == nil {
			t.Errorf("%s: accepted as %+v", c.method, m)
		}
	}
}

// What a file writes where a whole number belongs: also a float that is
// one, and a number that is none stays a float, so that a limit like
// 0.5 still divides whole numbers.
func TestReadValue(t *testing.T) {
	for _, c := range []struct {
		text string
		t    DataType
		want Value
	}{
		{"5", UInt32, UInt32Value(5)},
		{"5.0", UInt32, UInt32Value(5)},
		{"1e2", Int32, Int32Value(100)},
		{"0.5", UInt32, Float64Value(0.5)},
		{"-1", UInt32, Float64Value(-1)},
		{" 7 ", Int32, Int32Value(7)},
	} {
		if got, err := readValue(c.text, c.t); err != nil || !equal(got, c.want) || got.Type != c.want.Type {
			t.Errorf("%q as %s: %s %s (%v)", c.text, c.t, got.Type, got, err)
		}
	}
	if v, err := readValue("five", UInt32); err == nil {
		t.Errorf("five is read as %s", v)
	}
	lower, _ := readLimit(snippet(t, "<LOWER-LIMIT>0.5</LOWER-LIMIT>"), UInt32)
	upper, _ := readLimit(snippet(t, `<UPPER-LIMIT INTERVAL-TYPE="OPEN">3</UPPER-LIMIT>`), UInt32)
	for x, want := range map[uint32]bool{0: false, 1: true, 2: true, 3: false} {
		if inInterval(lower, upper, UInt32Value(x), false) != want {
			t.Errorf("%d in [0.5,3) is not %v", x, want)
		}
	}
}

// A constraint: the range of the valid values and ranges that say
// something else.
func TestConstraint(t *testing.T) {
	c, err := newConstraint(snippet(t, `<INTERNAL-CONSTR><LOWER-LIMIT>10</LOWER-LIMIT><UPPER-LIMIT INTERVAL-TYPE="OPEN">200</UPPER-LIMIT><SCALE-CONSTRS>
		<SCALE-CONSTR VALIDITY="NOT-AVAILABLE"><SHORT-LABEL>none</SHORT-LABEL><LOWER-LIMIT>255</LOWER-LIMIT><UPPER-LIMIT>255</UPPER-LIMIT></SCALE-CONSTR>
		<SCALE-CONSTR VALIDITY="NOT-DEFINED"><LOWER-LIMIT>100</LOWER-LIMIT><UPPER-LIMIT>110</UPPER-LIMIT></SCALE-CONSTR>
		<SCALE-CONSTR VALIDITY="VALID"><LOWER-LIMIT>240</LOWER-LIMIT><UPPER-LIMIT>250</UPPER-LIMIT></SCALE-CONSTR>
		</SCALE-CONSTRS></INTERNAL-CONSTR>`), UInt32)
	if err != nil {
		t.Fatal(err)
	}
	for x, want := range map[uint32]string{9: "NOT-VALID", 10: valid, 99: valid, 100: "NOT-DEFINED", 110: "NOT-DEFINED", 199: valid, 200: "NOT-VALID", 245: valid, 255: "NOT-AVAILABLE"} {
		validity, label := c.check(UInt32Value(x))
		if validity != want || (label == "none") != (x == 255) {
			t.Errorf("%d is %s (%s), want %s", x, validity, label, want)
		}
	}
	var none *constraint
	if validity, _ := none.check(UInt32Value(1)); validity != valid {
		t.Error("no constraint does not allow a value")
	}
	if c, err := newConstraint(nil, UInt32); c != nil || err != nil {
		t.Error("no element gives a constraint")
	}
	for _, text := range []string{
		"<PHYS-CONSTR><LOWER-LIMIT>x</LOWER-LIMIT></PHYS-CONSTR>",
		"<PHYS-CONSTR><UPPER-LIMIT>x</UPPER-LIMIT></PHYS-CONSTR>",
		`<PHYS-CONSTR><SCALE-CONSTRS><SCALE-CONSTR VALIDITY="VALID"><LOWER-LIMIT>x</LOWER-LIMIT></SCALE-CONSTR></SCALE-CONSTRS></PHYS-CONSTR>`,
		`<PHYS-CONSTR><SCALE-CONSTRS><SCALE-CONSTR VALIDITY="VALID"><UPPER-LIMIT>x</UPPER-LIMIT></SCALE-CONSTR></SCALE-CONSTRS></PHYS-CONSTR>`,
	} {
		if _, err := newConstraint(snippet(t, text), UInt32); err == nil {
			t.Errorf("%s: accepted", text)
		}
	}
	err = &invalidError{"internal", UInt32Value(255), "NOT-AVAILABLE", "none"}
	if err.Error() != "the internal value 255 is NOT-AVAILABLE (none)" {
		t.Error(err)
	}
}
