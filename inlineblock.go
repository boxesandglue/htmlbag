package htmlbag

import (
	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/node"
	"github.com/boxesandglue/boxesandglue/frontend"
	"golang.org/x/net/html"
)

// isInlineBlock reports whether item is an inline-block (CSS 2.1 §9.2.4): an
// element with display: inline-block that is laid out as a block and sits in
// its line as one atomic box, see collectHorizontalNodes.
//
// A replaced element (an image, an SVG, a formula, a barcode, a form control)
// is atomic in its line anyway and keeps its own path, as do a <br> and the
// table parts, whose display follows from the tag. A float and an absolutely
// positioned or running element are taken out of the line, CSS makes them a
// block (CSS 2.1 §9.7).
func isInlineBlock(item *HTMLItem) bool {
	if item == nil || item.Typ != html.ElementNode || item.Styles.Get("display") != "inline-block" {
		return false
	}
	switch item.Data {
	case "img", "svg", "math", "barcode", "input", "select", "textarea", "br",
		"table", "caption", "colgroup", "col", "thead", "tbody", "tfoot", "tr", "td", "th",
		inlineNodeElement:
		return false
	}
	if f := item.Styles.Get("float"); f != "" && f != "none" {
		return false
	}
	return !isPositionedElement(item) && runningElementName(item) == ""
}

// attrInlineBlock is the attribute of the VList an inline-block is set in. It
// holds the Text of the block, whose text is part of the text of the
// paragraph, see extractTextContent.
const attrInlineBlock = "_inlineBlock"

// inlineBlockText returns the Text of the block n is an inline-block of.
func inlineBlockText(n node.Node) (*frontend.Text, bool) {
	vl, ok := n.(*node.VList)
	if !ok || vl.Attributes == nil {
		return nil, false
	}
	te, ok := vl.Attributes[attrInlineBlock].(*frontend.Text)
	return te, ok
}

// newInlineBlock returns the VList that stands for the inline-block te, the
// block Output made of the element, in the line. Its size depends on the
// width of the paragraph: it is set by resolveDeferredSizing, see
// formatInlineBlock.
func (cb *CSSBuilder) newInlineBlock(te *frontend.Text, align replacedAlign) *node.VList {
	vl := node.NewVList()
	vl.Attributes = node.H{"origin": "inline-block", attrInlineBlock: te}
	setDeferredFormatter(vl, func(wd bag.ScaledPoint) (*node.VList, error) {
		return cb.formatInlineBlock(te, align, wd)
	})
	return vl
}

// inlineBlockMargins returns the left and the right margin of the
// inline-block te.
func inlineBlockMargins(te *frontend.Text) (bag.ScaledPoint, bag.ScaledPoint) {
	ml, _ := te.Settings[frontend.SettingMarginLeft].(bag.ScaledPoint)
	mr, _ := te.Settings[frontend.SettingMarginRight].(bag.ScaledPoint)
	return ml, mr
}

// inlineBlockMargin returns a side margin of an inline-block, a box as wide
// as the margin, or nil for none. A box, not a kern, so that a line break
// beside it does not take it away, and outside the box of the element, so
// that a link on it covers the border box only.
func inlineBlockMargin(wd bag.ScaledPoint) node.Node {
	if wd == 0 {
		return nil
	}
	k := node.NewKern()
	k.Kern = wd
	hl := node.Hpack(k)
	hl.Attributes = node.H{"origin": "inline-block margin"}
	return hl
}

// inlineBlockMaxMeasure is the widest an inline-block is set at to measure
// it. The max-content probe of a table cell asks for bag.MaxSP.
var inlineBlockMaxMeasure = bag.MustSP("10000pt")

