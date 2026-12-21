package htmlbag

import (
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/frontend"
	"golang.org/x/text/language"
)

func TestParseTextTransform(t *testing.T) {
	for _, tc := range []struct {
		in          string
		want        string
		unsupported int
		ok          bool
	}{
		{"none", "", 0, true},
		{"uppercase", "uppercase", 0, true},
		{"Capitalize", "capitalize", 0, true},
		{"capitalize full-width", "capitalize", 1, true},
		{"full-size-kana", "", 1, true},
		{"uppercase lowercase", "", 0, false},
		{"shout", "", 0, false},
	} {
		got, unsupported, ok := parseTextTransform(tc.in)
		if got != tc.want || len(unsupported) != tc.unsupported || ok != tc.ok {
			t.Errorf("parseTextTransform(%q) = %q, %v, %v, want %q, %d unsupported, %v", tc.in, got, unsupported, ok, tc.want, tc.unsupported, tc.ok)
		}
	}
}

// shown returns the text textTransformItems shows and the source text it
// keeps for extraction.
func shown(items []any) (shown, source string) {
	var a, b strings.Builder
	for _, itm := range items {
		switch t := itm.(type) {
		case string:
			a.WriteString(t)
			b.WriteString(t)
		case *frontend.Text:
			a.WriteString(t.Items[0].(string))
			b.WriteString(t.Settings[frontend.SettingActualText].(string))
		}
	}
	return a.String(), b.String()
}

// TestTextTransform checks the case transformations of CSS Text 3 §2.1:
// the full, language-sensitive mappings of Unicode, and capitalize with
// words that run on from the text before.
func TestTextTransform(t *testing.T) {
	for _, tc := range []struct {
		tr, lang, before, in, want string
	}{
		{textTransformUppercase, "de", "", "die Straße", "DIE STRASSE"},
		{textTransformUppercase, "tr", "", "istanbul", "İSTANBUL"},
		{textTransformUppercase, "en", "", "istanbul", "ISTANBUL"},
		{textTransformLowercase, "el", "", "ΟΔΟΣ ΜΑΣ", "οδος μας"},
		{textTransformLowercase, "en", "", "LOWERCASE Text", "lowercase text"},
		{textTransformCapitalize, "en", "", "capitalize these words", "Capitalize These Words"},
		{textTransformCapitalize, "en", "", "don't stop, self-evident (quoted) 'yes' iPhone 2nd", "Don't Stop, Self-Evident (Quoted) 'Yes' IPhone 2nd"},
		{textTransformCapitalize, "en", "foo", "bar baz", "bar Baz"},
		{textTransformCapitalize, "en", "foo ", "bar", "Bar"},
		{textTransformCapitalize, "nl", "", "ijsland", "IJsland"},
	} {
		ws := wordState{}
		ws.add(tc.before)
		items := textTransformItems(tc.tr, language.Make(tc.lang), &ws, tc.in)
		got, source := shown(items)
		if got != tc.want {
			t.Errorf("%s %s %q after %q = %q, want %q", tc.tr, tc.lang, tc.in, tc.before, got, tc.want)
		}
		if source != tc.in {
			t.Errorf("%s %q: source %q, want the input", tc.tr, tc.in, source)
		}
		for _, itm := range items {
			if txt, ok := itm.(*frontend.Text); ok && strings.ContainsAny(txt.Items[0].(string), " \t\n") {
				t.Errorf("%s %q: a span holds white space: %q", tc.tr, tc.in, txt.Items[0])
			}
		}
	}
}

// TestTextTransformNone keeps the text as one string.
func TestTextTransformNone(t *testing.T) {
	ws := wordState{}
	items := textTransformItems(textTransformNone, language.English, &ws, "keep it")
	if len(items) != 1 || items[0] != "keep it" {
		t.Errorf("items %v, want the string", items)
	}
	if ws.prev != 't' {
		t.Errorf("the word state did not see the text")
	}
}

