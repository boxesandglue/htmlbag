package htmlbag

import (
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/backend/node"
)

// vlistGlyphBaseline returns the baseline of the first glyph in vl, whose
// top edge is at top, in the same coordinates (PDF y, upwards).
func vlistGlyphBaseline(vl *node.VList, top bag.ScaledPoint) (bag.ScaledPoint, bool) {
	y := top
	for n := vl.List; n != nil; n = n.Next() {
		switch v := n.(type) {
		case *node.HList:
			base := y - v.Height
			if b, ok := hlistGlyphBaseline(v, base); ok {
				return b, true
			}
			y = base - v.Depth
		case *node.VList:
			if b, ok := vlistGlyphBaseline(v, y); ok {
				return b, true
			}
			y -= v.Height + v.Depth
		case *node.Glue:
			y -= v.Width
		case *node.Kern:
			y -= v.Kern
		}
	}
	return 0, false
}

func hlistGlyphBaseline(hl *node.HList, base bag.ScaledPoint) (bag.ScaledPoint, bool) {
	for n := hl.List; n != nil; n = n.Next() {
		switch v := n.(type) {
		case *node.Glyph:
			return base, true
		case *node.HList:
			if b, ok := hlistGlyphBaseline(v, base+v.Shift); ok {
				return b, true
			}
		case *node.VList:
			if b, ok := vlistGlyphBaseline(v, base+v.Shift+v.Height); ok {
				return b, true
			}
		}
	}
	return 0, false
}

// marginBoxText returns the object on pg that holds needle and the
// baseline of its first glyph.
func marginBoxText(t *testing.T, pg *document.Page, needle string) (document.Object, bag.ScaledPoint) {
	t.Helper()
	for _, obj := range pg.Objects {
		if obj.Vlist == nil {
			continue
		}
		var sb strings.Builder
		collectGlyphs(obj.Vlist.List, &sb)
		if !strings.Contains(sb.String(), needle) {
			continue
		}
		b, ok := vlistGlyphBaseline(obj.Vlist, obj.Y)
		if !ok {
			t.Fatalf("no glyph found in the object holding %q", needle)
		}
		return obj, b
	}
	t.Fatalf("%q is not on the page", needle)
	return document.Object{}, 0
}

// Padding on a page margin box moves its content: the content is aligned
// in the content box, inside the padding, and the box keeps the size of
// the margin area (htmlbag#128).
func TestMarginBoxPadding(t *testing.T) {
	const html = `<html><body><p>Text</p></body></html>`
	baseline := func(decl string) (document.Object, bag.ScaledPoint) {
		t.Helper()
		css := `@page { size: a5; margin: 30mm 20mm; @top-left { content: "Kopf"; ` + decl + ` } }`
		pages := renderHTMLPages(t, css, html)
		return marginBoxText(t, pages[0], "Kopf")
	}
	near := func(what string, got, want bag.ScaledPoint) {
		t.Helper()
		if d := got - want; d < -bag.MustSP("0.1pt") || d > bag.MustSP("0.1pt") {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}

	_, bottom := baseline("vertical-align: bottom")
	obj, bottomPadded := baseline("vertical-align: bottom; padding-bottom: 14mm")
	near("padding-bottom: 14mm with vertical-align: bottom raises the baseline", bottomPadded-bottom, bag.MustSP("14mm"))
	near("box height", obj.Vlist.Height+obj.Vlist.Depth, bag.MustSP("30mm"))

	_, middle := baseline("vertical-align: middle")
	_, middlePadded := baseline("vertical-align: middle; padding-bottom: 14mm")
	near("padding-bottom: 14mm with vertical-align: middle raises the baseline", middlePadded-middle, bag.MustSP("7mm"))

	_, top := baseline("vertical-align: top")
	_, topPadded := baseline("vertical-align: top; padding-top: 5mm")
	near("padding-top: 5mm with vertical-align: top lowers the baseline", top-topPadded, bag.MustSP("5mm"))

	// A5 is 148mm wide, the top-left area 108mm between the margins.
	obj, _ = baseline("padding: 0 10mm; border: 1pt solid black")
	near("box width with horizontal padding and a border", obj.Vlist.Width, bag.MustSP("108mm"))
	near("box x", obj.X, bag.MustSP("20mm"))
}
