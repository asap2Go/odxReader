package odxReader

import (
	"sort"
	"sync"
)

// layerKinds are the kinds of diagnostic layer, by the name of their
// element.
var layerKinds = map[string]bool{"PROTOCOL": true, "FUNCTIONAL-GROUP": true, "BASE-VARIANT": true, "ECU-VARIANT": true, "ECU-SHARED-DATA": true}

// Layer is a diagnostic layer: a protocol, a functional group, a base
// variant, an ECU variant or shared data. A layer holds objects of its
// own and inherits the objects of its parents (see Objects).
type Layer struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	// Kind is the name of the element: PROTOCOL, FUNCTIONAL-GROUP,
	// BASE-VARIANT, ECU-VARIANT or ECU-SHARED-DATA.
	Kind      string
	ShortName string
	LongName  string
	ID        string
	// Element is the layer in the file, with everything it holds.
	Element *Element
	File    *File

	db      *Database
	parents []parent
	imports []*Layer
	visible map[Class][]Object
	byName  map[Class]map[string]int // index into visible
	state   int                      // of the calculation of visible: 0 not started, 1 running, 2 done
	// the parameters of messages and structures as this layer sees them,
	// made ready for decoding, by the element that holds them
	lists sync.Map
}

// parent is a layer another one inherits from, and what is left out.
type parent struct {
	layer *Layer
	ref   *Element // the PARENT-REF
}

// Class is a kind of object that a layer inherits from its parents.
// The objects of a class share their names: a layer sees at most one
// object of a class under a SHORT-NAME.
type Class int

const (
	// DiagComms are the services (DIAG-SERVICE) and jobs
	// (SINGLE-ECU-JOB).
	DiagComms Class = iota
	// DOPs are the data objects of every kind: DATA-OBJECT-PROP,
	// DTC-DOP, STRUCTURE, the fields, MUX, ENV-DATA, ENV-DATA-DESC.
	DOPs
	// Tables are the elements TABLE.
	Tables
	// GlobalNegResponses are the negative responses every service of a
	// layer can get.
	GlobalNegResponses
	// DiagVariables are the elements DIAG-VARIABLE.
	DiagVariables
	// FunctClasses are the elements FUNCT-CLASS.
	FunctClasses
	// VariableGroups are the elements VARIABLE-GROUP.
	VariableGroups
	// AdditionalAudiences are the elements ADDITIONAL-AUDIENCE.
	AdditionalAudiences
	// StateCharts are the elements STATE-CHART.
	StateCharts
	// UnitGroups are the elements UNIT-GROUP.
	UnitGroups
	classCount
)

// classNames names the classes for messages.
var classNames = [classCount]string{"DIAG-COMM", "DOP", "TABLE", "GLOBAL-NEG-RESPONSE", "DIAG-VARIABLE", "FUNCT-CLASS",
	"VARIABLE-GROUP", "ADDITIONAL-AUDIENCE", "STATE-CHART", "UNIT-GROUP"}

func (c Class) String() string {
	if c < 0 || c >= classCount {
		return "unknown class"
	}
	return classNames[c]
}

// place says where a layer keeps its own objects of a class: the path
// of elements from the layer down to the list, and for classes whose
// list holds elements of several kinds (and links) nothing more, since
// every element of the list with a SHORT-NAME is an object.
var places = [classCount][][]string{
	DiagComms: {{"DIAG-COMMS"}},
	DOPs: {
		{"DIAG-DATA-DICTIONARY-SPEC", "DTC-DOPS"}, {"DIAG-DATA-DICTIONARY-SPEC", "ENV-DATA-DESCS"},
		{"DIAG-DATA-DICTIONARY-SPEC", "DATA-OBJECT-PROPS"}, {"DIAG-DATA-DICTIONARY-SPEC", "STRUCTURES"},
		{"DIAG-DATA-DICTIONARY-SPEC", "STATIC-FIELDS"}, {"DIAG-DATA-DICTIONARY-SPEC", "DYNAMIC-LENGTH-FIELDS"},
		{"DIAG-DATA-DICTIONARY-SPEC", "DYNAMIC-ENDMARKER-FIELDS"}, {"DIAG-DATA-DICTIONARY-SPEC", "END-OF-PDU-FIELDS"},
		{"DIAG-DATA-DICTIONARY-SPEC", "MUXS"}, {"DIAG-DATA-DICTIONARY-SPEC", "ENV-DATAS"},
	},
	Tables:              {{"DIAG-DATA-DICTIONARY-SPEC", "TABLES"}},
	GlobalNegResponses:  {{"GLOBAL-NEG-RESPONSES"}},
	DiagVariables:       {{"DIAG-VARIABLES"}},
	FunctClasses:        {{"FUNCT-CLASSS"}},
	VariableGroups:      {{"VARIABLE-GROUPS"}},
	AdditionalAudiences: {{"ADDITIONAL-AUDIENCES"}},
	StateCharts:         {{"STATE-CHARTS"}},
	UnitGroups:          {{"DIAG-DATA-DICTIONARY-SPEC", "UNIT-SPEC", "UNIT-GROUPS"}},
}

