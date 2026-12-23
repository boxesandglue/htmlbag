package htmlbag

import (
	"strings"

	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/backend/node"
	"github.com/boxesandglue/boxesandglue/backend/text/bidi"
	"github.com/boxesandglue/boxesandglue/frontend"
)

// mathMLNamespace is the MathML namespace URI required on the root <math>
// element of a standalone MathML document (PDF/UA-2 associated file,
// MathML Core).
const mathMLNamespace = "http://www.w3.org/1998/Math/MathML"

// ensureMathMLNamespace re-attaches the MathML namespace declaration to the
// root <math> element when it is missing. The HTML5 parser tracks the
// namespace implicitly, but html.Render drops the xmlns attribute when
// serialising foreign content; as a standalone associated file the MathML
// must be self-describing XML. If src already declares any xmlns it is left
// untouched.
func ensureMathMLNamespace(src string) string {
	if strings.Contains(src, "xmlns") {
		return src
	}
	return strings.Replace(src, "<math", `<math xmlns="`+mathMLNamespace+`"`, 1)
}

// pdfTagInfo records the PDF SSN role name and its HTML5 equivalent (if any)
// for a structural role. The SSN name is the role identifier in the PDF 1.7
// Standard Structure Namespace (and PDF 2.0 SSN, which inherits it). The
// HTML5 name is the lowercase tag name used when emitting under the HTML5
// namespace for PDF/UA-2.
type pdfTagInfo struct {
	ssn   string
	html5 string // empty if no HTML5 equivalent
}

// htmlToPDFTag maps HTML element names to structural role info. Use
// pdfRoleForTag to resolve the format-appropriate (role, namespace) pair.
//
// pre maps to P because PDF/UA-1 treats Code as an inline structure element
// — peer of Span/Quote/Link, never a top-level block. Goldmark renders
// Markdown code blocks as <pre><code>…</code></pre>; mapping <pre> to P
// keeps the inner <code> as inline Code inside a proper block container,
// which is what PAC expects. Without this PAC reports "Possibly
// inappropriate use of a Code structure element" for every fenced code
// block in the document.
var htmlToPDFTag = map[string]pdfTagInfo{
	"h1":         {"H1", "h1"},
	"h2":         {"H2", "h2"},
	"h3":         {"H3", "h3"},
	"h4":         {"H4", "h4"},
	"h5":         {"H5", "h5"},
	"h6":         {"H6", "h6"},
	"p":          {"P", "p"},
	"div":        {"Div", "div"},
	"span":       {"Span", "span"},
	"a":          {"Link", "a"},
	"img":        {"Figure", "img"},
	"figure":     {"Figure", "figure"},
	"figcaption": {"Caption", "figcaption"},
	"caption":    {"Caption", "caption"},
	"table":      {"Table", "table"},
	"thead":      {"THead", "thead"},
	"tbody":      {"TBody", "tbody"},
	"tfoot":      {"TFoot", "tfoot"},
	"tr":         {"TR", "tr"},
	"th":         {"TH", "th"},
	"td":         {"TD", "td"},
	"ul":         {"L", "ul"},
	"ol":         {"L", "ol"},
	"li":         {"LI", "li"},
	"blockquote": {"BlockQuote", "blockquote"},
	"code":       {"Code", "code"},
	"pre":        {"P", "p"},
	"section":    {"Sect", "section"},
	"article":    {"Art", "article"},
}

// canonicalToHTML5 maps canonical PDF SSN role names to their HTML5
// equivalents. Entries with empty html5 use the PDF 2.0 SSN namespace
// under UA-2. This map is the single source of truth for the format-
// aware role/namespace resolution in roleAndNS; htmlToPDFTag is its
// HTML-tag-keyed view (built at init time).
var canonicalToHTML5 = map[string]string{
	// PDF 2.0 SSN with no HTML5 equivalent
	"Document": "", // root element role
	"Part":     "",
	"Note":     "",
	"L":        "", // ambiguous: ul or ol; kept structural
	"LBody":    "",
	"Lbl":      "",
	// HTML5-mapped roles
	"Sect":       "section",
	"Art":        "article",
	"P":          "p",
	"H1":         "h1",
	"H2":         "h2",
	"H3":         "h3",
	"H4":         "h4",
	"H5":         "h5",
	"H6":         "h6",
	"Div":        "div",
	"Span":       "span",
	"Link":       "a",
	"Figure":     "figure",
	"Caption":    "caption",
	"Code":       "code",
	"BlockQuote": "blockquote",
	"Table":      "table",
	"THead":      "thead",
	"TBody":      "tbody",
	"TFoot":      "tfoot",
	"TR":         "tr",
	"TH":         "th",
	"TD":         "td",
	"LI":         "li",
}

