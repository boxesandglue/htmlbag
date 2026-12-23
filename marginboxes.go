package htmlbag

import (
	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/node"
	"github.com/boxesandglue/boxesandglue/frontend"
)

// marginBoxNames lists the sixteen page margin boxes in the painting order
// of CSS Paged Media 3 §5.2, clockwise from the top left corner.
var marginBoxNames = []string{"top-left-corner", "top-left", "top-center", "top-right", "top-right-corner", "right-top", "right-middle", "right-bottom", "bottom-right-corner", "bottom-right", "bottom-center", "bottom-left", "bottom-left-corner", "left-bottom", "left-middle", "left-top"}

// marginBoxDefaults holds the text-align and vertical-align of a margin box
// whose rule sets none (CSS Paged Media 3 §5.3, the table of margin boxes).
var marginBoxDefaults = map[string]struct {
	halign frontend.HorizontalAlignment
	valign frontend.VerticalAlignment
}{
	"top-left-corner":     {frontend.HAlignRight, frontend.VAlignMiddle},
	"top-left":            {frontend.HAlignLeft, frontend.VAlignMiddle},
	"top-center":          {frontend.HAlignCenter, frontend.VAlignMiddle},
	"top-right":           {frontend.HAlignRight, frontend.VAlignMiddle},
	"top-right-corner":    {frontend.HAlignLeft, frontend.VAlignMiddle},
	"right-top":           {frontend.HAlignCenter, frontend.VAlignTop},
	"right-middle":        {frontend.HAlignCenter, frontend.VAlignMiddle},
	"right-bottom":        {frontend.HAlignCenter, frontend.VAlignBottom},
	"bottom-right-corner": {frontend.HAlignLeft, frontend.VAlignMiddle},
	"bottom-right":        {frontend.HAlignRight, frontend.VAlignMiddle},
	"bottom-center":       {frontend.HAlignCenter, frontend.VAlignMiddle},
	"bottom-left":         {frontend.HAlignLeft, frontend.VAlignMiddle},
	"bottom-left-corner":  {frontend.HAlignRight, frontend.VAlignMiddle},
	"left-bottom":         {frontend.HAlignCenter, frontend.VAlignBottom},
	"left-middle":         {frontend.HAlignCenter, frontend.VAlignMiddle},
	"left-top":            {frontend.HAlignCenter, frontend.VAlignTop},
}

// marginBoxTrack is a side of the page with its three margin boxes: start,
// center and end, left to right or top to bottom.
type marginBoxTrack struct {
	names    [3]string
	vertical bool
}

var marginBoxTracks = []marginBoxTrack{
	{[3]string{"top-left", "top-center", "top-right"}, false},
	{[3]string{"bottom-left", "bottom-center", "bottom-right"}, false},
	{[3]string{"left-top", "left-middle", "left-bottom"}, true},
	{[3]string{"right-top", "right-middle", "right-bottom"}, true},
}

// marginBoxSize is what a margin box asks for along its track, as outer
// sizes (margin box of CSS, with margins, borders and padding): a fixed size
// when the rule sets width (height in a vertical track), otherwise its
// min-content and max-content size. A box that is not generated takes no
// room.
type marginBoxSize struct {
	generated bool
	fixed     bool
	size      bag.ScaledPoint
	min, max  bag.ScaledPoint
}

// auto reports whether the box takes its size from the room it gets.
func (m marginBoxSize) auto() bool {
	return m.generated && !m.fixed
}

// bounds returns the least and the most room the box asks for.
func (m marginBoxSize) bounds() (bag.ScaledPoint, bag.ScaledPoint) {
	switch {
	case !m.generated:
		return 0, 0
	case m.fixed:
		return m.size, m.size
	}
	return m.min, m.max
}

// share is a fraction of the flex space, computed without overflowing.
func share(flex bag.ScaledPoint, part, whole bag.ScaledPoint) bag.ScaledPoint {
	return bag.ScaledPoint(float64(flex) * float64(part) / float64(whole))
}

