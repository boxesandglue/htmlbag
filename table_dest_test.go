package htmlbag

import (
	"bytes"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/node"
)

// destPlaces returns where the destinations called name are in vl: "row" for
// one at the start of the first row of a table, "before" for one outside of
// a table and before it, anything else as "elsewhere".
func destPlaces(vl *node.VList, name string) []string {
	var places []string
	seenTable := false
	var walk func(n node.Node, inTable bool, firstRow bool)
	walk = func(n node.Node, inTable bool, firstRow bool) {
		for ; n != nil; n = n.Next() {
			switch v := n.(type) {
			case *node.VList:
				if isTable(v) {
					walk(v.List, true, true)
					seenTable = true
					continue
				}
				walk(v.List, inTable, false)
			case *node.HList:
				walk(v.List, inTable, inTable && firstRow && v.Prev() == nil)
			case *node.StartStop:
				if s, ok := v.Value.(string); !ok || v.Action != node.ActionDest || s != name {
					continue
				}
				switch {
				case inTable && firstRow && v.Prev() == nil:
					places = append(places, "row")
				case !inTable && !seenTable:
					places = append(places, "before")
				default:
					places = append(places, "elsewhere")
				}
			}
		}
	}
	walk(vl.List, false, false)
	return places
}

// A table with an id has a destination, which buildTable did not set, so that
// a link to the table led nowhere: at the top of its caption if it has one,
// where a link to "Table 1" should land, else at the start of its first row.
func TestTableIDIsADestination(t *testing.T) {
	for _, tc := range []struct {
		name, html, want string
	}{
		{"plain", `<table id="t"><tr><td>a</td><td>b</td></tr><tr><td>c</td><td>d</td></tr></table>`, "row"},
		{"header", `<table id="t"><thead><tr><th>h</th></tr></thead><tbody><tr><td>a</td></tr></tbody></table>`, "row"},
		{"border", `<table id="t" style="border: 1pt solid black; padding: 2pt"><tr><td>a</td></tr></table>`, "row"},
		{"caption", `<table id="t"><caption>Table 1. Numbers</caption><tr><td>a</td></tr></table>`, "before"},
		// A caption below the table (htmlbag#140) does not take it: a link
		// to the table shows the table.
		{"caption below", `<table id="t"><caption style="caption-side: bottom">Table 1. Numbers</caption><tr><td>a</td></tr></table>`, "row"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := destPlaces(buildHTML(t, floatBuilder(t), `<p>Text</p>`+tc.html), "t")
			if len(got) != 1 || got[0] != tc.want {
				t.Errorf("destination of the table at %v, want once at %q", got, tc.want)
			}
		})
	}
}

// A link to a table that runs over several pages finds its destination: the
// cut through the table keeps the destination on the first part, and the
// document does not warn about a missing one.
func TestLinkToSplitTable(t *testing.T) {
	var rows strings.Builder
	for i := range 80 {
		fmt.Fprintf(&rows, "<tr><td>row %d</td><td>value</td></tr>", i)
	}
	for _, tc := range []struct{ name, caption string }{
		{"plain", ""},
		{"caption", "<caption>Table 1. Long</caption>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log bytes.Buffer
			old := bag.Logger
			defer bag.SetLogger(old)
			bag.SetLogger(slog.New(slog.NewTextHandler(&log, nil)))
			out := renderHTMLToPDFUncompressed(t, `<html><body><p><a href="#t">See the table</a></p><table id="t">`+tc.caption+`<thead><tr><th>A</th><th>B</th></tr></thead><tbody>`+rows.String()+`</tbody></table></body></html>`)
			if n := len(regexp.MustCompile(`/Type\s*/Page\b[^s]`).FindAllString(out, -1)); n < 2 {
				t.Fatalf("%d page(s), the test needs the table on several", n)
			}
			if strings.Contains(log.String(), "does not exist") {
				t.Errorf("warning about a missing destination:\n%s", log.String())
			}
			if c := strings.Count(out, "(t)"); c < 2 {
				t.Errorf("the destination (t) appears %d times in the PDF, want the link and the name", c)
			}
		})
	}
}
