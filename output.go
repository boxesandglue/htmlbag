package htmlbag

import (
	"os"
	"strings"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/backend/node"
	"github.com/boxesandglue/boxesandglue/frontend"
	"github.com/boxesandglue/svgreader"
)

// hasSVGExt reports whether the URL refers to an SVG file by suffix.
// Margin-box content:url() resolution gets a filesystem path; query
// strings and other URL machinery are not in play here.
func hasSVGExt(url string) bool {
	return strings.HasSuffix(strings.ToLower(url), ".svg")
}

// parseSVGFile reads and parses the SVG file filename.
func parseSVGFile(filename string) (*svgreader.Document, error) {
	f, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return svgreader.Parse(f)
}

// loadSVGForMarginBox parses an SVG file and produces an image node sized
// to fit the margin box height while preserving the SVG's natural aspect
// ratio. Returns ok=false on any I/O or parse failure (caller falls back
// to an empty margin box, matching the silent-fail behaviour of the
// raster/PDF path).
func loadSVGForMarginBox(filename string, boxHt bag.ScaledPoint, df *frontend.Document) (*node.Rule, bool) {
	svgDoc, err := parseSVGFile(filename)
	if err != nil {
		return nil, false
	}
	naturalW := bag.ScaledPointFromFloat(svgDoc.Width)
	naturalH := bag.ScaledPointFromFloat(svgDoc.Height)
	var wd bag.ScaledPoint
	if naturalH > 0 && naturalW > 0 {
		wd = bag.ScaledPoint(float64(boxHt) * float64(naturalW) / float64(naturalH))
	} else {
		wd = boxHt
	}
	tr := svgTextRenderer(df, nil)
	return df.Doc.CreateSVGNodeFromDocument(svgDoc, wd, boxHt, tr), true
}

// pageMarginBoxFallbackFontSize seeds the page-context font size when
// nothing else is available. CSS Paged Media 3 §3.3: page context
// inherits from the root element; if the document never set
// font-size on <html>, the CSS initial value (medium ≈ 16px ≈ 12pt)
// applies. BeforeShipout reads cb.rootFontSize first and only falls
// back to this constant when the root font-size is unset.
var pageMarginBoxFallbackFontSize = bag.MustSP("12pt")

// evaluateContent turns parsed CSS content tokens into a displayable string.
// counters maps counter names (e.g. "page", "pages") to their current values
// — used for page-margin-box content and similar flat-scope lookups.
// target-* tokens are not resolved on this flat path; they collapse to "?".
func evaluateContent(tokens []ContentToken, counters map[string]int, namedString func(name, position string) string) string {
	var sb strings.Builder
	for _, tok := range tokens {
		switch tok.Type {
		case ContentString:
			sb.WriteString(tok.Value)
		case ContentNamedString:
			if namedString != nil {
				sb.WriteString(namedString(tok.Value, tok.Position))
			}
		case ContentCounter:
			if v, ok := counters[tok.Value]; ok {
				sb.WriteString(formatCounterStyle(v, tok.Style))
			}
		case ContentTargetCounter, ContentTargetCounters, ContentTargetText:
			sb.WriteString("?")
		case ContentAttr:
			// Flat path has no element scope (used for page-margin boxes);
			// attr() resolves to the empty string here.
		case ContentElement:
			// Running element placement is handled as a formatted VList
			// in BeforeShipout; it contributes no text here.
		}
	}
	return sb.String()
}

// resolveTargetID picks the explicit TargetID when set, otherwise falls
// back to the attrLookup (typically attr(href) on an <a>). The leading
// "#" is stripped for href values that point at fragments.
func resolveTargetID(tok ContentToken, attrLookup func(string) string) string {
	if tok.TargetID != "" {
		return tok.TargetID
	}
	if tok.TargetAttr != "" && attrLookup != nil {
		raw := attrLookup(tok.TargetAttr)
		return strings.TrimPrefix(raw, "#")
	}
	return ""
}

