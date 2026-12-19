package htmlbag

import (
	"strings"
	"testing"
)

// A footnote in a table is set wherever the table is. Inside a block that fit
// on the page, only its mark was.
func TestNestedTableFootnote(t *testing.T) {
	const table = `<table><tr><td>L01<span class="footnote">NOTE</span></td></tr></table>`
	for _, c := range []struct{ name, body string }{
		{"table", table},
		{"container", `<div><p>x</p>` + table + `</div>`},
		{"box", `<div style="border-left: 1pt solid black">` + table + `</div>`},
		{"table with a background", strings.Replace(table, "<table>", `<table style="background-color: #eee">`, 1)},
		{"split box", `<div style="border-left: 1pt solid black">` + strings.Replace(table, "<table>", "<table>"+markedRows(2, 14), 1) + `</div>`},
	} {
		t.Run(c.name, func(t *testing.T) {
			pages := renderHTMLPages(t, `@page { size: 200pt 200pt; margin: 0 }
body { margin: 0; font-size: 10pt; line-height: 20pt }
`+chainTableCSS, `<p>Before</p>`+c.body)
			n := 0
			for _, pg := range pages {
				n += strings.Count(pageText(pg), "NOTE")
			}
			if n != 1 {
				t.Errorf("footnote set %d times, want once", n)
			}
		})
	}
}
