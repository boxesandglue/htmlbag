package htmlbag

import (
	"fmt"
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/backend/node"
)

// A table inside another block, or with a border or background of its own,
// breaks between its rows. It used to be set whole, and the rows past the end
// of the page were lost. Every line and row is 20pt high, a page holds 10;
// the paragraph L01 and the 14 rows L02 to L15 need two.
func TestNestedTableBreaks(t *testing.T) {
	const box = `border-left: 1pt solid black`
	rows := markedRows(2, 15)
	for _, c := range []struct {
		name, body string
		onFirst    int
	}{
		{"table with a background", `<p>L01</p><table style="background-color: #eee">` + rows + `</table>`, 9},
		{"table with a border", `<p>L01</p><table style="border-collapse: separate; border-spacing: 0; ` + box + `">` + rows + `</table>`, 9},
		{"in a box", `<p>L01</p><div style="` + box + `"><table>` + rows + `</table></div>`, 9},
		{"after text in a box", `<div style="` + box + `"><p>L01</p><table>` + rows + `</table></div>`, 9},
		{"in a container in a box", `<div style="` + box + `"><section><p>L01</p><table>` + rows + `</table></section></div>`, 9},
		{"box with a table with a border", `<p>L01</p><div style="` + box + `"><table style="background-color: #eee">` + rows + `</table></div>`, 9},
		{"in nested containers", `<p>L01</p><section><div><h2>H01</h2><table>` + rows + `</table></div></section>`, 8},
		{"in a list item", `<p>L01</p><ul style="margin: 0"><li><p>TEXT</p><table>` + rows + `</table></li></ul>`, 8},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, n := chainPages(t, chainTableCSS, 10, c.body)
			if all := rowsOn(got, 0); all != 15 || n != 2 {
				t.Errorf("%d of 15 lines on %d pages, want all on 2 (%v)", all, n, got)
			}
			if first := rowsOn(got, 1); first != c.onFirst+1 {
				t.Errorf("%d lines on page 1, want %d (%v)", first, c.onFirst+1, got)
			}
		})
	}
}

// The rows a rowspan joins go to the next page together, and are parted only
// when no page holds them.
func TestNestedTableRowspan(t *testing.T) {
	joined := func(from, to int) string {
		return strings.Replace(markedRows(from, to), "<tr>",
			fmt.Sprintf(`<tr><td rowspan="%d">S</td>`, to-from+1), 1)
	}
	for _, c := range []struct {
		name, rows string
		lines      int
		first      int
	}{
		{"moves on", `<tr><td>A</td><td>L01</td></tr>` + joined(2, 5), 5, 1},
		{"taller than a page", joined(1, 14), 14, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, _ := chainPages(t, chainTableCSS, 3, `<div style="border-left: 1pt solid black"><table>`+c.rows+`</table></div>`)
			if all := rowsOn(got, 0); all != c.lines {
				t.Errorf("%d of %d lines (%v)", all, c.lines, got)
			}
			if first := rowsOn(got, 1); first != c.first {
				t.Errorf("%d lines on page 1, want %d (%v)", first, c.first, got)
			}
		})
	}
}

// Both parts of a table in a box have its header and footer rows.
func TestNestedTableRepeatsHeaderAndFooter(t *testing.T) {
	pages := renderHTMLPages(t, `@page { size: 200pt 200pt; margin: 0 }
body { margin: 0; font-size: 10pt; line-height: 20pt }
`+chainTableCSS, `<div style="background-color: #eee"><table><thead><tr><th>HEAD</th></tr></thead>
<tfoot><tr><td>FOOT</td></tr></tfoot>`+markedRows(1, 12)+`</table></div>`)
	if len(pages) != 2 {
		t.Fatalf("%d pages, want 2", len(pages))
	}
	for i, pg := range pages {
		txt := pageText(pg)
		if strings.Count(txt, "HEAD") != 1 || strings.Count(txt, "FOOT") != 1 {
			t.Errorf("page %d: %q, want one header and one footer row", i+1, txt)
		}
	}
	if txt := pageText(pages[0]); !strings.Contains(txt, "L08") || strings.Contains(txt, "L09") {
		t.Errorf("page 1 ends at the wrong row: %q", txt)
	}
}