// evaluateContentWithStack turns parsed CSS content tokens into a string,
// resolving counter() and counters() against the supplied StylesStack so
// nested counters along the ancestor chain (e.g. "2.1.1") work. The
// optional anchorPages, anchorTexts and anchorCounters (all from the
// previous render pass) plus attrLookup (current element's attribute
// resolver) feed target-counter() / target-text() and friends; pass nil
// for any of them when not in element scope.
func evaluateContentWithStack(tokens []ContentToken, ss StylesStack, anchorPages map[string]int, anchorTexts map[string]string, anchorCounters map[string]map[string][]int, attrLookup func(string) string) string {
	var sb strings.Builder
	for _, tok := range tokens {
		switch tok.Type {
		case ContentString:
			sb.WriteString(tok.Value)
		case ContentCounter:
			sb.WriteString(formatCounterStyle(ss.CounterValue(tok.Value), tok.Style))
		case ContentCounters:
			vals := ss.CounterValues(tok.Value)
			for i, v := range vals {
				if i > 0 {
					sb.WriteString(tok.Separator)
				}
				sb.WriteString(formatCounterStyle(v, tok.Style))
			}
		case ContentTargetCounter:
			// The "page" counter comes from anchorPages (assigned at
			// shipout); every other counter from the per-anchor snapshot
			// taken during the walk. Both resolve on pass 2+ via the aux
			// roundtrip and render "?" until then.
			if id := resolveTargetID(tok, attrLookup); id != "" {
				if tok.Value == "page" {
					if p, ok := anchorPages[id]; ok && p > 0 {
						sb.WriteString(formatCounterStyle(p, tok.Style))
						break
					}
				} else if chain, ok := anchorCounters[id][tok.Value]; ok && len(chain) > 0 {
					// target-counter() wants the innermost value: the
					// last element of the root-first chain.
					sb.WriteString(formatCounterStyle(chain[len(chain)-1], tok.Style))
					break
				}
			}
			sb.WriteString("?")
		case ContentTargetCounters:
			// Like ContentCounters, but against the anchor's snapshotted
			// chain instead of the live stack. "page" has no chain (it is
			// not a stack counter) and stays "?".
			if id := resolveTargetID(tok, attrLookup); id != "" {
				if chain, ok := anchorCounters[id][tok.Value]; ok && len(chain) > 0 {
					for i, v := range chain {
						if i > 0 {
							sb.WriteString(tok.Separator)
						}
						sb.WriteString(formatCounterStyle(v, tok.Style))
					}
					break
				}
			}
			sb.WriteString("?")
		case ContentTargetText:
			// v1 covers the default `content` (the anchor's text). The
			// CSS GCPM spec also defines `before`, `after`, and
			// `first-letter` — those need pseudo-element snapshots and
			// fall through to "?" for now.
			if tok.Value == "content" {
				if id := resolveTargetID(tok, attrLookup); id != "" {
					if t, ok := anchorTexts[id]; ok && t != "" {
						sb.WriteString(t)
						break
					}
				}
			}
			sb.WriteString("?")
		case ContentAttr:
			if attrLookup != nil {
				sb.WriteString(attrLookup(tok.Value))
			}
		}
	}
	return sb.String()
}

// firstContentURL returns the URL from the first ContentURL token, or "".
func firstContentURL(tokens []ContentToken) string {
	for _, tok := range tokens {
		if tok.Type == ContentURL {
			return tok.Value
		}
	}
	return ""
}

// firstContentElement returns the first ContentElement token (CSS GCPM
// `content: element(name)`), or false.
func firstContentElement(tokens []ContentToken) (ContentToken, bool) {
	for _, tok := range tokens {
		if tok.Type == ContentElement {
			return tok, true
		}
	}
	return ContentToken{}, false
}

// BeforeShipout should be called when placing a CSS page in the PDF. It adds
// page margin boxes to the current page.
func (cb *CSSBuilder) BeforeShipout() error {
	return cb.outputMarginBoxes(cb.currentPageDimensions)
}

