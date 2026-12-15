package odxReader

import (
	"errors"
	"fmt"
	"math"
)

// compuMethod is a COMPU-METHOD made ready for use: it turns an
// internal value into the physical one and back.
type compuMethod struct {
	category           string
	internal, physical DataType
	// COMPU-INTERNAL-TO-PHYS and COMPU-PHYS-TO-INTERNAL. With one of them
	// the other direction is its inverse, where it has one.
	toPhys, toIntern *compuTable
	// integral: neither type is a float, so the calculation is one in
	// whole numbers
	integral bool
}

// compuTable is one direction of a COMPU-METHOD as the file writes it.
type compuTable struct {
	in, out  DataType // of what goes in (the limits) and what comes out (COMPU-CONST)
	scales   []compuScale
	fallback Value // COMPU-DEFAULT-VALUE
	// fallbackInverse is the COMPU-INVERSE-VALUE of the default value
	fallbackInverse Value
	code            bool // PROG-CODE: a program does the conversion
}

// compuScale is a COMPU-SCALE: an interval and what holds inside it.
type compuScale struct {
	label        string // SHORT-LABEL
	lower, upper compuLimit
	inverse      Value // COMPU-INVERSE-VALUE
	constant     Value // COMPU-CONST
	// COMPU-RATIONAL-COEFFS: the coefficients of the powers of x, x^0 first
	rational bool
	num, den []float64
	// whole: all coefficients are whole numbers, as numI and denI
	whole      bool
	numI, denI []int64
}

// compuLimit is one end of an interval.
type compuLimit struct {
	given    bool
	infinite bool // the interval has no end here
	open     bool // the limit itself is outside
	value    Value
}

// The categories of COMPU-METHOD.
const (
	identical    = "IDENTICAL"
	linear       = "LINEAR"
	scaleLinear  = "SCALE-LINEAR"
	textTable    = "TEXTTABLE"
	tabIntp      = "TAB-INTP"
	ratFunc      = "RAT-FUNC"
	scaleRatFunc = "SCALE-RAT-FUNC"
	compuCode    = "COMPUCODE"
)

// errCode is the answer of a conversion that a program does.
var errCode = errors.New("the conversion is program code (COMPUCODE), which is not run")

// newCompuMethod reads a COMPU-METHOD for a pair of types. No
// COMPU-METHOD at all is read as IDENTICAL.
func newCompuMethod(e *Element, internal, physical DataType) (*compuMethod, error) {
	c := &compuMethod{category: e.Value("CATEGORY"), internal: internalType(internal), physical: internalType(physical)}
	if e == nil || c.category == "" {
		c.category = identical
	}
	c.integral = !c.internal.isFloat() && !c.physical.isFloat()
	numbers := true // the category calculates
	switch c.category {
	case identical:
		return c, nil
	case textTable, compuCode:
		numbers = false
	case linear, scaleLinear, tabIntp, ratFunc, scaleRatFunc:
		if !c.internal.isNumber() || !c.physical.isNumber() {
			return nil, fmt.Errorf("%s between %s and %s; it takes numbers", c.category, c.internal, c.physical)
		}
	default:
		return nil, fmt.Errorf("the category %q of COMPU-METHOD is not known", c.category)
	}
	var err error
	if t := e.Child("COMPU-INTERNAL-TO-PHYS"); t != nil {
		if c.toPhys, err = c.table(t, c.internal, c.physical, numbers); err != nil {
			return nil, fmt.Errorf("COMPU-INTERNAL-TO-PHYS: %v", err)
		}
	}
	if t := e.Child("COMPU-PHYS-TO-INTERNAL"); t != nil {
		if c.toIntern, err = c.table(t, c.physical, c.internal, numbers); err != nil {
			return nil, fmt.Errorf("COMPU-PHYS-TO-INTERNAL: %v", err)
		}
	}
	if c.toPhys == nil && c.toIntern == nil {
		return nil, fmt.Errorf("%s without COMPU-INTERNAL-TO-PHYS and COMPU-PHYS-TO-INTERNAL", c.category)
	}
	return c, nil
}