// flexTwo divides avail between the boxes x and y (CSS Paged Media 3
// §5.3.2.3). A box with a fixed size keeps it and the other one gets the
// rest. Two auto boxes share the flex space in proportion to their
// max-content sizes when both fit, else in proportion to what they ask for
// beyond their min-content sizes, else they shrink in proportion to their
// min-content sizes.
func flexTwo(x, y marginBoxSize, avail bag.ScaledPoint) (bag.ScaledPoint, bag.ScaledPoint) {
	xlo, xhi := x.bounds()
	ylo, yhi := y.bounds()
	switch {
	case !x.auto() && !y.auto():
		return xlo, ylo
	case !x.auto():
		return xlo, max(0, avail-xlo)
	case !y.auto():
		return max(0, avail-ylo), ylo
	}
	var xs bag.ScaledPoint
	sumMax, sumMin := xhi+yhi, xlo+ylo
	switch {
	case sumMax == 0:
		xs = avail / 2
	case sumMax <= avail:
		xs = xhi + share(avail-sumMax, xhi, sumMax)
	case sumMin < avail:
		xs = xlo + share(avail-sumMin, xhi-xlo, sumMax-sumMin)
	case sumMin == 0:
		xs = avail / 2
	default:
		xs = xlo + share(avail-sumMin, xlo, sumMin)
	}
	return xs, avail - xs
}

// resolveMarginTrack returns the outer sizes of the three boxes a (start), b
// (center) and c (end) of a track avail long, by CSS Paged Media 3 §5.3.2:
// without a center box the other two share the track. A center box is
// centered: it shares the track with an imaginary box twice as large as the
// larger of the other two, which then get half of what is left each.
func resolveMarginTrack(a, b, c marginBoxSize, avail bag.ScaledPoint) (bag.ScaledPoint, bag.ScaledPoint, bag.ScaledPoint) {
	if !b.generated {
		sa, sc := flexTwo(a, c, avail)
		return sa, 0, sc
	}
	alo, ahi := a.bounds()
	clo, chi := c.bounds()
	ac := marginBoxSize{generated: true, fixed: !a.auto() && !c.auto()}
	if ac.fixed {
		ac.size = 2 * max(alo, clo)
	} else {
		ac.min, ac.max = 2*max(alo, clo), 2*max(ahi, chi)
	}
	sb, _ := flexTwo(b, ac, avail)
	side := max(0, (avail-sb)/2)
	sideOf := func(m marginBoxSize) bag.ScaledPoint {
		switch {
		case !m.generated:
			return 0
		case m.fixed:
			return m.size
		}
		return side
	}
	return sideOf(a), sb, sideOf(c)
}

// placeInTrack returns the offsets of three boxes of the given sizes in a
// track avail long: the first at its start, the second centered, the third
// at its end.
func placeInTrack(sa, sb, sc, avail bag.ScaledPoint) (bag.ScaledPoint, bag.ScaledPoint, bag.ScaledPoint) {
	return 0, (avail - sb) / 2, avail - sc
}

// marginBoxContentWidths returns the min-content and max-content width of
// the lines vlAt sets, at a measure of one point and at the measure wide. ok
// is false when the widths cannot be read off the lines.
func marginBoxContentWidths(vlAt func(bag.ScaledPoint) (*node.VList, error), wide bag.ScaledPoint) (bag.ScaledPoint, bag.ScaledPoint, bool) {
	vl, err := vlAt(wide)
	if err != nil || vl == nil {
		return 0, 0, false
	}
	maxContent, ok := lineFitWidth(vl.List, wide)
	if !ok {
		return 0, 0, false
	}
	vl, err = vlAt(bag.Factor)
	if err != nil || vl == nil {
		return 0, 0, false
	}
	minContent, ok := lineFitWidth(vl.List, bag.Factor)
	if !ok {
		return 0, 0, false
	}
	return min(minContent, maxContent), maxContent, true
}
