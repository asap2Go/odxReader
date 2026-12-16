package odxReader

import "strconv"

// DiagComm is a service (DIAG-SERVICE) or a job (SINGLE-ECU-JOB) as a
// layer sees it. Two layers belong to it: Layer (of the Object) is the
// one that defines it, View the one it is seen from. The view matters:
// a parameter that names its data object by SHORT-NAME gets the object
// of that name the view sees, which may be another one than in the layer
// that defines the service.
type DiagComm struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	Object
	view *Layer
}

// DiagComms returns the services and jobs the layer sees.
func (l *Layer) DiagComms() []*DiagComm {
	objects := l.Objects(DiagComms)
	out := make([]*DiagComm, len(objects))
	for i := range objects {
		out[i] = &DiagComm{Object: objects[i], view: l}
	}
	return out
}

// DiagComm returns the service or job of that SHORT-NAME, nil if the
// layer sees none.
func (l *Layer) DiagComm(shortName string) *DiagComm {
	if o, ok := l.Object(DiagComms, shortName); ok {
		return &DiagComm{Object: o, view: l}
	}
	return nil
}

// View returns the layer the service or job is seen from: the one it was
// asked for by DiagComms or DiagComm.
func (c *DiagComm) View() *Layer { return c.view }

// IsService reports whether the object is a service, with a request and
// responses. A job has program code instead.
func (c *DiagComm) IsService() bool { return c.Element.Name == "DIAG-SERVICE" }

// Semantic returns what the service is for, as the file classifies it
// (the attribute SEMANTIC), for example CURRENTDATA or FAULTREAD.
func (c *DiagComm) Semantic() string { return c.Element.Attr("SEMANTIC") }

// LongName returns the LONG-NAME of the service.
func (c *DiagComm) LongName() string { return c.Element.Value("LONG-NAME") }

// Request returns the request of a service, nil for a job and for a
// service whose link to its request leads nowhere.
func (c *DiagComm) Request() *Message {
	return c.message(c.Element.Child("REQUEST-REF"))
}

// PosResponses returns the positive responses of a service.
func (c *DiagComm) PosResponses() []*Message {
	return c.messages(c.Element.Child("POS-RESPONSE-REFS"))
}

// NegResponses returns the negative responses of a service. The global
// negative responses of the layer are not among them (see
// Layer.Objects with GlobalNegResponses).
func (c *DiagComm) NegResponses() []*Message {
	return c.messages(c.Element.Child("NEG-RESPONSE-REFS"))
}

func (c *DiagComm) messages(refs *Element) []*Message {
	var out []*Message
	if refs != nil {
		for _, ref := range refs.Children {
			if m := c.message(ref); m != nil {
				out = append(out, m)
			}
		}
	}
	return out
}

func (c *DiagComm) message(ref *Element) *Message {
	if ref == nil {
		return nil
	}
	target := c.view.db.Target(ref)
	if target == nil {
		return nil
	}
	return &Message{Element: target, ShortName: target.ShortName(), view: c.view}
}

// Message is a request or a response: a sequence of parameters.
type Message struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	// Element is REQUEST, POS-RESPONSE, NEG-RESPONSE or
	// GLOBAL-NEG-RESPONSE.
	Element   *Element
	ShortName string
	view      *Layer
}

// View returns the layer the message is seen from, the one of its
// service.
func (m *Message) View() *Layer { return m.view }

// Params returns the parameters of the message in the order of the
// file.
func (m *Message) Params() []*Param { return params(m.Element, m.view) }

// params returns the parameters an element holds (a message or a
// structure).
func params(holder *Element, view *Layer) []*Param {
	list := holder.Child("PARAMS").All("PARAM")
	out := make([]*Param, len(list))
	for i, e := range list {
		out[i] = &Param{Element: e, ShortName: e.ShortName(), Type: e.Type(), view: view}
	}
	return out
}

// Param is a parameter of a message or of a structure.
type Param struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	Element   *Element
	ShortName string
	// Type is the kind of the parameter: CODED-CONST, VALUE, PHYS-CONST,
	// RESERVED, MATCHING-REQUEST-PARAM, NRC-CONST, SYSTEM, LENGTH-KEY,
	// DYNAMIC, TABLE-KEY, TABLE-STRUCT or TABLE-ENTRY.
	Type string
	view *Layer
	// plan is what decoding needs of the parameter, worked out once; nil
	// for a parameter that was not made for decoding
	plan *paramPlan
}

// View returns the layer the parameter is seen from, the one of its
// message. It is the layer whose data objects a DOP-SNREF names.
func (p *Param) View() *Layer { return p.view }

// Semantic returns what the parameter is for, as the file classifies
// it (the attribute SEMANTIC), for example SERVICE-ID or DATA.
func (p *Param) Semantic() string { return p.Element.Attr("SEMANTIC") }

// BytePosition returns the byte at which the parameter starts, counted
// from the start of its message or structure. A parameter without one
// follows the parameter before it.
func (p *Param) BytePosition() (position int, given bool) {
	return number(p.Element.Child("BYTE-POSITION"))
}

// BitPosition returns the bit of the first byte at which the parameter
// starts, 0 if the file gives none.
func (p *Param) BitPosition() int {
	position, _ := number(p.Element.Child("BIT-POSITION"))
	return position
}

// DOP returns the data object that says how the parameter is coded and
// converted. A parameter names it by a link or by its SHORT-NAME; a
// name is looked up among the data objects of the layer the parameter
// is seen from. Parameters with a constant code (CODED-CONST,
// NRC-CONST) and reserved bits have no data object.
func (p *Param) DOP() (Object, bool) {
	if ref := p.Element.Child("DOP-REF"); ref != nil {
		target := p.view.db.Target(ref)
		if target == nil {
			return Object{}, false
		}
		return Object{ShortName: target.ShortName(), Element: target, Layer: p.view.db.LayerOf(target)}, true
	}
	if ref := p.Element.Child("DOP-SNREF"); ref != nil {
		return p.view.Object(DOPs, ref.Attr("SHORT-NAME"))
	}
	return Object{}, false
}

// number reads the text of an element as a number that is not negative.
func number(e *Element) (int, bool) {
	if e == nil {
		return 0, false
	}
	n, err := strconv.ParseUint(e.Text, 10, 31)
	return int(n), err == nil
}