// table reads one direction.
func (c *compuMethod) table(e *Element, in, out DataType, numbers bool) (*compuTable, error) {
	t := &compuTable{in: in, out: out, code: e.Child("PROG-CODE") != nil}
	if c.category == compuCode {
		t.code = true
		return t, nil
	}
	list := e.Child("COMPU-SCALES").All("COMPU-SCALE")
	t.scales = make([]compuScale, len(list))
	for i, s := range list {
		if err := t.scales[i].read(s, in, out); err != nil {
			return nil, fmt.Errorf("COMPU-SCALE %d: %v", i+1, err)
		}
		if numbers && c.category != tabIntp && !t.scales[i].rational && t.scales[i].constant.IsZero() {
			return nil, fmt.Errorf("COMPU-SCALE %d has neither coefficients nor a constant", i+1)
		}
		if c.category == tabIntp && (!t.scales[i].lower.value.Type.isNumber() || !t.scales[i].constant.Type.isNumber()) {
			return nil, fmt.Errorf("COMPU-SCALE %d of a TAB-INTP lacks LOWER-LIMIT or COMPU-CONST", i+1)
		}
	}
	if len(t.scales) == 0 || (c.category == tabIntp && len(t.scales) < 2) {
		return nil, fmt.Errorf("%s with %d COMPU-SCALEs", c.category, len(t.scales))
	}
	if d := e.Child("COMPU-DEFAULT-VALUE"); d != nil {
		var err error
		if t.fallback, err = readConst(d, out); err != nil {
			return nil, fmt.Errorf("COMPU-DEFAULT-VALUE: %v", err)
		}
		if inv := d.Child("COMPU-INVERSE-VALUE"); inv != nil {
			if t.fallbackInverse, err = readConst(inv, in); err != nil {
				return nil, fmt.Errorf("COMPU-INVERSE-VALUE of COMPU-DEFAULT-VALUE: %v", err)
			}
		}
	}
	return t, nil
}

// read reads a COMPU-SCALE.
func (s *compuScale) read(e *Element, in, out DataType) (err error) {
	s.label = e.Value("SHORT-LABEL")
	if s.lower, err = readLimit(e.Child("LOWER-LIMIT"), in); err != nil {
		return fmt.Errorf("LOWER-LIMIT: %v", err)
	}
	if s.upper, err = readLimit(e.Child("UPPER-LIMIT"), in); err != nil {
		return fmt.Errorf("UPPER-LIMIT: %v", err)
	}
	if inv := e.Child("COMPU-INVERSE-VALUE"); inv != nil {
		if s.inverse, err = readConst(inv, in); err != nil {
			return fmt.Errorf("COMPU-INVERSE-VALUE: %v", err)
		}
	}
	if k := e.Child("COMPU-CONST"); k != nil {
		if s.constant, err = readConst(k, out); err != nil {
			return fmt.Errorf("COMPU-CONST: %v", err)
		}
	}
	if r := e.Child("COMPU-RATIONAL-COEFFS"); r != nil {
		s.rational, s.whole = true, true
		if s.num, s.numI, err = readCoeffs(r.Child("COMPU-NUMERATOR"), &s.whole); err != nil {
			return fmt.Errorf("COMPU-NUMERATOR: %v", err)
		}
		if s.den, s.denI, err = readCoeffs(r.Child("COMPU-DENOMINATOR"), &s.whole); err != nil {
			return fmt.Errorf("COMPU-DENOMINATOR: %v", err)
		}
		if len(s.num) == 0 {
			return errors.New("COMPU-NUMERATOR has no value")
		}
	}
	return nil
}

// readCoeffs reads the coefficients of a polynomial. whole stays true
// while all of them are whole numbers.
func readCoeffs(e *Element, whole *bool) ([]float64, []int64, error) {
	list := e.All("V")
	f, n := make([]float64, len(list)), make([]int64, len(list))
	for i, v := range list {
		x, err := parseFloat(v.Text)
		if err != nil || math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, nil, fmt.Errorf("%q is no number", v.Text)
		}
		f[i] = x
		if x != math.Trunc(x) || math.Abs(x) > 1<<53 {
			*whole = false
		} else {
			n[i] = int64(x)
		}
	}
	return f, n, nil
}

