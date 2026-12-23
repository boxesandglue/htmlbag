package htmlbag

import (
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/node"
)

// firstGlyphX returns the x of the first glyph in vl from its left edge, with
// the glue of the lines set as the lines are.
func firstGlyphX(vl *node.VList) (bag.ScaledPoint, bool) {
	var inH func(hl *node.HList, x bag.ScaledPoint) (bag.ScaledPoint, bool)
	var inV func(vl *node.VList, x bag.ScaledPoint) (bag.ScaledPoint, bool)
	inH = func(hl *node.HList, x bag.ScaledPoint) (bag.ScaledPoint, bool) {
		for n := hl.List; n != nil; n = n.Next() {
			switch v := n.(type) {
			case *node.Glyph:
				return x, true
			case *node.HList:
				if gx, ok := inH(v, x+v.ShiftX); ok {
					return gx, true
				}
				x += v.Width
			case *node.VList:
				if gx, ok := inV(v, x+v.ShiftX); ok {
					return gx, true
				}
				x += v.Width
			case *node.Kern:
				x += v.Kern
			case *node.Glue:
				x += v.Width
				if hl.GlueSign == 1 && v.StretchOrder == hl.GlueOrder {
					x += bag.ScaledPoint(hl.GlueSet * float64(v.Stretch))
				} else if hl.GlueSign == 2 && v.ShrinkOrder == hl.GlueOrder {
					x -= bag.ScaledPoint(hl.GlueSet * float64(v.Shrink))
				}
			}
		}
		return x, false
	}
	inV = func(vl *node.VList, x bag.ScaledPoint) (bag.ScaledPoint, bool) {
		for n := vl.List; n != nil; n = n.Next() {
			switch v := n.(type) {
			case *node.HList:
				if gx, ok := inH(v, x+v.ShiftX); ok {
					return gx, true
				}
			case *node.VList:
				if gx, ok := inV(v, x+v.ShiftX); ok {
					return gx, true
				}
			}
		}
		return 0, false
	}
	return inV(vl, 0)
}

// The boxes of a page side share it as CSS Paged Media 3 §5.3.2 has it.
func TestResolveMarginTrack(t *testing.T) {
	pt := func(f float64) bag.ScaledPoint { return bag.ScaledPoint(f * float64(bag.Factor)) }
	none := marginBoxSize{}
	auto := func(lo, hi float64) marginBoxSize {
		return marginBoxSize{generated: true, min: pt(lo), max: pt(hi)}
	}
	fixed := func(f float64) marginBoxSize { return marginBoxSize{generated: true, fixed: true, size: pt(f)} }
	for _, tc := range []struct {
		name       string
		a, b, c    marginBoxSize
		wa, wb, wc float64
	}{
		{"alone", auto(5, 10), none, none, 100, 0, 0},
		{"center alone", none, auto(5, 10), none, 0, 100, 0},
		{"two share by max-content", auto(5, 10), none, auto(5, 30), 25, 0, 75},
		{"two too wide share beyond min-content", auto(10, 80), none, auto(10, 80), 50, 0, 50},
		{"fixed and auto", fixed(40), none, auto(5, 10), 40, 0, 60},
		{"center between", auto(5, 10), auto(5, 20), auto(5, 30), 37.5, 25, 37.5},
		{"fixed center", auto(5, 10), fixed(50), none, 25, 50, 0},
		{"fixed side keeps its size", fixed(10), auto(5, 20), auto(5, 30), 10, 25, 37.5},
	} {
		wa, wb, wc := resolveMarginTrack(tc.a, tc.b, tc.c, pt(100))
		for _, w := range []struct {
			what      string
			got, want bag.ScaledPoint
		}{{"a", wa, pt(tc.wa)}, {"b", wb, pt(tc.wb)}, {"c", wc, pt(tc.wc)}} {
			if d := w.got - w.want; d < -2 || d > 2 {
				t.Errorf("%s: %s = %s, want %s", tc.name, w.what, w.got, w.want)
			}
		}
	}
}

// text-align and width on a margin box (htmlbag#138), and the boxes at the
// sides of the page, which were not drawn.
func TestMarginBoxAlignAndSize(t *testing.T) {
	near := func(what string, got, want bag.ScaledPoint) {
		t.Helper()
		if d := got - want; d < -bag.MustSP("0.1pt") || d > bag.MustSP("0.1pt") {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}
	// A6 is 105mm by 148mm.
	css := `@page { size: a6; margin: 20mm 10mm;
  @top-left { content: "Head"; text-align: right; width: 50mm; }
  @top-right { content: "R"; }
  @bottom-center { content: "Foot"; text-align: left; }
  @left-middle { content: "Side"; }
}`
	pages := renderHTMLPages(t, css, `<p>Text</p>`)
	obj, _ := marginBoxText(t, pages[0], "Head")
	near("top-left x", obj.X, bag.MustSP("10mm"))
	near("top-left width", obj.Vlist.Width, bag.MustSP("50mm"))
	if x, ok := firstGlyphX(obj.Vlist); !ok || x < bag.MustSP("30mm") {
		t.Errorf("text-align: right in @top-left: the text starts at %s in a box %s wide", x, obj.Vlist.Width)
	}
	obj, _ = marginBoxText(t, pages[0], "R")
	near("top-right gets the rest", obj.Vlist.Width, bag.MustSP("35mm"))
	obj, _ = marginBoxText(t, pages[0], "Foot")
	if x, ok := firstGlyphX(obj.Vlist); !ok || x > bag.MustSP("0.5pt") {
		t.Errorf("text-align: left in @bottom-center: the text starts at %s", x)
	}
	obj, _ = marginBoxText(t, pages[0], "Side")
	near("left-middle x", obj.X, 0)
	near("left-middle width", obj.Vlist.Width, bag.MustSP("10mm"))
	near("left-middle height", obj.Vlist.Height+obj.Vlist.Depth, bag.MustSP("108mm"))
}