// OutputMarginBoxes renders the margin boxes (@top-left, @bottom-center, ...)
// of the @page rule pg onto the document's current page, using the sheet
// size and margins from pd. It is meant for callers that manage pages
// themselves instead of letting the CSSBuilder paginate, for example xts
// with its grid pages. Width, Height and the four Margin fields of pd must
// be set; the content area fields are not needed. The page counter is
// taken from the number of pages in the document.
func (cb *CSSBuilder) OutputMarginBoxes(pd PageDimensions, pg *Page) error {
	pd.masterpage = pg
	return cb.outputMarginBoxes(pd)
}

func (cb *CSSBuilder) outputMarginBoxes(dimensions PageDimensions) error {
	mp := dimensions.masterpage
	if mp == nil {
		return nil
	}
	df := cb.frontend
	cb.Counters["page"] = len(df.Doc.Pages)
	pageTop := df.Doc.DefaultPageHeight

	// Collect the generated boxes with their styles and content.
	boxes := map[string]*marginBox{}
	for _, areaName := range marginBoxNames {
		area, ok := mp.PageArea[areaName]
		if !ok {
			continue
		}
		contentTokens := mp.PageAreaContent[areaName]
		if !hasContents(area, contentTokens) {
			continue
		}
		mb, err := cb.newMarginBox(areaName, area, contentTokens, dimensions)
		if err != nil {
			return err
		}
		boxes[areaName] = mb
	}
	if len(boxes) == 0 {
		return nil
	}

	// The corners take the corners of the page margins.
	corner := func(name string, x, y, wd, ht bag.ScaledPoint) {
		if mb := boxes[name]; mb != nil {
			mb.x, mb.y, mb.wd, mb.ht = x, y, wd, ht
		}
	}
	corner("top-left-corner", 0, pageTop, dimensions.MarginLeft, dimensions.MarginTop)
	corner("top-right-corner", dimensions.Width-dimensions.MarginRight, pageTop, dimensions.MarginRight, dimensions.MarginTop)
	corner("bottom-left-corner", 0, dimensions.MarginBottom, dimensions.MarginLeft, dimensions.MarginBottom)
	corner("bottom-right-corner", dimensions.Width-dimensions.MarginRight, dimensions.MarginBottom, dimensions.MarginRight, dimensions.MarginBottom)

	// The boxes along a side share it (CSS Paged Media 3 §5.3.2).
	for _, track := range marginBoxTracks {
		var tb [3]*marginBox
		generated := 0
		for i, name := range track.names {
			if tb[i] = boxes[name]; tb[i] != nil {
				generated++
			}
		}
		if generated == 0 {
			continue
		}
		// The track runs between the corners; across it the box fills the
		// page margin.
		var avail, across bag.ScaledPoint
		switch track.names[0] {
		case "top-left":
			avail, across = dimensions.Width-dimensions.MarginLeft-dimensions.MarginRight, dimensions.MarginTop
		case "bottom-left":
			avail, across = dimensions.Width-dimensions.MarginLeft-dimensions.MarginRight, dimensions.MarginBottom
		case "left-top":
			avail, across = dimensions.Height-dimensions.MarginTop-dimensions.MarginBottom, dimensions.MarginLeft
		case "right-top":
			avail, across = dimensions.Height-dimensions.MarginTop-dimensions.MarginBottom, dimensions.MarginRight
		}
		var sizes [3]marginBoxSize
		for i, mb := range tb {
			if mb != nil {
				// A box alone in its track gets all of it, and need not
				// be measured.
				sizes[i] = mb.trackSize(cb, track.vertical, avail, across, generated > 1)
			}
		}
		sa, sb, sc := resolveMarginTrack(sizes[0], sizes[1], sizes[2], avail)
		oa, ob, oc := placeInTrack(sa, sb, sc, avail)
		for i, mb := range tb {
			if mb == nil {
				continue
			}
			along, offset := [3]bag.ScaledPoint{sa, sb, sc}[i], [3]bag.ScaledPoint{oa, ob, oc}[i]
			if !track.vertical {
				mb.x, mb.wd, mb.ht = dimensions.MarginLeft+offset, along, across
				mb.y = pageTop
				if track.names[0] == "bottom-left" {
					mb.y = dimensions.MarginBottom
				}
				continue
			}
			// A box narrower than its margin, by its width, stands at the
			// edge of the page area.
			wd := across
			if mb.width > 0 {
				wd = min(across, mb.width+mb.extraX())
			}
			mb.wd, mb.ht = wd, along
			mb.y = pageTop - dimensions.MarginTop - offset
			mb.x = dimensions.MarginLeft - wd
			if track.names[0] == "right-top" {
				mb.x = dimensions.Width - dimensions.MarginRight
			}
		}
	}

	for _, areaName := range marginBoxNames {
		if mb := boxes[areaName]; mb != nil {
			if err := cb.paintMarginBox(mb); err != nil {
				return err
			}
		}
	}
	return nil
}