// readLimit reads LOWER-LIMIT or UPPER-LIMIT.
func readLimit(e *Element, t DataType) (compuLimit, error) {
	if e == nil {
		return compuLimit{}, nil
	}
	l := compuLimit{given: true}
	switch e.Attr("INTERVAL-TYPE") {
	case "INFINITE":
		l.infinite = true
		return l, nil
	case "OPEN":
		l.open = true
	}
	var err error
	l.value, err = readValue(e.Text, t)
	return l, err
}

// readConst reads an element that holds its value in V or in VT.
func readConst(e *Element, t DataType) (Value, error) {
	holder := e.Child("V")
	if vt := e.Child("VT"); vt != nil && (holder == nil || !t.isNumber()) {
		holder = vt
	}
	if holder == nil {
		return Value{}, errors.New("neither V nor VT")
	}
	return readValue(holder.Text, t)
}

// readValue reads a value of a type from a file. A whole number may be
// written as a float there, and a number that is no whole one stays a
// float.
func readValue(text string, t DataType) (Value, error) {
	v, err := parseValue(text, t)
	if err != nil && t.isInt() {
		if f, ferr := parseFloat(text); ferr == nil {
			if v, cerr := convert(Value{Type: Float64, Float: f}, t); cerr == nil && float64(v.Int) == f {
				return v, nil
			}
			return Value{Type: Float64, Float: f}, nil
		}
	}
	return v, err
}

// holds reports whether a value is in the interval of the scale.
func (s *compuScale) holds(x Value, alone bool) bool { return inInterval(s.lower, s.upper, x, alone) }

// inInterval reports whether a value is between two limits. alone says
// what an interval without upper limit stands for: the one value of its
// lower limit, or everything from there on.
func inInterval(lower, upper compuLimit, x Value, alone bool) bool {
	atLower := false
	switch {
	case !lower.given:
		if alone {
			return false
		}
	case !lower.infinite:
		order, ordered, ok := compare(x, lower.value)
		switch {
		case !ok || order < 0 || (order == 0 && lower.open):
			return false
		case !ordered:
			return order == 0 // a text is its limit or it is not
		}
		atLower = order == 0
	}
	switch {
	case !upper.given:
		return !alone || atLower || lower.infinite
	case !upper.infinite:
		order, _, ok := compare(x, upper.value)
		if !ok || order > 0 || (order == 0 && upper.open) {
			return false
		}
	}
	return true
}

// alone reports whether a scale without UPPER-LIMIT is one value in a
// category.
func alone(category string) bool { return category != linear && category != ratFunc }

// toPhysical converts an internal value.
func (c *compuMethod) toPhysical(v Value) (Value, error) {
	switch {
	case c.category == identical:
		return convert(v, c.physical)
	case c.toPhys != nil:
		return c.toPhys.apply(c, v)
	}
	return c.toIntern.invert(c, v)
}

// toInternal converts a physical value.
func (c *compuMethod) toInternal(v Value) (Value, error) {
	switch {
	case c.category == identical:
		return convert(v, c.internal)
	case c.toIntern != nil:
		return c.toIntern.apply(c, v)
	}
	return c.toPhys.invert(c, v)
}

// apply converts in the direction the file writes.
func (t *compuTable) apply(c *compuMethod, x Value) (Value, error) {
	if t.code {
		return Value{}, errCode
	}
	x, err := convert(x, t.in)
	if err != nil {
		return Value{}, err
	}
	if c.category == tabIntp {
		return t.interpolate(x, false)
	}
	for i := range t.scales {
		s := &t.scales[i]
		if !s.holds(x, alone(c.category)) {
			continue
		}
		if s.rational && c.category != textTable {
			return s.calculate(x, t.out, c.integral)
		}
		if s.constant.IsZero() {
			return Value{}, fmt.Errorf("COMPU-SCALE %d has no COMPU-CONST", i+1)
		}
		return s.constant, nil
	}
	if !t.fallback.IsZero() {
		return t.fallback, nil
	}
	return Value{}, fmt.Errorf("no COMPU-SCALE holds the value %s", x)
}