// pdf17OnlyRoles lists canonical role names whose target under
// PDF/UA-2 RoleMapNS must be the PDF 1.7 Standard Structure Namespace
// rather than PDF 2.0 SSN. PDF 2.0 §14.7.2 does not retain every PDF 1.7
// structure type in the PDF 2.0 SSN, and veraPDF's UA-2 profile rejects
// RoleMapNS targets that don't resolve to a recognised standard type. The
// PDF 1.7 SSN is one of the three allowed namespaces under ISO 14289-2
// §8.2.4, so mapping to it is conformant.
var pdf17OnlyRoles = map[string]bool{
	"Art":        true,
	"BlockQuote": true,
	"Code":       true,
}

// pdf20Renamed maps the canonical PDF 1.7 role names that PDF 2.0 SSN
// replaced to their PDF 2.0 names (ISO 32000-2 §14.8.4): under PDF/UA-2 a
// Note in the PDF 2.0 namespace is no standard type, and veraPDF rejects it.
var pdf20Renamed = map[string]string{
	"Note": "FENote",
}

// html5RoleMap returns the RoleMapNS contents for the HTML5 namespace
// under PDF/UA-2: each HTML5 element name we may emit as a structure
// role is mapped to its canonical equivalent in a standard namespace.
// Most roles target PDF 2.0 SSN; roles in pdf17OnlyRoles target PDF 1.7
// SSN. Built from canonicalToHTML5 so the two stay in lockstep.
func html5RoleMap() map[string]document.NamespaceRoleEntry {
	m := make(map[string]document.NamespaceRoleEntry, len(canonicalToHTML5))
	for canonical, html5 := range canonicalToHTML5 {
		if html5 == "" {
			continue
		}
		targetNS := document.NamespacePDF20SSN
		if pdf17OnlyRoles[canonical] {
			targetNS = document.NamespacePDF17SSN
		}
		m[html5] = document.NamespaceRoleEntry{
			TargetRole: canonical,
			TargetNS:   targetNS,
		}
	}
	return m
}

// roleAndNS translates a canonical PDF SSN role name to the (role, namespace)
// pair appropriate for the given document format.
//
//   - UA-1 (or any non-UA-2 format): returns (canonical, "") — empty NS means
//     no /NS attribute is written; the element falls into the default PDF 1.7
//     SSN, which is what UA-1 expects.
//   - UA-2: returns the HTML5-equivalent lowercase role with the HTML5
//     namespace if known, otherwise falls back to the canonical role, or its
//     PDF 2.0 name from pdf20Renamed, with the PDF 2.0 SSN namespace.
func roleAndNS(canonical string, format document.Format) (role, ns string) {
	if !format.IsPDFUA2() {
		return canonical, ""
	}
	if html5, ok := canonicalToHTML5[canonical]; ok && html5 != "" {
		return html5, document.NamespaceHTML5
	}
	if renamed, ok := pdf20Renamed[canonical]; ok {
		return renamed, document.NamespacePDF20SSN
	}
	return canonical, document.NamespacePDF20SSN
}

// newSE constructs a StructureElement with role and namespace resolved from
// the canonical PDF SSN name under the given format.
func newSE(canonical string, format document.Format) *document.StructureElement {
	role, ns := roleAndNS(canonical, format)
	return &document.StructureElement{Role: role, NS: ns}
}

// structKey names what a structure element was made for: a Text or an image
// node, and which of its elements when it has several.
type structKey struct {
	source    any
	part      string
	row, cell int
}