// marginBox is a generated page margin box of the page being finished.
type marginBox struct {
	name   string
	tokens []ContentToken
	styles *FormattingStyles
	halign frontend.HorizontalAlignment
	// text is the content as a string, running the element of
	// content: element(name) and imgURL the image of content: url().
	text    string
	running *frontend.Text
	imgURL  string
	// width and height are the declared content size, 0 for auto.
	width, height bag.ScaledPoint
	// The margin box (outer edges, with the margins) in PDF coordinates,
	// y at its top.
	x, y, wd, ht bag.ScaledPoint
}

// extraX is what margins, borders and padding add to the width of the box.
func (mb *marginBox) extraX() bag.ScaledPoint {
	s := mb.styles
	return s.marginLeft + s.marginRight + s.BorderLeftWidth + s.BorderRightWidth + s.PaddingLeft + s.PaddingRight
}

// extraY is what margins, borders and padding add to the height of the box.
func (mb *marginBox) extraY() bag.ScaledPoint {
	s := mb.styles
	return s.marginTop + s.marginBottom + s.BorderTopWidth + s.BorderBottomWidth + s.PaddingTop + s.PaddingBottom
}

// newMarginBox resolves the styles and the content of the margin box name
// for the page being finished, whose sheet and margins pd gives.
func (cb *CSSBuilder) newMarginBox(name string, area StyleMap, contentTokens []ContentToken, pd PageDimensions) (*marginBox, error) {
	styles := cb.stylesStack.PushStyles()
	defer cb.stylesStack.PopStyles()
	// CSS Paged Media 3 §3.3: the page context inherits from the root
	// element. Once HTMLNodeToText returns, cb.stylesStack is empty
	// (HTMLNodeToText was handed a slice-header copy, so its pushes never
	// reached cb.stylesStack), and a fresh push starts at Fontsize=0 — so
	// em-based margin-box rules would resolve against 0 and emit /F* 0 Tf
	// (invisible text). Seed from cb.rootFontSize (the value resolved on
	// <html>) and fall back to the CSS initial value (~16px ≈ 12pt) only
	// when the document never set a root font-size.
	if styles.Fontsize == 0 {
		if cb.rootFontSize > 0 {
			styles.Fontsize = cb.rootFontSize
		} else {
			styles.Fontsize = pageMarginBoxFallbackFontSize
		}
	}
	if err := StylesToStyles(styles, area, cb.frontend, styles.Fontsize); err != nil {
		return nil, err
	}
	mb := &marginBox{name: name, tokens: contentTokens, styles: styles}
	// The alignment comes from the name of the box unless the rule sets
	// one (CSS Paged Media 3 §5.3).
	defaults := marginBoxDefaults[name]
	mb.halign = defaults.halign
	if area.Get("text-align") != "" {
		mb.halign = styles.Halign
	}
	if area.Get("vertical-align") == "" {
		styles.Valign = defaults.valign
	}
	// A percentage refers to the page area between the page margins.
	lengths := styles.lengths()
	if wd := area.Get("width"); wd != "" && wd != "auto" {
		lengths.percent = pd.Width - pd.MarginLeft - pd.MarginRight
		if l, ok := lengths.length(wd); ok {
			mb.width = max(0, l)
		}
	}
	if ht := area.Get("height"); ht != "" && ht != "auto" {
		lengths.percent = pd.Height - pd.MarginTop - pd.MarginBottom
		if l, ok := lengths.length(ht); ok {
			mb.height = max(0, l)
		}
	}

	mb.imgURL = firstContentURL(contentTokens)
	if mb.imgURL == "" {
		if el, ok := firstContentElement(contentTokens); ok {
			mb.running = cb.runningElementOn(el.Value, el.Position, len(cb.frontend.Doc.Pages))
		}
	}
	for _, tok := range contentTokens {
		if tok.Type == ContentCounter && tok.Value == "pages" {
			cb.previousPassReads.Pages = true
		}
	}
	mb.text = evaluateContent(contentTokens, cb.Counters, func(name, position string) string {
		return cb.namedString(name, position, len(cb.frontend.Doc.Pages))
	})
	return mb, nil
}