// polyInt works out a polynomial in whole numbers. ok is false when the
// numbers get too large for it.
func polyInt(coeffs []int64, x int64) (sum int64, ok bool) {
	for i := len(coeffs) - 1; i >= 0; i-- { // Horner's scheme
		fits, product := mul64(sum, x)
		if !fits {
			return 0, false
		}
		sum = product + coeffs[i]
		if (coeffs[i] > 0 && sum < product) || (coeffs[i] < 0 && sum > product) {
			return 0, false
		}
	}
	return sum, true
}

// mul64 multiplies; fits is false when the product is no int64.
func mul64(a, b int64) (fits bool, product int64) {
	if a == 0 || b == 0 {
		return true, 0
	}
	product = a * b
	if product/b != a || (a == -1 && b == math.MinInt64) || (b == -1 && a == math.MinInt64) {
		return false, 0
	}
	return true, product
}

func polyFloat(coeffs []float64, x float64) float64 {
	sum := 0.0
	for i := len(coeffs) - 1; i >= 0; i-- {
		sum = sum*x + coeffs[i]
	}
	return sum
}

// calculate works out the quotient of the two polynomials of a scale.
// A calculation between whole-number types is one in whole numbers: its
// division drops the fraction. Any other one is in floats, and a result
// that has to be a whole number is rounded to the nearest one.
func (s *compuScale) calculate(x Value, out DataType, integral bool) (Value, error) {
	if integral && s.whole && x.Type.isInt() {
		num, ok := polyInt(s.numI, x.Int)
		den, ok2 := int64(1), true
		if len(s.denI) > 0 {
			den, ok2 = polyInt(s.denI, x.Int)
		}
		switch {
		case !ok || !ok2:
			return Value{}, fmt.Errorf("the calculation for %s leaves the range of whole numbers", x)
		case den == 0:
			return Value{}, fmt.Errorf("the calculation for %s divides by 0", x)
		case num == math.MinInt64 && den == -1:
			return Value{}, fmt.Errorf("the calculation for %s leaves the range of whole numbers", x)
		}
		if !fits(num/den, out) {
			return Value{}, fmt.Errorf("the result %d for %s is out of the range of %s", num/den, x, out)
		}
		return Value{Type: out, Int: num / den}, nil
	}
	f, _ := x.Number()
	num, den := polyFloat(s.num, f), 1.0
	if len(s.den) > 0 {
		den = polyFloat(s.den, f)
	}
	if den == 0 {
		return Value{}, fmt.Errorf("the calculation for %s divides by 0", x)
	}
	return floatResult(num/den, out, x)
}

// floatResult turns the result of a calculation in floats into a value.
func floatResult(r float64, out DataType, x Value) (Value, error) {
	if math.IsNaN(r) || math.IsInf(r, 0) {
		return Value{}, fmt.Errorf("the calculation for %s has no finite result", x)
	}
	v, err := convert(Value{Type: Float64, Float: r}, out)
	if err != nil {
		return Value{}, fmt.Errorf("the result for %s: %v", x, err)
	}
	return v, nil
}

// invert converts against the direction the file writes.
func (t *compuTable) invert(c *compuMethod, y Value) (Value, error) {
	switch {
	case t.code:
		return Value{}, errCode
	case c.category == ratFunc || c.category == scaleRatFunc:
		return Value{}, fmt.Errorf("%s has no inverse, and the file gives only one direction", c.category)
	}
	y, err := convert(y, t.out)
	if err != nil {
		return Value{}, err
	}
	if c.category == tabIntp {
		return t.interpolate(y, true)
	}
	for i := range t.scales {
		s := &t.scales[i]
		if !s.rational || c.category == textTable {
			if !equal(y, s.constant) {
				continue
			}
			switch {
			case !s.inverse.IsZero():
				return s.inverse, nil
			case s.lower.given && !s.lower.infinite && !s.lower.open:
				return s.lower.value, nil
			}
			continue
		}
		if x, ok := s.solve(y, t.in, c.integral); ok && (!s.inverse.IsZero() && equal(x, s.inverse) || s.holds(x, alone(c.category))) {
			return x, nil
		}
	}
	if !t.fallbackInverse.IsZero() && equal(y, t.fallback) {
		return t.fallbackInverse, nil
	}
	return Value{}, fmt.Errorf("no COMPU-SCALE leads to the value %s", y)
}

