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

// firstContentElement returns the running element name from the first
// ContentElement token (CSS GCPM `content: element(name)`), or "".
func firstContentElement(tokens []ContentToken) string {
	for _, tok := range tokens {
		if tok.Type == ContentElement {
			return tok.Value
		}
	}
	return ""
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
	var err error
	df := cb.frontend
	mp := dimensions.masterpage
	if mp != nil {
		pageMarginBoxes := make(map[string]*pageMarginBox)
		for areaName, attr := range mp.PageArea {
			pmb := &pageMarginBox{
				widthAuto: true,
			}
			pmb.hasContents = hasContents(attr, mp.PageAreaContent[areaName])
			if wd := attr.Get("width"); wd != "" && wd != "auto" {
				pmb.areaWidth = ParseRelativeSize(wd, dimensions.Width, dimensions.Width)
			}
			if ht := attr.Get("height"); ht != "" && ht != "auto" {
				pmb.areaHeight = ParseRelativeSize(ht, dimensions.Height, dimensions.Height)
			}

			pageMarginBoxes[areaName] = pmb
		}
		for areaName := range mp.PageArea {
			pmb := pageMarginBoxes[areaName]
			switch areaName {
			case "top-left-corner":
				pmb.x = 0
				pmb.y = df.Doc.DefaultPageHeight
				pmb.wd = dimensions.MarginLeft
				pmb.ht = dimensions.MarginTop
			case "top-right-corner":
				pmb.x = dimensions.Width - dimensions.MarginRight
				pmb.y = df.Doc.DefaultPageHeight
				pmb.wd = dimensions.MarginRight
				pmb.ht = dimensions.MarginTop
			case "bottom-left-corner":
				pmb.x = 0
				pmb.y = dimensions.MarginBottom
				pmb.wd = dimensions.MarginLeft
				pmb.ht = dimensions.MarginBottom
			case "bottom-right-corner":
				pmb.x = dimensions.Width - dimensions.MarginRight
				pmb.y = dimensions.MarginBottom
				pmb.wd = dimensions.MarginRight
				pmb.ht = dimensions.MarginBottom
			case "top-left", "top-center", "top-right":
				pmb.x = dimensions.MarginLeft
				pmb.y = df.Doc.DefaultPageHeight
				pmb.wd = dimensions.Width - dimensions.MarginLeft - dimensions.MarginRight
				pmb.ht = dimensions.MarginTop
				switch areaName {
				case "top-left":
					pmb.halign = frontend.HAlignLeft
				case "top-center":
					pmb.halign = frontend.HAlignCenter
				case "top-right":
					pmb.halign = frontend.HAlignRight
				}
			case "bottom-left", "bottom-center", "bottom-right":
				pmb.x = dimensions.MarginLeft
				pmb.y = dimensions.MarginBottom
				pmb.wd = dimensions.Width - dimensions.MarginLeft - dimensions.MarginRight
				pmb.ht = dimensions.MarginBottom
				switch areaName {
				case "bottom-left":
					pmb.halign = frontend.HAlignLeft
				case "bottom-center":
					pmb.halign = frontend.HAlignCenter
				case "bottom-right":
					pmb.halign = frontend.HAlignRight
				}
			}
		}
		// todo: calculate the area size
		for _, areaName := range []string{"top-left-corner", "top-left", "top-center", "top-right", "top-right-corner", "right-top", "right-middle", "right-bottom", "bottom-right-corner", "bottom-right", "bottom-center", "bottom-left", "bottom-left-corner", "left-bottom", "left-middle", "left-top"} {
			if area, ok := mp.PageArea[areaName]; ok {
				contentTokens := mp.PageAreaContent[areaName]
				if !hasContents(area, contentTokens) {
					continue
				}
				styles := cb.stylesStack.PushStyles()
				// CSS Paged Media 3 §3.3: the page context inherits
				// from the root element. Once HTMLNodeToText returns,
				// cb.stylesStack is empty (HTMLNodeToText was handed
				// a slice-header copy, so its pushes never reached
				// cb.stylesStack), and a fresh push starts at
				// Fontsize=0 — so em-based margin-box rules would
				// resolve against 0 and emit /F* 0 Tf (invisible
				// text). Seed from cb.rootFontSize (the value
				// resolved on <html>) and fall back to the CSS
				// initial value (~16px ≈ 12pt) only when the
				// document never set a root font-size.
				if styles.Fontsize == 0 {
					if cb.rootFontSize > 0 {
						styles.Fontsize = cb.rootFontSize
					} else {
						styles.Fontsize = pageMarginBoxFallbackFontSize
					}
				}
				if err = StylesToStyles(styles, area, cb.frontend, styles.Fontsize); err != nil {
					return err
				}
				pmb := pageMarginBoxes[areaName]

				// Apply margin to shrink and offset the margin box area.
				pmb.x += styles.marginLeft
				pmb.wd -= styles.marginLeft + styles.marginRight
				pmb.ht -= styles.marginTop + styles.marginBottom
				// Adjust vertical position: for top areas margin-top pushes
				// content down, for bottom areas it also pushes content down
				// (away from the content area boundary).
				if strings.HasPrefix(areaName, "top") {
					pmb.y -= styles.marginTop
				} else if strings.HasPrefix(areaName, "bottom") {
					pmb.y -= styles.marginTop
				}
				// The area is the margin box's border box. Its content
				// (text, image, running element) is laid out in the
				// content box inside border and padding, as in CSS
				// Paged Media 3 §5.3; HTMLBorder then adds padding and
				// border around it.
				contentWd := max(0, pmb.wd-styles.BorderLeftWidth-styles.BorderRightWidth-styles.PaddingLeft-styles.PaddingRight)
				contentHt := max(0, pmb.ht-styles.BorderTopWidth-styles.BorderBottomWidth-styles.PaddingTop-styles.PaddingBottom)

				vl := node.NewVList()
				var err error
				cb.Counters["page"] = len(cb.frontend.Doc.Pages)

				// Check for url() content (image in margin box).
				// The url() token carries the path the CSS parser already
				// resolved against the declaring stylesheet (issue #3).
				if imgURL := firstContentURL(contentTokens); imgURL != "" {
					boxHt := contentHt
					if pmb.areaHeight > 0 {
						boxHt = pmb.areaHeight
					}
					boxWd := contentWd

					// SVG-aware branch. df.Doc.LoadImageFile delegates to
					// baseline-pdf's image.DecodeConfig+tryParsePDFWithBox
					// pipeline, which knows JPEG/PNG/PDF but not SVG.
					// inline <img src="x.svg"> works because
					// inheritablestyles.go uses svgreader directly; the
					// margin-box content:url() path needs the same
					// treatment to keep behaviour consistent.
					if hasSVGExt(imgURL) {
						if svgNode, ok := loadSVGForMarginBox(imgURL, boxHt, df); ok {
							vl = node.Vpack(svgNode)
							switch pmb.halign {
							case frontend.HAlignCenter:
								pmb.x += (boxWd - svgNode.Width) / 2
							case frontend.HAlignRight:
								pmb.x += boxWd - svgNode.Width
							}
						}
					} else if imgfile, imgErr := df.Doc.LoadImageFile(imgURL); imgErr == nil {
						imgNode := df.Doc.CreateImageNodeFromImagefile(imgfile, 1, "/MediaBox")
						// Scale proportionally to fit the margin box height.
						scale := float64(boxHt) / float64(imgNode.Height)
						imgNode.Height = boxHt
						imgNode.Width = bag.ScaledPoint(float64(imgNode.Width) * scale)
						vl = node.Vpack(imgNode)
						// Align image within the margin box area.
						switch pmb.halign {
						case frontend.HAlignCenter:
							pmb.x += (boxWd - imgNode.Width) / 2
						case frontend.HAlignRight:
							pmb.x += boxWd - imgNode.Width
						}
					}
				}

				// Running element content (CSS GCPM element(name)): the
				// element captured via `position: running(name)` is
				// re-formatted at the margin box width. Its own computed
				// styles (from its original place in the document) apply;
				// the margin box's text-related styles do not leak in.
				isRunningElement := false
				if vl.List == nil {
					if elName := firstContentElement(contentTokens); elName != "" {
						if runTe, ok := cb.runningElements[elName]; ok {
							// The margin box is a pagination artifact:
							// its running element is built untagged, or
							// it would bring structure elements and
							// marked content into the artifact, which
							// PDF/UA does not allow.
							tagging := cb.enableTagging
							cb.enableTagging = false
							vl, err = cb.CreateVlist(runTe, contentWd)
							cb.enableTagging = tagging
							if err != nil {
								return err
							}
							isRunningElement = true
						}
					}
				}

				for _, tok := range contentTokens {
					if tok.Type == ContentCounter && tok.Value == "pages" {
						cb.previousPassReads.Pages = true
					}
				}
				c := evaluateContent(contentTokens, cb.Counters, func(name, position string) string {
					return cb.namedString(name, position, len(cb.frontend.Doc.Pages))
				})
				if vl.List != nil {
					// Image or running-element content: skip text rendering.
				} else if c != "" {
					txt := frontend.NewText()
					cb.applySettings(txt.Settings, styles)
					if styles.Fontsize > 0 {
						txt.Settings[frontend.SettingSize] = styles.Fontsize
					} else if styles.DefaultFontSize > 0 {
						txt.Settings[frontend.SettingSize] = styles.DefaultFontSize
					}
					txt.Settings[frontend.SettingHeight] = contentHt
					txt.Settings[frontend.SettingVAlign] = styles.Valign

					txt.Items = append(txt.Items, c)
					// The margin box paints its background with its box;
					// on the Text it would be painted again behind the runs.
					delete(txt.Settings, frontend.SettingBackgroundColor)
					defaultFontFamily := styles.DefaultFontFamily
					if defaultFontFamily == nil {
						defaultFontFamily = styles.fontfamily
					}
					if defaultFontFamily == nil {
						defaultFontFamily = df.FindFontFamily("serif")
					}
					vl, _, err = df.FormatParagraph(txt, contentWd, frontend.Family(defaultFontFamily), frontend.HorizontalAlign(pmb.halign))
					if err != nil {
						return err
					}

				} else {
					vl = node.NewVList()
					vl.Width = contentWd
					vl.Height = contentHt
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
				outputY := pmb.y
				if pmb.areaHeight > 0 && pmb.areaHeight < pmb.ht {
					outputY -= pmb.ht - pmb.areaHeight
				}
				// The text path handles vertical-align inside
				// FormatParagraph (SettingHeight + SettingVAlign); a
				// running element arrives as a finished VList at its
				// natural height, so align it here within the margin
				// box area. Without vertical-align it is centered, as
				// the text is and as CSS Paged Media 3 (§5.3) has it for
				// the top and bottom boxes and the corners.
				if isRunningElement {
					if free := pmb.ht - (vl.Height + vl.Depth); free > 0 {
						switch styles.Valign {
						case frontend.VAlignTop:
						case frontend.VAlignBottom:
							outputY -= free
						default:
							outputY -= free / 2
						}
					}
				}
				df.Doc.CurrentPage.OutputAt(pmb.x, outputY, vl)
				cb.stylesStack.PopStyles()
			}
		}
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
