package htmlbag

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/frontend"
)

// structureOutline renders html as PDF/UA and returns the structure tree, an
// element with its text per line, and the number of pages.
func structureOutline(t *testing.T, css, html string) (string, int) {
	t.Helper()
	fe, err := frontend.NewForWriter(&bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	fe.Doc.Format = document.FormatPDFUA
	if err := LoadIncludedFonts(fe); err != nil {
		t.Fatal(err)
	}
	cb, err := New(fe, NewCSSParserWithDefaults())
	if err != nil {
		t.Fatal(err)
	}
	if err := cb.AddCSS(css); err != nil {
		t.Fatal(err)
	}
	te, err := cb.HTMLToText(html)
	if err != nil {
		t.Fatal(err)
	}
	if err := cb.OutputPagesFromText(te); err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	var walk func(se *document.StructureElement, depth int)
	walk = func(se *document.StructureElement, depth int) {
		fmt.Fprintf(&sb, "%s%s %q %q\n", strings.Repeat(" ", depth), se.Role, se.ActualText, se.Alt)
		for _, c := range se.Children() {
			if c.Parent != se {
				t.Errorf("%s %q has another parent", c.Role, c.ActualText)
			}
			walk(c, depth+1)
		}
	}
	walk(cb.structureRoot, 0)
	return sb.String(), len(fe.Doc.Pages)
}

// Content that is set again because the next page has another width keeps its
// structure elements: the tree is the same as on pages of one width. It used
// to have a second element for everything set again, the first one without
// content but with its text.
func TestReflowKeepsStructure(t *testing.T) {
	dir := figureImages(t)
	repeat := func(n int, f string) string {
		var sb strings.Builder
		for i := 1; i <= n; i++ {
			sb.WriteString(strings.ReplaceAll(strings.ReplaceAll(f, "#", fmt.Sprint(i)), "DIR", dir))
		}
		return sb.String()
	}
	const words = "lorem ipsum dolor sit amet consetetur sadipscing elitr sed diam nonumy eirmod tempor"
	const box = `style="background-color: #eee"`
	for _, c := range []struct{ name, html string }{
		{"paragraphs", repeat(30, `<p>P# `+words+`</p>`)},
		{"containers", repeat(12, `<div id="d#"><h2>H#</h2><ul><li>a `+words+`</li><li><p>b</p><p>c</p></li></ul></div>`)},
		{"groupings", repeat(14, `<blockquote>Q# `+words+`</blockquote><pre><code>code #</code></pre>`)},
		{"images", repeat(20, `<p>P# <img src="DIR/photo.png" alt="photo #"> `+words+`</p><figure><img src="DIR/box.svg" alt="box #"><figcaption>F#</figcaption></figure>`)},
		{"right-to-left text with images", repeat(30, `<p dir="rtl">שלום # <img src="DIR/photo.png" alt="photo #"> עולם</p>`)},
		{"footnotes", repeat(30, `<p>P#<span class="footnote">Note #</span> `+words+`</p>`)},
		{"floats", repeat(10, `<div><img src="DIR/photo.png" alt="photo #" style="float: left; width: 60pt; height: 60pt"><p>A# `+words+`</p><p>B# `+words+`</p><p>C# `+words+`</p></div>`)},
		{"table", `<table id="t"><caption>CAP</caption><thead><tr><th>HEAD</th></tr></thead>` + repeat(60, `<tr><td>R# <img src="DIR/photo.png" alt="photo #"></td></tr>`) + `</table>`},
		{"table in a box", `<table ` + box + `><thead><tr><th>HEAD</th></tr></thead>` + repeat(60, `<tr><td>R#</td><td><ul><li>x</li></ul></td></tr>`) + `</table>`},
		{"after a table", repeat(12, `<p>P# `+words+`</p><table><tr><td>A#</td></tr><tr><td>B#</td></tr></table>`)},
	} {
		t.Run(c.name, func(t *testing.T) {
			const page = `@page { size: 300pt 400pt; margin: 20pt } `
			want, _ := structureOutline(t, page, c.html)
			got, pages := structureOutline(t, page+`@page :first { margin-right: 80pt } @page :left { margin-left: 50pt }`, c.html)
			if pages < 2 {
				t.Fatal("want more than one page")
			}
			if got != want {
				g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
				for i := range min(len(g), len(w)) {
					if g[i] != w[i] {
						t.Errorf("line %d: %s, want %s", i+1, g[i], w[i])
						break
					}
				}
				t.Errorf("%d elements, want %d", len(g)-1, len(w)-1)
			}
		})
	}
}
