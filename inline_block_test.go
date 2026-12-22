package htmlbag

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/backend/node"
)

// nodesByOrigin returns the VLists and HLists in n whose origin is origin,
// in the order they are set.
func nodesByOrigin(n node.Node, origin string) []node.Node {
	var found []node.Node
	for ; n != nil; n = n.Next() {
		var attrs node.H
		var list node.Node
		switch t := n.(type) {
		case *node.VList:
			attrs, list = t.Attributes, t.List
		case *node.HList:
			attrs, list = t.Attributes, t.List
		default:
			continue
		}
		if o, _ := attrs["origin"].(string); o == origin {
			found = append(found, n)
			continue
		}
		found = append(found, nodesByOrigin(list, origin)...)
	}
	return found
}

// inlineBlocks builds body at a measure of 200pt and returns its
// inline-blocks.
func inlineBlocks(t *testing.T, body string) []*node.VList {
	t.Helper()
	vl := buildHTML(t, floatBuilder(t), body)
	var out []*node.VList
	for _, n := range nodesByOrigin(vl.List, "inline-block") {
		out = append(out, n.(*node.VList))
	}
	return out
}

// oneInlineBlock is inlineBlocks for a body with one inline-block.
func oneInlineBlock(t *testing.T, body string) *node.VList {
	t.Helper()
	ibs := inlineBlocks(t, body)
	if len(ibs) != 1 {
		t.Fatalf("%d inline-blocks, want one", len(ibs))
	}
	return ibs[0]
}

// Without a width of its own an inline-block is as wide as its content, at
// most as wide as the paragraph less its margins; a width of its own is
// its width.
func TestInlineBlockWidth(t *testing.T) {
	short := oneInlineBlock(t, `<p>a <span style="display:inline-block">Box</span> b</p>`)
	if short.Width <= 0 || short.Width > bag.MustSP("30pt") {
		t.Errorf("a short inline-block is %s wide", short.Width)
	}
	fixed := oneInlineBlock(t, `<p>a <span style="display:inline-block; width: 60pt">Box</span> b</p>`)
	if fixed.Width != bag.MustSP("60pt") {
		t.Errorf("an inline-block with width 60pt is %s wide", fixed.Width)
	}
	long := oneInlineBlock(t, `<p>a <span style="display:inline-block; margin: 0 4pt">`+floatProse+`</span> b</p>`)
	if long.Width != bag.MustSP("192pt") {
		t.Errorf("a long inline-block with 4pt margins is %s wide, want 192pt", long.Width)
	}
	spaced := oneInlineBlock(t, `<p>a <span style="display:inline-block"> Box </span> b</p>`)
	if spaced.Width != short.Width {
		t.Errorf("white space at the edges of an inline-block takes %s", spaced.Width-short.Width)
	}
}

// An inline-block stands on the baseline of its last line. Without a line,
// its bottom margin edge is on the baseline.
func TestInlineBlockBaseline(t *testing.T) {
	one := oneInlineBlock(t, `<p>a <span style="display:inline-block; padding: 2pt">one</span> b</p>`)
	two := oneInlineBlock(t, `<p>a <span style="display:inline-block; padding: 2pt">one<br>two</span> b</p>`)
	if one.Depth != two.Depth {
		t.Errorf("depth %s with one line, %s with two", one.Depth, two.Depth)
	}
	if two.Height <= one.Height {
		t.Errorf("height %s with one line, %s with two", one.Height, two.Height)
	}
	if one.Depth <= bag.MustSP("2pt") {
		t.Errorf("the depth %s does not hold the padding below the line", one.Depth)
	}
	empty := oneInlineBlock(t, `<p>a <span style="display:inline-block; width: 20pt; height: 10pt; margin-bottom: 3pt; background: red"></span> b</p>`)
	if empty.Height != bag.MustSP("10pt") || empty.Depth != bag.MustSP("3pt") {
		t.Errorf("an empty inline-block is %s high and %s deep, want 10pt and 3pt", empty.Height, empty.Depth)
	}
}

// The side margins of an inline-block are boxes beside it in the line, its
// top margin is above it.
func TestInlineBlockMargins(t *testing.T) {
	vl := buildHTML(t, floatBuilder(t), `<p>a <span style="display:inline-block; margin: 5pt 3pt 0 7pt">Box</span> b</p>`)
	margins := nodesByOrigin(vl.List, "inline-block margin")
	if len(margins) != 2 {
		t.Fatalf("%d margin boxes, want 2", len(margins))
	}
	if l, r := margins[0].(*node.HList).Width, margins[1].(*node.HList).Width; l != bag.MustSP("7pt") || r != bag.MustSP("3pt") {
		t.Errorf("margins %s and %s, want 7pt and 3pt", l, r)
	}
	plain := oneInlineBlock(t, `<p>a <span style="display:inline-block">Box</span> b</p>`)
	ib := nodesByOrigin(vl.List, "inline-block")[0].(*node.VList)
	if ib.Height-plain.Height != bag.MustSP("5pt") {
		t.Errorf("the top margin adds %s above the box, want 5pt", ib.Height-plain.Height)
	}
}

// vertical-align moves an inline-block as it moves an image.
func TestInlineBlockVerticalAlign(t *testing.T) {
	base := oneInlineBlock(t, `<p>a <span style="display:inline-block">one<br>two</span> b</p>`)
	mid := oneInlineBlock(t, `<p>a <span style="display:inline-block; vertical-align: middle">one<br>two</span> b</p>`)
	if base.Height+base.Depth != mid.Height+mid.Depth {
		t.Fatalf("vertical-align changes the size of the box")
	}
	if mid.Height >= base.Height {
		t.Errorf("vertical-align: middle does not lower the box: height %s, on the baseline %s", mid.Height, base.Height)
	}
}

