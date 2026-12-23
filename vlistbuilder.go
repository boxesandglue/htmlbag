package htmlbag

import (
	"strings"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/color"
	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/backend/node"
	"github.com/boxesandglue/boxesandglue/frontend"
	"golang.org/x/net/html"
)

// CreateVlist builds a vlist (a vertical list) from the Text object.
func (cb *CSSBuilder) CreateVlist(te *frontend.Text, wd bag.ScaledPoint) (*node.VList, error) {
	vl, err := cb.buildVlistInternal(te, wd)
	if err != nil {
		return nil, err
	}
	return vl, nil
}

// isWhitespaceOnly returns true if the Text element contains only whitespace strings.
func isWhitespaceOnly(te *frontend.Text) bool {
	for _, itm := range te.Items {
		switch t := itm.(type) {
		case string:
			if strings.TrimSpace(t) != "" {
				return false
			}
		case *frontend.Text:
			if !isWhitespaceOnly(t) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (cb *CSSBuilder) buildVlistInternal(te *frontend.Text, wd bag.ScaledPoint) (*node.VList, error) {
	settings := te.Settings

	// Capture-and-strip the settingLangTag sentinel (an explicit lang=
	// switch on this element) before any formatting: frontend's strict
	// settings switch rejects unknown types. The PDF/UA tagging blocks
	// below stamp it as /Lang on the element's structure element. The
	// deferred restore keeps table measurement re-formatting idempotent.
	langTag, hasLangTag := settings[settingLangTag].(string)
	if hasLangTag {
		delete(settings, settingLangTag)
		defer func() { settings[settingLangTag] = langTag }()
	}

	if vlid, ok := settings[frontend.SettingPrerenderedVListID].(string); ok && len(te.Items) == 0 {
		return cb.placeholderBox(te, vlid), nil
	}

	// If a CSS width is specified, use it instead of the inherited width.
	if sWd, ok := settings[frontend.SettingWidth]; ok {
		if wdStr, ok := sWd.(string); ok {
			wd = ParseRelativeSize(wdStr, wd, wd)
		}
	}

	// SHALLOW extract: only direct insertMarkers in te.Items (no recursion
	// into nested *frontend.Text). Catches block-level markers that sit
	// as siblings of paragraph subtrees in a body container; inline
	// markers (footnote inside a span inside a <p>) stay nested and are
	// caught by the paragraph-branch's deep extractFootnotes below. A
	// footnote is not attached to the block: its call carries a marker
	// into the line that holds it, and the page builder commits it with
	// that line (insertsOnNode).
	if _, err := cb.extractFootnotesShallow(te, wd); err != nil {
		return nil, err
	}
	// A block-level page float becomes a blockInsert, which the block after
	// it carries to the page (attrFlowInserts): the float goes to the page
	// that holds its place in the flow.
	for _, class := range [...]InsertClass{InsertFloatTop, InsertFloatBottom} {
		if err := cb.extractFloatsShallow(te, wd, class); err != nil {
			return nil, err
		}
	}

	// Get padding-left from this element. It gets stamped onto the
	// container VList as PadLeft so the backend renderer shifts every
	// child (HList line or nested VList) to the right by that amount —
	// CSS-conformant block-content indentation.
	var paddingLeft bag.ScaledPoint
	if pl, ok := settings[frontend.SettingPaddingLeft]; ok {
		paddingLeft = pl.(bag.ScaledPoint)
	}
	// padding-right narrows the content area on the right (no shift, no
	// stamp). Without border/background the visual padding is invisible
	// but the line-break width must still respect it — otherwise a
	// `<ul>` with padding-inline-start resolved to padding-right (under
	// `direction: rtl`) renders text up to the page margin and the
	// outside marker drifts past the gutter.
	var paddingRight bag.ScaledPoint
	if pr, ok := settings[frontend.SettingPaddingRight]; ok {
		paddingRight = pr.(bag.ScaledPoint)
	}

	if isBox, ok := settings[frontend.SettingBox]; ok && isBox.(bool) {
		// PDF/UA: push a container structure element for this block
		var containerSE *document.StructureElement
		var savedStructureCurrent *document.StructureElement
		if cb.enableTagging {
			// An <img> with display: block gets its Figure from the leaf
			// branch below, with the BBox and the content. A Figure
			// around it would say the Alt twice.
			if tag, ok := settings[frontend.SettingDebug].(string); ok && tag != "img" {
				if canonical := canonicalRoleForTag(tag); canonical != "" {
					// A <figure> with blocks inside, such as a figcaption,
					// groups them: the image in it is a Figure of its own
					// with the Alt, and a Figure around the caption would
					// hide it behind that Alt.
					// Sect, not Div: ISO 32005 sees through a Div, and
					// a Caption in it would count as the child of the
					// element around the figure.
					if tag == "figure" {
						canonical = "Sect"
					}
					containerSE = cb.structElem(structKey{source: te}, canonical)
					// lang= switch on the container (e.g. a fenced div
					// with lang=en in a German document) → /Lang; the
					// structure tree inherits it to all children.
					containerSE.Lang = langTag
					id, _ := settings[frontend.SettingElementID].(string)
					cb.registerDestination(id, containerSE)
					addChild(cb.structureCurrent, containerSE)
					savedStructureCurrent = cb.structureCurrent
					cb.structureCurrent = containerSE
					// LI must contain LBody (PDF/UA 7.2)
					if canonical == "LI" {
						lbody := cb.structElem(structKey{source: te, part: "LBody"}, "LBody")
						addChild(containerSE, lbody)
						cb.structureCurrent = lbody
					}
					// PDF 1.7 §14.8.5.4: L elements should declare
					// /ListNumbering. PAC and matterhorn linters warn
					// otherwise. The HTML tag is sufficient to pick the
					// browser default; a CSS list-style-type override can
					// be threaded through a dedicated setting later.
					if canonical == "L" {
						switch tag {
						case "ol":
							containerSE.ListNumbering = "Decimal"
						case "ul":
							containerSE.ListNumbering = "Disc"
						}
					}
				}
			}
		}
		// If this box container has a prepend (e.g., list bullet or an
		// initial-letter box), pass it to the first child Text element so
		// FormatParagraph can render it. An initial letter also carries
		// the first-rows indent that carves out its corner.
		if prep, ok := settings[frontend.SettingPrepend]; ok {
			for _, itm := range te.Items {
				if t, ok := itm.(*frontend.Text); ok {
					t.Settings[frontend.SettingPrepend] = prep
					if il, ok := settings[frontend.SettingIndentLeft]; ok {
						if rows, ok := settings[frontend.SettingIndentLeftRows].(int); ok && rows > 0 {
							t.Settings[frontend.SettingIndentLeft] = il
							t.Settings[frontend.SettingIndentLeftRows] = rows
						}
					}
					break
				}
			}
		}

		// Extract border/padding values for this container
		hv := settingsToHTMLValues(settings)
		hasBorderOrBg := hv.boxed()

		// Calculate effective width for children
		childBaseWidth := wd
		if hasBorderOrBg {
			// HTMLBorder will handle all padding and borders visually
			childBaseWidth = wd - hv.BorderLeftWidth - hv.BorderRightWidth - hv.PaddingLeft - hv.PaddingRight
		}

		// The content box the children are laid out in: wd minus the padding
		// for a bare container, which shifts each child by its padding-left,
		// and childBaseWidth for a bordered one, whose padding HTMLBorder puts
		// around the children. Floats are placed in it and their bands are
		// measured from its edges.
		contentWd, contentX := childBaseWidth, bag.ScaledPoint(0)
		// What lies between this container's edges and its content box.
		ownLeft, ownRight, ownTop := paddingLeft, paddingRight, hv.PaddingTop
		if hasBorderOrBg {
			ownLeft = hv.BorderLeftWidth + hv.PaddingLeft
			ownRight = hv.BorderRightWidth + hv.PaddingRight
			ownTop = hv.BorderTopWidth + hv.PaddingTop
		} else {
			contentWd -= paddingLeft + paddingRight
			contentX = paddingLeft
		}

		vls := node.NewVList()
		vls.Attributes = node.H{"origin": "buildVListInternal"}

		// This container may itself be sitting in a float's band. Its border
		// and padding are under the float already, so the band moves into the
		// content box and is passed down from there: the lines of the children
		// keep clear of the float, and a border or background runs on under it,
		// as in CSS. A child with display: flow-root is narrowed as a whole
		// instead, by the container it sits in.
		defer captureFloatSettings(settings)()
		inheritedBands := takeBandStamp(settings).within(ownLeft, ownRight, ownTop)

		// Track previous element's margin-bottom for margin collapsing
		var prevMarginBottom bag.ScaledPoint
		// floatSpentMargin is the part of the pending collapsed margin a
		// float has already laid out below the previous child (see the
		// float branch); the next in-flow child adds only the rest.
		var floatSpentMargin bag.ScaledPoint
		// floatMarginKern is the margin kern laid out before a float, until
		// the next in-flow child says which margin-top it ends in.
		var floatMarginKern *node.Kern
		// inFlowSeen is set once a child in flow has been laid out.
		var inFlowSeen bool

		// The bands floats left behind, by side, if the container is inside
		// any. See float.go: the float itself is painted and leaves the
		// vertical flow; the band is what keeps the content after it clear.
		var bands floatBands
		// hanger is the band of a float with no footprint in the text (a
		// margin note pulled out of the block by a negative margin). It
		// narrows nothing, so it lives beside the text-narrowing bands: a note
		// and a figure written one after the other both start level with the
		// paragraph they precede, as they would in a browser. All the hanger
		// does is keep the container tall enough to hold its box.
		var hanger *floatBand

		for _, side := range [...]string{"left", "right"} {
			inherited := inheritedBands.left
			if side == "right" {
				inherited = inheritedBands.right
			}
			// Carried as live bands rather than stamped on every child at
			// once: a band shortens as the children fill it, so only the
			// children the float actually covers are narrowed, and a `clear`
			// among them ends it like any other.
			for _, ib := range inherited {
				*bands.of(side) = append(*bands.of(side), &floatBand{
					side:      side,
					inset:     ib.inset,
					edge:      ib.edge,
					remaining: ib.height,
					inherited: true,
				})
			}
		}

		// advance moves the cursor down by h past every live band.
		advance := func(h bag.ScaledPoint) {
			bands.consume(h)
			if hanger != nil && !hanger.consume(h) {
				hanger = nil
			}
		}
		// skipBand moves the cursor past whatever is left of a live band, so
		// that what comes next starts below the float rather than beside it.
		// The other bands pass by as much. The caller drops its reference to
		// the band.
		skipGap := func(gap bag.ScaledPoint, origin string) {
			if gap > 0 {
				k := node.NewKern()
				k.Kern = gap
				k.Attributes = node.H{"origin": origin}
				vls.List = node.InsertAfter(vls.List, node.Tail(vls.List), k)
				vls.Height += gap
				advance(gap)
			}
		}
		skipBand := func(b *floatBand, origin string) {
			skipGap(b.gap(), origin)
		}
		// skipSide is skipBand for every band on one side, which it empties.
		skipSide := func(side *[]*floatBand, origin string) {
			if bs := *side; len(bs) > 0 {
				*side = nil
				skipGap(gapOf(bs), origin)
			}
		}

		// pendingIns are the page floats and positioned elements met since
		// the last block. They go with the next block (attrFlowInserts),
		// so they come to the page that holds their place in the flow.
		// lastCarrier is the last block that can take them. A table cannot:
		// it commits its inserts with its last rows.
		var pendingIns []*Insert
		var lastCarrier *node.VList

		te.Items = cb.liftLeadingFloats(te.Items)
		cb.passTrimDown(te)
		for i, itm := range te.Items {
			if bi, ok := itm.(blockInsert); ok {
				pendingIns = append(pendingIns, bi.ins)
				continue
			}
			for _, side := range [...]*[]*floatBand{&bands.left, &bands.right} {
				if len(*side) > 0 && clearsBand(itm, (*side)[0]) {
					skipSide(side, "clear")
				}
			}
			if hanger != nil && clearsBand(itm, hanger) {
				skipBand(hanger, "clear")
				hanger = nil
			}
			if side, float, isFloat := floatSideOf(itm); isFloat {
				box, err := cb.buildFloat(float, contentWd)
				if err != nil {
					return nil, err
				}
				if box != nil && box.Width > 0 {
					// A float opening while floats are live stands beside them
					// (CSS 2.1 §9.5.1): past the margin box of those on its
					// own side, across from those on the other, as long as
					// the text keeps room between them. Where it does not,
					// it goes down past the float that ends first, and on
					// until it fits. CSS moves only the float down; here the
					// content after it goes down with it, as below a float
					// that leaves no room beside it. A float without a
					// footprint and one that narrows the text do not
					// compete, so those two share their position; two of the
					// former stack.
					footprint := floatFootprint(side, box.Width, cb.marginsOf(float), cb.pageIsRight())
					narrows := footprint > 0
					var stack bag.ScaledPoint
					if narrows {
						physical := resolveFloatSide(side, cb.pageIsRight())
						for {
							stack = stackEdge(*bands.of(physical))
							if !bands.live() || stack+footprint+textInset(*bands.opposite(physical)) < contentWd {
								break
							}
							skipBand(bands.first(), "float")
						}
					} else if hanger != nil {
						skipBand(hanger, "float")
						hanger = nil
					}
					// The float sits below the previous sibling's bottom
					// margin, where a browser puts it: that margin is laid
					// out before the float, and the next sibling's top margin
					// collapses with it, so a float between two blocks with
					// equal margins starts level with the block after it. Left
					// above the margin, the float's offset to that block would
					// depend on whatever the margins around it happen to be.
					// A float lifted from the start of a paragraph belongs at
					// the top of the paragraph's first line, so below the
					// paragraph's own top margin too.
					var floatMargin bag.ScaledPoint
					if i > 0 {
						floatMargin = prevMarginBottom
					}
					// Before the first child in flow, at the top of a container
					// with nothing above its content, that child's top margin
					// would collapse through the container in a browser and
					// take the float down with it. Here it stays inside the
					// container, so the float goes below it, level with the
					// child, as a float lifted out of a paragraph does.
					if !inFlowSeen && ownTop == 0 && !hasBorderOrBg {
						if mt := nextInFlowMarginTop(te.Items[i+1:]); mt > floatMargin {
							floatMargin = mt
						}
					}
					if p := cb.liftedFloats[itm]; p != nil {
						if mt, ok := p.Settings[frontend.SettingMarginTop].(bag.ScaledPoint); ok && mt > floatMargin {
							floatMargin = mt
						}
					}
					if floatMargin > floatSpentMargin {
						k := node.NewKern()
						k.Kern = floatMargin - floatSpentMargin
						k.Attributes = node.H{"origin": "margin", attrMarginTop: bag.ScaledPoint(0)}
						vls.List = node.InsertAfter(vls.List, node.Tail(vls.List), k)
						vls.Height += k.Kern
						advance(k.Kern)
						floatSpentMargin = floatMargin
						floatMarginKern = k
					}
					// The float, not the item it arrived in: a replaced element
					// comes wrapped in an anonymous inline run whose margins are
					// its own, which is to say zeros.
					opened := openBand(vls, box, side, contentX, contentWd, stack, cb.marginsOf(float), cb.pageIsRight())
					if narrows && opened.inset >= contentWd {
						// No room beside the float: the content after it goes
						// below it (CSS 2.1 §9.5), as after a clear, rather
						// than into a column of no width.
						skipBand(opened, "float without room beside it")
						continue
					}
					if narrows {
						*bands.of(opened.side) = append(*bands.of(opened.side), opened)
					} else {
						hanger = opened
					}
					continue
				}
			}
			clearBandStamp(itm)
			// Remembered before the child is built: the band may be spent by
			// the time it is, and the mark is about how it was built.
			inBand := bands.live()
			heightBefore, depthBefore := vls.Height, vls.Depth
			switch t := itm.(type) {
			case *frontend.Text:
				// Skip whitespace-only text elements (e.g. whitespace
				// between </ul> and </li> in the HTML tree).
				if _, hasTag := t.Settings[frontend.SettingDebug]; !hasTag && isWhitespaceOnly(t) {
					continue
				}
				inFlowSeen = true

				// Get margin-top of current element
				var curMarginTop bag.ScaledPoint
				if mt, ok := t.Settings[frontend.SettingMarginTop]; ok {
					curMarginTop = mt.(bag.ScaledPoint)
				}

				// Calculate collapsed margin (CSS margin collapsing)
				var marginGlue bag.ScaledPoint
				if i == 0 {
					// First element: use margin-top only
					marginGlue = curMarginTop
				} else {
					// Collapsed margin: max of previous bottom and current top
					marginGlue = bag.Max(prevMarginBottom, curMarginTop)
				}
				// A float before this child already laid out part of the
				// collapsed margin; only the rest is added here.
				marginGlue -= floatSpentMargin
				floatSpentMargin = 0
				if floatMarginKern != nil {
					floatMarginKern.Attributes[attrMarginTop] = curMarginTop
					floatMarginKern = nil
				}

				// Insert margin kern if needed
				if marginGlue > 0 {
					k := node.NewKern()
					k.Kern = marginGlue
					k.Attributes = node.H{"origin": "margin", attrMarginTop: curMarginTop}
					vls.List = node.InsertAfter(vls.List, node.Tail(vls.List), k)
					vls.Height += marginGlue
				}

				// The bands, moved into the child's box: its side margins and
				// the margin just laid out above it are under the float
				// already. A child with display: flow-root establishes its own
				// formatting context and keeps clear of the float as a whole
				// (CSS 2.1 §9.5): it is set that much narrower beside it, over
				// its full height, and passes no band on.
				ml, _ := t.Settings[frontend.SettingMarginLeft].(bag.ScaledPoint)
				mr, _ := t.Settings[frontend.SettingMarginRight].(bag.ScaledPoint)
				stamp := bands.stamp(ml, mr, max(marginGlue, 0))
				var asideLeft, asideRight bag.ScaledPoint
				if isFlowRoot(t) {
					asideLeft, asideRight = widest(stamp.left), widest(stamp.right)
				} else {
					stamp.put(t)
				}

				// Capture and strip the -bag-bookmark sentinel before the
				// element's Text is formatted: a leaf paragraph (<p>, <h2>…)
				// would otherwise carry the htmlbag-private SettingType into
				// frontend.FormatParagraph, whose strict switch rejects it.
				// The captured value is consumed by the outline-annotation
				// block below (after the VList is built).
				bmRaw, _ := t.Settings[settingBookmark].(string)
				delete(t.Settings, settingBookmark)

				var vl *node.VList
				if dbg, ok := t.Settings[frontend.SettingDebug].(string); ok && dbg == "table" {
					// CSS border/padding/background declared on the <table>
					// element itself are not handled inside buildTable
					// (which only paints cell borders). Wrap the resulting
					// VList with HTMLBorder so they render around the whole
					// table (CSS 2.1 §17.6, separated borders model).
					tableHv := settingsToHTMLValues(t.Settings)
					if !tableBorderInWrapper(t.Settings) {
						// Collapsing model: the edge cells draw the
						// table's border.
						tableHv.BorderTopWidth, tableHv.BorderRightWidth = 0, 0
						tableHv.BorderBottomWidth, tableHv.BorderLeftWidth = 0, 0
					}
					wrapTable := tableHv.boxed()
					// The table sits in the container's content box, as
					// every other child does (padding without a border or
					// background is a shift, as in the branch below).
					avail := childBaseWidth
					var padShift bag.ScaledPoint
					if !hasBorderOrBg {
						avail -= paddingLeft + paddingRight
						padShift = paddingLeft
					}
					tableWidth := avail
					// A table without a width takes the room its side
					// margins leave (CSS 2.1 §10.3.3); a percentage still
					// refers to the full width.
					ml, _ := t.Settings[frontend.SettingMarginLeft].(bag.ScaledPoint)
					if _, ok := t.Settings[frontend.SettingWidth]; !ok {
						mr, _ := t.Settings[frontend.SettingMarginRight].(bag.ScaledPoint)
						tableWidth -= ml + mr
					}
					if wrapTable {
						tableWidth -= tableHv.BorderLeftWidth + tableHv.BorderRightWidth + tableHv.PaddingLeft + tableHv.PaddingRight
					}
					var err error
					vl, err = cb.buildTable(t, tableWidth)
					if err != nil {
						return nil, err
					}
					if wrapTable {
						// The box splits as a block container with the
						// table as its only child (see planTableCut). The
						// table gets a list of its own, as HTMLBorder puts
						// the background into the one it is given.
						inner := vl
						vl = cb.HTMLBorder(node.Vpack(inner), tableHv)
						vl.SetAttribute("_splittable", true)
						vl.SetAttribute("_splittableInner", []node.Node{inner})
						vl.SetAttribute("_splittableHv", tableHv)
						vl.SetAttribute("_splittableInnerWidth", inner.Width)
						vl.SetAttribute(attrTableBox, true)
					}
					// margin-left moves the table as it moves any block, and
					// auto side margins share the room it leaves; a table
					// without a width is as wide as its content.
					mr, _ := t.Settings[frontend.SettingMarginRight].(bag.ScaledPoint)
					vl.ShiftX += padShift + ml + cb.autoMarginShift(t, vl.Width, avail-ml-mr)
					// position: relative moves it after that, as any child.
					if sx, ok := t.Settings[frontend.SettingShiftX].(bag.ScaledPoint); ok {
						vl.ShiftX += sx
					}
					// The table's own box carries its id, as a paragraph's does.
					if id, ok := t.Settings[frontend.SettingElementID].(string); ok && id != "" {
						vl.SetAttribute("id", id)
					}
				} else {
					// Two CSS shifts apply to every child of a block
					// container: the parent's padding-left (an offset
					// every child inherits) and the child's own
					// margin-left (a per-child offset). Both stack onto
					// the rendered VList's ShiftX. margin-right needs
					// only a width adjustment.
					var childMarginLeft, childMarginRight bag.ScaledPoint
					if ml, ok := t.Settings[frontend.SettingMarginLeft]; ok {
						childMarginLeft = ml.(bag.ScaledPoint)
					}
					if mr, ok := t.Settings[frontend.SettingMarginRight]; ok {
						childMarginRight = mr.(bag.ScaledPoint)
					}

					// Reduce the formatting width by padding-left so the
					// linebreaker builds lines that fit inside the
					// post-shift content area. HTMLBorder handles the
					// case with border/background.
					childWidth := contentWd - childMarginLeft - childMarginRight - asideLeft - asideRight
					var err error
					vl, err = cb.buildVlistInternal(t, childWidth)
					if err != nil {
						return nil, err
					}
					// CSS padding-left on the container shifts every
					// child to the right. margin-left on the child
					// itself stacks on top of that. A negative margin
					// moves the child left past the content edge (CSS 2.1
					// §8.3), as the width it added above assumes.
					shift := contentX + childMarginLeft + asideLeft
					// Auto side margins share the room a block's width
					// leaves, a pre-rendered box's its own; without a width
					// a block fills the line.
					if _, ok := t.Settings[frontend.SettingWidth]; ok || isPlaceholderBox(vl) {
						shift += cb.autoMarginShift(t, vl.Width, childWidth)
					}
					if shift != 0 {
						vl.ShiftX += shift
					}
					// CSS position: relative offsets — htmlbag's
					// Output() encodes left/right offsets as
					// SettingShiftX so the in-flow box keeps its
					// reservation while the painter draws it at
					// the shifted position. Stacks with the
					// padding/margin shift above.
					if sx, ok := t.Settings[frontend.SettingShiftX]; ok {
						vl.ShiftX += sx.(bag.ScaledPoint)
					}
				}
				// Propagate page-break-after to node attributes
				if pba, ok := t.Settings[frontend.SettingPageBreakAfter]; ok {
					if vl.Attributes == nil {
						vl.Attributes = node.H{}
					}
					vl.Attributes["pageBreakAfter"] = pba
				}
				if pbb, ok := t.Settings[frontend.SettingPageBreakBefore]; ok {
					if vl.Attributes == nil {
						vl.Attributes = node.H{}
					}
					vl.Attributes["pageBreakBefore"] = pbb
				}
				// page-break-inside / break-inside rides on an htmlbag-
				// private SettingType sentinel; copy it to the VList's
				// Attributes. The sentinel stays in Settings for reflow
				// rebuilds — the child is already built at this point, and
				// when the child is a leaf paragraph the leaf branch has
				// stripped its own copy before FormatParagraph ran.
				if pbi, ok := t.Settings[settingPageBreakInside]; ok {
					if vl.Attributes == nil {
						vl.Attributes = node.H{}
					}
					vl.Attributes["pageBreakInside"] = pbi
				}

				cb.placeTableDest(t, vl)
				cb.stampLineSnap(vl, t)

				if !isTable(vl) {
					addFlowInserts(vl, pendingIns)
					pendingIns = nil
					lastCarrier = vl
				} else if len(pendingIns) > 0 && lastCarrier != nil {
					addFlowInserts(lastCarrier, pendingIns)
					pendingIns = nil
				}

				vls.List = node.InsertAfter(vls.List, node.Tail(vls.List), vl)
				if vl.Width > vls.Width {
					vls.Width = vl.Width
				}
				// Vpack semantics: only the last child's depth remains the
				// container's depth; every earlier child's depth is interior
				// and belongs to the height. Under the half-leading model a
				// paragraph's depth carries L/2 plus the font depth, so
				// dropping it here made everything after a nested container
				// (blockquote > ul > li) sit one depth per level too high.
				vls.Height += vls.Depth + vl.Height
				vls.Depth = vl.Depth

				// A reflow rebuild (page width change during pagination)
				// re-runs this builder on already-registered content: skip
				// the callback and the heading/anchor registration below so
				// the collections keep their first-build entries. The page
				// builder transfers the recorded indices onto the rebuilt
				// nodes instead.
				if cb.ElementCallback != nil && !cb.reflowRebuild {
					if tag, ok := t.Settings[frontend.SettingDebug].(string); ok {
						cb.ElementCallback(ElementEvent{
							TagName:     tag,
							TextContent: extractTextContent(t),
							VList:       vl,
						})
					}
				}

				// Annotate heading / bookmarked VLists so the paginator can
				// assign page numbers and the outline builder can find them.
				// h1–h6 are recorded for the heading list / TOC unconditionally;
				// the CSS -bag-bookmark property additionally lets any element
				// enter the PDF outline (or removes an h-element from it).
				if tag, ok := t.Settings[frontend.SettingDebug].(string); ok && !cb.reflowRebuild {
					tagLevel := headingLevel(tag)
					isHeading := tagLevel > 0

					// Resolve the outline level: explicit -bag-bookmark level
					// wins, else the implicit heading level; `none` removes it.
					level, hasLevel, open, none := parseBookmark(bmRaw)
					bmLevel := tagLevel
					if hasLevel {
						bmLevel = level
					}
					if none {
						bmLevel = 0
					}

					// Record an entry when the element is a heading (for the
					// TOC, even if excluded from the outline) or when an
					// explicit -bag-bookmark gives a non-heading a level.
					if isHeading || (bmRaw != "" && bmLevel > 0) {
						if vl.Attributes == nil {
							vl.Attributes = node.H{}
						}
						vl.Attributes["_heading_idx"] = cb.headingCount
						level := ""
						if isHeading {
							level = tag
						}
						entry := HeadingEntry{
							Level:   level,
							Text:    extractTextContent(t),
							bmLevel: bmLevel,
							bmOpen:  open,
						}
						if se, ok := vl.Attributes["_heading_se"].(*document.StructureElement); ok {
							entry.SE = se
						}
						cb.Headings = append(cb.Headings, entry)
						cb.headingCount++
					}
				}

				// Restore the bookmark sentinel (captured and stripped above
				// so it cannot leak into FormatParagraph) now that the child
				// is built: a reflow rebuild at another page width must see
				// the same input again.
				if bmRaw != "" {
					t.Settings[settingBookmark] = bmRaw
				}

				// Block-level id="..." → record as an anchor target for
				// CSS target-counter() and target-text(). A heading with
				// an id ends up in both Headings and Anchors (same page
				// assignment): intentional, the CSS reference uses the
				// id while the outline uses the heading text.
				if dest, ok := t.Settings[frontend.SettingDest].(string); ok && dest != "" && !cb.reflowRebuild {
					if vl.Attributes == nil {
						vl.Attributes = node.H{}
					}
					vl.Attributes["_anchor_idx"] = cb.anchorCount
					cb.Anchors = append(cb.Anchors, AnchorEntry{
						ID:   dest,
						Text: truncateAnchorText(extractTextContent(t)),
						// Snapshotted during the HTML walk (Output); the
						// styles stack with the counter state no longer
						// exists at this point. Nil-map lookup yields nil
						// for ids without counters in scope.
						Counters: cb.anchorSnapshots[dest],
					})
					cb.anchorCount++
				}

				// Store margin-bottom for next iteration
				if mb, ok := t.Settings[frontend.SettingMarginBottom]; ok {
					prevMarginBottom = mb.(bag.ScaledPoint)
				} else {
					prevMarginBottom = 0
				}
			}
			// The advance is height + depth: a child's own depth becomes the
			// container's depth rather than its height, so the height delta
			// alone carries the PREVIOUS child's depth and misses this one's.
			childAdvance := (vls.Height + vls.Depth) - (heightBefore + depthBefore)
			// A child set beside a float is marked as such: a page break
			// between the float and the child leaves the child beside
			// nothing, and the paginator rebuilds it from the mark.
			if inBand && childAdvance > 0 {
				markInFloatBand(vls)
			}
			advance(childAdvance)
		}

		// A float taller than everything beside it extends its container rather
		// than hanging out of the bottom of it. A browser lets it overflow; this
		// engine does not paint out-of-flow content over the following flow, and
		// an overhanging float has nothing sensible to do at a page break.
		// An inherited band is the ancestor's to extend: it painted the float and
		// it is still counting this container's height against the band.
		var overhang bag.ScaledPoint
		for _, b := range append(append([]*floatBand{hanger}, bands.left...), bands.right...) {
			if b != nil && !b.inherited {
				overhang = max(overhang, b.gap())
			}
		}
		if overhang > 0 {
			k := node.NewKern()
			k.Kern = overhang
			k.Attributes = node.H{"origin": "float"}
			vls.List = node.InsertAfter(vls.List, node.Tail(vls.List), k)
			vls.Height += overhang
		}

		// Handle final margin-bottom after last element.
		if prevMarginBottom > 0 {
			if hasBorderOrBg || hv.PaddingBottom > 0 {
				// Border/padding blocks margin collapsing: add kern.
				k := node.NewKern()
				k.Kern = prevMarginBottom
				k.Attributes = node.H{"origin": "margin-bottom"}
				vls.List = node.InsertAfter(vls.List, node.Tail(vls.List), k)
				vls.Height += prevMarginBottom
			} else {
				// No border/padding: the last child's margin-bottom
				// collapses through the parent boundary (CSS margin
				// collapsing). Propagate the maximum to the parent.
				if mb, ok := te.Settings[frontend.SettingMarginBottom]; ok {
					parentMB := mb.(bag.ScaledPoint)
					if prevMarginBottom > parentMB {
						te.Settings[frontend.SettingMarginBottom] = prevMarginBottom
					}
				} else {
					te.Settings[frontend.SettingMarginBottom] = prevMarginBottom
				}
			}
		}

		// CSS height on a block (settingCSSHeight, stamped by Output()):
		// extend the box to the declared height so an empty block paints
		// its background / reserves flow space and a partially filled
		// block pushes the following flow down. Content taller than the
		// declared height keeps its natural size (min-height semantics,
		// no clipping). Runs before the vertical padding below so padding
		// stays outside the declared height (content box), matching what
		// HTMLBorder does for bordered blocks.
		if hRaw, ok := settings[settingCSSHeight]; ok {
			// The sentinel stays in Settings (no delete): the container's
			// settings never reach FormatParagraph, and a reflow rebuild at
			// another page width must see the declared height again.
			if h, ok := hRaw.(bag.ScaledPoint); ok {
				applyCSSHeight(vls, h)
			}
			if !hasBorderOrBg {
				// Without border/background HTMLBorder does not run, so
				// set the box width here (explicit width: via the
				// SettingWidth resolution at the top of this function).
				vls.Width = wd
			}
		}
		// An explicit width is the box's width (CSS 2.1 §10.3.3), not the
		// widest child: a child's margins do not count there, so an indented
		// child left the box that much narrower than it was declared.
		// auto is the initial value, so declaring it must change nothing.
		if w, ok := settings[frontend.SettingWidth].(string); ok && w != "auto" && !hasBorderOrBg {
			vls.Width = wd
		}

		// An id on a container names a destination as on a paragraph, but
		// a container never reaches FormatParagraph, where bag sets it. It
		// goes first among the children, before the paddings, the border
		// and the snapshots a split takes, so it lands at the top of the
		// container's content in its first fragment.
		if d := destNode(te); d != nil {
			vls.List = node.InsertBefore(vls.List, vls.List, d)
		}

		// CSS padding-top/bottom on a box without border/background:
		// HTMLBorder does not run, so reserve the vertical padding as
		// kerns around the children (with border/background HTMLBorder
		// adds the padding itself).
		if !hasBorderOrBg {
			if hv.PaddingTop > 0 {
				k := node.NewKern()
				k.Kern = hv.PaddingTop
				k.Attributes = node.H{"origin": "padding-top"}
				vls.List = node.InsertBefore(vls.List, vls.List, k)
				vls.Height += hv.PaddingTop
			}
			if hv.PaddingBottom > 0 {
				k := node.NewKern()
				k.Kern = hv.PaddingBottom
				k.Attributes = node.H{"origin": "padding-bottom"}
				vls.List = node.InsertAfter(vls.List, node.Tail(vls.List), k)
				vls.Height += hv.PaddingBottom
			}
			// A transparent block container (<ul>, <ol>, a plain <div>)
			// taller than the remaining page space must fragment across
			// pages like a bare paragraph does — expose the child list to
			// the paginator, mirroring the leaf branch. The zero HTMLValues
			// is the no-wrapper sentinel for outputBlockSplit. Containers
			// holding a table keep their dedicated splice paths in
			// outputGroupNodes (which the _splittable attribute would
			// disable). break-inside: avoid does not keep the container
			// out of this: the paginator moves it on whole when it fits on
			// an empty page and splits it only when it is taller, as for a
			// box with border or background (avoidBreakInside, planSplit).
			if !hasTableChild(vls.List) {
				var splittableInner []node.Node
				for n := vls.List; n != nil; n = n.Next() {
					splittableInner = append(splittableInner, n)
				}
				if len(splittableInner) > 0 {
					splittableInner = cb.cloneDecoration(vls, te, splittableInner, true, hv)
					vls.Attributes["_splittable"] = true
					vls.Attributes["_splittableInner"] = splittableInner
					vls.Attributes["_splittableHv"] = HTMLValues{}
					// The container's own packed width, not the offered
					// width: fragments must report the same box width as
					// the unsplit container, or centred content inside
					// (display math, centred paragraphs) shifts.
					vls.Attributes["_splittableInnerWidth"] = vls.Width
					// Source Text, offered width and the item index of
					// every child: lets outputBlockSplit rebuild the
					// children a page break separated from the float
					// they were set beside.
					stampItemIndices(te, vls, containerItemIdxKey)
					vls.Attributes["_splittableContainerTe"] = te
					vls.Attributes["_splittableContainerWd"] = wd
					cb.stampFragLines(vls.Attributes, te)
				}
			}
		}

		// Apply borders/background to this block container
		if hasBorderOrBg {
			vls.Width = childBaseWidth
			// Snapshot the inner children before HTMLBorder mutates the
			// list (it prepends a bg-rule and re-wraps in hpack/vpack).
			// outputBlockSplit reuses this snapshot to fragment the block
			// across pages when it's taller than the content area.
			var splittableInner []node.Node
			for n := vls.List; n != nil; n = n.Next() {
				splittableInner = append(splittableInner, n)
			}
			splittableHv := hv
			splittableInnerWidth := childBaseWidth
			// Item indices on the inner children, before HTMLBorder puts
			// another VList around them (see the bare branch above).
			stampItemIndices(te, vls, containerItemIdxKey)

			vls = cb.HTMLBorder(vls, hv)

			if len(splittableInner) > 0 {
				if vls.Attributes == nil {
					vls.Attributes = node.H{}
				}
				vls.Attributes["_splittable"] = true
				vls.Attributes["_splittableInner"] = splittableInner
				vls.Attributes["_splittableHv"] = splittableHv
				vls.Attributes["_splittableInnerWidth"] = splittableInnerWidth
				vls.Attributes["_splittableContainerTe"] = te
				vls.Attributes["_splittableContainerWd"] = wd
				cb.stampFragLines(vls.Attributes, te)
				cb.cloneDecoration(vls, te, nil, false, hv)
			}
		}

		// PDF/UA: pop structure element back to parent
		if containerSE != nil {
			cb.structureCurrent = savedStructureCurrent
			// A heading that holds a block, such as an image with
			// display: block, is a container: its element is the
			// destination of its outline entry, as for the leaf
			// (PDF/UA-2 §8.8).
			switch strings.ToUpper(containerSE.Role) {
			case "H1", "H2", "H3", "H4", "H5", "H6":
				if vls.Attributes == nil {
					vls.Attributes = node.H{}
				}
				vls.Attributes["_heading_se"] = containerSE
			}
		}

		// Page floats and positioned elements with no block after them go
		// with the last block before them, or with the container.
		if len(pendingIns) > 0 {
			if lastCarrier != nil {
				addFlowInserts(lastCarrier, pendingIns)
			} else {
				addFlowInserts(vls, pendingIns)
			}
		}
		return vls, nil
	}

	// Extract border/padding values first to calculate content width
	hv := settingsToHTMLValues(settings)

	// Reduce width by border and padding (CSS box-sizing: border-box behavior)
	contentWidth := wd - hv.BorderLeftWidth - hv.BorderRightWidth - hv.PaddingLeft - hv.PaddingRight

	// DEEP extract: nested insertMarkers (e.g. footnote inside a span
	// inside this <p>). Top-of-function shallow only caught direct
	// te.Items, so inline markers still need a recursive pass here.
	// As above, the footnotes travel with their lines.
	if _, err := cb.extractFootnotes(te, contentWidth); err != nil {
		return nil, err
	}
	// The floats too: each goes with the line that holds it.
	for _, class := range [...]InsertClass{InsertFloatTop, InsertFloatBottom} {
		if _, err := cb.extractFloats(te, contentWidth, class, true); err != nil {
			return nil, err
		}
	}
	// The page floats and positioned elements that stand between the
	// blocks of a paragraph's content go with the paragraph.
	blockIns, restoreBlockInserts := takeBlockInserts(te)
	defer restoreBlockInserts()

	// Pull inline-anchor markers out of the Text tree before the
	// paragraph builds so they don't confuse Mknodes. The indices
	// land on the resulting VList so flushInserts can stamp the page.
	inlineAnchorIndices := extractAnchorMarkers(te)

	// Resolve any DeferredSizer-marked replaced content against the
	// contentWidth that actually reaches this leaf. Sizers were attached
	// upstream (collectHorizontalNodes / similar) when the real container
	// width was not yet known; this is the canonical materialization
	// point for block flow. The cell path materializes separately at its
	// own known cell width (Phase 2+). Sizers are idempotent, so a later
	// pass at a different width re-renders correctly.
	resolveDeferredSizing(te.Items, contentWidth)

	// The side paddings belong to the box, not to its lines: the lines are
	// set at contentWidth, HTMLBorder pads around them when the box has a
	// border or background, and without one they are shifted by the
	// padding-left (lineShift below). FormatParagraph would read
	// SettingPaddingLeft as the paragraph indent, which takes the padding
	// off a second time and gives way to any other indent, such as a
	// float's band. So it never sees them; they are restored after it, as
	// a table cell's measuring passes and a page-width reflow format this
	// same Text again.
	restoreSidePadding := captureSidePadding(te)

	// Inside a float's band: the lines this paragraph contributes have to keep
	// clear of the float, which is the linebreaker's own per-row inset, a
	// staircase per side that follows the floats beside it. The row count is resolved here rather than in the container,
	// because it is the band's height divided by the leading these lines will
	// be set at — which only this point knows. The band is measured from the
	// paragraph's edges; the lines sit in its content box, with or without
	// a border.
	lineShift := hv.BorderLeftWidth + hv.PaddingLeft
	bandIndent := floatIndentFor(te.Settings, lineBox{
		left:  lineShift,
		right: hv.BorderRightWidth + hv.PaddingRight,
		top:   hv.BorderTopWidth + hv.PaddingTop,
	})
	if bandIndent.rows() > 0 {
		// The indent channel is shared with text-indent and the initial-letter
		// corner, and the band is derived per pass — so what was there before is
		// put back rather than left overwritten by a float that may not even be
		// beside this paragraph at another page width.
		defer restoreSettings(te.Settings, []frontend.SettingType{
			frontend.SettingIndentLeftSteps, frontend.SettingIndentRightSteps,
		})()
		for key, value := range bandIndent.settings() {
			te.Settings[key] = value
		}
	}

	// The background of the block is painted with its box from hv. On the
	// Text, FormatParagraph would paint it once more behind the runs.
	defer withoutParagraphBackground(te)()

	// PDF/UA: a block that holds nothing but one image is a Figure with its
	// alt text (tagged below). An image among text, or beside another image,
	// is a Figure of its own inside the element of the block, which keeps its
	// text: the /Alt of a Figure replaces its content for assistive
	// technology. The Figures go on the image nodes before FormatParagraph
	// copies them into the lines.
	hasText := strings.TrimSpace(extractTextContent(te)) != ""
	figureBlock := false
	var inlineFigures []*document.StructureElement
	if cb.enableTagging {
		tag, _ := settings[frontend.SettingDebug].(string)
		switch canonicalRoleForTag(tag) {
		case "Figure":
			// <figure> or <img> as a block is a Figure itself.
		case "P", "":
			if n := countImageAlts(te); !hasText && n == 1 {
				figureBlock = true
			} else if n > 0 {
				inlineFigures = cb.tagInlineFigures(te)
			}
		default:
			inlineFigures = cb.tagInlineFigures(te)
		}
	}
	// A block of right-to-left text with an image or a formula among the
	// text gets no ActualText, which would hide their alternate text, and
	// its content stream is in visual order. Its text runs between them
	// become elements of their own with ActualText in reading order; the
	// glyphs take them along through FormatParagraph.
	var inlineOrder []*document.StructureElement
	if cb.enableTagging && (len(inlineFigures) > 0 || containsFormula(te)) && hasRightToLeft(te) {
		tag, _ := settings[frontend.SettingDebug].(string)
		if canonical, intoParent := cb.blockRole(tag, hasText, figureBlock, len(inlineFigures) > 0); canonical != "" && canonical != "Figure" && !intoParent {
			inlineOrder = splitTextRuns(te, cb.frontend.Doc.Format)
		}
	}

	// FormatParagraph -> Mknodes handles SettingPrepend (e.g., bullet points).
	// Block-level Text that only contains inline children reaches this leaf
	// branch (HTMLNodeToText leaves SettingBox off because cur flips to
	// ModeHorizontal after inline content), so it still has the private
	// settings the box branch reads.
	restorePrivate := capturePrivateSettings(te)
	vl, _, err := cb.frontend.FormatParagraph(te, contentWidth)
	// Restored, as the side paddings are, so a reflow rebuild or a
	// FormatParagraphTail pass at another page width sees the same input.
	restorePrivate()
	restoreSidePadding()
	if err != nil {
		return nil, err
	}
	trimLines(vl, cb.trims[te])
	if cb.breakTrims[te] {
		vl.SetAttribute(attrTrimAtBreak, true)
	}
	// Attach the page-break-inside value onto the returned VList.
	// Done after FormatParagraph (and before HTMLBorder below) so the
	// attribute sits on the outermost wrapper the paginator will see —
	// matching the shape produced by the box branch.
	if pbi, ok := te.Settings[settingPageBreakInside]; ok {
		if vl.Attributes == nil {
			vl.Attributes = node.H{}
		}
		vl.Attributes["pageBreakInside"] = pbi
	}
	// Propagate page-break-before / page-break-after on leaf blocks
	// (e.g. <h1 style="break-before: page">). The box branch above does
	// this for container blocks; without the mirror here the paginator
	// never sees the forced-break attribute on simple block leaves.
	if pbb, ok := te.Settings[frontend.SettingPageBreakBefore]; ok {
		if vl.Attributes == nil {
			vl.Attributes = node.H{}
		}
		vl.Attributes["pageBreakBefore"] = pbb
	}
	if pba, ok := te.Settings[frontend.SettingPageBreakAfter]; ok {
		if vl.Attributes == nil {
			vl.Attributes = node.H{}
		}
		vl.Attributes["pageBreakAfter"] = pba
	}

	if len(inlineAnchorIndices) > 0 {
		if vl.Attributes == nil {
			vl.Attributes = node.H{}
		}
		existing, _ := vl.Attributes["_anchor_indices"].([]int)
		vl.Attributes["_anchor_indices"] = append(existing, inlineAnchorIndices...)
	}

	addFlowInserts(vl, blockIns)

	// CSS height on a leaf block: extend to the declared height before the
	// border wrap so padding/border stay outside the height (content box).
	// Content taller than the declared height keeps its natural size
	// (min-height semantics, no clipping).
	if cssHeight, _ := te.Settings[settingCSSHeight].(bag.ScaledPoint); cssHeight > 0 {
		applyCSSHeight(vl, cssHeight)
	}

	// Apply borders if any are defined
	if hv.boxed() {
		// Snapshot the inner children (typically HList lines for <pre>)
		// before HTMLBorder mutates the list. outputBlockSplit reuses this
		// snapshot to fragment the block across pages when its wrapped
		// height exceeds the content area.
		var splittableInner []node.Node
		for n := vl.List; n != nil; n = n.Next() {
			splittableInner = append(splittableInner, n)
		}
		splittableHv := hv
		splittableInnerWidth := contentWidth

		vl = cb.HTMLBorder(vl, hv)

		if len(splittableInner) > 0 {
			if vl.Attributes == nil {
				vl.Attributes = node.H{}
			}
			vl.Attributes["_splittable"] = true
			vl.Attributes["_splittableInner"] = splittableInner
			vl.Attributes["_splittableHv"] = splittableHv
			vl.Attributes["_splittableInnerWidth"] = splittableInnerWidth
			// Source Text and its formatting width: lets outputBlockSplit
			// re-break the not-yet-placed lines when an automatic page
			// break switches to a page with a different content width.
			vl.Attributes["_splittableTe"] = te
			vl.Attributes["_splittableTeWidth"] = contentWidth
			cb.stampFragLines(vl.Attributes, te)
			if bandIndent.rows() > 0 {
				vl.Attributes[attrFloatBandIndent] = bandIndent
			}
			cb.cloneDecoration(vl, te, nil, false, hv)
		}
	} else {
		// Without a border or background the box is as wide as it was
		// offered, and its lines start at the content edge.
		shiftLines(vl.List, lineShift)
		vl.Width = wd
		// CSS padding-top/bottom without border/background: HTMLBorder
		// does not run, so reserve the vertical padding as kerns around
		// the lines. Inserted before the splittable snapshot so a
		// fragmented paragraph keeps padding-top with its first and
		// padding-bottom with its last fragment.
		if hv.PaddingTop > 0 {
			k := node.NewKern()
			k.Kern = hv.PaddingTop
			k.Attributes = node.H{"origin": "padding-top"}
			vl.List = node.InsertBefore(vl.List, vl.List, k)
			vl.Height += hv.PaddingTop
		}
		if hv.PaddingBottom > 0 {
			k := node.NewKern()
			k.Kern = hv.PaddingBottom
			k.Attributes = node.H{"origin": "padding-bottom"}
			vl.List = node.InsertAfter(vl.List, node.Tail(vl.List), k)
			vl.Height += hv.PaddingBottom
		}
		// No border/background: still expose the line list so the paginator
		// can fragment overlong paragraphs across pages. Zero-value hv acts
		// as a sentinel for outputBlockSplit to skip HTMLBorder wrapping.
		var splittableInner []node.Node
		for n := vl.List; n != nil; n = n.Next() {
			splittableInner = append(splittableInner, n)
		}
		splittableInner = cb.cloneDecoration(vl, te, splittableInner, true, hv)
		if len(splittableInner) > 1 {
			if vl.Attributes == nil {
				vl.Attributes = node.H{}
			}
			vl.Attributes["_splittable"] = true
			vl.Attributes["_splittableInner"] = splittableInner
			vl.Attributes["_splittableHv"] = HTMLValues{}
			vl.Attributes["_splittableInnerWidth"] = wd
			// Source Text and its formatting width for width-change reflow
			// in outputBlockSplit (see the bordered branch above), and the
			// shift its lines take.
			vl.Attributes["_splittableTe"] = te
			vl.Attributes["_splittableTeWidth"] = contentWidth
			if lineShift != 0 {
				vl.Attributes[attrLineShift] = lineShift
			}
			cb.stampFragLines(vl.Attributes, te)
			if bandIndent.rows() > 0 {
				vl.Attributes[attrFloatBandIndent] = bandIndent
			}
		}
		// Box model trace overlay for the borderless leaf (HTMLBorder does
		// not run here). The vertical padding kerns above are already part
		// of the box, so they shrink the content box inward. Inserted
		// after the splittable snapshot: a later fragmentation drops the
		// overlay instead of duplicating it at full height per fragment.
		if cb.TraceBoxModel || hv.traceBoxModel {
			cb.traceBoxModel(vl, hv, true)
		}
	}

	// PDF/UA: tag leaf block elements (p, h1-h6, pre, code), an anonymous run
	// that holds an image, such as the image of a <figure> beside its
	// figcaption, and any text that has no element of its own: an anonymous
	// run beside a block, or the content of an element without a role such
	// as <main> or <dd>. Untagged, it would be an artifact, which is valid
	// but keeps the text from assistive technology.
	if cb.enableTagging {
		if tag, _ := settings[frontend.SettingDebug].(string); tag != "" || hasText || figureBlock || len(inlineFigures) > 0 {
			canonical, intoParent := cb.blockRole(tag, hasText, figureBlock, len(inlineFigures) > 0)
			if parent := cb.structureCurrent; intoParent {
				tagVList(vl, parent)
				for _, idx := range inlineAnchorIndices {
					if idx >= 0 && idx < len(cb.Anchors) {
						cb.registerDestination(cb.Anchors[idx].ID, parent)
					}
				}
				if containsFormula(te) {
					linkFormulaSEs(te, parent)
				}
				for _, fig := range inlineFigures {
					addChild(parent, fig)
				}
				canonical = ""
			}

			if canonical != "" {
				se := cb.structElem(structKey{source: te}, canonical)
				// lang= switch declared on this block element → /Lang.
				se.Lang = langTag
				// A block that contains an inline <math> gets a Formula child
				// (linked below), one with an image among its text a Figure
				// child. In that case we must NOT stamp ActualText on the
				// block: ActualText replaces the element's entire content
				// for assistive technology (PDF 1.7 §14.9.4), which would mask
				// the child's /Alt and read the sentence without the
				// formula or image. Letting the structure stand — text MCRs
				// plus the child element — keeps it reachable.
				hasFormula := cb.enableTagging && containsFormula(te)
				switch {
				case figureBlock:
					se.Alt = firstImageAlt(te)
				case canonical == "Figure":
					se.Alt = findImageAlt(te)
				case !hasFormula && len(inlineFigures) == 0:
					se.ActualText = extractTextContent(te)
				}
				// Stash heading SE on the VList so the outer caller can
				// link it to its HeadingEntry (UA-2 §8.8: outline
				// destinations must be structure destinations).
				switch canonical {
				case "H1", "H2", "H3", "H4", "H5", "H6":
					if vl.Attributes == nil {
						vl.Attributes = node.H{}
					}
					vl.Attributes["_heading_se"] = se
				}
				// A link to the block or to an inline id inside it leads to
				// this element (PDF/UA-2 §8.8).
				id, _ := te.Settings[frontend.SettingElementID].(string)
				cb.registerDestination(id, se)
				for _, idx := range inlineAnchorIndices {
					if idx >= 0 && idx < len(cb.Anchors) {
						cb.registerDestination(cb.Anchors[idx].ID, se)
					}
				}
				// contentSE is the structure element that directly owns the
				// block's inline content (glyphs and any inline Formula). For
				// most blocks that is se itself; LI nests an LBody and <pre>
				// nests a Code, so a Formula inside them must attach there.
				contentSE := se
				// LI must contain exactly one LBody (PDF/UA 7.2)
				switch {
				case cb.captionTables[te] != nil:
					// The caption of a table is the first child of the
					// Table element, which buildTable creates next, or,
					// set below the table, its last child (ISO 32005).
					table := cb.captionTables[te]
					if tableSE := cb.tableElements[table]; tableSE != nil {
						addChild(tableSE, se)
					} else {
						cb.pendingCaptions[table] = append(cb.pendingCaptions[table], se)
					}
					tagVList(vl, se)
				case canonical == "LI":
					addChild(cb.structureCurrent, se)
					lbody := cb.structElem(structKey{source: te, part: "LBody"}, "LBody")
					lbody.ActualText = se.ActualText
					se.ActualText = ""
					addChild(se, lbody)
					tagVList(vl, lbody)
					contentSE = lbody
				case tag == "pre":
					// PDF/UA-1 (ISO 14289-1, based on PDF 1.7 §14.8) treats
					// Code as an inline structure element — it must live
					// inside a block container, never at the block level
					// itself. Markdown fenced code blocks render as
					// <pre><code>…</code></pre>; the natural structure tree
					// is therefore P > Code > glyphs. We mirror the LI/LBody
					// pattern: the outer VList stays untouched (visual
					// layout unchanged), the StructElem hierarchy gains a
					// Code child, and the glyph-level marked content
					// attaches under Code via the inner tag.
					addChild(cb.structureCurrent, se)
					code := cb.structElem(structKey{source: te, part: "Code"}, "Code")
					code.ActualText = se.ActualText
					se.ActualText = ""
					addChild(se, code)
					tagVList(vl, code)
					contentSE = code
				case isGrouping(canonical):
					// ISO 32005 sees through a Div and does not allow
					// content in a Sect, Art or BlockQuote. Text in such an
					// element is an anonymous paragraph.
					addChild(cb.structureCurrent, se)
					para := cb.structElem(structKey{source: te, part: "P"}, "P")
					para.ActualText = se.ActualText
					se.ActualText = ""
					addChild(se, para)
					tagVList(vl, para)
					contentSE = para
				case canonical == "Figure" && hasFormXObjectImage(te):
					// PDF/UA-1 §7.1 Note 1: a Figure whose entire body is a
					// Form XObject (imported PDF) attaches via /StructParent
					// on the XObject and an OBJR entry in se.K — no marked
					// content sequence on the page. This stops Acrobat's
					// tag inspector from expanding XObject path operators.
					addChild(cb.structureCurrent, se)
					tagVListAsXObjectFigure(vl, se)
				default:
					addChild(cb.structureCurrent, se)
					tagVList(vl, se)
				}
				// Link any inline <math> Formula elements as children of the
				// block's content SE. The /K serializer (document.go) sorts
				// them into document reading order relative to the surrounding
				// text marked-content runs, so a mid-sentence formula reads in
				// place.
				switch {
				case inlineOrder != nil:
					// The text runs, Figures and Formulas of a block of
					// right-to-left text, in reading order: its content
					// stream is in visual order (splitTextRuns).
					contentSE.KeepOrder = true
					for _, child := range inlineOrder {
						addChild(contentSE, child)
					}
				default:
					if hasFormula {
						linkFormulaSEs(te, contentSE)
					}
					// The Figures of images among the text, sorted into
					// reading order in the same way.
					for _, fig := range inlineFigures {
						addChild(contentSE, fig)
					}
				}
			}
		} else if containsFormula(te) {
			// Block-level <math> with no HTML tag of its own: a display
			// formula that is a direct child of a block container is
			// classified inline and wrapped in an anonymous box, so no block
			// structure element is created here and the leaf-tagging branch
			// above is skipped. Without this, the Formula structure element
			// that collectHorizontalNodes built would be orphaned and the
			// formula would never appear in the structure tree. Link it to
			// the nearest structural parent (Document or the enclosing
			// block); its glyph marked-content resolves via the ParentTree.
			linkFormulaSEs(te, cb.structureCurrent)
		}
	}

	return vl, nil
}

// containsFormula reports whether the Text tree holds an inline <math>
// formula that collectHorizontalNodes tagged with a Formula structure
// element.
func containsFormula(te *frontend.Text) bool {
	for _, itm := range te.Items {
		switch t := itm.(type) {
		case *node.HList:
			if t.Attributes != nil {
				if _, ok := t.Attributes["_formula_se"]; ok {
					return true
				}
			}
		case *frontend.Text:
			if containsFormula(t) {
				return true
			}
		}
	}
	return false
}

// linkFormulaSEs walks the Text tree and attaches every inline-formula
// structure element (stashed under "_formula_se" by collectHorizontalNodes)
// as a child of parent, in document order.
func linkFormulaSEs(te *frontend.Text, parent *document.StructureElement) {
	for _, itm := range te.Items {
		switch t := itm.(type) {
		case *node.HList:
			if t.Attributes != nil {
				if se, ok := t.Attributes["_formula_se"].(*document.StructureElement); ok {
					addChild(parent, se)
				}
			}
		case *frontend.Text:
			linkFormulaSEs(t, parent)
		}
	}
}

// extractTextContent recursively collects string content from a Text tree.
func extractTextContent(te *frontend.Text) string {
	var b strings.Builder
	for _, itm := range te.Items {
		switch t := itm.(type) {
		case string:
			b.WriteString(t)
		case *frontend.Text:
			// A transformed text reads as its source, see
			// textTransformItems.
			if actual, ok := t.Settings[frontend.SettingActualText].(string); ok {
				b.WriteString(actual)
			} else {
				b.WriteString(extractTextContent(t))
			}
		case *node.VList:
			// The text of an inline-block is in the line.
			if blk, ok := inlineBlockText(t); ok {
				b.WriteString(extractTextContent(blk))
			}
		}
	}
	return b.String()
}

// extractTextFromHTMLItem collects text content from an HTMLItem tree.
// Used to capture an anchor's textual representation at collection
// time, before the inline subtree has been rendered into frontend.Text.
func extractTextFromHTMLItem(item *HTMLItem) string {
	if item == nil {
		return ""
	}
	var b strings.Builder
	var walk func(it *HTMLItem)
	walk = func(it *HTMLItem) {
		if it.Typ == html.TextNode {
			b.WriteString(it.Data)
			return
		}
		for _, c := range it.Children {
			walk(c)
		}
	}
	walk(item)
	return b.String()
}

// hasFormXObjectImage reports whether the (recursively inspected) Text tree
// contains an *node.Image whose underlying Imagefile is a PDF import (Format
// == "pdf"). Only PDF imports are written as Form XObjects whose internal
// path operators trip Acrobat's tag inspector; raster images (PNG/JPEG) go
// through a /Subtype /Image XObject which Acrobat treats as atomic, so they
// can keep using the conventional MCID-on-page tagging path.
func hasFormXObjectImage(te *frontend.Text) bool {
	for _, itm := range te.Items {
		switch t := itm.(type) {
		case *node.Image:
			if t.ImageFile != nil && t.ImageFile.Format == "pdf" {
				return true
			}
		case *frontend.Text:
			if hasFormXObjectImage(t) {
				return true
			}
		}
	}
	return false
}

// findImageNodeForXObjectFigure walks a VList looking for the *node.Image
// whose underlying Imagefile is a PDF import. The backend uses this at
// shipout time to attach the /StructParent index to the right Imagefile.
func findImageNodeForXObjectFigure(head node.Node) *node.Image {
	for n := head; n != nil; n = n.Next() {
		switch t := n.(type) {
		case *node.Image:
			if t.ImageFile != nil && t.ImageFile.Format == "pdf" {
				return t
			}
		case *node.HList:
			if img := findImageNodeForXObjectFigure(t.List); img != nil {
				return img
			}
		case *node.VList:
			if img := findImageNodeForXObjectFigure(t.List); img != nil {
				return img
			}
		}
	}
	return nil
}

// findImageAlt checks if a Text element contains an image and returns its
// alt text. Two image carriers are recognised:
//
//   - *node.Image — produced by the raster/PDF path in inheritablestyles.go
//     (the alt attribute is stamped onto imgNode.Attributes["alt"]).
//   - *node.VList — produced by the SVG path, which wraps the SVG render
//     in a Vpack and stamps alt onto its Attributes.
//
// Returns the empty string when neither is present in the (recursively
// inspected) Text tree.
func findImageAlt(te *frontend.Text) string {
	for _, itm := range te.Items {
		switch t := itm.(type) {
		case *node.Image:
			if t.Attributes != nil {
				if alt, ok := t.Attributes["alt"].(string); ok {
					return alt
				}
			}
		case *node.VList:
			if t.Attributes != nil {
				if alt, ok := t.Attributes["alt"].(string); ok {
					return alt
				}
			}
		case *frontend.Text:
			if alt := findImageAlt(t); alt != "" {
				return alt
			}
		}
	}
	return ""
}

// withoutParagraphBackground removes the background color from the settings
// of te and returns the function that puts it back. htmlbag paints the
// background of a block, a cell or a margin box with its box. Left on the Text
// that goes to FormatParagraph, boxes and glue would paint it a second time
// behind the runs of each line. The background of an inline element is on a
// child Text and stays.
func withoutParagraphBackground(te *frontend.Text) func() {
	restore := restoreSettings(te.Settings, []frontend.SettingType{frontend.SettingBackgroundColor})
	delete(te.Settings, frontend.SettingBackgroundColor)
	return restore
}

// settingsToHTMLValues extracts border/padding/background settings into HTMLValues.
func settingsToHTMLValues(settings frontend.TypesettingSettings) HTMLValues {
	hv := HTMLValues{}
	hv.traceBoxModel, _ = settings[settingTraceBoxModel].(bool)
	hv.Transparency, _ = settings[settingTransparency].(float64)
	hv.transform, _ = settings[settingTransform].(*cssTransform)

	if v, ok := settings[frontend.SettingBackgroundColor]; ok && v != nil {
		hv.BackgroundColor = v.(*color.Color)
	}
	if v, ok := settings[frontend.SettingBorderTopWidth]; ok && v != nil {
		hv.BorderTopWidth = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingBorderRightWidth]; ok && v != nil {
		hv.BorderRightWidth = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingBorderBottomWidth]; ok && v != nil {
		hv.BorderBottomWidth = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingBorderLeftWidth]; ok && v != nil {
		hv.BorderLeftWidth = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingBorderTopColor]; ok && v != nil {
		hv.BorderTopColor = v.(*color.Color)
	}
	if v, ok := settings[frontend.SettingBorderRightColor]; ok && v != nil {
		hv.BorderRightColor = v.(*color.Color)
	}
	if v, ok := settings[frontend.SettingBorderBottomColor]; ok && v != nil {
		hv.BorderBottomColor = v.(*color.Color)
	}
	if v, ok := settings[frontend.SettingBorderLeftColor]; ok && v != nil {
		hv.BorderLeftColor = v.(*color.Color)
	}
	if v, ok := settings[frontend.SettingBorderTopStyle]; ok && v != nil {
		hv.BorderTopStyle = v.(frontend.BorderStyle)
	}
	if v, ok := settings[frontend.SettingBorderRightStyle]; ok && v != nil {
		hv.BorderRightStyle = v.(frontend.BorderStyle)
	}
	if v, ok := settings[frontend.SettingBorderBottomStyle]; ok && v != nil {
		hv.BorderBottomStyle = v.(frontend.BorderStyle)
	}
	if v, ok := settings[frontend.SettingBorderLeftStyle]; ok && v != nil {
		hv.BorderLeftStyle = v.(frontend.BorderStyle)
	}
	if v, ok := settings[frontend.SettingBorderTopLeftRadius]; ok && v != nil {
		hv.BorderTopLeftRadius = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingBorderTopRightRadius]; ok && v != nil {
		hv.BorderTopRightRadius = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingBorderBottomLeftRadius]; ok && v != nil {
		hv.BorderBottomLeftRadius = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingBorderBottomRightRadius]; ok && v != nil {
		hv.BorderBottomRightRadius = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingPaddingTop]; ok && v != nil {
		hv.PaddingTop = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingPaddingRight]; ok && v != nil {
		hv.PaddingRight = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingPaddingBottom]; ok && v != nil {
		hv.PaddingBottom = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingPaddingLeft]; ok && v != nil {
		hv.PaddingLeft = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingMarginTop]; ok && v != nil {
		hv.MarginTop = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingMarginRight]; ok && v != nil {
		hv.MarginRight = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingMarginBottom]; ok && v != nil {
		hv.MarginBottom = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingMarginLeft]; ok && v != nil {
		hv.MarginLeft = v.(bag.ScaledPoint)
	}

	return hv
}

// applyCSSHeight extends vl to the declared CSS height by appending a kern
// when the natural content is shorter. Content taller than the declared
// height keeps its natural size (min-height semantics, no clipping).
func applyCSSHeight(vl *node.VList, h bag.ScaledPoint) {
	if h <= vl.Height+vl.Depth {
		return
	}
	k := cssHeightKern(h - vl.Height - vl.Depth)
	vl.List = node.InsertAfter(vl.List, node.Tail(vl.List), k)
	vl.Height += k.Kern
}

// cssHeightKern is the space applyCSSHeight adds below a block's content.
// A page break may split it, as it would split the content it stands for.
func cssHeightKern(h bag.ScaledPoint) *node.Kern {
	k := node.NewKern()
	k.Kern = h
	k.Attributes = node.H{"origin": "css height"}
	return k
}

// cssHeight reports whether n is the space applyCSSHeight adds.
func cssHeight(n node.Node) (*node.Kern, bool) {
	k, ok := n.(*node.Kern)
	if !ok || k.Attributes == nil {
		return nil, false
	}
	o, _ := k.Attributes["origin"].(string)
	return k, o == "css height"
}

// attrPlaceholder marks the box of a block-level data-vlist-id placeholder,
// which the paginator places whole.
const attrPlaceholder = "_placeholder"

// placeholderBox is the block a data-vlist-id placeholder among blocks stands
// for: the pre-rendered VList at its own width, never broken. It is a copy,
// as a rebuild at another width builds the block again and the VList must
// not be linked into two lists.
func (cb *CSSBuilder) placeholderBox(te *frontend.Text, vlid string) *node.VList {
	pending, ok := cb.PendingVLists[vlid]
	if !ok || pending == nil {
		bag.Logger.Warn("data-vlist-id has no pre-rendered box", "id", vlid)
		return node.NewVList()
	}
	box := node.Vpack(pending.Copy())
	box.Attributes = node.H{"origin": "data-vlist-id", attrPlaceholder: true}
	if id, ok := te.Settings[frontend.SettingElementID].(string); ok && id != "" {
		box.SetAttribute("id", id)
	}
	if d := destNode(te); d != nil {
		box.List = node.InsertBefore(box.List, box.List, d)
	}
	return box
}

// placeTableDest puts the named destination of a table with an id into vl, the
// box built for t. buildTable sets the table's cells, not the table, so no
// destination of the id reaches the page otherwise, and a link to the table
// leads nowhere. A table with a caption has it at the top of its first
// caption, which htmlbag sets above the table, so that a link to "Table 1"
// shows the caption. One without has it at the start of its first row: the
// rows are the children of the table's list, a destination among them would
// count as a row.
func (cb *CSSBuilder) placeTableDest(t *frontend.Text, vl *node.VList) {
	if table := cb.captionTables[t]; table != nil {
		if cb.firstCaptions[table] == t {
			if d := destNode(table); d != nil {
				vl.List = node.InsertBefore(vl.List, vl.List, d)
			}
		}
		return
	}
	if dbg, _ := t.Settings[frontend.SettingDebug].(string); dbg != "table" {
		return
	}
	if _, captioned := cb.firstCaptions[t]; captioned {
		return
	}
	d := destNode(t)
	if d == nil {
		return
	}
	tbl := vl
	if !isTable(tbl) {
		// A table with its own border or background is the only child of
		// the box that paints them.
		inner, _ := vl.Attributes["_splittableInner"].([]node.Node)
		if len(inner) != 1 || !isTable(inner[0]) {
			return
		}
		tbl = inner[0].(*node.VList)
	}
	if row, ok := tbl.List.(*node.HList); ok {
		row.List = node.InsertBefore(row.List, row.List, d)
	}
}

// destNode is the named destination of an element with an id, for a box that
// bag does not format as a paragraph (a container, a placeholder), or nil.
func destNode(te *frontend.Text) node.Node {
	name, ok := te.Settings[frontend.SettingDest].(string)
	if !ok || name == "" {
		return nil
	}
	d := node.NewStartStop()
	d.Action = node.ActionDest
	d.Value = name
	return d
}

// isPlaceholderBox reports whether n is the box of a data-vlist-id placeholder.
func isPlaceholderBox(n node.Node) bool {
	vl, ok := n.(*node.VList)
	if !ok || vl.Attributes == nil {
		return false
	}
	p, _ := vl.Attributes[attrPlaceholder].(bool)
	return p
}

// attrLineShift is the shift of the lines of a leaf paragraph without a border
// or background: its border and padding on the left. A width reflow of the
// paragraph's rest (outputBlockSplit) shifts the lines it sets by it as well.
const attrLineShift = "_lineShift"

// captureSidePadding removes padding-left and padding-right from te and returns
// the restore. See the leaf branch of buildVlistInternal.
func captureSidePadding(te *frontend.Text) func() {
	restore := restoreSettings(te.Settings, []frontend.SettingType{frontend.SettingPaddingLeft, frontend.SettingPaddingRight})
	delete(te.Settings, frontend.SettingPaddingLeft)
	delete(te.Settings, frontend.SettingPaddingRight)
	return restore
}

// shiftLines moves every box in the list n, the lines of a paragraph, right by
// shift.
func shiftLines(n node.Node, shift bag.ScaledPoint) {
	if shift == 0 {
		return
	}
	for ; n != nil; n = n.Next() {
		switch c := n.(type) {
		case *node.HList:
			c.ShiftX += shift
		case *node.VList:
			c.ShiftX += shift
		}
	}
}