// formatInlineBlock sets the inline-block te for a paragraph wd wide.
//
// Without a width of its own the block shrinks to fit (CSS 2.1 §10.3.9):
// min(max-content, max(min-content, wd)). A width of at most 5pt is the
// min-content probe of a table cell, the block is then as narrow as its
// longest word.
//
// The box stands in the line on the baseline of its last line (CSS 2.1
// §10.8.1): its height is what is above that baseline, its depth the rest.
// Without a line in it, the bottom margin edge is on the baseline. Its
// margins take room around the border box, which carries the background,
// the border, the opacity and the transform of the element. vertical-align
// moves the margin box.
//
// The block is no structure element of its own: its content belongs to the
// element of the paragraph, as the content of an inline element does.
func (cb *CSSBuilder) formatInlineBlock(te *frontend.Text, align replacedAlign, wd bag.ScaledPoint) (*node.VList, error) {
	wd = min(wd, inlineBlockMaxMeasure)
	savedTagging := cb.enableTagging
	cb.enableTagging = false
	defer func() { cb.enableTagging = savedTagging }()

	margin := func(k frontend.SettingType) bag.ScaledPoint {
		m, _ := te.Settings[k].(bag.ScaledPoint)
		return m
	}
	mt, mb := margin(frontend.SettingMarginTop), margin(frontend.SettingMarginBottom)
	ml, mr := inlineBlockMargins(te)

	// A percentage width refers to the paragraph, the room to shrink into
	// is what the margins leave of it.
	if w, ok := te.Settings[frontend.SettingWidth].(string); !ok || w == "auto" {
		wd = cb.shrinkToFit(te, wd-ml-mr)
	}
	box, err := cb.CreateVlist(te, wd)
	if err != nil || box == nil {
		return box, err
	}

	total := box.Height + box.Depth
	above := total
	if bl, ok := lastBaseline(box); ok {
		above = bl
	}
	box.Height, box.Depth = above, total-above

	// The top and bottom margins are kerns above and below the box, the
	// side margins are boxes of their own beside it, see inlineBlockMargin.
	var head node.Node = box
	if mt != 0 {
		k := node.NewKern()
		k.Kern = mt
		head = node.InsertBefore(head, box, k)
	}
	if mb != 0 {
		k := node.NewKern()
		k.Kern = mb
		node.InsertAfter(head, box, k)
	}
	vl := node.NewVList()
	vl.Attributes = node.H{"origin": "inline-block"}
	vl.List = head
	vl.Width = box.Width
	vl.Height = mt + above
	vl.Depth = total - above + mb
	align.apply(&vl.Height, &vl.Depth)
	return vl, nil
}

// shrinkToFit returns the width of the inline-block te without a width of its
// own in a paragraph wd wide, see formatInlineBlock.
func (cb *CSSBuilder) shrinkToFit(te *frontend.Text, wd bag.ScaledPoint) bag.ScaledPoint {
	minContent := func() bag.ScaledPoint {
		if fit, ok := cb.fitWidth(te, bag.Factor); ok {
			return fit
		}
		return wd
	}
	if wd <= bag.MustSP("5pt") {
		return minContent()
	}
	maxContent, ok := cb.fitWidth(te, min(2*wd, inlineBlockMaxMeasure))
	if !ok {
		return wd
	}
	if maxContent <= wd {
		return maxContent
	}
	return max(wd, minContent())
}

// lastBaseline returns the distance from the top of the box vl to the
// baseline of its last line, and false if it has none. It goes through the
// lists a block is made of and through the border and padding wrapper
// HTMLBorder packs, as lineFitWidth does.
func lastBaseline(vl *node.VList) (bag.ScaledPoint, bool) {
	var y, found bag.ScaledPoint
	ok := false
	for n := vl.List; n != nil; n = n.Next() {
		switch t := n.(type) {
		case *node.VList:
			if bl, has := lastBaseline(t); has {
				found, ok = y+bl, true
			}
			y += t.Height + t.Depth
		case *node.HList:
			if bl, has := hlistBaseline(t); has {
				found, ok = y+bl, true
			}
			y += t.Height + t.Depth
		case *node.Kern:
			y += t.Kern
		case *node.Glue:
			y += t.Width
		case *node.Rule:
			y += t.Height + t.Depth
		}
	}
	return found, ok
}

// hlistBaseline returns the distance from the top of hl to the baseline of
// the last line in it: hl itself if it is a line, the last line of the block
// inside a padding wrapper.
func hlistBaseline(hl *node.HList) (bag.ScaledPoint, bool) {
	switch origin, _ := hl.Attributes["origin"].(string); origin {
	case "line":
		return hl.Height, true
	case "hpack padding":
		var found bag.ScaledPoint
		ok := false
		for n := hl.List; n != nil; n = n.Next() {
			if vl, isVL := n.(*node.VList); isVL {
				if bl, has := lastBaseline(vl); has {
					// A VList in an HList stands with its baseline on that
					// of the HList.
					found, ok = hl.Height-vl.Height+bl, true
				}
			}
		}
		return found, ok
	}
	return 0, false
}