// structElem returns the structure element for key, a new one with the role
// canonical. Content that is built again for a page of another width
// (reflowRebuild) gets the element of its first build, which is in the tree
// already: a second one would leave the first behind without content but with
// its ActualText, so a screen reader would read the text twice.
func (cb *CSSBuilder) structElem(key structKey, canonical string) *document.StructureElement {
	if te, ok := key.source.(*frontend.Text); ok {
		if source, ok := cb.structSources[te]; ok {
			key.source = source
		}
	}
	if se := cb.structElems[key]; se != nil && cb.reflowRebuild {
		return se
	}
	se := newSE(canonical, cb.frontend.Doc.Format)
	if cb.structElems == nil {
		cb.structElems = map[structKey]*document.StructureElement{}
	}
	cb.structElems[key] = se
	return se
}

// sameStructure gives te, a copy made of source for a rebuild, the structure
// elements of source.
func (cb *CSSBuilder) sameStructure(te, source *frontend.Text) {
	if first, ok := cb.structSources[source]; ok {
		source = first
	}
	if cb.structSources == nil {
		cb.structSources = map[*frontend.Text]*frontend.Text{}
	}
	cb.structSources[te] = source
}

// addChild puts child below parent unless it is in the tree already, as the
// element of rebuilt content is (structElem).
func addChild(parent, child *document.StructureElement) {
	if child.Parent == nil {
		parent.AddChild(child)
	}
}

// canonicalRoleForTag returns the canonical PDF SSN role name for an HTML
// tag, or "" if the tag has no structural mapping. Use this for internal
// logic that needs stable identifiers ("P", "LI", "Figure") regardless of
// the document format. Pass the result to newSE or roleAndNS to obtain the
// emission-ready (role, namespace) pair.
func canonicalRoleForTag(htmlTag string) string {
	if info, ok := htmlToPDFTag[htmlTag]; ok {
		return info.ssn
	}
	return ""
}

// isGrouping reports whether a role groups blocks and must not hold text
// itself.
func isGrouping(canonical string) bool {
	switch canonical {
	case "Div", "Sect", "Art", "BlockQuote":
		return true
	}
	return false
}

// blockRole returns the role of the structure element of a block of text
// with the HTML tag tag, "" for none. hasText, figureBlock and inlineFigures
// describe its content: text, nothing but one image, images among the text.
// intoParent reports that the text is content of the element around it,
// cb.structureCurrent, instead.
func (cb *CSSBuilder) blockRole(tag string, hasText, figureBlock, inlineFigures bool) (canonical string, intoParent bool) {
	canonical = canonicalRoleForTag(tag)
	if canonical == "P" || canonical == "" {
		if figureBlock {
			canonical = "Figure"
		} else if hasText || inlineFigures {
			canonical = "P"
		}
	}
	// A grouping element without text or images has nothing to tag. A
	// background of such a box stays an artifact.
	if isGrouping(canonical) && !hasText && !inlineFigures {
		canonical = ""
	}
	// Text without an element of its own in a paragraph or a heading,
	// beside a block in it such as an image with display: block, is content
	// of that element, as in the accessibility tree of a browser: a P must
	// not hold a P (ISO 32005), and the image is a Figure in the paragraph,
	// as one among text.
	if canonical == "P" && tag == "" && holdsInlineOnly(cb.structureCurrent) {
		return "", true
	}
	return canonical, false
}

// hasRightToLeft reports whether the text of te has a right-to-left
// character (bidi class R or AL).
func hasRightToLeft(te *frontend.Text) bool {
	for _, r := range extractTextContent(te) {
		props, _ := bidi.LookupRune(r)
		if c := props.Class(); c == bidi.R || c == bidi.AL {
			return true
		}
	}
	return false
}