// trackSize is what the box asks for along its track, see marginBoxSize.
// across is the extent of the box across the track (the page margin), avail
// the length of the track. Without measure the content is not measured.
func (mb *marginBox) trackSize(cb *CSSBuilder, vertical bool, avail, across bag.ScaledPoint, measure bool) marginBoxSize {
	size := marginBoxSize{generated: true}
	if !vertical {
		if mb.width > 0 {
			size.fixed, size.size = true, mb.width+mb.extraX()
			return size
		}
		if measure {
			lo, hi := mb.contentWidths(cb, avail, across-mb.extraY())
			size.min, size.max = lo+mb.extraX(), hi+mb.extraX()
		}
		return size
	}
	if mb.height > 0 {
		size.fixed, size.size = true, mb.height+mb.extraY()
		return size
	}
	if measure {
		wd := across
		if mb.width > 0 {
			wd = min(across, mb.width+mb.extraX())
		}
		ht := mb.contentHeight(cb, max(0, wd-mb.extraX()))
		size.min, size.max = ht+mb.extraY(), ht+mb.extraY()
	}
	return size
}

// contentWidths returns the min-content and max-content width of the box's
// content, ht being the height of its content box in a horizontal track.
// Content whose width cannot be measured asks for the whole track.
func (mb *marginBox) contentWidths(cb *CSSBuilder, avail, ht bag.ScaledPoint) (bag.ScaledPoint, bag.ScaledPoint) {
	wide := 2*avail + bag.Factor
	switch {
	case mb.imgURL != "":
		if img, imgWd, _ := cb.marginBoxImage(mb, wide, ht); img != nil {
			return imgWd, imgWd
		}
		return 0, 0
	case mb.running != nil:
		hi, ok := cb.fitWidth(mb.running, wide)
		if !ok {
			return avail, avail
		}
		lo, ok := cb.fitWidth(mb.running, bag.Factor)
		if !ok {
			lo = hi
		}
		return min(lo, hi), hi
	case mb.text != "":
		lo, hi, ok := marginBoxContentWidths(func(wd bag.ScaledPoint) (*node.VList, error) {
			return cb.marginBoxParagraph(mb, wd, 0)
		}, wide)
		if !ok {
			return avail, avail
		}
		return lo, hi
	}
	return 0, 0
}

// contentHeight returns the height of the box's content set at width wd.
func (mb *marginBox) contentHeight(cb *CSSBuilder, wd bag.ScaledPoint) bag.ScaledPoint {
	var vl *node.VList
	switch {
	case mb.imgURL != "":
		if img, _, imgHt := cb.marginBoxImage(mb, wd, 0); img != nil {
			return imgHt
		}
	case mb.running != nil:
		vl, _ = cb.marginBoxRunning(mb, wd)
	case mb.text != "":
		vl, _ = cb.marginBoxParagraph(mb, wd, 0)
	}
	if vl == nil {
		return 0
	}
	return vl.Height + vl.Depth
}