// A row that breaks inside does so in a box, too.
func TestNestedTableRowBreaksInside(t *testing.T) {
	var lines []string
	for i := 1; i <= 14; i++ {
		lines = append(lines, fmt.Sprintf("L%02d", i))
	}
	got, _ := chainPages(t, chainTableCSS+`tr { break-inside: auto }`, 4,
		`<div style="border-left: 1pt solid black"><table><tr><td>`+strings.Join(lines, "<br>")+`</td></tr></table></div>`)
	if rowsOn(got, 1) != 4 || rowsOn(got, 0) != 14 {
		t.Errorf("want 4 of 14 lines on page 1, got %v", got)
	}
}

// break-inside: avoid keeps a table and a container with one whole when they
// fit on an empty page, and gives way when they do not. A heading goes along
// with the block that is kept.
func TestTableBreakInsideAvoid(t *testing.T) {
	const avoid = ` style="break-inside: avoid"`
	for _, c := range []struct {
		name, body string
		lines      int
		first      int
	}{
		{"table", `<table` + avoid + `>` + markedRows(1, 6) + `</table>`, 6, 0},
		{"container", `<div` + avoid + `><p>L01</p><table>` + markedRows(2, 6) + `</table></div>`, 6, 0},
		{"table taller than a page", `<table` + avoid + `>` + markedRows(1, 14) + `</table>`, 14, 5},
		{"in a box, taller than a page", `<div style="border-left: 1pt solid black"><table` + avoid + `>` + markedRows(1, 14) + `</table></div>`, 14, 0},
		{"paragraph taller than a page in a box", `<div style="border-left: 1pt solid black"><p` + avoid + `>` + brLines(14) + `</p></div>`, 14, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, _ := chainPages(t, chainTableCSS, 5, c.body)
			if all := rowsOn(got, 0); all != c.lines {
				t.Errorf("%d of %d lines (%v)", all, c.lines, got)
			}
			if first := rowsOn(got, 1); first != c.first {
				t.Errorf("%d lines on page 1, want %d (%v)", first, c.first, got)
			}
		})
	}
	t.Run("heading before a kept paragraph", func(t *testing.T) {
		got, _ := chainPages(t, "", 5, `<h2>H01</h2><p`+avoid+`>`+brLines(6)+`</p>`)
		if got["H01"] != 2 || rowsOn(got, 2) != 6 {
			t.Errorf("want the heading on page 2 with its paragraph, got %v", got)
		}
	})
}

func brLines(n int) string {
	var ls []string
	for i := 1; i <= n; i++ {
		ls = append(ls, fmt.Sprintf("L%02d", i))
	}
	return strings.Join(ls, "<br>")
}

// A container that is taken apart for its table keeps its margin-left.
func TestContainerOfLongTableKeepsMargin(t *testing.T) {
	pages := renderHTMLPages(t, `@page { size: 200pt 200pt; margin: 0 }
body { margin: 0; font-size: 10pt; line-height: 20pt }
p { margin: 0 }
`+chainTableCSS, `<p>A</p><div style="margin-left: 30pt"><p>B</p><table>`+markedRows(1, 14)+`</table></div>`)
	for i, pg := range pages {
		if x := rowsLeft(pg); x != bag.MustSP("30pt") {
			t.Errorf("page %d: rows at %s, want 30pt", i+1, x)
		}
	}
}

// rowsLeft is the left edge of the first table row on pg.
func rowsLeft(pg *document.Page) bag.ScaledPoint {
	found := bag.ScaledPoint(-1)
	var walk func(n node.Node, x bag.ScaledPoint)
	walk = func(n node.Node, x bag.ScaledPoint) {
		for ; n != nil && found < 0; n = n.Next() {
			switch v := n.(type) {
			case *node.HList:
				if o, _ := v.Attributes["origin"].(string); o == "table row" {
					found = x + v.ShiftX
				}
			case *node.VList:
				walk(v.List, x+v.ShiftX)
			}
		}
	}
	for _, obj := range pg.Objects {
		if obj.Vlist != nil {
			walk(obj.Vlist, obj.X)
		}
	}
	return found
}
