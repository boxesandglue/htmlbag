package htmlbag

import (
	"fmt"
	"strings"
	"testing"
)

const chainTableCSS = `table { border-collapse: collapse }
td, th { padding: 0; font-weight: normal }
`

func markedRows(from, to int) string {
	var sb strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&sb, "<tr><td>L%02d</td></tr>", i)
	}
	return sb.String()
}

// A heading before a table needs room for the rows the table starts with, not
// for the whole table, which breaks between its rows. Every line and row is
// 20pt high, a page holds 10. stay is the least room, in lines, that keeps
// the heading and the start of the table on page 1.
func TestBreakAfterAvoidBeforeTable(t *testing.T) {
	rows := markedRows(1, 14)
	const (
		head = `<thead><tr><th>HEAD</th></tr></thead>`
		foot = `<tfoot><tr><td>FOOT</td></tr></tfoot>`
	)
	for _, c := range []struct {
		name, body string
		stay       int
		onFirst    int // rows on page 1 with that room
	}{
		{"plain", `<h2>H01</h2><table>` + rows + `</table>`, 2, 1},
		{"header", `<h2>H01</h2><table>` + head + rows + `</table>`, 3, 1},
		{"header and footer", `<h2>H01</h2><table>` + head + foot + rows + `</table>`, 4, 1},
		{"caption", `<h2>H01</h2><table><caption>CAP</caption>` + rows + `</table>`, 3, 1},
		{"two headings", `<h2>H01</h2><h2>H02</h2><table>` + rows + `</table>`, 3, 1},
		{"rowspan", `<h2>H01</h2><table><tr><td rowspan="3">A</td><td>L01</td></tr><tr><td>L02</td></tr><tr><td>L03</td></tr><tr><td>B</td><td>L04</td></tr>` +
			strings.ReplaceAll(markedRows(5, 14), "<tr>", "<tr><td>B</td>") + `</table>`, 4, 3},
		{"in a container", `<h2>H01</h2><div><table>` + rows + `</table></div>`, 2, 1},
		{"heading in the container", `<h2>H01</h2><div><h2>H02</h2><table>` + rows + `</table></div>`, 3, 1},
		{"text in the container", `<h2>H01</h2><div><p>TEXT</p><table>` + rows + `</table></div>`, 2, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, _ := chainPages(t, chainTableCSS, c.stay, c.body)
			if got["H01"] != 1 {
				t.Errorf("room %d: heading on page %d, want 1 (%v)", c.stay, got["H01"], got)
			}
			if n := rowsOn(got, 1); n != c.onFirst {
				t.Errorf("room %d: %d rows on page 1, want %d (%v)", c.stay, n, c.onFirst, got)
			}
			if n := rowsOn(got, 0); n != 14 {
				t.Errorf("room %d: %d rows in all, want 14 (%v)", c.stay, n, got)
			}

			got, _ = chainPages(t, chainTableCSS, c.stay-1, c.body)
			if got["H01"] != 2 || rowsOn(got, 1) != 0 {
				t.Errorf("room %d: heading on page %d, want it on 2 with the table (%v)", c.stay-1, got["H01"], got)
			}
		})
	}
}

// rowsOn counts the L markers on page, or on all pages for 0.
func rowsOn(got map[string]int, page int) int {
	n := 0
	for m, p := range got {
		if strings.HasPrefix(m, "L") && (page == 0 || p == page) {
			n++
		}
	}
	return n
}

// A table with break-inside: avoid, or in a container with it, goes to the
// next page whole, and its heading with it.
func TestBreakAfterAvoidBeforeTableKeptWhole(t *testing.T) {
	for _, c := range []struct{ name, body string }{
		{"table", `<h2>H01</h2><table style="break-inside: avoid">` + markedRows(1, 6) + `</table>`},
		{"container", `<h2>H01</h2><div style="break-inside: avoid"><table>` + markedRows(1, 6) + `</table></div>`},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, _ := chainPages(t, chainTableCSS, 5, c.body)
			if got["H01"] != 2 || rowsOn(got, 2) != 6 {
				t.Errorf("want the heading and all 6 rows on page 2, got %v", got)
			}
		})
	}
}

// A table that fits stays whole behind its heading.
func TestBreakAfterAvoidBeforeTableThatFits(t *testing.T) {
	got, n := chainPages(t, chainTableCSS, 5, `<h2>H01</h2><table>`+markedRows(1, 4)+`</table>`)
	if got["H01"] != 1 || rowsOn(got, 1) != 4 || n != 1 {
		t.Errorf("want the heading and 4 rows on one page, got %v on %d pages", got, n)
	}
}

// A first row that breaks inside needs room for a line of it only.
func TestBreakAfterAvoidBeforeTableRowThatBreaks(t *testing.T) {
	var lines []string
	for i := 1; i <= 14; i++ {
		lines = append(lines, fmt.Sprintf("L%02d", i))
	}
	body := `<h2>H01</h2><table><tr><td>` + strings.Join(lines, "<br>") + `</td></tr></table>`
	got, _ := chainPages(t, chainTableCSS+`tr { break-inside: auto }`, 4, body)
	if got["H01"] != 1 || rowsOn(got, 1) != 3 || rowsOn(got, 0) != 14 {
		t.Errorf("want the heading and 3 of 14 lines on page 1, got %v", got)
	}
}