// splitTextRuns cuts the text of te at the images and formulas with an
// element of their own (tagInlineFigures, collectHorizontalNodes) and makes
// each run of text between them a Span with the run as ActualText. Every
// string of a run moves into a Text of its own with SettingStructure, so its
// glyphs become the content of the Span. It returns the Spans, Figures and
// Formulas in reading order. White space before the first word of a run
// goes into its ActualText; a run of nothing but white space has no glyphs
// and gets no Span.
func splitTextRuns(te *frontend.Text, format document.Format) []*document.StructureElement {
	var order []*document.StructureElement
	var run *document.StructureElement
	var space strings.Builder
	var walk func(te *frontend.Text)
	walk = func(te *frontend.Text) {
		for i, itm := range te.Items {
			switch t := itm.(type) {
			case string:
				if run == nil {
					if strings.TrimSpace(t) == "" {
						space.WriteString(t)
						continue
					}
					run = newSE("Span", format)
					run.ActualText = space.String()
					space.Reset()
					order = append(order, run)
				}
				run.ActualText += t
				wrapped := frontend.NewText()
				wrapped.Settings[frontend.SettingStructure] = run
				wrapped.Items = append(wrapped.Items, t)
				te.Items[i] = wrapped
			case *frontend.Text:
				// A run from an earlier build keeps its Span.
				if se, ok := t.Settings[frontend.SettingStructure].(*document.StructureElement); ok {
					if se != run {
						run = se
						order = append(order, run)
					}
					continue
				}
				// A transformed text (textTransformItems) is part of the
				// run with its source text, and its glyphs are the
				// content of the run's Span.
				if actual, ok := t.Settings[frontend.SettingActualText].(string); ok {
					if run == nil {
						run = newSE("Span", format)
						run.ActualText = space.String()
						space.Reset()
						order = append(order, run)
					}
					run.ActualText += actual
					t.Settings[frontend.SettingStructure] = run
					continue
				}
				walk(t)
			case *node.HList:
				if se, ok := t.Attributes["_formula_se"].(*document.StructureElement); ok {
					order = append(order, se)
					run = nil
					space.Reset()
				}
			case *node.Image:
				if se, ok := t.Attributes["tag"].(*document.StructureElement); ok {
					order = append(order, se)
					run = nil
					space.Reset()
				}
			case *node.VList:
				if se, ok := t.Attributes["tag"].(*document.StructureElement); ok {
					order = append(order, se)
					run = nil
					space.Reset()
				}
			}
		}
	}
	walk(te)
	return order
}

// holdsInlineOnly reports whether se, if any, is an element whose content is
// inline, a paragraph or a heading, which must not hold a P.
func holdsInlineOnly(se *document.StructureElement) bool {
	if se == nil {
		return false
	}
	switch strings.ToUpper(se.Role) {
	case "P", "H1", "H2", "H3", "H4", "H5", "H6":
		return true
	}
	return false
}

// tagVList sets the "tag" attribute on a VList so that the backend emits
// the correct BDC/EMC marked content operators during shipout.
func tagVList(vl *node.VList, se *document.StructureElement) {
	if vl.Attributes == nil {
		vl.Attributes = node.H{}
	}
	vl.Attributes["tag"] = se
}

// eachImageAlt calls fn for each image in the Text tree te that has an alt
// text, in document order, with the attributes of the node the image is drawn
// with: a *node.Image for a raster or PDF image, a *node.VList for an SVG or
// an image sized later. An image with an empty alt is decorative and skipped.
func eachImageAlt(te *frontend.Text, fn func(attrs node.H, alt string)) {
	for _, itm := range te.Items {
		var attrs node.H
		switch t := itm.(type) {
		case *node.Image:
			attrs = t.Attributes
		case *node.VList:
			attrs = t.Attributes
		case *frontend.Text:
			eachImageAlt(t, fn)
			continue
		}
		if alt, _ := attrs["alt"].(string); alt != "" {
			fn(attrs, alt)
		}
	}
}

// firstImageAlt returns the first alt text of an image in te, or "".
func firstImageAlt(te *frontend.Text) string {
	first := ""
	eachImageAlt(te, func(_ node.H, alt string) {
		if first == "" {
			first = alt
		}
	})
	return first
}

// countImageAlts returns the number of images with an alt text in te.
func countImageAlts(te *frontend.Text) int {
	n := 0
	eachImageAlt(te, func(node.H, string) { n++ })
	return n
}