// marginBoxParagraph sets the text of mb at width wd, ht high (0 for its
// natural height).
func (cb *CSSBuilder) marginBoxParagraph(mb *marginBox, wd, ht bag.ScaledPoint) (*node.VList, error) {
	df := cb.frontend
	styles := mb.styles
	txt := frontend.NewText()
	cb.applySettings(txt.Settings, styles)
	if styles.Fontsize > 0 {
		txt.Settings[frontend.SettingSize] = styles.Fontsize
	} else if styles.DefaultFontSize > 0 {
		txt.Settings[frontend.SettingSize] = styles.DefaultFontSize
	}
	if ht > 0 {
		txt.Settings[frontend.SettingHeight] = ht
		txt.Settings[frontend.SettingVAlign] = styles.Valign
	}
	txt.Items = append(txt.Items, mb.text)
	// The margin box paints its background with its box; on the Text it
	// would be painted again behind the runs.
	delete(txt.Settings, frontend.SettingBackgroundColor)
	defaultFontFamily := styles.DefaultFontFamily
	if defaultFontFamily == nil {
		defaultFontFamily = styles.fontfamily
	}
	if defaultFontFamily == nil {
		defaultFontFamily = df.FindFontFamily("serif")
	}
	vl, _, err := df.FormatParagraph(txt, wd, frontend.Family(defaultFontFamily), frontend.HorizontalAlign(mb.halign))
	return vl, err
}

// marginBoxRunning sets the running element of mb at width wd. The margin
// box is a pagination artifact: its running element is built untagged, or
// it would bring structure elements and marked content into the artifact,
// which PDF/UA does not allow.
func (cb *CSSBuilder) marginBoxRunning(mb *marginBox, wd bag.ScaledPoint) (*node.VList, error) {
	tagging := cb.enableTagging
	cb.enableTagging = false
	defer func() { cb.enableTagging = tagging }()
	return cb.CreateVlist(mb.running, wd)
}

// marginBoxImage loads the image of mb, scaled to the height ht, or to the
// width wd when ht is 0, with its width and height. It returns nil when the
// image cannot be loaded.
// The url() token carries the path the CSS parser already resolved against
// the declaring stylesheet (issue #3).
func (cb *CSSBuilder) marginBoxImage(mb *marginBox, wd, ht bag.ScaledPoint) (node.Node, bag.ScaledPoint, bag.ScaledPoint) {
	df := cb.frontend
	if mb.height > 0 {
		ht = mb.height
	}
	// SVG-aware branch. df.Doc.LoadImageFile delegates to baseline-pdf's
	// image.DecodeConfig+tryParsePDFWithBox pipeline, which knows
	// JPEG/PNG/PDF but not SVG. inline <img src="x.svg"> works because
	// inheritablestyles.go uses svgreader directly; the margin-box
	// content:url() path needs the same treatment.
	if hasSVGExt(mb.imgURL) {
		if ht == 0 {
			ht = wd
		}
		if svgNode, ok := loadSVGForMarginBox(mb.imgURL, ht, df); ok {
			return svgNode, svgNode.Width, svgNode.Height + svgNode.Depth
		}
		return nil, 0, 0
	}
	imgfile, err := df.Doc.LoadImageFile(mb.imgURL)
	if err != nil {
		return nil, 0, 0
	}
	imgNode := df.Doc.CreateImageNodeFromImagefile(imgfile, 1, "/MediaBox")
	if imgNode.Height == 0 || imgNode.Width == 0 {
		return imgNode, imgNode.Width, imgNode.Height
	}
	// Scale proportionally to fit the margin box height, or its width.
	if ht > 0 {
		scale := float64(ht) / float64(imgNode.Height)
		imgNode.Height = ht
		imgNode.Width = bag.ScaledPoint(float64(imgNode.Width) * scale)
	} else if wd > 0 {
		scale := float64(wd) / float64(imgNode.Width)
		imgNode.Width = wd
		imgNode.Height = bag.ScaledPoint(float64(imgNode.Height) * scale)
	}
	return imgNode, imgNode.Width, imgNode.Height
}

