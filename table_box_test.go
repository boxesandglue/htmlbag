package htmlbag

import (
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/backend/node"
)

const boxedTableCSS = `table { border-collapse: separate; border-spacing: 0; background-color: #eee; border: 2pt solid black }
td, th { padding: 0 }
`

// withOrigin counts the nodes of an origin on pg.
func withOrigin(pg *document.Page, origin string) int {
	count := 0
	has := func(h node.H) {
		if o, _ := h["origin"].(string); o == origin {
			count++
		}
	}
	var walk func(n node.Node)
	walk = func(n node.Node) {
		for ; n != nil; n = n.Next() {
			switch v := n.(type) {
			case *node.HList:
				has(v.Attributes)
				walk(v.List)
			case *node.VList:
				has(v.Attributes)
				walk(v.List)
			case *node.Rule:
				has(v.Attributes)
			case *node.Glue:
				has(v.Attributes)
			}
		}
	}
	for _, obj := range pg.Objects {
		if obj.Vlist != nil {
			walk(obj.Vlist)
		}
	}
	return count
}

// The border and background of a table with header or footer rows used to be
// left out. They are on every page of it.
func TestTableWithHeaderHasBorderAndBackground(t *testing.T) {
	for _, c := range []struct {
		name, parts string
		rows, pages int
	}{
		{"header", `<thead><tr><th>HEAD</th></tr></thead>`, 3, 1},
		{"footer", `<tfoot><tr><td>FOOT</td></tr></tfoot>`, 3, 1},
		{"header, two pages", `<thead><tr><th>HEAD</th></tr></thead>`, 12, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			pages := renderHTMLPages(t, `@page { size: 200pt 200pt; margin: 0 }
body { margin: 0; font-size: 10pt; line-height: 20pt }
`+boxedTableCSS, `<table>`+c.parts+markedRows(1, c.rows)+`</table>`)
			if len(pages) != c.pages {
				t.Fatalf("%d pages, want %d", len(pages), c.pages)
			}
			for i, pg := range pages {
				if withOrigin(pg, "html background color") != 1 || withOrigin(pg, "paddingLeft + borderLeft") != 1 {
					t.Errorf("page %d: no border or background", i+1)
				}
				if strings.Contains(c.parts, "HEAD") && strings.Count(pageText(pg), "HEAD") != 1 {
					t.Errorf("page %d: want one header row in %q", i+1, pageText(pg))
				}
			}
		})
	}
}

// A table with a border and background is set again at the width of the next
// page, as one without them is.
func TestPageWidthReflowBoxedTable(t *testing.T) {
	const anchor = `<tr><td><span id="x">LAST</span></td></tr>`
	css := reflowNarrowFirstCSS + boxedTableCSS + `table { width: 100% }`
	for _, c := range []struct{ name, html string }{
		{"header", `<table><thead><tr><th>HEAD</th></tr></thead><tbody>` + itemRows(60) + anchor + `</tbody></table>`},
		{"no header", `<table><tbody>` + itemRows(60) + anchor + `</tbody></table>`},
		{"cut row", `<table><thead><tr><th>HEAD</th></tr></thead><tbody><tr style="break-inside: auto"><td colspan="9999">` +
			strings.Repeat("x<br>", 70) + `</td></tr>` + itemRows(60) + anchor + `</tbody></table>`},
	} {
		t.Run(c.name, func(t *testing.T) {
			pages, cb := renderHTMLPagesCB(t, css, `<html><body>`+c.html+`</body></html>`)
			requireAllRows(t, pages, 60)
			// The border is 2pt on either side.
			requireWidth(t, "page 1 rows", widestRow(pages[0]), bag.MustSP("130mm")-bag.MustSP("4pt"))
			requireWidth(t, "last page rows", widestRow(pages[len(pages)-1]), bag.MustSP("170mm")-bag.MustSP("4pt"))
			for _, a := range cb.Anchors {
				if a.ID == "x" && a.Page != len(pages) {
					t.Errorf("anchor in the last row on page %d, want %d", a.Page, len(pages))
				}
			}
			all := ""
			for _, pg := range pages {
				all += pageText(pg)
			}
			if n := strings.Count(all, "LAST"); n != 1 {
				t.Errorf("last row set %d times", n)
			}
			if strings.Contains(c.html, "HEAD") && strings.Count(all, "HEAD") != len(pages) {
				t.Errorf("%d header rows on %d pages", strings.Count(all, "HEAD"), len(pages))
			}
		})
	}
}