// notInherited names the lists of a PARENT-REF that leave objects of a
// class out. The other classes cannot be left out.
var notInherited = map[Class]string{
	DiagComms:          "NOT-INHERITED-DIAG-COMMS",
	DOPs:               "NOT-INHERITED-DOPS",
	Tables:             "NOT-INHERITED-TABLES",
	GlobalNegResponses: "NOT-INHERITED-GLOBAL-NEG-RESPONSES",
	DiagVariables:      "NOT-INHERITED-VARIABLES",
}

// Object is an object as a layer sees it: defined in the layer itself or
// inherited.
type Object struct {
	ShortName string
	// Element is the object in its file.
	Element *Element
	// Layer is the layer that defines the object.
	Layer *Layer
}

// level says how special the objects of a parent are for a layer that
// inherits them: a smaller number wins. Shared data comes right after
// the layer itself, then the layers from the special to the general.
var level = map[string]int{"ECU-SHARED-DATA": 0, "ECU-VARIANT": 1, "BASE-VARIANT": 2, "FUNCTIONAL-GROUP": 3, "PROTOCOL": 4}

// mayInherit says from which kinds of layer a kind may inherit.
var mayInherit = map[string]map[string]bool{
	"PROTOCOL":         {"ECU-SHARED-DATA": true},
	"FUNCTIONAL-GROUP": {"ECU-SHARED-DATA": true, "PROTOCOL": true},
	"BASE-VARIANT":     {"ECU-SHARED-DATA": true, "PROTOCOL": true, "FUNCTIONAL-GROUP": true},
	"ECU-VARIANT":      {"ECU-SHARED-DATA": true, "BASE-VARIANT": true},
	"ECU-SHARED-DATA":  {},
}

// connect resolves the parents and imports of a layer.
func (l *Layer) connect() {
	for _, ref := range l.Element.Child("PARENT-REFS").All("PARENT-REF") {
		p := l.db.byElement[l.db.Target(ref)]
		switch {
		case p == nil:
			// a link that leads nowhere is noted by the check of all links
			if l.db.Target(ref) != nil {
				l.db.warn(ref, "%s %s: a PARENT-REF leads to %s, which is no diagnostic layer", l.Kind, l.ShortName, l.db.Target(ref).Name)
			}
			continue
		case !mayInherit[l.Kind][p.Kind]:
			l.db.warn(ref, "%s %s inherits from %s %s, which is not allowed for these kinds of layer; it is read as written", l.Kind, l.ShortName, p.Kind, p.ShortName)
		}
		l.parents = append(l.parents, parent{p, ref})
	}
	// the parents in the order of their level, so that the objects of a
	// layer come in a fixed order
	sort.SliceStable(l.parents, func(i, j int) bool { return level[l.parents[i].layer.Kind] < level[l.parents[j].layer.Kind] })
	for _, ref := range l.Element.Child("IMPORT-REFS").All("IMPORT-REF") {
		target := l.db.Target(ref)
		switch p := l.db.byElement[target]; {
		case p != nil && p.Kind == "ECU-SHARED-DATA":
			l.imports = append(l.imports, p)
		case target != nil:
			l.db.warn(ref, "%s %s: an IMPORT-REF leads to %s %s; only shared data can be imported", l.Kind, l.ShortName, target.Name, target.ShortName())
		}
	}
}

// Parents returns the layers this one inherits from directly, the most
// special first.
func (l *Layer) Parents() []*Layer {
	out := make([]*Layer, len(l.parents))
	for i := range l.parents {
		out[i] = l.parents[i].layer
	}
	return out
}