// tagInlineFigures gives each image with an alt text in the Text tree te a
// Figure element of its own, with that /Alt, in the "tag" attribute of the
// node the image is drawn with, and returns the elements in document order.
// Boxes and glue gives each a marked-content sequence of its own, which
// interrupts the sequence of the text around it, as for an inline formula.
// The caller links them below the element that holds the text, whose
// /ActualText would hide them.
func (cb *CSSBuilder) tagInlineFigures(te *frontend.Text) []*document.StructureElement {
	var figures []*document.StructureElement
	eachImageAlt(te, func(attrs node.H, alt string) {
		se, ok := attrs["tag"].(*document.StructureElement)
		if !ok || !cb.reflowRebuild {
			se = newSE("Figure", cb.frontend.Doc.Format)
			se.Alt = alt
			attrs["tag"] = se
		}
		figures = append(figures, se)
	})
	return figures
}

// tagFloatFigure gives box, the float box of n, an image that floats beside
// the text of a container, a Figure with the alt text of n, below the element
// the float stands in. Taken out of the text, the image is not among those
// tagInlineFigures finds, and the box would be an artifact (issue #117). The
// box is painted before the text beside it, so the Figure reads before it,
// as in the source. An image without an alt text is decorative and stays an
// artifact.
func (cb *CSSBuilder) tagFloatFigure(n node.Node, box *node.VList) {
	if !cb.enableTagging || cb.structureCurrent == nil {
		return
	}
	var attrs node.H
	switch t := n.(type) {
	case *node.Image:
		attrs = t.Attributes
	case *node.VList:
		attrs = t.Attributes
	}
	alt, _ := attrs["alt"].(string)
	if alt == "" {
		return
	}
	se := cb.structElem(structKey{source: n}, "Figure")
	se.Alt = alt
	addChild(cb.structureCurrent, se)
	if img, ok := n.(*node.Image); ok && img.ImageFile != nil && img.ImageFile.Format == "pdf" {
		tagVListAsXObjectFigure(box, se)
		return
	}
	tagVList(box, se)
}

// tagVListAsXObjectFigure marks the VList as a Figure whose body is a single
// imported PDF Form XObject. Instead of emitting a BDC/EMC pair on the page
// around the /Do, the backend will route the structure attachment via a
// /StructParent on the XObject and an OBJR entry in se.K — PDF 1.7 §14.7.4.4
// + PDF/UA-1 §7.1 Note 1. This is the only path that stops Adobe Acrobat's
// tag inspector from expanding the imported XObject's path operators into a
// "Pfad / Path" list under the Figure tag.
func tagVListAsXObjectFigure(vl *node.VList, se *document.StructureElement) {
	if vl.Attributes == nil {
		vl.Attributes = node.H{}
	}
	vl.Attributes["tag"] = se
	vl.Attributes["xobject-figure"] = true
}

// registerDestination makes se the structure destination of links to id,
// unless an element closer to the start of the document has it already.
func (cb *CSSBuilder) registerDestination(id string, se *document.StructureElement) {
	if id == "" || se == nil {
		return
	}
	doc := cb.frontend.Doc
	if doc.StructureDestinations == nil {
		doc.StructureDestinations = map[string]*document.StructureElement{}
	}
	if _, ok := doc.StructureDestinations[id]; !ok {
		doc.StructureDestinations[id] = se
	}
}

// noteCaption records that caption, a block set above table (or below it,
// without above), is the table's caption, so that its structure element goes
// into the Table. The first caption above the table carries its destination.
func (cb *CSSBuilder) noteCaption(caption, table *frontend.Text, above bool) {
	if cb.captionTables == nil {
		cb.captionTables = map[*frontend.Text]*frontend.Text{}
		cb.pendingCaptions = map[*frontend.Text][]*document.StructureElement{}
	}
	cb.captionTables[caption] = table
	if !above {
		return
	}
	if cb.firstCaptions == nil {
		cb.firstCaptions = map[*frontend.Text]*frontend.Text{}
	}
	if _, ok := cb.firstCaptions[table]; !ok {
		cb.firstCaptions[table] = caption
	}
}