// TestTextTransformInHTML is the case of htmlbag#132: the E of the TeX logo
// in capitals, while the text reads TeX. A word runs on across elements, a
// line break and a new block start a word.
func TestTextTransformInHTML(t *testing.T) {
	cb := floatBuilder(t)
	te, err := cb.HTMLToText(`<!DOCTYPE html><html><body>
<p id="a">T<span style="text-transform: uppercase">e</span>X</p>
<p style="text-transform: capitalize"><b>foo</b>bar baz<br>next line</p>
<p style="text-transform: capitalize">new block</p>
</body></html>`)
	if err != nil {
		t.Fatal(err)
	}
	var paragraphs []*frontend.Text
	var find func(te *frontend.Text)
	find = func(te *frontend.Text) {
		for _, itm := range te.Items {
			if c, ok := itm.(*frontend.Text); ok {
				if c.Settings[frontend.SettingBox] == true {
					find(c)
				} else if strings.TrimSpace(extractTextContent(c)) != "" {
					paragraphs = append(paragraphs, c)
				}
			}
		}
	}
	find(te)
	if len(paragraphs) != 3 {
		t.Fatalf("%d paragraphs, want 3", len(paragraphs))
	}
	var shownText func(te *frontend.Text) string
	shownText = func(te *frontend.Text) string {
		var b strings.Builder
		for _, itm := range te.Items {
			switch t := itm.(type) {
			case string:
				b.WriteString(t)
			case *frontend.Text:
				b.WriteString(shownText(t))
			}
		}
		return b.String()
	}
	for i, want := range []struct{ shown, source string }{
		{"TEX", "TeX"},
		{"Foobar BazNext Line", "foobar baznext line"},
		{"New Block", "new block"},
	} {
		p := paragraphs[i]
		if got := strings.TrimSpace(shownText(p)); got != want.shown {
			t.Errorf("paragraph %d shows %q, want %q", i, got, want.shown)
		}
		if got := strings.TrimSpace(extractTextContent(p)); got != want.source {
			t.Errorf("paragraph %d reads %q, want %q", i, got, want.source)
		}
	}
}

// TestTextTransformPDF checks the PDF: the glyphs of the transformed word
// are in a span with the source text as /ActualText, in an untagged and in
// a tagged document, where the span nests in the sequence of the structure
// element and the structure reads the source too.
func TestTextTransformPDF(t *testing.T) {
	const html = `<!DOCTYPE html><html><body><p>T<span style="text-transform: uppercase">e</span>X and <span style="font-variant-caps: small-caps">small</span></p></body></html>`
	pdf := renderHTMLToPDFUncompressed(t, html)
	for _, want := range []string{"/Span <</ActualText (e)>> BDC", "/Span <</ActualText (small)>> BDC"} {
		if !strings.Contains(pdf, want) {
			t.Errorf("%q is missing in the untagged PDF", want)
		}
	}
	for _, format := range []document.Format{document.FormatPDFUA, document.FormatPDFUA2} {
		root, pdf := renderTagged(t, t.TempDir(), html, format)
		if !strings.Contains(pdf, "/Span <</ActualText (e)>> BDC") {
			t.Errorf("%s: the span is missing", format)
		}
		checkMarkedContent(t, pdf)
		var texts []string
		var walk func(se *document.StructureElement)
		walk = func(se *document.StructureElement) {
			if se.ActualText != "" {
				texts = append(texts, se.ActualText)
			}
			for _, c := range se.Children() {
				walk(c)
			}
		}
		walk(root)
		joined := strings.Join(texts, "|")
		if strings.Contains(joined, "TEX") || strings.Contains(joined, "SMALL") {
			t.Errorf("%s: the structure reads the transformed text: %q", format, joined)
		}
	}
}

// renderHTMLToPDFUncompressed is renderHTMLToPDF with the content streams
// left uncompressed.
func renderHTMLToPDFUncompressed(t *testing.T, html string) string {
	t.Helper()
	_, pdf := renderTagged(t, t.TempDir(), html, document.FormatPDF)
	return pdf
}
