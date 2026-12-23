package htmlbag

import (
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/backend/node"
)

// rulePres collects the Pre of every rule on pg.
func rulePres(pg *document.Page) string {
	var sb strings.Builder
	var walk func(n node.Node)
	walk = func(n node.Node) {
		for ; n != nil; n = n.Next() {
			switch v := n.(type) {
			case *node.Rule:
				sb.WriteString(v.Pre)
				sb.WriteString("\n")
			case *node.HList:
				walk(v.List)
			case *node.VList:
				walk(v.List)
			}
		}
	}
	for _, obj := range pg.Objects {
		if obj.Vlist != nil {
			walk(obj.Vlist)
		}
	}
	return sb.String()
}

// Dashed and dotted borders are stroked on blocks, table cells and column
// rules; they drew nothing before (htmlbag#141). The styles that are not
// supported are drawn solid with a warning.
func TestBorderStyles(t *testing.T) {
	const page = `@page { size: a6; margin: 1cm }`
	for _, tc := range []struct {
		name, css, html string
		want, avoid     []string
	}{
		{"dashed block", "div { border: 1pt dashed black }", `<div>Text</div>`, []string{"0 J", " d ", " S Q"}, nil},
		{"dotted block", "div { border: 2pt dotted black }", `<div>Text</div>`, []string{"1 J", "[0 "}, nil},
		{"dashed cell", "td { border: 1pt dashed black }", `<table><tr><td>Cell</td></tr></table>`, []string{"0 J", " S Q"}, nil},
		{"dotted collapsed table", "table { border: 2pt dotted black; border-collapse: collapse }", `<table><tr><td>Cell</td></tr></table>`, []string{"1 J"}, nil},
		{"double drawn solid", "div { border: 3pt double black }", `<div>Text</div>`, []string{" f"}, []string{" J "}},
		{"no border style", "div { border: 3pt wobbly black }", `<div>Text</div>`, nil, []string{" f", " J "}},
		{"dotted column rule", "body { column-count: 2; column-rule: 1pt dotted gray }", strings.Repeat("<p>Text in two columns.</p>", 10), []string{"1 J"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pages := renderHTMLPages(t, page+tc.css, tc.html)
			got := rulePres(pages[0])
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("the rules lack %q:\n%s", w, got)
				}
			}
			for _, a := range tc.avoid {
				if strings.Contains(got, a) {
					t.Errorf("the rules have %q:\n%s", a, got)
				}
			}
		})
	}
}

// A border style that is drawn solid is reported once per stylesheet.
func TestBorderStyleSolidFallbackWarns(t *testing.T) {
	doc := "<html><body>" + strings.Repeat(`<p class="x">Text</p>`, 20) + "</body></html>"
	got := warningsOf(t, ".x { border: 1pt double black; } .y { border-style: groove; }", doc)
	if len(got) != 2 || !strings.Contains(got[0], "double") || !strings.Contains(got[1], "groove") {
		t.Errorf("want a warning each for double and groove, got %q", got)
	}
}