// Imports returns the shared data whose objects the layer may link to
// (IMPORT-REF). Importing alone makes none of them an object of the
// layer.
func (l *Layer) Imports() []*Layer { return append([]*Layer(nil), l.imports...) }

// Objects returns the objects of a class that the layer sees: its own
// and those it inherits, each SHORT-NAME once. An object of the layer
// itself replaces an inherited one of the same name, an object of a more
// special parent one of a more general parent, and a PARENT-REF can
// leave objects out (NOT-INHERITED). The own objects come first, in
// the order of the file.
func (l *Layer) Objects(c Class) []Object {
	if c < 0 || c >= classCount {
		return nil
	}
	return l.visible[c]
}

// Object returns the object of a class that the layer sees under a
// SHORT-NAME.
func (l *Layer) Object(c Class, shortName string) (Object, bool) {
	if c < 0 || c >= classCount {
		return Object{}, false
	}
	i, ok := l.byName[c][shortName]
	if !ok {
		return Object{}, false
	}
	return l.visible[c][i], true
}

// owned is an object the layer defines, with the element of the layer
// that brings it in: the object itself or a link to it.
type owned struct {
	Object
	at *Element
}

// own returns the objects of a class that the layer defines. A link in
// the list of services or variables (DIAG-COMM-REF, DIAG-VARIABLE-REF)
// brings the object it leads to into the layer as if it were defined
// there.
func (l *Layer) own(c Class) []owned {
	var out []owned
	for _, steps := range places[c] {
		list := l.Element
		for _, step := range steps {
			list = list.Child(step)
		}
		if list == nil {
			continue
		}
		for _, e := range list.Children {
			o := Object{Element: e, Layer: l}
			if IsRef(e) {
				target := l.db.Target(e)
				if target == nil {
					continue // noted by the check of all links
				}
				o.Element = target
				if from := l.db.LayerOf(target); from != nil {
					o.Layer = from
				}
			}
			if o.ShortName = o.Element.ShortName(); o.ShortName != "" {
				out = append(out, owned{o, e})
			}
		}
	}
	return out
}

// resolve works out what the layer sees of every class. The parents are
// resolved first; a layer that inherits from itself keeps what it has
// when the circle closes.
func (l *Layer) resolve() {
	switch l.state {
	case 1:
		l.db.warn(l.Element, "%s %s inherits from itself through its parents", l.Kind, l.ShortName)
		return
	case 2:
		return
	}
	l.state = 1
	for _, p := range l.parents {
		p.layer.resolve()
	}
	l.byName = map[Class]map[string]int{}
	for c := Class(0); c < classCount; c++ {
		names := map[string]int{}
		var seen []Object
		for _, o := range l.own(c) {
			if at, twice := names[o.ShortName]; twice {
				if seen[at].Element != o.Element {
					l.db.warn(o.at, "%s %s defines the %s %s more than once; the first one is used", l.Kind, l.ShortName, c, o.ShortName)
				}
				continue
			}
			names[o.ShortName] = len(seen)
			seen = append(seen, o.Object)
		}
		// one level of parents after the other: the objects of a level
		// do not replace those of a more special one
		for from := 0; from < len(l.parents); {
			to := from
			for to < len(l.parents) && level[l.parents[to].layer.Kind] == level[l.parents[from].layer.Kind] {
				to++
			}
			added := map[string]int{}
			for _, p := range l.parents[from:to] {
				left := map[string]bool{}
				if list := p.ref.Child(notInherited[c]); list != nil {
					for _, entry := range list.Children {
						for _, ref := range entry.Children {
							left[ref.Attr("SHORT-NAME")] = true
						}
					}
				}
				for _, o := range p.layer.visible[c] {
					if left[o.ShortName] {
						continue
					}
					if _, has := names[o.ShortName]; has {
						if at, same := added[o.ShortName]; same && seen[at].Element != o.Element {
							// the same object on two ways is one object; two objects are not allowed
							l.db.warn(p.ref, "%s %s inherits two objects %s of the class %s from layers of the same level (%s and %s); the first one is used",
								l.Kind, l.ShortName, o.ShortName, c, seen[at].Layer.ShortName, o.Layer.ShortName)
						}
						continue
					}
					names[o.ShortName], added[o.ShortName] = len(seen), len(seen)
					seen = append(seen, o)
				}
			}
			from = to
		}
		l.visible[c], l.byName[c] = seen, names
	}
	l.state = 2
}
