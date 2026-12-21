package htmlbag

import (
	"bytes"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/frontend"
)

// CSS Values 4 §6.1.1: an em in font-size refers to the parent's font
// size, an em in any other property to the element's own. A heading with
// font-size: 2em under a 10pt parent has a 20pt em for its margins.
func TestEmRefersToOwnFontSize(t *testing.T) {
	fe, err := frontend.NewForWriter(&bytes.Buffer{})
	if err != nil {
		t.Fatalf("frontend.NewForWriter: %v", err)
	}
	parent := bag.MustSP("10pt")
	ih := &FormattingStyles{DefaultFontSize: parent, Fontsize: parent}
	css := "font-size: 2em; margin-top: 1em; margin-left: .5em; padding-top: 1em; " +
		"padding-left: .5em; text-indent: 1em; letter-spacing: .1em; " +
		"border-top-style: solid; border-top-width: .1em; line-height: 1.5em"
	if err := StylesToStyles(ih, resolveCSSText(css), fe, parent); err != nil {
		t.Fatalf("StylesToStyles: %v", err)
	}
	for _, c := range []struct {
		name      string
		got, want bag.ScaledPoint
	}{
		{"font-size", ih.Fontsize, bag.MustSP("20pt")},
		{"margin-top", ih.marginTop, bag.MustSP("20pt")},
		{"margin-left", ih.marginLeft, bag.MustSP("10pt")},
		{"padding-top", ih.PaddingTop, bag.MustSP("20pt")},
		{"padding-left", ih.PaddingLeft, bag.MustSP("10pt")},
		{"text-indent", ih.indent, bag.MustSP("20pt")},
		{"letter-spacing", ih.letterSpacing, bag.MustSP("2pt")},
		{"border-top-width", ih.BorderTopWidth, bag.MustSP("2pt")},
		{"line-height", ih.lineheight, bag.MustSP("30pt")},
	} {
		if c.got != c.want {
			t.Errorf("%s = %s, want %s", c.name, c.got, c.want)
		}
	}
}

// rem keeps referring to the root font size, whatever the element's own.
func TestRemIgnoresOwnFontSize(t *testing.T) {
	fe, err := frontend.NewForWriter(&bytes.Buffer{})
	if err != nil {
		t.Fatalf("frontend.NewForWriter: %v", err)
	}
	root := bag.MustSP("10pt")
	ih := &FormattingStyles{DefaultFontSize: root, Fontsize: root}
	if err := StylesToStyles(ih, resolveCSSText("font-size: 24pt; margin-top: 1.5rem"), fe, root); err != nil {
		t.Fatalf("StylesToStyles: %v", err)
	}
	if want := bag.MustSP("15pt"); ih.marginTop != want {
		t.Errorf("margin-top = %s, want %s", ih.marginTop, want)
	}
}