// A line breaks before and after an inline-block, never inside it.
func TestInlineBlockIsNotBroken(t *testing.T) {
	vl := buildHTML(t, floatBuilder(t), `<p>`+floatProse+` <span style="display:inline-block">one two three</span> `+floatProse+`</p>`)
	ibs := nodesByOrigin(vl.List, "inline-block")
	if len(ibs) != 1 {
		t.Fatalf("%d inline-blocks, want one", len(ibs))
	}
	if lines := nodesByOrigin(ibs[0].(*node.VList).List, "line"); len(lines) != 1 {
		t.Errorf("the inline-block has %d lines, want one", len(lines))
	}
}

// A list item with display: inline-block is no list item, it has no marker.
func TestInlineBlockListItem(t *testing.T) {
	vl := buildHTML(t, floatBuilder(t), `<ul><li style="display:inline-block">Home</li><li style="display:inline-block">About</li></ul>`)
	if n := len(nodesByOrigin(vl.List, "inline-block")); n != 2 {
		t.Fatalf("%d inline-blocks, want 2", n)
	}
	var sb strings.Builder
	collectGlyphs(vl.List, &sb)
	if got := sb.String(); got != "HomeAbout" {
		t.Errorf("text %q, want the items without markers", got)
	}
}

// A float or an absolutely positioned element is a block, display:
// inline-block does not put it in the line.
func TestInlineBlockFloat(t *testing.T) {
	vl := buildHTML(t, floatBuilder(t), `<div><p><span style="display:inline-block; float:left; width:60pt; height:40pt">F</span>`+floatProse+`</p></div>`)
	if floatBox(vl) == nil {
		t.Error("the float with display: inline-block does not float")
	}
	if n := len(nodesByOrigin(vl.List, "inline-block")); n != 0 {
		t.Errorf("%d inline-blocks, want none", n)
	}
}

// borderBox returns the only border box in body, set at a measure of 200pt.
// A table takes the box of a cell that holds only an inline-block as the
// cell's contents, its border box is the same.
func borderBox(t *testing.T, body string) *node.VList {
	t.Helper()
	vl := buildHTML(t, floatBuilder(t), body)
	boxes := nodesByOrigin(vl.List, "vpack padding")
	if len(boxes) != 1 {
		t.Fatalf("%d border boxes, want one", len(boxes))
	}
	return boxes[0].(*node.VList)
}

// In a table cell an inline-block shrinks to fit as in a paragraph, alone in
// the cell and among text, and the cell is wide enough for it.
func TestInlineBlockInTableCell(t *testing.T) {
	const box = `<span style="display:inline-block; border: 1pt solid black">two words</span>`
	para := borderBox(t, `<p>`+box+`</p>`)
	for name, cell := range map[string]string{
		"alone":      box,
		"among text": `x ` + box + ` y`,
	} {
		t.Run(name, func(t *testing.T) {
			if ib := borderBox(t, `<table><tr><td>`+cell+`</td><td>z</td></tr></table>`); ib.Width != para.Width {
				t.Errorf("the inline-block is %s wide in a cell, %s in a paragraph", ib.Width, para.Width)
			}
		})
	}
	// The narrowest the column can be is the longest word, here without
	// hyphenation.
	ib := borderBox(t, `<table style="width: 10pt"><tr><td><span style="display:inline-block; border: 1pt solid black; hyphens: manual">Typesetting is fun</span></td></tr></table>`)
	if ib.Width < bag.MustSP("30pt") {
		t.Errorf("in a narrow table the inline-block is %s wide, narrower than its longest word", ib.Width)
	}
}

var linkRect = regexp.MustCompile(`/Rect *\[(\S+) \S+ (\S+) \S+\]`)

// linkWidth returns the width of the only link rectangle in pdf.
func linkWidth(t *testing.T, pdf string) float64 {
	t.Helper()
	m := linkRect.FindAllStringSubmatch(pdf, -1)
	if len(m) != 1 {
		t.Fatalf("%d links, want one", len(m))
	}
	x1, _ := strconv.ParseFloat(m[0][1], 64)
	x2, _ := strconv.ParseFloat(m[0][2], 64)
	return x2 - x1
}

// A link on an inline-block covers its border box, not its margins.
func TestInlineBlockLink(t *testing.T) {
	const a = `<p>Link: <a href="https://example.com" style="display:inline-block; border: 1pt solid blue; padding: 2pt 6pt%s">Button</a>.</p>`
	plain := linkWidth(t, renderOpacityPDF(t, strings.Replace(a, "%s", "", 1)))
	margins := linkWidth(t, renderOpacityPDF(t, strings.Replace(a, "%s", "; margin: 0 20pt 0 5pt", 1)))
	if plain != margins {
		t.Errorf("the link is %g wide without margins, %g with", plain, margins)
	}
}

// The text of an inline-block is part of the paragraph's structure element.
func TestInlineBlockStructure(t *testing.T) {
	root, pdf := renderTagged(t, t.TempDir(), `<html lang="en"><body><p>Press <kbd style="display:inline-block; border: 1pt solid black">Ctrl</kbd> now.</p></body></html>`, document.FormatPDFUA2)
	checkMarkedContent(t, pdf)
	p := findSE(root, "p")
	if p == nil {
		t.Fatal("no p")
	}
	if p.ActualText != "Press Ctrl now." {
		t.Errorf("ActualText %q", p.ActualText)
	}
}