// solve finds the x of a linear scale for a y: y = (n0 + n1*x) / d. A
// scale that is constant (n1 = 0) has an x only where the file names
// one. An x that has to be a whole number is the nearest one.
func (s *compuScale) solve(y Value, in DataType, integral bool) (Value, bool) {
	if len(s.num) > 2 || len(s.den) > 1 {
		return Value{}, false // no line
	}
	if integral && s.whole && y.Type.isInt() {
		n0, n1, d := s.numI[0], int64(0), int64(1)
		if len(s.numI) > 1 {
			n1 = s.numI[1]
		}
		if len(s.denI) > 0 {
			d = s.denI[0]
		}
		if d == 0 {
			return Value{}, false
		}
		if n1 == 0 {
			return s.inverse, !s.inverse.IsZero() && n0/d == y.Int
		}
		ok, yd := mul64(y.Int, d)
		if !ok || (n0 < 0 && yd > math.MaxInt64+n0) || (n0 > 0 && yd < math.MinInt64+n0) {
			return Value{}, false
		}
		// the nearest whole number to (yd-n0)/n1; exact wherever the
		// division of the way there dropped nothing
		x := int64(math.Round(float64(yd-n0) / float64(n1)))
		if (yd-n0)%n1 == 0 {
			x = (yd - n0) / n1
		}
		return Value{Type: in, Int: x}, fits(x, in)
	}
	f, _ := y.Number()
	n0, n1, d := s.num[0], 0.0, 1.0
	if len(s.num) > 1 {
		n1 = s.num[1]
	}
	if len(s.den) > 0 {
		d = s.den[0]
	}
	if d == 0 {
		return Value{}, false
	}
	if n1 == 0 {
		return s.inverse, !s.inverse.IsZero() && n0/d == f
	}
	x, err := convert(Value{Type: Float64, Float: (f*d - n0) / n1}, in)
	return x, err == nil && !math.IsNaN(x.Float) && !math.IsInf(x.Float, 0)
}

// interpolate reads a TAB-INTP: the points of its scales and straight
// lines between neighbours. The first pair of neighbours that has the
// value between them decides. back reads it from the results to the
// inputs.
func (t *compuTable) interpolate(x Value, back bool) (Value, error) {
	f, _ := x.Number()
	result := t.out
	if back {
		result = t.in
	}
	for i := 0; i+1 < len(t.scales); i++ {
		x0, _ := t.scales[i].lower.value.Number()
		x1, _ := t.scales[i+1].lower.value.Number()
		y0, _ := t.scales[i].constant.Number()
		y1, _ := t.scales[i+1].constant.Number()
		if back {
			x0, x1, y0, y1 = y0, y1, x0, x1
		}
		if (f < x0 && f < x1) || (f > x0 && f > x1) || math.IsNaN(f) {
			continue
		}
		if x0 == x1 {
			return floatResult(y0, result, x)
		}
		return floatResult(y0+(f-x0)*(y1-y0)/(x1-x0), result, x)
	}
	return Value{}, fmt.Errorf("the value %s is outside the points of the TAB-INTP", x)
}

// texts returns the texts a conversion to text knows, in the order of
// the file and each one once.
func (c *compuMethod) texts() []string {
	var out []string
	seen := map[string]bool{}
	add := func(v Value) {
		if v.Type.isText() && !seen[v.Text] {
			seen[v.Text] = true
			out = append(out, v.Text)
		}
	}
	if c.toPhys != nil && c.physical.isText() {
		for i := range c.toPhys.scales {
			add(c.toPhys.scales[i].constant)
		}
	} else if c.toIntern != nil && c.physical.isText() {
		for i := range c.toIntern.scales {
			add(c.toIntern.scales[i].lower.value)
		}
	}
	return out
}