// paintMarginBox sets the content of mb into its box and puts it on the
// current page.
func (cb *CSSBuilder) paintMarginBox(mb *marginBox) error {
	df := cb.frontend
	styles := mb.styles
	x, y, wd, ht := mb.x, mb.y, mb.wd, mb.ht
	// The margins shrink and offset the box.
	x += styles.marginLeft
	wd -= styles.marginLeft + styles.marginRight
	ht -= styles.marginTop + styles.marginBottom
	y -= styles.marginTop
	// The area is the margin box's border box. Its content (text, image,
	// running element) is laid out in the content box inside border and
	// padding, as in CSS Paged Media 3 §5.3; HTMLBorder then adds padding
	// and border around it.
	contentWd := max(0, wd-styles.BorderLeftWidth-styles.BorderRightWidth-styles.PaddingLeft-styles.PaddingRight)
	contentHt := max(0, ht-styles.BorderTopWidth-styles.BorderBottomWidth-styles.PaddingTop-styles.PaddingBottom)
	vertical := false
	for _, track := range marginBoxTracks {
		if track.vertical && (track.names[0] == mb.name || track.names[1] == mb.name || track.names[2] == mb.name) {
			vertical = true
		}
	}
	// In the top and bottom tracks a height smaller than the margin is the
	// height of the box, which stands at the bottom of the margin.
	areaHeight := bag.ScaledPoint(0)
	if !vertical && mb.height > 0 {
		areaHeight = mb.height
	}

	var vl *node.VList
	var err error
	isRunningElement := false
	switch {
	case mb.imgURL != "":
		boxHt := contentHt
		if areaHeight > 0 {
			boxHt = areaHeight
		}
		if vertical && mb.height == 0 {
			boxHt = 0
		}
		if img, imgWd, _ := cb.marginBoxImage(mb, contentWd, boxHt); img != nil {
			vl = node.Vpack(img)
			// Align the image within the margin box area.
			switch mb.halign {
			case frontend.HAlignCenter:
				x += (contentWd - imgWd) / 2
			case frontend.HAlignRight, frontend.HAlignEnd:
				x += contentWd - imgWd
			}
		}
	case mb.running != nil:
		// Running element content (CSS GCPM element(name)): the element
		// captured via `position: running(name)` is re-formatted at the
		// margin box width. Its own computed styles (from its original
		// place in the document) apply; the margin box's text-related
		// styles do not leak in.
		if vl, err = cb.marginBoxRunning(mb, contentWd); err != nil {
			return err
		}
		isRunningElement = true
	}
	if vl == nil || vl.List == nil {
		if mb.text != "" {
			if vl, err = cb.marginBoxParagraph(mb, contentWd, contentHt); err != nil {
				return err
			}
		} else {
			vl = node.NewVList()
			vl.Width = contentWd
			vl.Height = contentHt
		}
	}
	hv := HTMLValues{
		BorderLeftWidth:         styles.BorderLeftWidth,
		BorderRightWidth:        styles.BorderRightWidth,
		BorderTopWidth:          styles.BorderTopWidth,
		BorderBottomWidth:       styles.BorderBottomWidth,
		BorderTopStyle:          styles.BorderTopStyle,
		BorderLeftStyle:         styles.BorderLeftStyle,
		BorderRightStyle:        styles.BorderRightStyle,
		BorderBottomStyle:       styles.BorderBottomStyle,
		BorderTopColor:          styles.BorderTopColor,
		BorderLeftColor:         styles.BorderLeftColor,
		BorderRightColor:        styles.BorderRightColor,
		BorderBottomColor:       styles.BorderBottomColor,
		PaddingLeft:             styles.PaddingLeft,
		PaddingRight:            styles.PaddingRight,
		PaddingBottom:           styles.PaddingBottom,
		PaddingTop:              styles.PaddingTop,
		BorderTopLeftRadius:     styles.BorderTopLeftRadius,
		BorderTopRightRadius:    styles.BorderTopRightRadius,
		BorderBottomLeftRadius:  styles.BorderBottomLeftRadius,
		BorderBottomRightRadius: styles.BorderBottomRightRadius,
		BackgroundColor:         styles.BackgroundColor,
	}
	vl = cb.HTMLBorder(vl, hv)
	// PDF/UA: mark margin boxes as pagination artifacts
	if cb.enableTagging {
		if vl.Attributes == nil {
			vl.Attributes = node.H{}
		}
		vl.Attributes["artifact"] = document.ArtifactPagination
	}
	outputY := y
	if areaHeight > 0 && areaHeight < ht {
		outputY -= ht - areaHeight
	}
	// The text path handles vertical-align inside FormatParagraph
	// (SettingHeight + SettingVAlign); a running element or an image
	// arrives as a finished VList at its natural height, so align it here
	// within the margin box area. Without vertical-align it is centered, as
	// the text is and as CSS Paged Media 3 (§5.3) has it for the top and
	// bottom boxes and the corners.
	if isRunningElement || (vertical && mb.imgURL != "") {
		if free := ht - (vl.Height + vl.Depth); free > 0 {
			switch styles.Valign {
			case frontend.VAlignTop:
			case frontend.VAlignBottom:
				outputY -= free
			default:
				outputY -= free / 2
			}
		}
	}
	df.Doc.CurrentPage.OutputAt(x, outputY, vl)
	if isRunningElement {
		cb.paintRunningPositioned(vl)
	}
	return nil
}

