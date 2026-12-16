package odxReader

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// differ returns where two trees differ, "" if they are the same.
func differ(a, b *Element, path string) string {
	path += "/" + a.Name
	switch {
	case a.Name != b.Name:
		return fmt.Sprintf("%s: the name %q and %q", path, a.Name, b.Name)
	case a.Text != b.Text:
		return fmt.Sprintf("%s: the text %q and %q", path, a.Text, b.Text)
	case len(a.Attrs) != len(b.Attrs):
		return fmt.Sprintf("%s: %d and %d attributes", path, len(a.Attrs), len(b.Attrs))
	case len(a.Children) != len(b.Children):
		return fmt.Sprintf("%s: %d and %d children", path, len(a.Children), len(b.Children))
	}
	for i := range a.Attrs {
		if a.Attrs[i] != b.Attrs[i] {
			return fmt.Sprintf("%s: the attribute %q and %q", path, a.Attrs[i], b.Attrs[i])
		}
	}
	for i := range a.Children {
		if a.Children[i].parent != a || b.Children[i].parent != b {
			return path + ": a child that does not know its parent"
		}
		if d := differ(a.Children[i], b.Children[i], path); d != "" {
			return d
		}
	}
	return ""
}

// compareReaders reads a document with the fast reader and with the decoder of
// the standard library. What the fast one reads, the other one reads
// as the same tree.
func compareReaders(t testing.TB, data []byte) (fast bool) {
	t.Helper()
	data, err := toUTF8(data)
	if err != nil {
		return false
	}
	quick, ok := fastParse(data)
	if !ok {
		return false
	}
	slow, err := slowParse(data)
	if err != nil {
		t.Fatalf("the fast reader reads what the decoder refuses (%v):\n%q", err, data)
	}
	if quick.parent != nil {
		t.Fatal("the root has a parent")
	}
	if d := differ(quick, slow, ""); d != "" {
		t.Fatalf("the fast reader and the decoder differ: %s\n%q", d, data)
	}
	return true
}

