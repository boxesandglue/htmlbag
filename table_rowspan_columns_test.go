package htmlbag

import (
	"slices"
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/node"
)

// rowTexts is the text of every table row on the first page.
func rowTexts(t *testing.T, html string) []string {
	t.Helper()
	var out []string
	var walk func(n node.Node)
	walk = func(n node.Node) {
		for ; n != nil; n = n.Next() {
			switch v := n.(type) {
			case *node.HList:
				if o, _ := v.Attributes["origin"].(string); o == "table row" {
					var sb strings.Builder
					collectComponents(v.List, &sb)
					out = append(out, sb.String())
				}
			case *node.VList:
				walk(v.List)
			}
		}
	}
	for _, obj := range renderHTMLPages(t, chainTableCSS, html)[0].Objects {
		if obj.Vlist != nil {
			walk(obj.Vlist)
		}
	}
	return out
}

// The cells of a row can all come from the rowspans above it. Such a row used
// to be dropped, which moved the next one up beside the spanning cells.
func TestRowWithoutCells(t *testing.T) {
	got := rowTexts(t, `<table><tr><td rowspan="2">A</td><td rowspan="2">B</td></tr><tr></tr><tr><td>C</td><td>D</td></tr></table>`)
	if want := []string{"AB", "", "CD"}; !slices.Equal(got, want) {
		t.Errorf("rows %q, want %q", got, want)
	}
}

// A row with more cells than the one its rowspan starts in, and a rowspan
// past the last row, used to crash.
func TestRowspanMakesTableWider(t *testing.T) {
	got := rowTexts(t, `<table><tr><td>A</td></tr><tr><td rowspan="9">B</td></tr><tr><td>C</td></tr><tr><td>D</td></tr></table>`)
	if want := []string{"A", "B", "C", "D"}; !slices.Equal(got, want) {
		t.Errorf("rows %q, want %q", got, want)
	}
}