// buildPages takes the internal pagebox slice and outputs each item with page
// breaks in between.
func (cb *CSSBuilder) buildPages() error {
	/*
		The pagebox is a slice of nodes that are either a StartStop node or a VList
		node.
		The start node (a StartStop node that has an empty Start field) denotes the
		start of a box (such as a div or a p).
		The VList node is actually something to typeset.
	*/
	pd, err := cb.PageSize()
	if err != nil {
		return err
	}
	y := pd.Height - pd.MarginTop
	var height, shiftDown bag.ScaledPoint
	for _, n := range cb.pagebox {
		switch t := n.(type) {
		case *node.StartStop:
			// start node
			tAttribs := t.Attributes
			if _, ok := tAttribs["pagebreak"]; ok {
				if err := cb.NewPage(); err != nil {
					return err
				}
			}
			var hv HTMLValues
			var ok bool
			shiftDown = tAttribs["shiftDown"].(bag.ScaledPoint)
			y -= shiftDown

			if hv, ok = tAttribs["hv"].(HTMLValues); ok {
				if t.StartNode == nil {
					// top start node -> draw border
					x := t.Attributes["x"].(bag.ScaledPoint)
					vl := node.NewVList()
					vl.Width = tAttribs["hsize"].(bag.ScaledPoint)
					vl.Height = tAttribs["height"].(bag.ScaledPoint)
					vl = cb.HTMLBorder(vl, hv)
					cb.frontend.Doc.CurrentPage.OutputAt(x, y, vl)
					y -= hv.PaddingTop + hv.BorderTopWidth
				} else {
					// bottom start node -> just move cursor
					y -= hv.PaddingBottom + hv.BorderBottomWidth
				}
			}

		case *node.VList:
			tAttribs := t.Attributes
			height = tAttribs["height"].(bag.ScaledPoint)
			x := tAttribs["x"].(bag.ScaledPoint)
			cb.frontend.Doc.CurrentPage.OutputAt(x, y, t)
			y -= height
		}
	}
	return nil
}