func TestFastReader(t *testing.T) {
	for _, name := range append(append([]string{decodeFile}, testFiles...), flashFiles...) {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if !compareReaders(t, data) {
			t.Errorf("%s is not read by the fast reader", name)
		}
	}
	// what the fast reader reads
	for _, text := range []string{
		`<A/>`, `<A></A>`, ` <A/> `, `<A b="1" c='2'/>`, `<A>text</A>`, `<A> a <B/> b <C>c</C> d </A>`, `<?xml version="1.0"?><A/>`, `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n<A/>",
		`<?xml version='1.0' encoding='utf-8'?><A/>`, `<!-- c --><A><!-- c --></A><!-- c -->`, `<A>&lt;&gt;&amp;&apos;&quot;&#65;&#x42;&#x20AC;</A>`, `<A b="&lt;&#10;'"/>`, `<A b='"'/>`,
		"<A>line\r\nline\rline</A>", "<A b=\"x\r\ny\"/>", `<A><![CDATA[<raw> & ]]]></A>`, `<A>x<![CDATA[ y ]]>z</A>`, `<A><![CDATA[]]></A>`, "<A><![CDATA[a\r\nb]]></A>",
		`<p:A xmlns:p="urn:x"><p:B p:c="1"/></p:A>`, `<A xmlns="urn:x" xmlns:xsi="` + instanceNamespace + `" xsi:type="T" xsi:schemaLocation="a b"/>`,
		`<A xmlns:i="` + instanceNamespace + `"><B i:type="T"><C xmlns:i="urn:other" i:type="U"/></B><D i:type="V"/></A>`, `<A i:type="T" xmlns:i="` + instanceNamespace + `"/>`,
		`<A xml:lang="en" q:r="1"/>`, `<A-B_C.D x-y_z.w="1"/>`, `<A >` + "\n" + `</A >`, `<A b = "1"/>`[:0] + `<A b="1" />`, "<A\tb=\"1\"\n/>", `<A>` + strings.Repeat("x", 100) + `</A>`,
		`<?xml version="1.0" encoding="ISO-8859-1"?><A/>`, "<?xml version=\"1.0\" encoding=\"iso-8859-1\"?><A b=\"\xe4\x80\x9f\">\xb0C \xff</A>",
		"<?xml version=\"1.0\" encoding=\"Windows-1252\"?><A b=\"\xe4\x80\x9f\">\xb0C \x81\x8d\xff</A>", "<?xml version='1.0' encoding=' latin1 '?><A>\xa0x\x85</A>",
		`<A>&#9;x&#13;</A>`, `<A>&#x2a;&#x2A;</A>`, `<?xml version="1.0" encoding=UTF-8?><A/>`, `<?xml encoding="UTF-8?><A/>`, `<?xml versions="2" version=?><A/>`, `<?xml x="encoding=" ?><A/>`, `<?xml version=1?><A/>`, `<?xml version=1.0?><A/>`, "<A>\u00a0x\u0085</A>", `<A b="  spaced  "> spaced </A>`, strings.Repeat("<A>", 256) + strings.Repeat("</A>", 256),
	} {
		if !compareReaders(t, []byte(text)) {
			t.Errorf("not read by the fast reader: %q", text)
		}
	}
	// what it leaves to the decoder: other shapes, and everything wrong
	for _, text := range []string{
		``, ` `, `text`, `<A>`, `</A>`, `<A></B>`, `<A/><B/>`, `<A/>text`, `text<A/>`, `<A b/>`, `<A b=1/>`, `<A b="1"c="2"/>`, `<A b="<"/>`, `<A b="1"`, `<A`, `<`, `<A/`, `<1A/>`, `<-A/>`, `<A:/>`, `<:A/>`, `<a:b:c/>`,
		`<Ä/>`, `<A ä="1"/>`, `<A>&unknown;</A>`, `<A>&#0;</A>`, `<A>&#xD800;</A>`, `<A>&#1114112;</A>`, `<A>&#x;</A>`, `<A>&#;</A>`, `<A>&amp</A>`, `<A>& </A>`, `<A>&#65</A>`, `<A>]]></A>`,
		`<!DOCTYPE A><A/>`, `<?pi x?><A/>`, `<A><?pi x?></A>`, `<?xml version="1.1"?><A/>`, `<?xml version="1.0" encoding="EBCDIC"?><A/>`, `<?xmlx?><A/>`, `<?xml version="1.0"`, `<A><!-- a -- b --></A>`,
		`<A><!-- open</A>`, `<A><![CDATA[open</A>`, `<A><!ELEMENT></A>`, "<A>\x00</A>", "<A>\x1f</A>", "<A>\xff</A>", "<A>\uffff</A>", "<A>\ufffe</A>", "<A b=\"\x01\"/>", strings.Repeat("<A>", 257) + strings.Repeat("</A>", 257),
		`<A>&#12345678;</A>`, `<A>&#xFFFFFFFFF;</A>`, `<A>&#X41;</A>`, `<A>&#x4G;</A>`, `<A>&#4a;</A>`, `<?xml?><A/>`, `<?xml version="1.0"?><A></A`, `<A></A  x>`, `<A b="1"/x>`, `<A b="1`, `<A b='1"/>`, `<A>&#xFFFE;</A>`,
		"<A>ï¿", `<A></AB>`, `<AB></A>`, `<A b="&unknown;"/>`, `<A b="&#0;"/>`,
	} {
		if compareReaders(t, []byte(text)) {
			t.Errorf("read by the fast reader: %q", text)
		}
		// and the two together read or refuse it as the decoder alone does
		data, _ := toUTF8([]byte(text))
		both, err := parseElements([]byte(text))
		alone, errAlone := slowParse(data)
		if (err == nil) != (errAlone == nil) || (err == nil && differ(both, alone, "") != "") || (err != nil && err.Error() != errAlone.Error()) {
			t.Errorf("%q: %v, and the decoder alone %v", text, err, errAlone)
		}
	}
}

// FuzzFastReader reads any bytes with the fast reader and with the
// decoder of the standard library: what the fast one reads, the decoder
// reads as the same tree.
func FuzzFastReader(f *testing.F) {
	for _, name := range append([]string{decodeFile}, testFiles...) {
		data, err := os.ReadFile(name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	for _, text := range []string{
		`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n<A/>", `<A b="&lt;&#10;'" c='"'> a <B/> b &amp;&#x20AC; <![CDATA[<raw> & ]]]> d </A><!-- c -->`, "<A b=\"x\r\ny\">line\r\nline\rline</A>",
		`<A xmlns:i="` + instanceNamespace + `"><B i:type="T"><C xmlns:i="urn:other" i:type="U"/></B><D i:type="V"/><p:E xml:lang="en" xmlns:p="urn:x" p:q="1"/></A>`,
		"<A> x\u0085 &#9;y&#13;</A>", `<A-B_C.D x-y_z.w="1" ></A-B_C.D >`,
	} {
		f.Add([]byte(text))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		compareReaders(t, data)
	})
}
