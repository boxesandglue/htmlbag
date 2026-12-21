package htmlbag

import (
	"slices"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/node"
)

// inlineEdges returns the margin and padding kerns of the inline boxes in
// vl, in reading order, as "origin width".
func inlineEdges(vl *node.VList) []string {
	var out []string
	var walk func(n node.Node)
	walk = func(n node.Node) {
		for e := n; e != nil; e = e.Next() {
			switch c := e.(type) {
			case *node.VList:
				walk(c.List)
			case *node.HList:
				walk(c.List)
			case *node.Kern:
				switch origin, _ := c.Attributes["origin"].(string); origin {
				case "margin left", "margin right", "padding left", "padding right":
					out = append(out, origin+" "+c.Kern.String())
				}
			}
		}
	}
	walk(vl)
	return out
}

// TestInlineMargins checks htmlbag#131: the horizontal margins of an inline
// element apply, negative ones too, and the margins and the padding of an
// element with mixed content come once around all of it (CSS 2.1 §8.3,
// §9.4.2), not around each run.
func TestInlineMargins(t *testing.T) {
	pt := func(s string) string { return bag.MustSP(s).String() }
	for name, c := range map[string]struct {
		body string
		want []string
	}{
		"margin-left": {
			`<p>A<span style="margin-left: 10pt">B</span></p>`,
			[]string{"margin left " + pt("10pt")},
		},
		"negative margins": {
			`<p>A<span style="margin-left: -5pt; margin-right: -3pt">B</span>C</p>`,
			[]string{"margin left " + pt("-5pt"), "margin right " + pt("-3pt")},
		},
		"mixed content": {
			`<p>A<span style="margin: 0 2pt; padding: 0 1pt">B<b>C</b>D</span>E</p>`,
			[]string{"margin left " + pt("2pt"), "padding left " + pt("1pt"), "padding right " + pt("1pt"), "margin right " + pt("2pt")},
		},
		"nested elements": {
			`<p>A<span style="padding-left: 1pt"><i style="padding-left: 2pt">B</i>C</span></p>`,
			[]string{"padding left " + pt("1pt"), "padding left " + pt("2pt")},
		},
		"generated content": {
			`<style>.x::before { content: "*" } .x::after { content: "*" }</style><p>A<span class="x" style="padding: 0 1pt">B</span>C</p>`,
			[]string{"padding left " + pt("1pt"), "padding right " + pt("1pt")},
		},
		"vertical margins have no effect": {
			`<p>A<span style="margin: 10pt 0">B</span>C</p>`,
			nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := inlineEdges(buildHTML(t, floatBuilder(t), c.body))
			if !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
