package htmlbag

import (
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	pdf "github.com/boxesandglue/baseline-pdf"
	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/color"
	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/backend/font"
	"github.com/boxesandglue/boxesandglue/backend/lang"
	"github.com/boxesandglue/boxesandglue/backend/node"
	"github.com/boxesandglue/boxesandglue/frontend"
	"github.com/boxesandglue/boxesandglue/frontend/math/mathml"
	"github.com/boxesandglue/svgreader"
	"golang.org/x/net/html"
	"golang.org/x/text/language"
)

var (
	tenpt    = bag.MustSP("10pt")
	tenptflt = bag.MustSP("10pt").ToPT()
)

// settingPageBreakInside is an htmlbag-private frontend.SettingType sentinel
// used to stash the CSS page-break-inside / break-inside value on a
// frontend.Text's Settings map so it survives the Text → VList/row
// materialization pipeline. Upstream frontend.SettingType constants are
// assigned via positive iota; a negative value cannot collide with any
// current or future upstream constant, which avoids widening the external
// frontend API for an htmlbag-internal concern. The sentinel is never
// emitted outside htmlbag: buildVlistInternal and buildTable read it,
// copy the value onto the resulting node's Attributes["pageBreakInside"],
// and delete the sentinel from the source Text's Settings so it cannot
// leak into frontend.FormatParagraph (whose setting-type switch has a
// strict "unknown setting" default that would otherwise error).
const settingPageBreakInside frontend.SettingType = -1

// settingBookmark is an htmlbag-private frontend.SettingType sentinel that
// carries the CSS -bag-bookmark value from style resolution to VList
// construction, mirroring settingPageBreakInside. vlistbuilder reads it to
// build the PDF outline and deletes it from the source Text's Settings so it
// never reaches frontend.FormatParagraph.
const settingBookmark frontend.SettingType = -2

// settingCSSHeight is an htmlbag-private frontend.SettingType sentinel that
// carries the resolved CSS height of a block element. Output() stamps it on
// block Texts (plus SettingBox for empty blocks so they reach the box
// branch); buildVlistInternal materializes the height as a kern and deletes
// the sentinel so it never reaches frontend.FormatParagraph. Two cases:
// an empty block must not collapse (colored swatch, bare spacer), and a
// block whose content is shorter than the declared height must reserve the
// full height in the flow. Content taller than the declared height keeps
// its natural size: min-height semantics, nothing is ever clipped or
// overlapped (CSS overflow: visible painting over following flow is not
// something a typesetting engine should do by default).
const settingCSSHeight frontend.SettingType = -3

// settingLangTag is an htmlbag-private frontend.SettingType sentinel
// carrying a language tag the element itself declared via lang= /
// xml:lang= when that tag differs from the inherited language. The
// PDF/UA tagging paths read it and stamp /Lang on the element's
// structure element; descendants inherit /Lang through the structure
// tree (PDF 1.7 §14.9.2), so only actual switches are stamped.
const settingLangTag frontend.SettingType = -4

// settingFixedHeight carries the -bag-fixed-height of a <tr> to buildTR,
// which moves it onto the row and deletes it, as with settingCSSHeight.
const settingFixedHeight frontend.SettingType = -10

// settingTraceBoxModel marks an element whose -bag-trace is boxmodel, so its
// box gets the box model overlay without the global CSSBuilder.TraceBoxModel.
// Read into HTMLValues where the box is built, and captured from the Text and
// its inline children before FormatParagraph (capturePrivateSettings).
const settingTraceBoxModel frontend.SettingType = -11

// settingTraceLineGrid marks an element whose -bag-trace has linegrid, so that
// its font and line-height define the grid of the flow it is in. Read from
// the Text before the flow starts and captured like settingTraceBoxModel.
const settingTraceLineGrid frontend.SettingType = -12

// settingTransparency carries 1 minus the CSS opacity of an element to the
// place where its box is built (HTMLValues.Transparency). Like the trace marks
// it must not reach FormatParagraph, see capturePrivateSettings.
const settingTransparency frontend.SettingType = -14

// settingBackgroundBelow carries the backgrounds that show through a
// transparent cell to buildTD, see resolveRowBackground.
const settingBackgroundBelow frontend.SettingType = -13

// Sentinels for CSS floats that text flows beside (see float.go). They carry
// state from style resolution and from the block container down to the
// paragraph, and are consumed before FormatParagraph, whose settings switch
// rejects types it does not know.
//
// settingFloat and attrFloat mark the float itself — the first for an element,
// the second for a replaced one, which never becomes a frontend.Text.
// settingClear marks a child that ends the band. settingFloatBands carries the
// bands a child sits in (a bandStamp). settingFlowRoot marks a block with
// display: flow-root, which keeps clear of a float as a whole.
const (
	settingFloat      frontend.SettingType = -5
	settingClear      frontend.SettingType = -6
	settingFloatBands frontend.SettingType = -7
	settingFlowRoot   frontend.SettingType = -8
)

// capturePrivateSettings removes htmlbag's own settings, the negative ones
// above, from te and every Text inline in it, and returns the restore. It goes
// right before frontend formats a Text, whose strict settings switch rejects a
// type it does not know: applySettings stamps them wherever they are declared,
// a <span> included, and whoever makes use of one has read it by then.
// Captured rather than consumed, because the same Text is formatted more than
// once: a table cell measures min/max/final, a page-width reflow rebuilds the
// page.
func capturePrivateSettings(te *frontend.Text) func() {
	type saved struct {
		settings frontend.TypesettingSettings
		key      frontend.SettingType
		value    any
	}
	var taken []saved
	var walk func(t *frontend.Text)
	walk = func(t *frontend.Text) {
		if t == nil {
			return
		}
		for k, v := range t.Settings {
			if k < 0 {
				taken = append(taken, saved{t.Settings, k, v})
				delete(t.Settings, k)
			}
		}
		for _, itm := range t.Items {
			if inner, ok := itm.(*frontend.Text); ok {
				walk(inner)
			}
		}
	}
	walk(te)
	return func() {
		for _, s := range taken {
			s.settings[s.key] = s.value
		}
	}
}

const attrFloat = "float"

// attrFloatMargins carries a floated replaced element's own margins, for the
// same reason attrFloat carries its side: it never becomes a frontend.Text, and
// the anonymous inline run it arrives in has margins of its own (zeros), so
// reading them from there gives a picture no more space than its own box.
const attrFloatMargins = "float-margins"

// isCSSHeightExempt reports whether an element's CSS height is the business
// of a dedicated layout path (table layout, replaced elements) rather than
// the settingCSSHeight flow-space mechanism.
// isTableRowOrCell reports whether tag is a table row or cell, the table
// parts whose CSS `height` acts as the minimum height of the row.
func isTableRowOrCell(tag string) bool {
	switch tag {
	case "tr", "td", "th":
		return true
	}
	return false
}

// isReplacedElement reports whether tag is drawn by collectHorizontalNodes
// as one opaque box rather than from its children. Output() routes such an
// element with display: block through the inline pass, otherwise nothing
// would draw it.
func isReplacedElement(tag string) bool {
	switch tag {
	case "img", "svg", "math", "barcode":
		return true
	}
	return isFormControl(tag)
}

func isCSSHeightExempt(tag string) bool {
	switch tag {
	case "table", "thead", "tbody", "tfoot", "tr", "td", "th", "col", "colgroup", "caption", "img":
		return true
	}
	return false
}

// ParseVerticalAlign parses the input ("top","middle",...) and returns the
// VerticalAlignment value.
func ParseVerticalAlign(align string, styles *FormattingStyles) frontend.VerticalAlignment {
	switch align {
	case "top":
		return frontend.VAlignTop
	case "middle":
		return frontend.VAlignMiddle
	case "bottom":
		return frontend.VAlignBottom
	case "inherit":
		return styles.Valign
	default:
		return styles.Valign
	}
}

// lastAlignments are the values of text-align-last. auto, the initial value,
// leaves the last line to text-align.
var lastAlignments = map[string]frontend.HorizontalAlignment{
	"auto":    frontend.HAlignDefault,
	"initial": frontend.HAlignDefault,
	"start":   frontend.HAlignStart,
	"end":     frontend.HAlignEnd,
	"left":    frontend.HAlignLeft,
	"right":   frontend.HAlignRight,
	"center":  frontend.HAlignCenter,
	"justify": frontend.HAlignJustified,
}

// ParseHorizontalAlign parses the input ("left","center") and returns the
// HorizontalAlignment value. CSS Text 3 §7 logical keywords "start" and "end"
// stay logical here; FormatParagraph resolves them to physical Left/Right
// after paragraph direction is known.
func ParseHorizontalAlign(align string, styles *FormattingStyles) frontend.HorizontalAlignment {
	switch align {
	case "left":
		return frontend.HAlignLeft
	case "center":
		return frontend.HAlignCenter
	case "right":
		return frontend.HAlignRight
	case "justify":
		return frontend.HAlignJustified
	case "start":
		return frontend.HAlignStart
	case "end":
		return frontend.HAlignEnd
	case "inherit":
		return styles.Halign
	default:
		return styles.Halign
	}
}

// ParseRelativeSize converts the string fs to a scaled point. This can be an
// absolute size like 12pt but also a size like 1.2 or 2em. cur is the size a
// percentage, an em and a plain number refer to, root the one a rem refers
// to. It knows no font, so an ex and a ch are half of cur. A value it cannot
// read is cur. Code that knows the element's styles uses their lengths
// instead, see lengthContext.
func ParseRelativeSize(fs string, cur bag.ScaledPoint, root bag.ScaledPoint) bag.ScaledPoint {
	if l, ok := (lengthContext{percent: cur, em: cur, rem: root}).length(fs); ok {
		return l
	}
	return cur
}

// cssGenericFontFamilyAliases maps CSS Fonts 4 generic-family keywords to the
// internal htmlbag family names. The codebase registers "sans" / "serif" /
// "monospace" (htmlbag/fonts.go); CSS uses "sans-serif" as the spec keyword,
// so a verbatim FindFontFamily lookup misses. Only sans-serif needs aliasing
// — "serif" and "monospace" already match by identity, and the remaining
// generics (cursive, fantasy, system-ui, …) are not registered, so they fall
// through to the surrounding fallback.
var cssGenericFontFamilyAliases = map[string]string{
	"sans-serif": "sans",
}

// fontFamilyHint is attached to every unresolved-font-family diagnostic. The
// most likely user question behind such a message is "why is my font not
// used" and the answer is that htmlbag, unlike a browser, never consults the
// system font database.
const fontFamilyHint = "no system font lookup; register the family via @font-face"

// fontFamilyDiag deduplicates the unresolved-font-family diagnostics. The
// fallback semantics recover silently (CSS Fonts 4 §3.1), so without dedup a
// single typo would repeat once per element and per aux pass. The state is
// keyed to the current document: per-element calls within a run share it, a
// new run (fresh frontend.Document, e.g. each aux pass or watch rebuild)
// resets it. Interleaved use of two documents can repeat a message, never
// suppress a first-time one.
var fontFamilyDiag = struct {
	sync.Mutex
	doc      *frontend.Document
	reported map[string]bool
}{}

// fontFamilyDiagFirst reports whether key has not been diagnosed yet for the
// given document and marks it as diagnosed.
func fontFamilyDiagFirst(df *frontend.Document, key string) bool {
	fontFamilyDiag.Lock()
	defer fontFamilyDiag.Unlock()
	if fontFamilyDiag.doc != df {
		fontFamilyDiag.doc = df
		fontFamilyDiag.reported = map[string]bool{}
	}
	if fontFamilyDiag.reported[key] {
		return false
	}
	fontFamilyDiag.reported[key] = true
	return true
}

// logFontFamilyFullMiss logs (once per unique value per document) that no
// entry of the font-family value resolved and the caller reverts to 'serif'.
func logFontFamilyFullMiss(df *frontend.Document, v string) {
	if fontFamilyDiagFirst(df, "fullmiss:"+v) {
		bag.Logger.Warn("Font family not found, reverting to 'serif'", "requested family", v, "hint", fontFamilyHint)
	}
}

// resolveCSSFontFamilyList parses a CSS font-family value (a comma-separated
// prioritised list per CSS Fonts 4 §3.1) and returns ALL families that
// resolve against the document's registered families, in declaration order.
// Each candidate is trimmed of surrounding whitespace and CSS string quotes,
// then looked up directly first and via the generic-keyword alias table if
// the direct lookup misses. Unknown candidates are skipped — the resulting
// stack contains only resolvable entries, deduplicated to preserve
// determinism (a family listed twice contributes once at its first position).
// Each skipped candidate is reported once per document (Info level); a full
// miss stays silent here because the callers decide (and report) the
// fallback. Returns nil if no candidate resolves.
//
// resolveCSSFontFamily is a thin wrapper that returns the first entry of the
// stack and exists for callers that only need the primary family.
func resolveCSSFontFamilyList(v string, df *frontend.Document) []*frontend.FontFamily {
	var stack []*frontend.FontFamily
	var unresolved []string
	seen := map[*frontend.FontFamily]bool{}
	add := func(ff *frontend.FontFamily) {
		if ff == nil || seen[ff] {
			return
		}
		seen[ff] = true
		stack = append(stack, ff)
	}
	for _, part := range strings.Split(v, ",") {
		name := strings.TrimSpace(part)
		name = strings.Trim(name, `"'`)
		if name == "" {
			continue
		}
		if ff := df.FindFontFamily(name); ff != nil {
			add(ff)
			continue
		}
		if alias, ok := cssGenericFontFamilyAliases[name]; ok {
			if ff := df.FindFontFamily(alias); ff != nil {
				add(ff)
				continue
			}
		}
		unresolved = append(unresolved, name)
	}
	if len(stack) > 0 {
		for _, name := range unresolved {
			if fontFamilyDiagFirst(df, "entry:"+name) {
				bag.Logger.Info("font-family entry not registered, using fallback", "family", name, "used", stack[0].Name, "hint", fontFamilyHint)
			}
		}
	}
	return stack
}

func resolveCSSFontFamily(v string, df *frontend.Document) *frontend.FontFamily {
	stack := resolveCSSFontFamilyList(v, df)
	if len(stack) == 0 {
		return nil
	}
	return stack[0]
}

// applyFontFace sets the font family, weight and style of attributes on ih
// and reports whether it set any of them: they choose the element's first
// available font, which ex and ch refer to.
func applyFontFace(ih *FormattingStyles, attributes StyleMap, df *frontend.Document) bool {
	set := false
	if sv, ok := attributes["font-style"]; ok {
		set = true
		switch sv.String() {
		case "italic":
			ih.fontstyle = frontend.FontStyleItalic
		case "normal":
			ih.fontstyle = frontend.FontStyleNormal
		}
	}
	if sv, ok := attributes["font-weight"]; ok {
		set = true
		ih.Fontweight = frontend.ResolveFontWeight(sv.String(), ih.Fontweight)
	}
	if sv, ok := attributes["font-family"]; ok {
		set = true
		v := sv.String()
		ih.fontfamilyStack = resolveCSSFontFamilyList(v, df)
		if len(ih.fontfamilyStack) > 0 {
			ih.fontfamily = ih.fontfamilyStack[0]
		} else {
			// Warn, not Error: the condition is fully recovered from
			// (the PDF is still produced).
			logFontFamilyFullMiss(df, v)
			ih.fontfamily = df.FindFontFamily("serif")
			ih.fontfamilyStack = nil
		}
	}
	return set
}

// StylesToStyles updates the inheritable formattingStyles from the attributes
// (of the current HTML element).
func StylesToStyles(ih *FormattingStyles, attributes StyleMap, df *frontend.Document, curFontSize bag.ScaledPoint) error {
	// Resolve font size first, since some of the attributes depend on the
	// current font size. An em in font-size refers to the parent's size
	// (curFontSize), an em in every other property to the element's own
	// (CSS Values 4 §6.1.1): h1 { font-size: 2em; margin: .5em } has a
	// margin of one parent em.
	// An ex or a ch in font-size refers to the parent's font, which
	// ih.fontUnits still is here.
	if v, ok := attributes["font-size"]; ok {
		parent := lengthContext{percent: curFontSize, em: curFontSize, rem: ih.DefaultFontSize, units: ih.fontUnits}
		if l, ok := parent.length(v.String()); ok {
			ih.Fontsize = l
		} else {
			ih.Fontsize = curFontSize
		}
	}
	fontSize := ih.Fontsize
	// The face comes next: an ex or a ch in any other property refers to
	// the element's first available font.
	if applyFontFace(ih, attributes, df) || ih.fontUnits == nil {
		ih.fontUnits = newFontUnits(df, ih.fontfamily, ih.Fontweight, ih.fontstyle)
	}
	lengths := lengthContext{percent: fontSize, em: fontSize, rem: ih.DefaultFontSize, units: ih.fontUnits}
	// setLength sets *dst to the length v. A value that is no length
	// leaves *dst as it is, as CSS ignores an invalid declaration.
	setLength := func(dst *bag.ScaledPoint, v string) {
		if l, ok := lengths.length(v); ok {
			*dst = l
		}
	}
	// The text decoration this element declares itself, added to the
	// propagated ones after the loop.
	decorationLine := frontend.TextDecorationLineNone
	decorationStyle := frontend.TextDecorationStyleSolid
	var decorationColor *color.Color
	for k, sv := range attributes {
		// Most properties are a keyword, a length or a color, which the CSS
		// text carries faithfully. The few that have internal structure
		// (content lists, url() references) reach for sv's tokens instead.
		v := sv.String()
		switch k {
		case "font-size":
			// already set
		case "hyphens":
			// CSS Text 3 §6: "none" suppresses automatic and soft-hyphen
			// breaks; "manual" allows only soft-hyphen (U+00AD) breaks;
			// "auto" lets the UA hyphenate per language patterns. We carry
			// the keyword as-is and translate to the no-op language at
			// ApplySettings when it's "none" or "manual".
			ih.hyphens = strings.ToLower(strings.TrimSpace(v))
		case "line-snap":
			// CSS Line Grid 1: inherited. contain is not supported and
			// warned about, it leaves the value as it is.
			if s, ok := lineSnapValues[strings.ToLower(strings.TrimSpace(v))]; ok {
				ih.lineSnap = s
			}
		case "hyphenate-character":
			if character, ok := parseHyphenCharacter(v); ok {
				ih.hyphenCharacter = character
			}
		case "hyphenate-limit-chars":
			if limits, ok := parseHyphenLimits(v); ok {
				ih.hyphenLimits = limits
			}
		case "direction":
			// CSS Writing Modes 3 §2.1: explicit base direction for the
			// paragraph. Overrides the content-based auto-detection in
			// FormatParagraph. Unknown values are dropped so the auto path
			// still applies.
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "ltr", "rtl":
				ih.direction = strings.ToLower(strings.TrimSpace(v))
				ih.directionDeclared = true
			}
		case "unicode-bidi":
			// CSS Writing Modes 3 §2.2, not inherited. On an inline
			// element embed, isolate, the overrides and plaintext open a
			// level of their own in the bidi algorithm (ApplySettings
			// passes them on as SettingUnicodeBidi). On a block plaintext
			// sets the paragraph direction from the first strong
			// character, the overrides override the paragraph.
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "plaintext", "isolate", "embed", "bidi-override", "isolate-override", "normal":
				ih.unicodeBidi = strings.ToLower(strings.TrimSpace(v))
			}
		case "-bag-linebreak-hyphen-penalty":
			// boxesandglue-specific: Knuth-Plass hyphen penalty (int).
			// Lower values encourage hyphenation.
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				ih.hyphenPenalty = &n
			}
		case "-bag-linebreak-tolerance":
			// boxesandglue-specific: the line breaker's tolerance, a limit
			// on a line's adjustment ratio, not a badness (float). Higher
			// values allow looser lines.
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f >= 0 {
				ih.linebreakTolerance = &f
			}
		case "-bag-ragged-stretch":
			// boxesandglue-specific: finite stretch of the glue that fills
			// a ragged line (ragged2e), so a ragged paragraph hyphenates.
			// none and 0 keep infinite stretch, auto (and undeclared) is
			// the default of effectiveRaggedStretch.
			switch v = strings.TrimSpace(v); v {
			case "auto":
				ih.raggedStretch = nil
			case "none":
				var none bag.ScaledPoint
				ih.raggedStretch = &none
			default:
				if l, ok := lengths.length(v); ok && l >= 0 {
					ih.raggedStretch = &l
				}
			}
		case "-bag-line-breaker":
			// boxesandglue-specific: how a paragraph chooses its breaks.
			// auto keeps Knuth-Plass; any other name selects a breaker
			// registered with CSSBuilder.RegisterBreaker.
			// inherit, unset and revert keep the cloned parent's breaker.
			switch b := strings.ToLower(strings.TrimSpace(v)); {
			case b == "auto" || b == "initial":
				ih.breaker = ""
			case b != "" && !builtinBreaker(b):
				ih.breaker = b
			}
		case "-bag-leading-model":
			// boxesandglue-specific: how the leading (line-height minus the
			// line's natural height) is distributed. "half" splits it above
			// and below each line box (CSS 2.1 section 10.8.1), "trailing"
			// puts all of it below the line (the TeX-flavored default).
			// Any other name selects a model registered with
			// CSSBuilder.RegisterLineModel.
			// inherit, unset and revert keep the cloned parent's model.
			switch lm := strings.ToLower(strings.TrimSpace(v)); {
			case lm == "half" || lm == "trailing":
				ih.leadingModel = lm
				ih.lineModel = ""
			case lm == "initial":
				ih.leadingModel = "half"
				ih.lineModel = ""
			case lm != "" && !builtinLeadingModel(lm):
				ih.lineModel = lm
			}
		case "display":
			ih.Hide = (v == "none")
			ih.flowRoot = (v == "flow-root")
		case "background-color":
			ih.BackgroundColor = df.GetColor(v)
		case "opacity":
			if opacity, ok := parseOpacity(v); ok {
				ih.transparency = 1 - opacity
			}
		case "transform":
			ih.transform, _ = parseTransform(v, lengths)
		case "transform-origin":
			if origin, ok := parseTransformOrigin(v, lengths); ok {
				ih.transformOrigin = &origin
			}
		case "border-right-width", "border-left-width", "border-top-width", "border-bottom-width":
			size, ok := lengths.length(v)
			if !ok {
				break
			}
			switch k {
			case "border-right-width":
				ih.BorderRightWidth = size
			case "border-left-width":
				ih.BorderLeftWidth = size
			case "border-top-width":
				ih.BorderTopWidth = size
			case "border-bottom-width":
				ih.BorderBottomWidth = size
			}
		case "border-top-right-radius", "border-top-left-radius", "border-bottom-right-radius", "border-bottom-left-radius":
			size, ok := lengths.length(v)
			if !ok {
				break
			}
			switch k {
			case "border-top-right-radius":
				ih.BorderTopRightRadius = size
			case "border-top-left-radius":
				ih.BorderTopLeftRadius = size
			case "border-bottom-left-radius":
				ih.BorderBottomLeftRadius = size
			case "border-bottom-right-radius":
				ih.BorderBottomRightRadius = size
			}
		case "border-right-style", "border-left-style", "border-top-style", "border-bottom-style":
			sty := parseBorderStyle(v)
			switch k {
			case "border-right-style":
				ih.BorderRightStyle = sty
			case "border-left-style":
				ih.BorderLeftStyle = sty
			case "border-top-style":
				ih.BorderTopStyle = sty
			case "border-bottom-style":
				ih.BorderBottomStyle = sty
			}

		case "border-right-color":
			ih.BorderRightColor = df.GetColor(v)
		case "border-left-color":
			ih.BorderLeftColor = df.GetColor(v)
		case "border-top-color":
			ih.BorderTopColor = df.GetColor(v)
		case "border-bottom-color":
			ih.BorderBottomColor = df.GetColor(v)
		case "border-spacing":
			// One length for both directions, or horizontal then vertical.
			parts := strings.Fields(v)
			if len(parts) >= 1 {
				setLength(&ih.borderSpacingH, parts[0])
				ih.borderSpacingV = ih.borderSpacingH
			}
			if len(parts) >= 2 {
				setLength(&ih.borderSpacingV, parts[1])
			}
		case "color":
			if v == "transparent" {
				// The keyword means "paint nothing", which is what a background
				// wants. Text without a color operator would come out black.
				v = "rgba(0,0,0,0)"
			}
			ih.color = df.GetColor(v)
		case "content":
			// Check for leader() function: leader('.') or leader(".")
			if strings.HasPrefix(v, "leader(") && strings.HasSuffix(v, ")") {
				if pattern, ok := leaderPattern(v[7 : len(v)-1]); ok {
					ih.leaderContent = pattern
				}
			}
		case "font-style", "font-weight", "font-family":
			// already set, see applyFontFace
		case "font-feature-settings":
			if strings.TrimSpace(v) == "normal" {
				ih.fontfeatures = nil
			} else {
				ih.fontfeatures = append(ih.fontfeatures, cssFontFeatureSettings(v)...)
			}
		case "font-variant-numeric":
			if features, ok := parseFontVariantNumeric(v); ok {
				ih.numericFeatures = features
			}
		case "font-variation-settings":
			// Parse CSS syntax: "wght" 700, "wdth" 100
			if ih.variationSettings == nil {
				ih.variationSettings = make(map[string]float64)
			}
			parseVariationSettings(v, ih.variationSettings)
		case "list-style-type":
			ih.ListStyleType = v
		case "text-transform":
			if tr, _, ok := parseTextTransform(v); ok {
				ih.textTransform = tr
			}
		case "hanging-punctuation":
			switch v {
			case "allow-end":
				ih.hangingPunctuation = frontend.HangingPunctuationAllowEnd
			}
		case "letter-spacing":
			if v != "normal" {
				setLength(&ih.letterSpacing, v)
			}
		case "word-spacing":
			switch v = strings.TrimSpace(v); {
			case v == "normal":
				ih.wordSpacing = 0
			case strings.HasSuffix(v, "%"):
				// CSS Text 4 takes a percentage of the space width, which
				// the font only knows when the text is set.
				bag.Logger.Warn("word-spacing takes `normal` or a length, ignoring the percentage", "value", v)
			default:
				setLength(&ih.wordSpacing, v)
			}
		case "line-height":
			if v == "normal" {
				ih.lineheight = 0
				ih.lineheightFactor = 1.2
			} else if factor, err := strconv.ParseFloat(v, 64); err == nil {
				// Unitless value like "1.5" — store as factor, inherit per element
				ih.lineheight = 0
				ih.lineheightFactor = factor
			} else {
				// Absolute value like "18pt", "1.5em", "150%"
				if l, ok := lengths.length(v); ok {
					ih.lineheight = l
					ih.lineheightFactor = 0
				}
			}
		case "margin-bottom":
			// auto is 0 above and below a block (CSS 2.1 §10.6.3).
			if v != "auto" {
				setLength(&ih.marginBottom, v)
			}
		case "margin-left":
			if ih.marginLeftAuto = v == "auto"; !ih.marginLeftAuto {
				setLength(&ih.marginLeft, v)
			}
		case "margin-right":
			if ih.marginRightAuto = v == "auto"; !ih.marginRightAuto {
				setLength(&ih.marginRight, v)
			}
		case "margin-top":
			if v != "auto" {
				setLength(&ih.marginTop, v)
			}
		case "page-break-after", "break-after":
			ih.pageBreakAfter = v
		case "page-break-before", "break-before":
			ih.pageBreakBefore = v
		case "page-break-inside", "break-inside":
			ih.pageBreakInside = v
		case "widows", "orphans":
			n := 0
			if lv := strings.TrimSpace(v); lv != "initial" {
				var err error
				if n, err = strconv.Atoi(lv); err != nil || n < 1 {
					break
				}
			}
			if k == "widows" {
				ih.widows = n
			} else {
				ih.orphans = n
			}
		case "-bag-bookmark":
			// boxesandglue-specific PDF outline control. Grammar:
			// `none | [<integer>] [open|closed]`. Read in vlistbuilder.
			ih.bookmark = strings.ToLower(strings.TrimSpace(v))
		case "-bag-trace":
			// boxmodel, linegrid, both or none; anything else traces
			// nothing.
			traces := strings.Fields(strings.ToLower(v))
			ih.traceBoxModel = slices.Contains(traces, "boxmodel")
			ih.traceLineGrid = slices.Contains(traces, "linegrid")
		case "position":
			// CSS 2.1 §9.3.1: position keyword. Unknown values
			// fall through to static via the lowercase-trim. We
			// only act on it later when IsPositioned() is true.
			ih.position = strings.ToLower(strings.TrimSpace(v))
		case "top":
			ih.topOffset = parseOffsetValue(v, lengths)
		case "right":
			ih.rightOffset = parseOffsetValue(v, lengths)
		case "bottom":
			ih.bottomOffset = parseOffsetValue(v, lengths)
		case "left":
			ih.leftOffset = parseOffsetValue(v, lengths)
		case "z-index":
			ih.zIndex = parseZIndexValue(v)
		case "padding-inline-start":
			setLength(&ih.paddingInlineStart, v)
		case "padding-bottom":
			setLength(&ih.PaddingBottom, v)
		case "padding-left":
			setLength(&ih.PaddingLeft, v)
		case "padding-right":
			setLength(&ih.PaddingRight, v)
		case "padding-top":
			setLength(&ih.PaddingTop, v)
		case "-bag-tab-stops":
			stops, err := parseTabStops(v, lengths)
			if err != nil {
				return err
			}
			ih.tabStops = stops
		case "tab-size":
			if ts, err := strconv.Atoi(v); err == nil {
				ih.tabsizeSpaces = ts
			} else {
				setLength(&ih.tabsize, v)
			}
		case "float":
			// Only the values text flows beside; the paged-media ones
			// (top/before/bottom/after) are handled by isFloatElement.
			// inside and outside are resolved against the page the float
			// lands on (see resolveFloatSide).
			if v == "left" || v == "right" || v == "inside" || v == "outside" {
				ih.floatSide = v
			}
		case "-bag-float-gutter":
			if l, ok := lengths.length(v); ok {
				ih.floatGutter = max(0, l)
			}
		case "clear":
			if v == "left" || v == "right" || v == "both" || v == "inside" || v == "outside" {
				ih.clear = v
			}
		case "text-align":
			ih.Halign = ParseHorizontalAlign(v, ih)
		case "text-align-last":
			// Any other value leaves the inherited one in place, which
			// covers inherit, unset and revert.
			if align, ok := lastAlignments[strings.ToLower(strings.TrimSpace(v))]; ok {
				ih.halignLast = align
			}
		case "text-box-trim":
			ih.textBoxTrim = parseTextBoxTrim(v, ih.textBoxTrim)
		case "text-box-edge":
			checkTextBoxEdge(v)
		case "text-box":
			ih.textBoxTrim = parseTextBox(v, ih.textBoxTrim)
		case "-bag-text-box-trim-at-break":
			switch v {
			case "none":
				ih.trimAtBreak = false
			case "trim-end":
				ih.trimAtBreak = true
			default:
				bag.Logger.Warn("unknown -bag-text-box-trim-at-break value", "value", v)
			}
		case "column-count":
			switch n, err := strconv.Atoi(strings.TrimSpace(v)); {
			case v == "auto":
				ih.multicol.count = 0
			case err == nil && n > 0:
				ih.multicol.count = n
			default:
				bag.Logger.Warn("column-count needs auto or a positive integer", "value", v)
			}
		case "column-gap":
			if v == "normal" {
				ih.multicol.gap, ih.multicol.gapSet = 0, false
			} else {
				if l, ok := lengths.length(v); ok {
					ih.multicol.gap, ih.multicol.gapSet = l, true
				}
			}
		case "column-span":
			switch v {
			case "none":
				ih.multicol.spanAll = false
			case "all":
				ih.multicol.spanAll = true
			default:
				bag.Logger.Warn("unknown column-span value", "value", v)
			}
		case "column-fill":
			switch v {
			case "balance", "balance-all":
				ih.multicol.fillAuto = false
			case "auto":
				ih.multicol.fillAuto = true
			default:
				bag.Logger.Warn("unknown column-fill value", "value", v)
			}
		case "column-rule-width":
			setLength(&ih.multicol.ruleWidth, v)
		case "column-rule-style":
			ih.multicol.ruleStyle = parseBorderStyle(v)
		case "column-rule-color":
			// currentcolor, the initial value, is the element's color,
			// which Output fills in.
			ih.multicol.ruleColor = nil
			if !strings.EqualFold(v, "currentcolor") {
				ih.multicol.ruleColor = df.GetColor(v)
			}
		case "box-decoration-break":
			switch v {
			case "slice":
				ih.decorationClone = false
			case "clone":
				ih.decorationClone = true
			default:
				bag.Logger.Warn("unknown box-decoration-break value", "value", v)
			}
		case "caption-side":
			switch v {
			case "top", "block-start":
				ih.captionBottom = false
			case "bottom", "block-end":
				ih.captionBottom = true
			default:
				bag.Logger.Warn("unknown caption-side value, ignoring it", "value", v)
			}
		case "border-collapse":
			switch v {
			case "separate":
				ih.borderModel = frontend.BorderModelSeparate
			case "collapse":
				ih.borderModel = frontend.BorderModelCollapse
			}
		case "text-decoration-style":
			switch v {
			case "solid":
				decorationStyle = frontend.TextDecorationStyleSolid
			case "double":
				decorationStyle = frontend.TextDecorationStyleDouble
			case "dotted":
				decorationStyle = frontend.TextDecorationStyleDotted
			case "dashed":
				decorationStyle = frontend.TextDecorationStyleDashed
			case "wavy":
				decorationStyle = frontend.TextDecorationStyleWavy
			}
		case "text-decoration-color":
			decorationColor = df.GetColor(v)
		case "text-decoration-line":
			// CSS allows several lines at once ("underline line-through").
			for _, kw := range strings.Fields(v) {
				switch kw {
				case "underline":
					decorationLine |= frontend.TextDecorationUnderline
				case "overline":
					decorationLine |= frontend.TextDecorationOverline
				case "line-through":
					decorationLine |= frontend.TextDecorationLineThrough
				}
			}
		case "text-indent":
			setLength(&ih.indent, v)
			ih.indentRows = 1
		case "-bag-italic-correction":
			// Custom property: heuristic kerns between adjacent slanted
			// and upright glyph runs (there is no OpenType metric for
			// text italic correction). Inherited; "auto" enables, "none"
			// disables.
			ih.italicCorrection = strings.TrimSpace(v) == "auto"
		case "font-synthesis-style":
			ih.synthesizeItalic = strings.TrimSpace(v) == "auto"
		case "font-synthesis":
			ih.synthesizeItalic = slices.Contains(strings.Fields(v), "style")
		case "font-synthesis-small-caps":
			ih.smallCapsNoSynth = strings.TrimSpace(v) == "none"
		case "font-variant-caps":
			ih.smallCaps = strings.TrimSpace(v) == "small-caps"
		case "initial-letter":
			// CSS Inline Layout 3 dropcaps. v1 reads the size (number of
			// lines the initial spans); the optional sink argument and
			// raised caps are not supported. The selector matcher has no
			// ::first-letter pseudo-element matching yet, so the
			// property is accepted on the block element itself.
			fields := strings.Fields(v)
			if len(fields) > 0 {
				if fields[0] == "normal" {
					ih.initialLetterLines = 0
				} else if n, err := strconv.ParseFloat(fields[0], 64); err == nil && n >= 1 {
					ih.initialLetterLines = int(n + 0.5)
				}
			}
		case "user-select":
			// ignore
		case "counter-reset":
			// CSS Lists 3 §3.1: counter-reset is a list of one or more
			// "<name> [<integer>]?" pairs. Each pair creates a counter
			// in this element's scope. The integer is optional and
			// defaults to 0.
			ih.counterReset = parseCounterList(v, 0)
		case "counter-increment":
			// CSS Lists 3 §3.2: counter-increment increments the nearest
			// counter of the given name in the ancestor chain. The
			// integer is optional and defaults to 1.
			ih.counterIncrement = parseCounterList(v, 1)
		case "vertical-align":
			switch v {
			case "baseline":
				// Align with the parent's baseline. The inherited shift is
				// kept on purpose: the parent's baseline may itself be
				// shifted, and children align relative to it.
			// sub/super shift to the proper script position of the
			// *parent's* box (CSS 2.1 §10.8.1), so the offset is computed
			// from the parent font size (curFontSize). ih.Fontsize is
			// already the element's own size at this point, and script
			// markup almost always shrinks font-size — the shift must not
			// shrink with it. -1/5 and +1/3 of the parent em follow common
			// UA practice. The shift adds to an inherited one so nested
			// scripts stack.
			case "sub":
				ih.yoffset -= curFontSize / 5
			case "super":
				ih.yoffset += curFontSize / 3
			case "top", "text-top":
				// CSS distinguishes between top (line-box top) and text-top
				// (parent font ascent). htmlbag has no first-class line-box
				// layout, so both map to VAlignTop. For inline images this is
				// resolved to "image top at parent ascent" (text-top semantics)
				// via the Height/Depth split in the img-case handler.
				ih.Valign = frontend.VAlignTop
			case "middle":
				ih.Valign = frontend.VAlignMiddle
			case "bottom", "text-bottom":
				ih.Valign = frontend.VAlignBottom
			default:
				// <length> | <percentage>: explicit baseline shift, positive
				// raises. Percentages refer to the element's own line-height,
				// em lengths to its own font size (CSS 2.1 §10.8.1); the
				// shift adds to an inherited one. The leading-character guard
				// keeps non-numeric keywords (inherit, …) away from the
				// numeric parser, leaving them as no-ops as before.
				if v != "" && strings.ContainsRune("+-.0123456789", rune(v[0])) {
					base := ih.Fontsize
					if strings.HasSuffix(v, "%") {
						if ih.lineheightFactor != 0 {
							base = bag.MultiplyFloat(ih.Fontsize, ih.lineheightFactor)
						} else if ih.lineheight != 0 {
							base = ih.lineheight
						} else {
							// line-height: normal — same 1.2 the UA default
							// stylesheet (CSSdefaults) declares.
							base = bag.MultiplyFloat(ih.Fontsize, 1.2)
						}
					}
					shift := lengthContext{percent: base, em: ih.Fontsize, rem: ih.DefaultFontSize, units: ih.fontUnits}
					if l, ok := shift.length(v); ok {
						ih.yoffset += l
					}
				}
			}
		case "width":
			// The width stays a string until the table or box that reads it
			// knows its percentage base. That code has no font, so a length
			// in em, rem, ex or ch is resolved here, where the font is final.
			if isFontRelative(v) {
				if l, ok := lengths.length(v); ok {
					v = fmt.Sprintf("%dsp", l)
				}
			}
			ih.width = v
		case "height":
			// As width: the code that reads it has no font.
			if isFontRelative(v) {
				if l, ok := lengths.length(v); ok {
					v = fmt.Sprintf("%dsp", l)
				}
			}
			ih.height = v
		case "-bag-fixed-height":
			if lv := strings.ToLower(strings.TrimSpace(v)); lv == "none" {
				ih.fixedHeight = ""
			} else {
				ih.fixedHeight = lv
			}
		case "white-space":
			// CSS Text 3 §3. Only `pre` was recognised, so `pre-line` — the
			// value you want for prose that carries a hard break — collapsed
			// its newlines like `normal` and the break was lost.
			switch v {
			case "normal":
				ih.whiteSpace = frontend.WhiteSpaceNormal
			case "nowrap":
				ih.whiteSpace = frontend.WhiteSpaceNowrap
			case "pre":
				ih.whiteSpace = frontend.WhiteSpacePre
			case "pre-wrap":
				ih.whiteSpace = frontend.WhiteSpacePreWrap
			case "pre-line":
				ih.whiteSpace = frontend.WhiteSpacePreLine
			}
			ih.preserveWhitespace = ih.whiteSpace == frontend.WhiteSpacePre ||
				ih.whiteSpace == frontend.WhiteSpacePreWrap
		case "-bag-font-expansion":
			if strings.HasSuffix(v, "%") {
				p := strings.TrimSuffix(v, "%")
				f, err := strconv.ParseFloat(p, 64)
				if err != nil {
					return err
				}
				fe := f / 100
				ih.fontexpansion = &fe
			}
		case "-bag-word-spacing":
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "inherit", "unset":
				// The cloned parent styles already carry the inherited limits.
			case "normal", "initial":
				ih.wordSpacingLimits = nil
			default:
				if ws, ok := parseWordSpacingLimits(v); ok {
					ih.wordSpacingLimits = &ws
				} else {
					bag.Logger.Warn("-bag-word-spacing needs three percentages or numbers, minimum, natural and maximum width, ignoring it", "value", v)
				}
			}
		case "-bag-horizontal-scale":
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "inherit", "unset":
				// The cloned parent styles already carry the inherited scale.
			case "initial":
				hs := 1.0
				ih.horizontalScale = &hs
			default:
				if hs, ok := parseHorizontalScale(v); ok {
					ih.horizontalScale = &hs
				} else {
					bag.Logger.Warn("-bag-horizontal-scale needs a positive number or percentage, ignoring it", "value", v)
				}
			}
		default:
			bag.Logger.Debug("unresolved attribute", k, v)
		}
	}

	// CSS Text Decoration 3 §2.2: a decoration is not inherited but
	// propagated. A descendant draws the lines of its ancestors, each in the
	// style and colour of the element that declared it, and its own lines in
	// addition; `none` cannot take an ancestor's line away. So a struck span
	// inside <u> keeps the underline (boxesandglue#96).
	//
	// text-decoration-color's initial value is `currentcolor`, resolved with
	// originating-element semantics: the line takes the colour of the element
	// that declares the decoration and keeps it across descendants that change
	// `color`. So an underlined paragraph holding a red span underlines the red
	// word in the paragraph's colour, not in red.
	//
	// It cannot be done inside the property loop. The declarations arrive as a
	// map, so whether `color` is seen before or after `text-decoration-line` is
	// chance — the same reason the border widths below are resolved here.
	//
	// Leaving the colour unset is not equivalent. Glyphs are filled, so a run's
	// colour is set as the non-stroking colour, but the decoration is stroked,
	// and the stroking colour is a separate graphics state entry. Nothing sets
	// it, so an unset decoration colour falls back to black.
	if decorationLine != frontend.TextDecorationLineNone {
		if decorationColor == nil {
			decorationColor = ih.color
		}
		ih.addTextDecoration(frontend.TextDecoration{Line: decorationLine, Style: decorationStyle, Color: decorationColor})
	}

	// CSS 2.1 §8.5.3: `border-style: none` (and `hidden`) forces the used
	// border width to zero. This has to run after the whole declaration
	// block is in, not inside the loop: the shorthand `border: none`
	// arrives from the cascade as the longhand pair (style none, width 1pt),
	// and the map the loop walks has no defined order, so the width may
	// well be seen last. Without this, `border: none` — the usual way to
	// take borders off table cells — draws a 1pt line.
	if ih.BorderTopStyle == frontend.BorderStyleNone {
		ih.BorderTopWidth = 0
	}
	if ih.BorderRightStyle == frontend.BorderStyleNone {
		ih.BorderRightWidth = 0
	}
	if ih.BorderBottomStyle == frontend.BorderStyleNone {
		ih.BorderBottomWidth = 0
	}
	if ih.BorderLeftStyle == frontend.BorderStyleNone {
		ih.BorderLeftWidth = 0
	}
	return nil
}

// FormattingStyles are HTML formatting styles.
type FormattingStyles struct {
	BackgroundColor *color.Color
	// rowBackground holds the backgrounds of the enclosing row group and row
	// that can be seen, the lowest first, see resolveRowBackground. Unlike
	// BackgroundColor it is inherited.
	rowBackground []*color.Color
	// backgroundBelow is the part of rowBackground that a cell paints below
	// its BackgroundColor.
	backgroundBelow   []*color.Color
	BorderLeftWidth   bag.ScaledPoint
	BorderRightWidth  bag.ScaledPoint
	BorderBottomWidth bag.ScaledPoint
	// borderModel and the spacing are the table properties border-collapse
	// and border-spacing. Both inherit, so a nested table follows its outer
	// one unless it says otherwise. The initial value is separate, as in
	// CSS; the stack root and the UA stylesheet set it.
	borderModel             frontend.BorderModel
	borderSpacingH          bag.ScaledPoint
	borderSpacingV          bag.ScaledPoint
	BorderTopWidth          bag.ScaledPoint
	BorderTopLeftRadius     bag.ScaledPoint
	BorderTopRightRadius    bag.ScaledPoint
	BorderBottomLeftRadius  bag.ScaledPoint
	BorderBottomRightRadius bag.ScaledPoint
	BorderLeftColor         *color.Color
	BorderRightColor        *color.Color
	BorderBottomColor       *color.Color
	BorderTopColor          *color.Color
	BorderLeftStyle         frontend.BorderStyle
	BorderRightStyle        frontend.BorderStyle
	BorderBottomStyle       frontend.BorderStyle
	BorderTopStyle          frontend.BorderStyle
	DefaultFontSize         bag.ScaledPoint
	DefaultFontFamily       *frontend.FontFamily
	color                   *color.Color
	Hide                    bool
	fontfamily              *frontend.FontFamily
	// fontfamilyStack mirrors the full CSS-prioritised font-family list. It
	// is consulted only by per-glyph coverage fallback; the primary entry
	// stays in fontfamily so single-family inputs follow the original
	// single-shape path. Empty / nil ⇒ no stack semantics, treat as if
	// only fontfamily were set.
	fontfamilyStack    []*frontend.FontFamily
	fontfeatures       []string
	numericFeatures    []string           // font-variant-numeric, replaced as a whole
	variationSettings  map[string]float64 // axis tag -> value (e.g., "wght" -> 700)
	Fontsize           bag.ScaledPoint
	fontstyle          frontend.FontStyle
	Fontweight         frontend.FontWeight
	fontexpansion      *float64
	horizontalScale    *float64 // -bag-horizontal-scale; nil writes no setting, so documents without it are unchanged
	wordSpacing        bag.ScaledPoint
	wordSpacingLimits  *frontend.WordSpacing // -bag-word-spacing; nil keeps the font's own stretch and shrink
	Halign             frontend.HorizontalAlignment
	halignLast         frontend.HorizontalAlignment // text-align-last
	hangingPunctuation frontend.HangingPunctuation
	direction          string           // CSS direction: "" (no explicit value, defaults to LTR unless overridden by unicode-bidi), "ltr", "rtl"
	directionDeclared  bool             // the element itself declares direction, so its dir= attribute does not apply; NOT inherited (Clone drops it)
	unicodeBidi        string           // CSS unicode-bidi (Writing Modes 3 §2.2) the element itself declares, "" for none; NOT inherited (Clone drops it), as in CSS
	hyphens            string           // CSS hyphens: "" (auto), "auto", "manual", "none"
	lineSnap           bool             // line-snap: baseline
	hyphenCharacter    *string          // hyphenate-character, nil for auto
	hyphenLimits       *hyphenLimits    // CSS hyphenate-limit-chars, nil for auto
	hyphenPenalty      *int             // -bag-linebreak-hyphen-penalty (nil = inherit/default)
	linebreakTolerance *float64         // -bag-linebreak-tolerance (nil = inherit/default)
	raggedStretch      *bag.ScaledPoint // -bag-ragged-stretch, 0 for infinite stretch (none), nil for the default
	leadingModel       string           // -bag-leading-model: "half" or "trailing" ("" = inherit/default)
	lineModel          string           // -bag-leading-model naming a registered line model
	breaker            string           // -bag-line-breaker naming a registered breaker
	indent             bag.ScaledPoint
	initialLetterLines int
	italicCorrection   bool
	synthesizeItalic   bool // font-synthesis-style: auto
	smallCaps          bool
	smallCapsNoSynth   bool   // font-synthesis-small-caps: none, so the zero value is auto
	textTransform      string // text-transform, see textTransformItems; inherited
	indentRows         int
	language           string     // BCP47 tag (e.g. "en", "ar", "de-DE")
	langPattern        *lang.Lang // resolved hyphenator for {language, hyphens}; nil = use parent / doc default
	declaredLang       string     // lang= the element itself declared, only when it differs from the inherited language; NOT inherited (Clone drops it), feeds /Lang on the element's StructElem
	letterSpacing      bag.ScaledPoint
	lineheight         bag.ScaledPoint
	lineheightFactor   float64 // unitless line-height factor (e.g. 1.2); recalculated per element
	ListStyleType      string
	marginBottom       bag.ScaledPoint
	marginLeft         bag.ScaledPoint
	marginRight        bag.ScaledPoint
	marginTop          bag.ScaledPoint
	// marginLeftAuto and marginRightAuto are margin-left and margin-right
	// auto, which take up the room a block's width leaves (autoMargins).
	marginLeftAuto, marginRightAuto bool
	// multicol holds the column properties, which are not inherited.
	multicol multicol
	// textBoxTrim is text-box-trim, which is not inherited.
	textBoxTrim        textBoxTrim
	decorationClone    bool // box-decoration-break: clone, not inherited
	trimAtBreak        bool // -bag-text-box-trim-at-break: trim-end, not inherited
	paddingInlineStart bag.ScaledPoint
	OlCounter          int
	// captionBottom is caption-side: bottom, which is inherited.
	captionBottom bool
	// LocalCounters holds the CSS counters that this element's children
	// created (a counter-reset reaches the following siblings) or that a
	// counter-increment created implicitly. Children look up counter
	// values by walking the StylesStack from the top down, so siblings
	// share them (e.g. <li counter-increment: list-item> below an <ol>).
	LocalCounters    map[string]int
	counterReset     map[string]int // CSS counter-reset on THIS element
	counterIncrement map[string]int // CSS counter-increment on THIS element
	ListPaddingLeft  bag.ScaledPoint
	PaddingBottom    bag.ScaledPoint
	PaddingLeft      bag.ScaledPoint
	PaddingRight     bag.ScaledPoint
	PaddingTop       bag.ScaledPoint
	// TextDecorations are the text decorations of this element and its
	// ancestors, outermost first. An element adds the one it declares to the
	// ones it inherits; in CSS decorations propagate rather than inherit.
	TextDecorations []frontend.TextDecoration
	// floatSide and clear are CSS float/clear (see float.go). Neither is
	// inherited: both are cleared for each element as its own styles resolve.
	floatSide string
	// flowRoot is display: flow-root, a block that keeps clear of a float as a
	// whole. Not inherited, as Clone leaves it out.
	flowRoot bool
	// fontUnits gives ex and ch of the element's first available font,
	// see newFontUnits. It is inherited until an element sets a font of
	// its own: an ex in font-size refers to the parent's font.
	fontUnits func() fontUnits
	// floatGutter is -bag-float-gutter, the space beside a float whose
	// margin on the side of the text is not positive. Inherited, 9pt at
	// the root.
	floatGutter        bag.ScaledPoint
	clear              string
	leaderContent      string
	preserveWhitespace bool
	whiteSpace         frontend.WhiteSpace
	tabsize            bag.ScaledPoint
	tabsizeSpaces      int
	// tabStops are the -bag-tab-stops; an empty list is "none".
	tabStops        []frontend.TabStop
	Valign          frontend.VerticalAlignment
	width           string
	height          string
	fixedHeight     string // -bag-fixed-height (non-inherited; "" = none)
	pageBreakAfter  string
	pageBreakBefore string
	pageBreakInside string
	widows          int     // 0 = initial (2)
	orphans         int     // 0 = initial (2)
	bookmark        string  // -bag-bookmark raw value (non-inherited; "" = unset)
	traceBoxModel   bool    // -bag-trace: boxmodel (non-inherited)
	transparency    float64 // 1 - opacity (non-inherited; 0 = opaque)
	traceLineGrid   bool    // -bag-trace: linegrid (non-inherited)
	// transform and transform-origin (non-inherited; nil = none, 50% 50%),
	// see elementTransform.
	transform       *cssTransform
	transformOrigin *[2]boxLength
	yoffset         bag.ScaledPoint
	// relativeYOffset is the sum of the top/bottom offsets of the
	// position: relative inline elements around the text. It moves the
	// glyphs after line layout, so unlike yoffset it is never a line shift.
	relativeYOffset bag.ScaledPoint
	// CSS positioning (CSS 2.1 §9-§10). None of these inherit; Clone()
	// deliberately drops them so every element starts at the default
	// (position: static, all offsets/z-index auto).
	position     string           // "", "static", "relative", "absolute", "fixed", "sticky"
	topOffset    *bag.ScaledPoint // nil = auto; *0 = explicit zero — distinction matters for the CSS 2.1 §10.3.7 width-resolution algorithm
	rightOffset  *bag.ScaledPoint
	bottomOffset *bag.ScaledPoint
	leftOffset   *bag.ScaledPoint
	zIndex       *int // nil = auto; *0 = explicit zero
}

// fragLines resolves the widows and orphans, which default to 2.
func (is *FormattingStyles) fragLines() fragLines {
	fl := defaultFragLines
	if is.widows > 0 {
		fl.widows = is.widows
	}
	if is.orphans > 0 {
		fl.orphans = is.orphans
	}
	return fl
}

// IsPositioned reports whether the element participates in CSS positioning
// (anything other than the default position: static).
func (is *FormattingStyles) IsPositioned() bool {
	switch is.position {
	case "relative", "absolute", "fixed", "sticky":
		return true
	}
	return false
}

// applyInlineRelativeOffset moves the text of a position: relative inline
// element by its top or bottom offset (CSS 2.1 §9.4.3): top wins, and the
// offset adds to an enclosing relative inline's. The shift is applied to the
// glyphs after the lines are set, so the line box and the neighbours stay
// where they are. The offsets are resolved against the element's own font
// size, as em lengths are in CSS. A percentage refers to the height of the
// containing block, which is not known for an inline, so it computes to auto.
func applyInlineRelativeOffset(sty *FormattingStyles, attributes StyleMap) {
	if sty.position != "relative" {
		return
	}
	offset := func(key string) (bag.ScaledPoint, bool) {
		v := strings.TrimSpace(attributes.Get(key))
		if v == "" || v == "auto" || strings.HasSuffix(v, "%") || !strings.ContainsRune("+-.0123456789", rune(v[0])) {
			return 0, false
		}
		return sty.lengths().length(v)
	}
	if top, ok := offset("top"); ok {
		sty.relativeYOffset -= top
	} else if bottom, ok := offset("bottom"); ok {
		sty.relativeYOffset += bottom
	}
}

// parseOffsetValue turns a CSS top/right/bottom/left value into a
// *bag.ScaledPoint. Returns nil for empty input or the keyword "auto"
// so the caller can distinguish "no constraint" from "explicit zero".
func parseOffsetValue(v string, lengths lengthContext) *bag.ScaledPoint {
	v = strings.TrimSpace(v)
	if v == "" || v == "auto" {
		return nil
	}
	val, ok := lengths.length(v)
	if !ok {
		return nil
	}
	return &val
}

// parseFixedHeight reads a -bag-fixed-height value. Unlike ParseRelativeSize
// it takes lengths only, so a percentage or a bare number is not read
// relative to the font size.
func parseFixedHeight(v string, cur, root bag.ScaledPoint) (bag.ScaledPoint, bool) {
	var h bag.ScaledPoint
	if n, ok := strings.CutSuffix(v, "rem"); ok {
		f, err := strconv.ParseFloat(n, 64)
		if err != nil {
			return 0, false
		}
		h = bag.MultiplyFloat(root, f)
	} else if n, ok := strings.CutSuffix(v, "em"); ok {
		f, err := strconv.ParseFloat(n, 64)
		if err != nil {
			return 0, false
		}
		h = bag.MultiplyFloat(cur, f)
	} else {
		var err error
		if h, err = bag.SP(v); err != nil {
			return 0, false
		}
	}
	return h, h > 0
}

// parseZIndexValue turns a CSS z-index value into a *int. Returns nil
// for empty / "auto" so the caller can distinguish "no stacking
// intent" from "explicit z-index: 0".
func parseZIndexValue(v string) *int {
	v = strings.TrimSpace(v)
	if v == "" || v == "auto" {
		return nil
	}
	if n, err := strconv.Atoi(v); err == nil {
		return &n
	}
	return nil
}

// parseHorizontalScale reads a -bag-horizontal-scale value, a percentage or a
// number as the CSS scale property takes them, so 90% and 0.9 are the same.
func parseHorizontalScale(v string) (float64, bool) {
	v = strings.TrimSpace(v)
	div := 1.0
	if p, ok := strings.CutSuffix(v, "%"); ok {
		v, div = p, 100
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f <= 0 || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, false
	}
	return f / div, true
}

// parseWordSpacingLimits reads a -bag-word-spacing value: the minimum,
// natural and maximum width of a word space, in that order, each a
// percentage of the font's space width or a number, 80% and 0.8 being the
// same. The order follows the minimum, desired and maximum word spacing of
// typesetting programs. The minimum may not exceed the natural width, nor
// the natural width the maximum.
func parseWordSpacingLimits(v string) (frontend.WordSpacing, bool) {
	fields := strings.Fields(v)
	if len(fields) != 3 {
		return frontend.WordSpacing{}, false
	}
	var f [3]float64
	for i, field := range fields {
		div := 1.0
		if p, ok := strings.CutSuffix(field, "%"); ok {
			field, div = p, 100
		}
		n, err := strconv.ParseFloat(field, 64)
		if err != nil || n < 0 || math.IsInf(n, 0) || math.IsNaN(n) {
			return frontend.WordSpacing{}, false
		}
		f[i] = n / div
	}
	if f[0] > f[1] || f[1] > f[2] {
		return frontend.WordSpacing{}, false
	}
	return frontend.WordSpacing{Min: f[0], Opt: f[1], Max: f[2]}, true
}

// addTextDecoration appends the decoration an element declares to the ones it
// propagates. The list is shared with the parent, so it is copied first. A
// decoration already in the list is not added again: <s><s>x</s></s> would
// draw the same line twice, and a style applied to the same element twice
// would double it.
func (is *FormattingStyles) addTextDecoration(d frontend.TextDecoration) {
	for _, have := range is.TextDecorations {
		if have.Line == d.Line && have.Style == d.Style && sameColor(have.Color, d.Color) {
			return
		}
	}
	is.TextDecorations = append(slices.Clip(is.TextDecorations), d)
}

// sameColor reports whether a and b are the same colour, or both unset.
func sameColor(a, b *color.Color) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.PDFStringStroking() == b.PDFStringStroking()
}

// resolveRowBackground hands the background of a row or a row group to its
// cells. background-color is not inherited, but rows paint nothing themselves,
// so the cells paint for them. CSS stacks row group, row and cell, so a
// transparent color lets the ones below show through and an opaque color ends
// the stack. The table is left out: it paints its own background.
func (is *FormattingStyles) resolveRowBackground(element string) {
	switch element {
	case "thead", "tbody", "tfoot", "tr":
		if col := is.BackgroundColor; paintsBackground(col) {
			if col.Transparency == 0 {
				is.rowBackground = []*color.Color{col}
			} else {
				// Clip: sibling rows share the list of their row group.
				is.rowBackground = append(slices.Clip(is.rowBackground), col)
			}
		}
	case "td", "th":
		below := is.rowBackground
		if !paintsBackground(is.BackgroundColor) {
			is.BackgroundColor = nil
			if n := len(below); n > 0 {
				is.BackgroundColor = below[n-1]
				below = below[:n-1]
			}
		} else if is.BackgroundColor.Transparency == 0 {
			below = nil
		}
		is.backgroundBelow = below
		// The content of the cell, a nested table for example, is on its own.
		is.rowBackground = nil
	}
}

// paintsBackground reports whether col leaves a mark.
func paintsBackground(col *color.Color) bool {
	return col != nil && col.Space != color.ColorNone && col.Transparency < 1
}

// Clone mimics style inheritance.
func (is *FormattingStyles) Clone() *FormattingStyles {
	// inherit
	newFontFeatures := make([]string, len(is.fontfeatures))
	copy(newFontFeatures, is.fontfeatures)
	var newVariationSettings map[string]float64
	if is.variationSettings != nil {
		newVariationSettings = make(map[string]float64, len(is.variationSettings))
		for k, v := range is.variationSettings {
			newVariationSettings[k] = v
		}
	}
	newis := &FormattingStyles{
		rowBackground:      is.rowBackground,
		borderModel:        is.borderModel,
		borderSpacingH:     is.borderSpacingH,
		borderSpacingV:     is.borderSpacingV,
		color:              is.color,
		DefaultFontSize:    is.DefaultFontSize,
		DefaultFontFamily:  is.DefaultFontFamily,
		fontexpansion:      is.fontexpansion,
		horizontalScale:    is.horizontalScale,
		wordSpacing:        is.wordSpacing,
		wordSpacingLimits:  is.wordSpacingLimits,
		fontfamily:         is.fontfamily,
		fontfamilyStack:    is.fontfamilyStack,
		fontfeatures:       newFontFeatures,
		numericFeatures:    is.numericFeatures,
		variationSettings:  newVariationSettings,
		italicCorrection:   is.italicCorrection,
		synthesizeItalic:   is.synthesizeItalic,
		smallCaps:          is.smallCaps,
		textTransform:      is.textTransform,
		smallCapsNoSynth:   is.smallCapsNoSynth,
		Fontsize:           is.Fontsize,
		fontstyle:          is.fontstyle,
		Fontweight:         is.Fontweight,
		direction:          is.direction,
		hangingPunctuation: is.hangingPunctuation,
		hyphens:            is.hyphens,
		lineSnap:           is.lineSnap,
		hyphenCharacter:    is.hyphenCharacter,
		hyphenLimits:       is.hyphenLimits,
		hyphenPenalty:      is.hyphenPenalty,
		linebreakTolerance: is.linebreakTolerance,
		raggedStretch:      is.raggedStretch,
		leadingModel:       is.leadingModel,
		lineModel:          is.lineModel,
		breaker:            is.breaker,
		language:           is.language,
		langPattern:        is.langPattern,
		letterSpacing:      is.letterSpacing,
		lineheight:         is.lineheight,
		lineheightFactor:   is.lineheightFactor,
		ListStyleType:      is.ListStyleType,
		ListPaddingLeft:    is.ListPaddingLeft,
		OlCounter:          is.OlCounter,
		captionBottom:      is.captionBottom,
		preserveWhitespace: is.preserveWhitespace,
		// CSS Text Decoration 3 §2.2: a decoration propagates to in-flow
		// descendants, so <u>a <b>b</b></u> underlines both runs. Without this
		// the field reset to none on every child and only a leaf element that
		// declared the property itself was ever decorated.
		TextDecorations: is.TextDecorations,
		whiteSpace:      is.whiteSpace,
		tabsize:         is.tabsize,
		tabsizeSpaces:   is.tabsizeSpaces,
		floatGutter:     is.floatGutter,
		fontUnits:       is.fontUnits,
		tabStops:        is.tabStops,
		Valign:          is.Valign,
		Halign:          is.Halign,
		halignLast:      is.halignLast,
		// vertical-align itself does not inherit, but the baseline shift it
		// produces carries over: descendant inline boxes align to the
		// parent's (shifted) baseline. Nested sub/super/length values add
		// their own shift on top (see the vertical-align case in
		// StylesToStyles).
		yoffset:         is.yoffset,
		relativeYOffset: is.relativeYOffset,
		widows:          is.widows,
		orphans:         is.orphans,
	}
	return newis
}

// noHyphenationKey is the cache key used for the document-wide no-op
// hyphenator. Any string that does not match a known BCP47 tag would do; this
// one is reserved enough to avoid colliding with a real language id.
const noHyphenationKey = "x-htmlbag-nohyphenation"

// applyLangAndHyphens reads HTML lang= / xml:lang= / dir= from item.Attributes
// and resolves the effective hyphenation language and base direction for ih.
// The resolution follows CSS Text 3 §6:
//
//   - hyphens: "none"   → no-op hyphenator (no breakpoints inserted)
//   - hyphens: "manual" → no-op hyphenator. Soft-hyphen (U+00AD) breaks are
//     created at glyph-build time, independent of patterns.
//   - hyphens: "" / "auto" → frontend.GetLanguage(language). Unknown tags
//     resolve to a no-op hyphenator (UA must not
//     hyphenate without matching patterns).
//
// HTML5 treats lang as the inheritable language tag; xml:lang is honoured as
// a fallback only when lang is missing. dir= is mapped to CSS direction with
// UA-stylesheet priority — author CSS direction:… wins (HTML §3.2.6.2).
func applyLangAndHyphens(ih *FormattingStyles, attrs map[string]string, df *frontend.Document) {
	// ih is freshly cloned from the parent style, so ih.language still
	// holds the inherited language here; an empty value means the
	// document default applies.
	inherited := ih.language
	if inherited == "" {
		inherited = df.Doc.DefaultLanguageTag
	}
	declared := ""
	if v, ok := attrs["lang"]; ok {
		ih.language = strings.TrimSpace(v)
		declared = ih.language
	} else if v, ok := attrs["xml:lang"]; ok {
		ih.language = strings.TrimSpace(v)
		declared = ih.language
	}
	// Record an explicit language switch for the PDF/UA tagging paths
	// (BCP47 tags compare case-insensitively). declaredLang is per
	// element and intentionally not inherited (Clone drops it).
	ih.declaredLang = ""
	if declared != "" && !strings.EqualFold(declared, inherited) {
		ih.declaredLang = declared
	}
	// HTML dir= attribute (HTML §15.3.5). Equivalent to a UA-stylesheet
	// rule [dir=rtl] { direction: rtl; }, so author-CSS direction on the
	// element wins; an inherited direction does not. "auto" is the
	// UA rule [dir=auto] { unicode-bidi: plaintext } in CSSdefaults: the
	// direction comes from the first strong character.
	if !ih.directionDeclared {
		if v, ok := attrs["dir"]; ok {
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "ltr", "rtl":
				ih.direction = strings.ToLower(strings.TrimSpace(v))
			}
		}
	}
	// `white-space: pre` and `nowrap` do not wrap, so automatic hyphenation
	// must not introduce breaks either (CSS Text 3 §3: these values suppress
	// line breaking within the text).
	hyphens := ih.hyphens
	if ih.whiteSpace == frontend.WhiteSpacePre || ih.whiteSpace == frontend.WhiteSpaceNowrap {
		hyphens = "none"
	}
	switch hyphens {
	case "none", "manual":
		l, err := df.GetLanguageCached(noHyphenationKey)
		if err != nil {
			bag.Logger.Error("Cannot create no-op hyphenator", "err", err)
			return
		}
		ih.langPattern = l
	default:
		// "auto" or empty — honour the language tag. Without one, the
		// document language holds, which limits make a language of its own
		// and a parent's limits leave for a child without them.
		l := df.Doc.DefaultLanguage
		if ih.language != "" {
			var err error
			if l, err = df.GetLanguageCached(ih.language); err != nil {
				bag.Logger.Error("Cannot resolve language", "tag", ih.language, "err", err)
				return
			}
		} else if ih.hyphenLimits == nil && ih.langPattern == nil {
			return
		}
		ih.langPattern = limitedLanguage(df, l, ih.hyphenLimits)
	}
}

// hasVisibleDecoration reports whether a block with no content still
// paints something on its own: a border edge with non-zero width or a
// background color.
func hasVisibleDecoration(settings frontend.TypesettingSettings) bool {
	for _, k := range []frontend.SettingType{
		frontend.SettingBorderTopWidth,
		frontend.SettingBorderBottomWidth,
		frontend.SettingBorderLeftWidth,
		frontend.SettingBorderRightWidth,
	} {
		if wd, ok := settings[k].(bag.ScaledPoint); ok && wd > 0 {
			return true
		}
	}
	if bg, ok := settings[frontend.SettingBackgroundColor]; ok && bg != nil {
		if col, ok := bg.(*color.Color); ok && col != nil {
			return true
		}
	}
	return false
}

// ApplySettings converts the inheritable settings to boxes and glue text
// settings.
func ApplySettings(settings frontend.TypesettingSettings, ih *FormattingStyles) {
	// Neither is inherited, so both are absent on every element that did not
	// declare them (the styles clone copies a named field list, and these are
	// not in it).
	if ih.floatSide != "" {
		settings[settingFloat] = ih.floatSide
	}
	if ih.clear != "" {
		settings[settingClear] = ih.clear
	}
	if ih.flowRoot {
		settings[settingFlowRoot] = true
	}
	if ih.Fontweight > 0 {
		settings[frontend.SettingFontWeight] = ih.Fontweight
	}
	settings[frontend.SettingBackgroundColor] = ih.BackgroundColor
	if len(ih.backgroundBelow) > 0 {
		settings[settingBackgroundBelow] = ih.backgroundBelow
	}
	// An inline background covers the font's ascent and descent, the content
	// area browsers paint (CSS 2.1 §10.6.1 leaves it to the user agent).
	settings[frontend.SettingBackgroundArea] = frontend.BackgroundAreaAscentDescent
	settings[frontend.SettingBorderCollapse] = ih.borderModel
	settings[frontend.SettingBorderSpacingHorizontal] = ih.borderSpacingH
	settings[frontend.SettingBorderSpacingVertical] = ih.borderSpacingV
	settings[frontend.SettingBorderTopWidth] = ih.BorderTopWidth
	settings[frontend.SettingBorderLeftWidth] = ih.BorderLeftWidth
	settings[frontend.SettingBorderRightWidth] = ih.BorderRightWidth
	settings[frontend.SettingBorderBottomWidth] = ih.BorderBottomWidth
	settings[frontend.SettingBorderTopColor] = ih.BorderTopColor
	settings[frontend.SettingBorderLeftColor] = ih.BorderLeftColor
	settings[frontend.SettingBorderRightColor] = ih.BorderRightColor
	settings[frontend.SettingBorderBottomColor] = ih.BorderBottomColor
	settings[frontend.SettingBorderTopStyle] = ih.BorderTopStyle
	settings[frontend.SettingBorderLeftStyle] = ih.BorderLeftStyle
	settings[frontend.SettingBorderRightStyle] = ih.BorderRightStyle
	settings[frontend.SettingBorderBottomStyle] = ih.BorderBottomStyle
	settings[frontend.SettingBorderTopLeftRadius] = ih.BorderTopLeftRadius
	settings[frontend.SettingBorderTopRightRadius] = ih.BorderTopRightRadius
	settings[frontend.SettingBorderBottomLeftRadius] = ih.BorderBottomLeftRadius
	settings[frontend.SettingBorderBottomRightRadius] = ih.BorderBottomRightRadius
	settings[frontend.SettingColor] = ih.color
	if ih.fontexpansion != nil {
		settings[frontend.SettingFontExpansion] = *ih.fontexpansion
	} else {
		settings[frontend.SettingFontExpansion] = 0.05
	}
	if ih.horizontalScale != nil {
		settings[frontend.SettingHorizontalScale] = *ih.horizontalScale
	}
	settings[frontend.SettingFontFamily] = ih.fontfamily
	settings[frontend.SettingSynthesizeStyle] = ih.synthesizeItalic
	if len(ih.fontfamilyStack) > 1 {
		settings[frontend.SettingFontFamilyStack] = ih.fontfamilyStack
	}
	settings[frontend.SettingHAlign] = ih.Halign
	settings[frontend.SettingHAlignLast] = ih.halignLast
	settings[frontend.SettingHyphenCharacter] = nil
	if ih.hyphenCharacter != nil {
		settings[frontend.SettingHyphenCharacter] = *ih.hyphenCharacter
	}
	settings[frontend.SettingHangingPunctuation] = ih.hangingPunctuation
	settings[frontend.SettingItalicCorrection] = ih.italicCorrection
	// text-indent is logical: it indents the line-start edge, which the
	// frontend picks once it knows the paragraph direction.
	settings[frontend.SettingIndentStart] = ih.indent
	settings[frontend.SettingIndentStartRows] = ih.indentRows
	if ih.lineheightFactor != 0 {
		settings[frontend.SettingLeading] = bag.ScaledPoint(float64(ih.Fontsize) * ih.lineheightFactor)
	} else {
		settings[frontend.SettingLeading] = ih.lineheight
	}
	settings[frontend.SettingLetterSpacing] = ih.letterSpacing
	if ih.wordSpacing != 0 {
		settings[frontend.SettingWordSpacing] = ih.wordSpacing
	}
	if ih.wordSpacingLimits != nil {
		settings[frontend.SettingWordSpacingLimits] = *ih.wordSpacingLimits
	}
	settings[frontend.SettingMarginBottom] = ih.marginBottom
	settings[frontend.SettingMarginRight] = ih.marginRight
	settings[frontend.SettingMarginLeft] = ih.marginLeft
	settings[frontend.SettingMarginTop] = ih.marginTop
	settings[frontend.SettingOpenTypeFeature] = ih.openTypeFeatures()
	if ih.variationSettings != nil {
		settings[frontend.SettingFontVariationSettings] = ih.variationSettings
	}
	settings[frontend.SettingPaddingRight] = ih.PaddingRight
	settings[frontend.SettingPaddingLeft] = ih.PaddingLeft
	settings[frontend.SettingPaddingTop] = ih.PaddingTop
	settings[frontend.SettingPaddingBottom] = ih.PaddingBottom
	settings[frontend.SettingPreserveWhitespace] = ih.preserveWhitespace
	settings[frontend.SettingWhiteSpace] = ih.whiteSpace
	settings[frontend.SettingSize] = ih.Fontsize
	settings[frontend.SettingStyle] = ih.fontstyle
	settings[frontend.SettingYOffset] = ih.yoffset + ih.relativeYOffset
	settings[frontend.SettingTabSize] = ih.tabsize
	settings[frontend.SettingTabSizeSpaces] = ih.tabsizeSpaces
	if len(ih.tabStops) > 0 {
		settings[frontend.SettingTabStops] = ih.tabStops
	}
	// Set even when empty: the text of an element replaces its parent's list.
	settings[frontend.SettingTextDecorations] = ih.TextDecorations

	if ih.Valign != frontend.VAlignDefault {
		settings[frontend.SettingVAlign] = ih.Valign
	}

	if ih.pageBreakAfter != "" {
		settings[frontend.SettingPageBreakAfter] = ih.pageBreakAfter
	}
	if ih.pageBreakBefore != "" {
		settings[frontend.SettingPageBreakBefore] = ih.pageBreakBefore
	}
	if ih.pageBreakInside != "" {
		settings[settingPageBreakInside] = ih.pageBreakInside
	}
	if ih.bookmark != "" {
		settings[settingBookmark] = ih.bookmark
	}
	if ih.transparency > 0 {
		settings[settingTransparency] = ih.transparency
	}
	if t := ih.elementTransform(); t != nil {
		settings[settingTransform] = t
	}
	if ih.traceBoxModel {
		settings[settingTraceBoxModel] = true
	}
	if ih.traceLineGrid {
		settings[settingTraceLineGrid] = true
	}
	if ih.width != "" {
		settings[frontend.SettingWidth] = ih.width
	}
	if ih.leaderContent != "" {
		settings[frontend.SettingLeader] = ih.leaderContent
	}
	if ih.langPattern != nil {
		settings[frontend.SettingLanguage] = ih.langPattern
	}
	if ih.hyphens != "" {
		settings[frontend.SettingHyphens] = ih.hyphens
	}
	// Resolution rules (CSS Writing Modes 3 §2):
	//   1. Explicit `direction: ltr|rtl` always wins.
	//   2. Otherwise, if the element declares `unicode-bidi: plaintext` we
	//      leave SettingDirection unset so the backend's
	//      detectParagraphDirection fills it in from the first strong
	//      character. With plaintext on a paragraph the backend detects it
	//      even when the direction is set (SettingUnicodeBidi below).
	//   3. Otherwise the CSS default applies: LTR.
	switch ih.direction {
	case "rtl":
		settings[frontend.SettingDirection] = frontend.DirectionRTL
	case "ltr":
		settings[frontend.SettingDirection] = frontend.DirectionLTR
	default:
		if ih.unicodeBidi != "plaintext" {
			settings[frontend.SettingDirection] = frontend.DirectionLTR
		}
	}
	// unicode-bidi is not inherited: only the element that declares it
	// gets the setting, and the backend does not copy it to child texts.
	switch ih.unicodeBidi {
	case "embed":
		settings[frontend.SettingUnicodeBidi] = frontend.UnicodeBidiEmbed
	case "isolate":
		settings[frontend.SettingUnicodeBidi] = frontend.UnicodeBidiIsolate
	case "bidi-override":
		settings[frontend.SettingUnicodeBidi] = frontend.UnicodeBidiBidiOverride
	case "isolate-override":
		settings[frontend.SettingUnicodeBidi] = frontend.UnicodeBidiIsolateOverride
	case "plaintext":
		settings[frontend.SettingUnicodeBidi] = frontend.UnicodeBidiPlaintext
	}
	ragged := ih.effectiveRaggedStretch()
	if ih.Halign == frontend.HAlignJustified || ih.halignLast == frontend.HAlignJustified {
		// The frontend ignores the ragged stretch then.
		ragged = 0
	}
	if ih.hyphenPenalty != nil {
		settings[frontend.SettingHyphenPenalty] = *ih.hyphenPenalty
	} else if ragged > 0 {
		settings[frontend.SettingHyphenPenalty] = raggedHyphenPenalty
	}
	if ih.leadingModel != "" {
		settings[frontend.SettingHalfLeading] = ih.leadingModel == "half"
	}
	if ih.linebreakTolerance != nil {
		settings[frontend.SettingLinebreakTolerance] = *ih.linebreakTolerance
	}
	if ragged > 0 {
		settings[frontend.SettingRaggedStretch] = ragged
	}
}

// defaultRaggedStretch is the stretch of a ragged line's edge, in em of the
// paragraph's font, when -bag-ragged-stretch is not declared: 2em, as
// \RaggedRightRightskip of LaTeX's ragged2e.
const defaultRaggedStretch = 2.0

// raggedHyphenPenalty is the hyphen penalty of ragged text with finite edge
// stretch when -bag-linebreak-hyphen-penalty is not declared. The edge glue
// stretches only by its own 2em or so, so a line with 1em of room is already
// about as costly as a hyphen at TeX's 50: such text would hyphenate in
// almost every paragraph. At 500 it hyphenates where a line would otherwise
// leave a hole.
const raggedHyphenPenalty = 500

// effectiveRaggedStretch is the finite stretch of the edge glue of a ragged
// line, 0 for infinite stretch. A declared -bag-ragged-stretch wins. Without
// one, text that may be hyphenated (hyphens other than none, soft hyphens
// included) gets defaultRaggedStretch of its own font size, so a ragged
// paragraph evens out its edge and uses its hyphenation points. Justified
// text ignores the value.
func (ih *FormattingStyles) effectiveRaggedStretch() bag.ScaledPoint {
	if ih.raggedStretch != nil {
		return *ih.raggedStretch
	}
	if ih.hyphens == "none" {
		return 0
	}
	return bag.MultiplyFloat(ih.Fontsize, defaultRaggedStretch)
}

// builtinBreaker reports whether name is a -bag-line-breaker value htmlbag
// handles itself, and so never a registered breaker's name.
func builtinBreaker(name string) bool {
	switch name {
	case "auto", "inherit", "initial", "unset", "revert", "revert-layer":
		return true
	}
	return false
}

// builtinLeadingModel reports whether name is a -bag-leading-model value
// htmlbag handles itself, and so never a registered line model's name.
func builtinLeadingModel(name string) bool {
	switch name {
	case "half", "trailing", "inherit", "initial", "unset", "revert", "revert-layer":
		return true
	}
	return false
}

// applySettings is ApplySettings plus the registered line model and breaker
// the styles name, which ApplySettings has no CSSBuilder to look up.
func (cb *CSSBuilder) applySettings(settings frontend.TypesettingSettings, ih *FormattingStyles) {
	ApplySettings(settings, ih)
	if cb == nil {
		return
	}
	cb.applyBreaker(settings, ih)
	if ih.lineModel == "" {
		return
	}
	f := cb.lineModels[ih.lineModel]
	if f == nil {
		if !cb.warnedLineModels[ih.lineModel] {
			if cb.warnedLineModels == nil {
				cb.warnedLineModels = map[string]bool{}
			}
			cb.warnedLineModels[ih.lineModel] = true
			bag.Logger.Warn("-bag-leading-model names no registered line model, keeping the built-in leading", "name", ih.lineModel)
		}
		return
	}
	lineHeight, _ := settings[frontend.SettingLeading].(bag.ScaledPoint)
	lm := f(LineModelStyles{
		Name:       ih.lineModel,
		FontSize:   ih.Fontsize,
		LineHeight: lineHeight,
		Language:   ih.language,
		Font:       cb.strutFont(ih, settings),
	})
	if lm != nil {
		settings[frontend.SettingLineModel] = lm
		// Under a registered model the vertical-align shift is a line shift,
		// so the model can grow the line with it. The glyphs move the same.
		// A relative offset stays a y offset, as it must not grow the line.
		// Set both even when 0, or a nested run inherits its parent's.
		settings[frontend.SettingYOffset] = ih.relativeYOffset
		settings[frontend.SettingLineShift] = ih.yoffset
	}
}

// parseCounterList parses a CSS counter-reset / counter-increment value
// like "section" or "section 1 sub 0" — a whitespace-separated list of
// names, each optionally followed by an integer. Names without a number
// take defaultValue (0 for counter-reset, 1 for counter-increment).
func parseCounterList(v string, defaultValue int) map[string]int {
	out := map[string]int{}
	fields := strings.Fields(v)
	i := 0
	for i < len(fields) {
		name := fields[i]
		i++
		val := defaultValue
		if i < len(fields) {
			if n, err := strconv.Atoi(fields[i]); err == nil {
				val = n
				i++
			}
		}
		out[name] = val
	}
	return out
}

// StylesStack mimics CSS style inheritance.
type StylesStack []*FormattingStyles

// applyCounters performs the per-element counter bookkeeping for the
// styles at the top of the stack. counter-reset creates a counter whose
// scope is the element, its descendants and its following siblings with
// theirs (CSS Lists 3 §4.4), so it goes into the parent's frame: there
// it replaces a counter of the same name that a previous sibling
// created, and it nests inside one that an ancestor created, which sits
// a frame further down. counter-increment finds the innermost counter
// of the given name on the ancestor chain (creating one at the parent
// scope when none exists, per CSS Lists 3 §3.2) and bumps it.
func (ss *StylesStack) applyCounters() {
	if len(*ss) == 0 {
		return
	}
	cur := (*ss)[len(*ss)-1]
	scope := cur
	if len(*ss) >= 2 {
		scope = (*ss)[len(*ss)-2]
	}
	for name, n := range cur.counterReset {
		if scope.LocalCounters == nil {
			scope.LocalCounters = map[string]int{}
		}
		scope.LocalCounters[name] = n
	}
	for name, n := range cur.counterIncrement {
		// Walk up the stack to find an existing counter of this name.
		idx := -1
		for j := len(*ss) - 1; j >= 0; j-- {
			if _, ok := (*ss)[j].LocalCounters[name]; ok {
				idx = j
				break
			}
		}
		if idx == -1 {
			// Implicit reset at the parent (or root if no parent) per
			// the spec. We anchor it at the parent scope so siblings
			// share the counter; if we're already at root, anchor here.
			anchor := 0
			if len(*ss) >= 2 {
				anchor = len(*ss) - 2
			}
			if (*ss)[anchor].LocalCounters == nil {
				(*ss)[anchor].LocalCounters = map[string]int{}
			}
			(*ss)[anchor].LocalCounters[name] = 0
			idx = anchor
		}
		(*ss)[idx].LocalCounters[name] += n
	}
}

// CounterValue returns the value of the innermost counter with the given
// name (walking the stack top-down). Returns 0 when no such counter
// exists, matching the CSS fallback for counter(name).
func (ss StylesStack) CounterValue(name string) int {
	for i := len(ss) - 1; i >= 0; i-- {
		if v, ok := ss[i].LocalCounters[name]; ok {
			return v
		}
	}
	return 0
}

// CounterValues returns every counter with the given name along the
// ancestor chain, root-first. counters(name, sep) uses this for nested
// numbering like "2.1.1".
func (ss StylesStack) CounterValues(name string) []int {
	var out []int
	for i := 0; i < len(ss); i++ {
		if v, ok := ss[i].LocalCounters[name]; ok {
			out = append(out, v)
		}
	}
	return out
}

// CounterSnapshot captures every counter visible on the stack as
// root-first value chains keyed by counter name, in the shape
// AnchorEntry.Counters expects. Taken at anchor-registration time
// because the stack (and with it the counter state) is torn down long
// before target-counter() references to the anchor are resolved.
// Returns nil when no counters are in scope.
func (ss StylesStack) CounterSnapshot() map[string][]int {
	var out map[string][]int
	for i := 0; i < len(ss); i++ {
		for name, v := range ss[i].LocalCounters {
			if out == nil {
				out = map[string][]int{}
			}
			out[name] = append(out[name], v)
		}
	}
	return out
}

// PushStyles creates a new style instance, pushes it onto the stack and returns
// the new style.
func (ss *StylesStack) PushStyles() *FormattingStyles {
	var is *FormattingStyles
	if len(*ss) == 0 {
		// The stack root carries the CSS-conforming defaults for content
		// that never passes a body element (HTML fragments, e.g. xts
		// paragraphs). Full documents get the same defaults from the UA
		// stylesheet's body rule (CSSdefaults); keep both in sync.
		is = &FormattingStyles{Halign: frontend.HAlignStart, leadingModel: "half", borderModel: frontend.BorderModelSeparate, floatGutter: floatGutter}
	} else {
		is = (*ss)[len(*ss)-1].Clone()
	}
	*ss = append(*ss, is)
	return is
}

// PopStyles removes the top style from the stack.
func (ss *StylesStack) PopStyles() {
	*ss = (*ss)[:len(*ss)-1]
}

// CurrentStyle returns the current style from the stack. CurrentStyle does not
// change the stack.
func (ss StylesStack) CurrentStyle() *FormattingStyles {
	return ss[len(ss)-1]
}

// SetDefaultFontFamily sets the font family that should be used as a default
// for the document.
func (ss *StylesStack) SetDefaultFontFamily(ff *frontend.FontFamily) {
	for _, sty := range *ss {
		sty.DefaultFontFamily = ff
	}
}

// SetDefaultFontSize sets the document font size which should be used for rem
// calculation.
func (ss *StylesStack) SetDefaultFontSize(size bag.ScaledPoint) {
	for _, sty := range *ss {
		sty.DefaultFontSize = size
	}
}

// parseCSSContentValue parses a CSS content value string, handling quoted
// strings and CSS unicode escapes like \2022 (→ "•").
func parseCSSContentValue(val string) string {
	val = strings.TrimSpace(val)
	// Remove surrounding quotes
	if (strings.HasPrefix(val, `"`) && strings.HasSuffix(val, `"`)) ||
		(strings.HasPrefix(val, `'`) && strings.HasSuffix(val, `'`)) {
		val = val[1 : len(val)-1]
	}
	// Resolve CSS unicode escapes: \HHHH
	var b strings.Builder
	for i := 0; i < len(val); i++ {
		if val[i] == '\\' && i+1 < len(val) {
			// Collect hex digits (up to 6)
			j := i + 1
			for j < len(val) && j < i+7 && isHexDigit(val[j]) {
				j++
			}
			if j > i+1 {
				cp, err := strconv.ParseInt(val[i+1:j], 16, 32)
				if err == nil {
					b.WriteRune(rune(cp))
				}
				// Skip optional trailing space after hex escape
				if j < len(val) && val[j] == ' ' {
					j++
				}
				i = j - 1
				continue
			}
		}
		b.WriteByte(val[i])
	}
	return b.String()
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// Output turns HTML structure into a nested frontend.Text element.
// anchorPages provides the id → page map from a previous render pass
// (used to resolve CSS target-counter() references). Pass nil on the
// first pass or when the call is not in a target-counter context.
func Output(cb *CSSBuilder, item *HTMLItem, ss StylesStack, df *frontend.Document, anchorPages map[string]int) (*frontend.Text, error) {
	// item is guaranteed to be in vertical direction
	newte := frontend.NewText()
	cb.noteSource(newte, item.Node)
	cb.notePageName(newte, item)
	styles := ss.PushStyles()
	if err := StylesToStyles(styles, item.Styles, df, ss.CurrentStyle().Fontsize); err != nil {
		return nil, err
	}
	styles.resolveRowBackground(item.Data)
	if m := styles.multicol; m.count > 1 {
		if !m.gapSet {
			m.gap = styles.Fontsize
		}
		if m.ruleColor == nil {
			m.ruleColor = styles.color
		}
		m.boxed = styles.BackgroundColor != nil ||
			styles.BorderTopWidth > 0 || styles.BorderBottomWidth > 0 || styles.BorderLeftWidth > 0 || styles.BorderRightWidth > 0 ||
			styles.PaddingTop > 0 || styles.PaddingBottom > 0 || styles.PaddingLeft > 0 || styles.PaddingRight > 0
		if cb.multicols == nil {
			cb.multicols = map[*frontend.Text]multicol{}
		}
		cb.multicols[newte] = m
	}
	if styles.multicol.spanAll {
		cb.markSpanner(newte)
	}
	if styles.textBoxTrim != (textBoxTrim{}) {
		if cb.trims == nil {
			cb.trims = map[*frontend.Text]textBoxTrim{}
		}
		cb.trims[newte] = styles.textBoxTrim
		if cb.ownTrims == nil {
			cb.ownTrims = map[*frontend.Text]textBoxTrim{}
		}
		cb.ownTrims[newte] = styles.textBoxTrim
		newte.Settings[frontend.SettingRecordLineTrims] = true
	}
	if styles.trimAtBreak {
		if cb.breakTrims == nil {
			cb.breakTrims = map[*frontend.Text]bool{}
		}
		cb.breakTrims[newte] = true
		newte.Settings[frontend.SettingRecordLineTrims] = true
	}
	if styles.decorationClone {
		if cb.clones == nil {
			cb.clones = map[*frontend.Text]bool{}
		}
		cb.clones[newte] = true
	}
	if styles.marginLeftAuto || styles.marginRightAuto {
		if cb.autoMargins == nil {
			cb.autoMargins = map[*frontend.Text]autoMargin{}
		}
		cb.autoMargins[newte] = autoMargin{left: styles.marginLeftAuto, right: styles.marginRightAuto}
	}
	if styles.floatSide != "" {
		if cb.floatGutters == nil {
			cb.floatGutters = map[*frontend.Text]bag.ScaledPoint{}
		}
		cb.floatGutters[newte] = styles.floatGutter
	}
	// styles is re-assigned inside the children loop (each inline run
	// pushes its own frame); keep the block element's own styles for the
	// block-level post-processing at the end of this function.
	blockStyles := styles
	// Resolve `padding-inline-start` (CSS Logical Properties) into the
	// matching physical padding for the resolved direction. Explicit
	// physical padding wins on the matching side.
	if styles.paddingInlineStart != 0 {
		if styles.direction == "rtl" {
			if styles.PaddingRight == 0 {
				styles.PaddingRight = styles.paddingInlineStart
			}
		} else {
			if styles.PaddingLeft == 0 {
				styles.PaddingLeft = styles.paddingInlineStart
			}
		}
		styles.paddingInlineStart = 0
	}
	// For RTL elements where the cascade landed `padding-left` on
	// the element with no explicit `padding-right`, treat the value
	// as logical inline-start padding and swap it onto the inline-
	// start (right) side. This mirrors what browsers do when their
	// UA stylesheet uses `padding-inline-start`: under `direction:
	// rtl` the gutter ends up on the right, not the left. Authors
	// who really want physical `padding-left: 40pt` on an RTL list
	// can add an explicit `padding-right: 0` to suppress this swap
	// (or set `padding-right` themselves, in which case nothing
	// changes).
	if styles.direction == "rtl" && styles.PaddingLeft > 0 && styles.PaddingRight == 0 {
		styles.PaddingRight = styles.PaddingLeft
		styles.PaddingLeft = 0
	}
	applyLangAndHyphens(styles, item.Attributes, df)
	// CSS Lists 3: process counter-reset / counter-increment on this
	// element before any child sees the resulting counter values. The
	// stack walks performed by counter()/counters() at content time read
	// these values directly off the styles in the stack.
	ss.applyCounters()
	cb.applySettings(newte.Settings, styles)
	newte.Settings[frontend.SettingDebug] = item.Data
	// An explicit language switch on this block element (lang= differing
	// from the inherited language) rides along as a private sentinel so
	// the PDF/UA tagging in buildVlistInternal can stamp /Lang on the
	// element's structure element. Block-level only: inline runs have no
	// structure elements of their own (yet).
	if styles.declaredLang != "" {
		newte.Settings[settingLangTag] = styles.declaredLang
	}
	cb.setFragLines(newte, styles.fragLines())
	cb.setLineSnap(newte, styles.lineSnap)
	// Remember the element's own resolved CSS height: `styles` is
	// reassigned when an inline run starts below, but the empty-block
	// check at the end of this function needs the element's value.
	elementCSSHeight := bag.ScaledPoint(0)
	if styles.height != "" {
		elementCSSHeight = ParseRelativeSize(styles.height, styles.Fontsize, styles.DefaultFontSize)
	}
	elementFixedHeight := bag.ScaledPoint(0)
	if styles.fixedHeight != "" && item.Data == "tr" {
		if h, ok := parseFixedHeight(styles.fixedHeight, styles.Fontsize, styles.DefaultFontSize); ok {
			elementFixedHeight = h
		} else {
			bag.Logger.Warn("-bag-fixed-height needs a positive length, ignoring it", "value", styles.fixedHeight)
		}
	}
	// CSS 2.1 §9.4.3 position: relative — element stays in flow,
	// reserving its original slot, but renders at an offset. v1
	// supports horizontal offsets via SettingShiftX (consumed by
	// vlistbuilder when wrapping the child VList). Vertical offsets
	// would need a backend VList.ShiftY, deferred to v2; we warn
	// when authors set top/bottom on a relative element so the gap
	// between intent and v1 capability is visible.
	if styles.position == "relative" {
		switch {
		case styles.leftOffset != nil:
			newte.Settings[frontend.SettingShiftX] = *styles.leftOffset
		case styles.rightOffset != nil:
			newte.Settings[frontend.SettingShiftX] = -*styles.rightOffset
		}
		if styles.topOffset != nil || styles.bottomOffset != nil {
			bag.Logger.Warn("position: relative top/bottom offsets are not implemented in v1; only left/right take effect")
		}
	}
	// Any element with an id attribute creates a named PDF destination.
	// The counter snapshot for target-counter()/target-counters() must
	// be taken here, right after ss.applyCounters() above: the VList
	// builder that later registers the AnchorEntry runs when the styles
	// stack is long gone.
	if id, ok := item.Attributes["id"]; ok {
		newte.Settings[frontend.SettingDest] = id
		newte.Settings[frontend.SettingElementID] = id
		if id != "" {
			cb.recordAnchorSnapshot(id, ss)
		}
	}
	// The table this caption belongs to sets it below its rows.
	if item.Data == "caption" && styles.captionBottom {
		if cb.captionsBelow == nil {
			cb.captionsBelow = map[*frontend.Text]bool{}
		}
		cb.captionsBelow[newte] = true
	}
	// A named string reads the counters here as well, its marker goes into
	// the element's first paragraph once that exists.
	stringsMarker, hasStrings := cb.setStrings(item, ss, anchorPages)
	// A placeholder for a pre-rendered VList among a cell's contents or
	// among blocks; the td case below handles one on the cell itself.
	if vlid, ok := item.Attributes["data-vlist-id"]; ok && item.Data != "td" && item.Data != "th" {
		cb.notePlaceholder(vlid)
		newte.Settings[frontend.SettingPrerenderedVListID] = vlid
	}
	// An <li> with display: inline-block is no list item and has no marker.
	tag := item.Data
	if tag == "li" && isInlineBlock(item) {
		tag = ""
	}
	switch tag {
	case "html":
		if fs, ok := item.Styles["font-size"]; ok {
			rfs := ParseRelativeSize(fs.String(), 0, 0)
			ss.SetDefaultFontSize(rfs)
			cb.rootFontSize = rfs
		}
		if ffs, ok := item.Styles["font-family"]; ok {
			ff := resolveCSSFontFamily(ffs.String(), df)
			if ff == nil {
				logFontFamilyFullMiss(df, ffs.String())
				ff = df.FindFontFamily("serif")
			}
			ss.SetDefaultFontFamily(ff)
		}
	case "body":
		if ffs, ok := item.Styles["font-family"]; ok {
			ff := resolveCSSFontFamily(ffs.String(), df)
			if ff == nil {
				logFontFamilyFullMiss(df, ffs.String())
				ff = df.FindFontFamily("serif")
			}
			ss.SetDefaultFontFamily(ff)
		}
	case "td", "th":
		if cs, ok := item.Attributes["colspan"]; ok {
			if colspan, err := strconv.Atoi(cs); err == nil {
				newte.Settings[frontend.SettingColspan] = colspan
			}
		}
		if rs, ok := item.Attributes["rowspan"]; ok {
			if rowspan, err := strconv.Atoi(rs); err == nil {
				newte.Settings[frontend.SettingRowspan] = rowspan
			}
		}
		if vlid, ok := item.Attributes["data-vlist-id"]; ok {
			cb.notePlaceholder(vlid)
			newte.Settings[frontend.SettingPrerenderedVListID] = vlid
		}
	case "col":
		// First check data-width (from XTS), then CSS width, then the
		// plain HTML width attribute (where a bare number means pixels)
		if wd, ok := item.Attributes["data-width"]; ok {
			newte.Settings[frontend.SettingColumnWidth] = wd
		} else if wd := item.Styles.Get("width"); wd != "" {
			newte.Settings[frontend.SettingColumnWidth] = wd
		} else if wd, ok := item.Attributes["width"]; ok {
			if _, err := strconv.ParseFloat(wd, 64); err == nil {
				wd += "px"
			}
			newte.Settings[frontend.SettingColumnWidth] = wd
		}
	// case "table":
	// 	tbl, err := processTable(item, ss, df)
	// 	ss.PopStyles()
	// 	if err != nil {
	// 		return nil, err
	// 	}
	// 	newte.Items = append(newte.Items, tbl)
	// 	return newte, nil
	case "ol", "ul":
		styles.OlCounter = 0
		// ListPaddingLeft is the gutter into which <li>'s marker hangs.
		// Read it from the inline-start side (padding-left for LTR,
		// padding-right for RTL). The logical-to-physical resolution
		// runs at the top of Output() so styles.PaddingLeft/Right are
		// already the correct physical values here. Only overwrite
		// when this list declares an explicit inline-start padding —
		// nested lists with padding: 0 keep the outer gutter so markers
		// stay aligned with the outer ones.
		var inlineStartPad bag.ScaledPoint
		if styles.direction == "rtl" {
			inlineStartPad = styles.PaddingRight
		} else {
			inlineStartPad = styles.PaddingLeft
		}
		if inlineStartPad > 0 {
			styles.ListPaddingLeft = inlineStartPad
		}
	case "li":
		var marker string
		// CSS Lists 3 / CSS Pseudo 4 distinguish two pseudos for list
		// items: ::marker is the dedicated marker pseudo (the bullet or
		// number), ::before is generated content between the marker and
		// the body. This codebase historically used ::before for both
		// because ::marker was unimplemented; we keep that as a legacy
		// path and let ::marker win when both are set.
		resolveContent := func(v StyleValue) string {
			tokens := parseContentTokens(v.tokens())
			attrLookup := func(name string) string {
				return item.Attributes[name]
			}
			cb.notePreviousPassReads(tokens, attrLookup)
			return evaluateContentWithStack(tokens, ss, anchorPages, cb.anchorTexts, cb.anchorCounters, attrLookup)
		}
		if markerContent, ok := item.Styles["marker::content"]; ok {
			marker = resolveContent(markerContent)
		} else if beforeContent, ok := item.Styles["before::content"]; ok {
			marker = resolveContent(beforeContent)
		} else if strings.HasPrefix(styles.ListStyleType, `"`) && strings.HasSuffix(styles.ListStyleType, `"`) {
			marker = strings.TrimPrefix(styles.ListStyleType, `"`)
			marker = strings.TrimSuffix(marker, `"`)
		} else {
			// The same formatter that counter() uses, so lower-roman,
			// upper-alpha and the rest look the same as markers and as
			// generated content. An ordered style takes the "." suffix
			// of a list number; a bullet stands alone.
			styleType := styles.ListStyleType
			if styleType == "" {
				styleType = "disc"
			}
			marker = formatCounterStyle(styles.OlCounter, styleType)
			if counterStyleIsNumeric(styleType) {
				marker += "."
			}
		}
		markerSettings := make(frontend.TypesettingSettings, len(newte.Settings))
		for k, v := range newte.Settings {
			// htmlbag's own sentinels (negative SettingTypes) describe the
			// <li>, not the marker's text, and BuildNodelistFromString
			// rejects them: lang, -bag-bookmark or page-break-inside on an
			// <li> stopped the document.
			if k < 0 {
				continue
			}
			markerSettings[k] = v
		}
		// text-align on the ::before pseudo controls how the marker is
		// laid out inside the gutter. CSS browsers render markers as if
		// `text-align: right` (numbers right-aligned to the padding
		// edge); we keep that as the default. `text-align: left` gives
		// the legal-code look where every marker starts at the same X.
		markerAlign := "right"
		// Apply ::before then ::marker properties to the marker
		// settings. ::marker wins when both pseudos set the same
		// property; the spec treats ::marker as the dedicated marker
		// pseudo, ::before remains supported for legacy stylesheets.
		applyMarkerProps := func(prefix string) {
			for sKey, sValue := range item.Styles {
				if !strings.HasPrefix(sKey, prefix) {
					continue
				}
				sVal := sValue.String()
				switch strings.TrimPrefix(sKey, prefix) {
				case "color":
					if c := df.GetColor(sVal); c != nil {
						markerSettings[frontend.SettingColor] = c
					}
				case "font-weight":
					if fw, err := strconv.Atoi(sVal); err == nil {
						markerSettings[frontend.SettingFontWeight] = frontend.FontWeight(fw)
					} else if sVal == "bold" {
						markerSettings[frontend.SettingFontWeight] = frontend.FontWeight700
					}
				case "font-style":
					switch sVal {
					case "italic", "oblique":
						markerSettings[frontend.SettingStyle] = frontend.FontStyleItalic
					case "normal":
						markerSettings[frontend.SettingStyle] = frontend.FontStyleNormal
					}
				case "font-family":
					if ff := resolveCSSFontFamily(sVal, df); ff != nil {
						markerSettings[frontend.SettingFontFamily] = ff
					}
				case "font-size":
					// em/% resolve against the <li>'s own font size,
					// not the document root — a marker stays in scale
					// with its surrounding line.
					li := lengthContext{percent: styles.Fontsize, em: styles.Fontsize, rem: styles.Fontsize, units: styles.fontUnits}
					sz, ok := li.length(sVal)
					if !ok {
						sz = styles.Fontsize
					}
					if sz > 0 {
						markerSettings[frontend.SettingSize] = sz
					}
				case "text-align":
					if sVal == "left" || sVal == "right" {
						markerAlign = sVal
					}
				}
			}
		}
		applyMarkerProps("before::")
		applyMarkerProps("marker::")
		if marker != "" {
			n, err := df.BuildNodelistFromString(markerSettings, marker)
			if err != nil {
				return nil, err
			}
			gap := node.NewKern()
			gap.Kern = styles.Fontsize / 3 // ~0.33em

			var hbox *node.HList
			rtl := styles.direction == "rtl"
			_ = gap // RTL path replaces gap with a fil-stretch; LTR paths use it.
			switch {
			case rtl:
				// RTL right-aligned marker (AntennaHouse / Prince
				// convention): every marker's right edge lands at the
				// same X = +ListPaddingLeft from the line's content
				// origin (= the right page-padding edge once the
				// backend paints the hbox at x+hsize). Multi-digit
				// markers grow leftward toward the content, so
				// numerical lists stay column-aligned regardless of
				// directionality.
				//
				// Build [fil-stretch (natural=0), marker, closing
				// (rigid, natural=-ListPaddingLeft)]. After HpackTo
				// to width 0 the leading fil expands to
				// ListPaddingLeft-mw, placing the marker at
				// [ListPaddingLeft-mw, ListPaddingLeft]. The closing
				// glue's negative width returns the hbox to X=0 so
				// the running sumX in the backend is unaffected.
				leadFill := node.NewGlue()
				leadFill.Stretch = 1 * bag.Factor
				leadFill.StretchOrder = node.StretchFil
				closing := node.NewGlue()
				closing.Width = -styles.ListPaddingLeft

				node.InsertBefore(n, n, leadFill)
				node.InsertAfter(leadFill, node.Tail(n), closing)
				hbox = node.HpackTo(leadFill, 0)
			case markerAlign == "left":
				// Left-aligned: a hard -ListPaddingLeft shift puts the
				// marker's leftmost edge flush at X = -ListPaddingLeft,
				// then a fil-stretch glue after the gap absorbs the
				// remaining space up to the body anchor.
				leftShift := node.NewGlue()
				leftShift.Width = -styles.ListPaddingLeft
				fill := node.NewGlue()
				fill.Stretch = 1 * bag.Factor
				fill.StretchOrder = node.StretchFil

				node.InsertBefore(n, n, leftShift)
				markerTail := node.Tail(n) // last glyph of the marker
				node.InsertAfter(leftShift, markerTail, gap)
				node.InsertAfter(leftShift, gap, fill)
				hbox = node.HpackTo(leftShift, 0)
			default:
				// Right-aligned (default): a fil-stretch glue absorbs
				// the space before the marker, so its rightmost edge
				// stays anchored at X = 0 (minus the gap).
				glue1 := node.NewGlue()
				glue1.Width = -styles.ListPaddingLeft
				glue1.Stretch = 1 * bag.Factor
				glue1.StretchOrder = node.StretchFil

				node.InsertBefore(n, n, glue1)
				node.InsertAfter(glue1, node.Tail(n), gap)
				hbox = node.HpackTo(glue1, 0)
			}
			// CSS list-style-position: outside — anchor the marker at
			// the line's content origin (line.x + IndentLeft for LTR,
			// line.x + hsize for RTL) so it stays in the gutter even
			// when the body uses text-align: center/right.
			// FormatParagraph stamps the resolved anchor onto the
			// hbox just before Mknodes.
			if hbox.Attributes == nil {
				hbox.Attributes = node.H{}
			}
			hbox.Attributes["outside-marker"] = true
			if rtl {
				hbox.Attributes["outside-marker-rtl"] = true
			}
			newte.Settings[frontend.SettingPrepend] = hbox
		}
	}

	var te *frontend.Text
	cur := ModeVertical
	// lastWasHardBreak: see the matching loop inside collectHorizontalNodes.
	// A forced line break terminates pending inter-word whitespace; the
	// next inline text must start flush with the line box. Without this,
	// source like "<div>foo<br>\n  bar</div>" produced a leading-space
	// indent on every line after a <br>.
	lastWasHardBreak := false

	// display = "none"
	if styles.Hide {
		ss.PopStyles()
		return newte, nil
	}

	// A replaced element (img, svg, math, barcode) classified as block via
	// CSS `display: block` lands here instead of in collectHorizontalNodes,
	// but it is only rendered there. Route it through the inline pass and
	// wrap the result in a block container so the surrounding layout still
	// treats it as a block.
	// SettingWidth must be stripped from both container settings: the inline
	// img path reads the width directly from item.Attributes and passes it
	// to newRasterImageFormatter as widthPct. Leaving SettingWidth in
	// either container would have buildVlistInternal reduce the container
	// width too, stacking with the formatter's own percent-of-parent math
	// (50% * 50% * 50% = 12.5%).
	if isReplacedElement(item.Data) {
		delete(newte.Settings, frontend.SettingWidth)
		if isFormControl(item.Data) {
			// The control paints its border and background itself.
			deleteBoxSettings(newte.Settings)
		}
		inner := frontend.NewText()
		cb.applySettings(inner.Settings, styles)
		delete(inner.Settings, frontend.SettingWidth)
		if isFormControl(item.Data) {
			deleteBoxSettings(inner.Settings)
		}
		// The box around the image takes its margins and padding; on the
		// inner Text they would apply a second time.
		for _, k := range []frontend.SettingType{
			frontend.SettingMarginTop, frontend.SettingMarginRight, frontend.SettingMarginBottom, frontend.SettingMarginLeft,
			frontend.SettingPaddingTop, frontend.SettingPaddingRight, frontend.SettingPaddingBottom, frontend.SettingPaddingLeft,
		} {
			delete(inner.Settings, k)
		}
		// The image is a block, so the text-align it inherits does not
		// place it; its side margins do (CSS 2.1 §10.3.3, §10.3.4). The
		// box branch formats the line at the width less the fixed margins,
		// so aligning that line is where auto margins put the image, and
		// with none it sits at the start.
		switch {
		case styles.marginLeftAuto && styles.marginRightAuto:
			inner.Settings[frontend.SettingHAlign] = frontend.HAlignCenter
		case styles.marginLeftAuto:
			inner.Settings[frontend.SettingHAlign] = frontend.HAlignRight
		case styles.marginRightAuto:
			inner.Settings[frontend.SettingHAlign] = frontend.HAlignLeft
		default:
			inner.Settings[frontend.SettingHAlign] = frontend.HAlignStart
		}
		if err := collectHorizontalNodes(cb, inner, item, ss, ss.CurrentStyle().Fontsize, ss.CurrentStyle().DefaultFontSize, df, anchorPages); err != nil {
			ss.PopStyles()
			return nil, err
		}
		newte.Items = append(newte.Items, inner)
		newte.Settings[frontend.SettingBox] = true
		ss.PopStyles()
		return newte, nil
	}

	// Generated content on the block element itself (issue #4): CSS
	// Pseudo 4 renders ::before as the element's first inline content
	// and ::after as its last. ::before is evaluated here, after the
	// ss.applyCounters() call above, so `h1::before { content:
	// counter(chapter) ". " }` sees the heading's own increment;
	// ::after is evaluated below the children loop so it sees counter
	// changes made by descendants. The pending run attaches to the
	// first inline run of the element (sharing its line box) or becomes
	// an anonymous run when the first flow child is block-level.
	var beforeRun *frontend.Text
	if !generatedContentExempt(tag) {
		if beforeContent, ok := item.Styles["before::content"]; ok && !beforeContent.isEmpty() {
			beforeRun = frontend.NewText()
			cb.applySettings(beforeRun.Settings, blockStyles)
			dropElementSentinels(beforeRun.Settings)
			appendGeneratedContent(cb, beforeRun, beforeContent, blockStyles, item, ss, anchorPages)
			if len(beforeRun.Items) == 0 {
				beforeRun = nil
			}
		}
	}

	for _, itm := range item.Children {
		if itm.Dir == ModeHorizontal {
			// Strip leading whitespace from text nodes that immediately
			// follow a <br>: the forced line break already terminated the
			// inline run, so the source-side newline+indent must not
			// re-introduce a leading inter-word glue on the next line.
			// Whitespace-only text nodes drop out entirely; the
			// lastWasHardBreak flag stays true so a consecutive <br>
			// sibling still chains correctly.
			if lastWasHardBreak && itm.Typ == html.TextNode {
				itm.Data = trimAfterBreak(itm.Data, len(blockStyles.tabStops) > 0)
				if itm.Data == "" {
					continue
				}
			}

			// Going from vertical to horizontal.
			if cur == ModeVertical && itm.Data == " " {
				// there is only a whitespace element.
				continue
			}
			// now in horizontal mode, there can be more children in horizontal
			// mode, so append all of them to a single frontend.Text element
			if itm.Typ == html.TextNode && cur == ModeVertical {
				itm.Data = strings.TrimLeft(itm.Data, " ")
			}
			if te == nil {
				te = frontend.NewText()
				cb.noteSource(te, itm.Node)
				cb.words.reset()
				styles = ss.PushStyles()
				cb.setFragLines(te, styles.fragLines())
				cb.setLineSnap(te, styles.lineSnap)
				// A pending block-level ::before joins the first inline
				// run so the generated text shares its line box.
				if beforeRun != nil {
					te.Items = append(te.Items, beforeRun.Items...)
					beforeRun = nil
				}
			}
			cb.applySettings(te.Settings, styles)
			if isFootnoteElement(itm) {
				// Footnote inline element: collect its contents into a
				// separate Text and append a sentinel to te. extractFootnotes
				// will later replace the sentinel with a marker call and
				// format the body as a standalone paragraph.
				fnText := frontend.NewText()
				if err := cb.applyFootnoteSettings(fnText.Settings, itm, ss, df, styles.Fontsize); err != nil {
					return nil, err
				}
				if err := collectHorizontalNodes(cb, fnText, itm, ss, ss.CurrentStyle().Fontsize, ss.CurrentStyle().DefaultFontSize, df, anchorPages); err != nil {
					return nil, err
				}
				te.Items = append(te.Items, insertMarker{Class: InsertFootnote, Body: fnText})
			} else if isFloatElement(itm) {
				// Float element (top or bottom, per position attribute):
				// collect contents into a separate Text and leave a
				// sentinel. extractFloats replaces the sentinel with an
				// empty placeholder (no in-text glyph) and formats the
				// body for placement at the appropriate page edge.
				flText := frontend.NewText()
				cb.applySettings(flText.Settings, styles)
				if err := collectHorizontalNodes(cb, flText, itm, ss, ss.CurrentStyle().Fontsize, ss.CurrentStyle().DefaultFontSize, df, anchorPages); err != nil {
					return nil, err
				}
				te.Items = append(te.Items, insertMarker{Class: floatClassFor(itm), Body: flText})
			} else if name := runningElementName(itm); name != "" {
				// Inline element with position: running(name) is out of
				// flow. Its marker in the line, as a footnote call's, takes
				// it to the page of the line for the page margin boxes.
				ins, err := cb.captureRunningElement(name, itm, ss, df, anchorPages)
				if err != nil {
					return nil, err
				}
				te.Items = append(te.Items, newInsertMarker(ins))
			} else {
				warnInlinePlaceholders(itm)
				if err := collectHorizontalNodes(cb, te, itm, ss, ss.CurrentStyle().Fontsize, ss.CurrentStyle().DefaultFontSize, df, anchorPages); err != nil {
					return nil, err
				}
			}
			cur = ModeHorizontal
			lastWasHardBreak = itm.Typ == html.ElementNode && itm.Data == "br"
		} else {
			lastWasHardBreak = false
			// still vertical
			if itm.Data == "li" {
				styles.OlCounter++
			}
			if te != nil {
				newte.Items = append(newte.Items, te)
				newte.Settings[frontend.SettingBox] = true
				te = nil
			}
			// The first flow child is block-level: the pending ::before
			// cannot join an inline run, it becomes an anonymous run
			// preceding this child (CSS 2.1 §9.2.1.1 anonymous block).
			if beforeRun != nil {
				newte.Items = append(newte.Items, beforeRun)
				newte.Settings[frontend.SettingBox] = true
				beforeRun = nil
			}
			// Block-level float: build the body via a recursive Output()
			// call (treats float children as block-level), and append a
			// marker to the parent. extractFloatsShallow picks up the
			// marker at formatting time and lifts the body into the
			// page-level insert system.
			if isPositionedElement(itm) {
				// Out of flow: handlePositioned formats the body
				// against the resolved containing-block geometry and
				// resolves top/right/bottom/left into PDF coordinates.
				// What it returns stands in newte.Items as a
				// blockInsert, which takes no room: the block after it
				// brings the element to its page, where flushInserts
				// paints it.
				ins, err := cb.handlePositioned(itm, ss, df, anchorPages)
				if err != nil {
					return nil, err
				}
				newte.Items = append(newte.Items, blockInsert{ins})
				continue
			}
			if name := runningElementName(itm); name != "" {
				// CSS GCPM running element: removed from the normal
				// flow. As a blockInsert it comes to the page of the
				// block after it, which shows it in the page margin
				// boxes with content: element(name).
				ins, err := cb.captureRunningElement(name, itm, ss, df, anchorPages)
				if err != nil {
					return nil, err
				}
				newte.Items = append(newte.Items, blockInsert{ins})
				continue
			}
			if isFloatElement(itm) {
				floatBody, err := Output(cb, itm, ss, df, anchorPages)
				if err != nil {
					return nil, err
				}
				newte.Items = append(newte.Items, insertMarker{Class: floatClassFor(itm), Body: floatBody, block: true})
				continue
			}
			te, err := Output(cb, itm, ss, df, anchorPages)
			if err != nil {
				return nil, err
			}
			// Always include tr/td/th/col elements even if empty (for table
			// structure; the cells of a tr can all come from rowspans
			// above it), empty blocks that carry an explicit CSS
			// height (visible swatches / spacers, settingCSSHeight),
			// and empty blocks that still paint something through a
			// border or background (<hr> is a zero-content element
			// whose whole rendering is its border), and a cell's
			// placeholders for a pre-rendered VList, and one among blocks.
			isPlaceholder := te.Settings[frontend.SettingPrerenderedVListID] != nil
			var below []any
			if itm.Data == "table" {
				above, under := cb.liftCaptions(te)
				for _, c := range above {
					cb.noteCaption(c.(*frontend.Text), te, true)
				}
				for _, c := range under {
					cb.noteCaption(c.(*frontend.Text), te, false)
				}
				newte.Items = append(newte.Items, above...)
				below = under
			}
			if len(te.Items) > 0 || itm.Data == "tr" || itm.Data == "td" || itm.Data == "th" || itm.Data == "col" || te.Settings[settingCSSHeight] != nil || hasVisibleDecoration(te.Settings) || isPlaceholder {
				newte.Items = append(newte.Items, te)
			}
			newte.Items = append(newte.Items, below...)
		}
	}
	if item.Dir == ModeVertical && cur == ModeVertical {
		newte.Settings[frontend.SettingBox] = true
	}
	switch item.Data {
	case "ul", "ol":
		ulte := frontend.NewText()
		cb.applySettings(ulte.Settings, styles)
		ulte.Settings[frontend.SettingDebug] = item.Data
		ulte.Settings[frontend.SettingBox] = true
	}
	// ::after joins the still-open trailing inline run; when none is
	// open (the last child was block-level or the element is empty) it
	// forms an anonymous final run. A ::before still pending here means
	// the element had no children at all — both pseudos then share one
	// run so they render on a single line.
	if !generatedContentExempt(tag) {
		if afterContent, ok := item.Styles["after::content"]; ok && !afterContent.isEmpty() {
			run := te
			if run == nil {
				if beforeRun != nil {
					run = beforeRun
				} else {
					run = frontend.NewText()
					cb.applySettings(run.Settings, blockStyles)
					dropElementSentinels(run.Settings)
				}
			}
			appendGeneratedContent(cb, run, afterContent, blockStyles, item, ss, anchorPages)
			if run != te && run != beforeRun && len(run.Items) > 0 {
				if len(newte.Items) > 0 {
					newte.Settings[frontend.SettingBox] = true
				}
				newte.Items = append(newte.Items, run)
			}
		}
	}
	// A ::before that never found flow content to attach to (element
	// without children) still renders on its own.
	if beforeRun != nil {
		if len(newte.Items) > 0 {
			newte.Settings[frontend.SettingBox] = true
		}
		newte.Items = append(newte.Items, beforeRun)
	}
	if te != nil {
		// A trailing inline run that follows block-level sibling(s) needs an
		// anonymous block box around it, otherwise the container is left
		// un-boxed and lays all its items out inline, merging the trailing
		// run onto the previous block's line (CSS 2.1 §9.2.1.1). The mid-run
		// case is already handled where a following block flushes te above;
		// only the final run reaches here un-boxed. len(newte.Items) > 0 keeps
		// a pure inline paragraph (e.g. a <p> with only inline content) from
		// being promoted to a box.
		if len(newte.Items) > 0 {
			newte.Settings[frontend.SettingBox] = true
		}
		newte.Items = append(newte.Items, te)
		ss.PopStyles()
		te = nil
	}
	// A block with an explicit CSS height reserves that much flow space:
	// an empty block (colored swatch, bare spacer) must not collapse, and
	// a block whose content is shorter than the declared height pushes the
	// following flow down accordingly (min-height semantics, see
	// settingCSSHeight). Stamp the private sentinel; buildVlistInternal
	// materializes it. Table-internal and replaced elements keep their own
	// height handling and are exempt.
	if item.Typ == html.ElementNode && elementCSSHeight > 0 && !isCSSHeightExempt(item.Data) {
		if len(newte.Items) == 0 {
			newte.Settings[frontend.SettingBox] = true
		}
		newte.Settings[settingCSSHeight] = elementCSSHeight
	} else if elementCSSHeight > 0 && isTableRowOrCell(item.Data) {
		// CSS 2.1 §17.5.3: `height` on a row or cell is a lower bound for
		// the row. The sentinel is only carried here; buildTR and buildTD
		// move it onto the frontend row/cell and delete it, so it never
		// reaches the settings switch in frontend.FormatParagraph.
		newte.Settings[settingCSSHeight] = elementCSSHeight
	}
	if elementFixedHeight > 0 {
		newte.Settings[settingFixedHeight] = elementFixedHeight
	}
	// CSS initial-letter: carve the paragraph's first letter out as a
	// dropcap spanning several lines.
	if blockStyles.initialLetterLines > 1 {
		if err := applyInitialLetter(newte, blockStyles, df); err != nil {
			ss.PopStyles()
			return nil, err
		}
	}
	if hasStrings {
		plantMarker(newte, stringsMarker)
	}
	ss.PopStyles()
	return newte, nil
}

// generatedContentExempt reports whether ::before/::after generated
// content must not be injected as inline runs on this element: <li>
// feeds ::before into the marker path, and table-structural elements'
// Items are walked by buildTable, which expects only element sub-Texts
// (a generated run would be silently skipped there).
func generatedContentExempt(name string) bool {
	switch name {
	case "li", "table", "thead", "tbody", "tfoot", "tr", "colgroup", "col":
		return true
	}
	return false
}

// appendGeneratedContent renders a CSS content value (from ::before or
// ::after) into te.Items as one or more sub-Texts: strings accumulate,
// ContentLeader emits its own SettingLeader sub-Text so Mknodes can
// build the fil³ glue. sty must be the pseudo-element's resolved style;
// generated content inherits from its originating element. The styles
// stack is only read (counter()/counters() walk it), nothing is pushed.
func appendGeneratedContent(cb *CSSBuilder, te *frontend.Text, contentValue StyleValue, sty *FormattingStyles, item *HTMLItem, ss StylesStack, anchorPages map[string]int) {
	tokens := parseContentTokens(contentValue.tokens())
	if len(tokens) == 0 {
		return
	}
	attrLookup := func(name string) string {
		return item.Attributes[name]
	}
	flushString := func(s string) {
		if s == "" {
			return
		}
		txt := frontend.NewText()
		cb.applySettings(txt.Settings, sty)
		dropElementSentinels(txt.Settings)
		if sty.smallCaps {
			txt.Items = append(txt.Items, cb.smallCapsItems(cb.frontend, sty, s)...)
		} else {
			txt.Items = append(txt.Items, s)
		}
		te.Items = append(te.Items, txt)
	}
	var buf strings.Builder
	single := make([]ContentToken, 1)
	for _, tok := range tokens {
		if tok.Type == ContentLeader {
			flushString(buf.String())
			buf.Reset()
			leaderTxt := frontend.NewText()
			cb.applySettings(leaderTxt.Settings, sty)
			dropElementSentinels(leaderTxt.Settings)
			leaderTxt.Settings[frontend.SettingLeader] = tok.Value
			te.Items = append(te.Items, leaderTxt)
			continue
		}
		single[0] = tok
		cb.notePreviousPassReads(single, attrLookup)
		buf.WriteString(evaluateContentWithStack(single, ss, anchorPages, cb.anchorTexts, cb.anchorCounters, attrLookup))
	}
	flushString(buf.String())
}

// applyFootnoteSettings puts the styles of fn, a footnote element, into the
// settings of the footnote's body, a Text made for it. Without them the
// number that formatFootnoteBody puts in front of the note was set in the
// styles of the element around the footnote, at the paragraph's size next
// to a note made smaller in CSS. parentSize is the font size relative sizes
// of fn resolve against.
func (cb *CSSBuilder) applyFootnoteSettings(settings frontend.TypesettingSettings, fn *HTMLItem, ss StylesStack, df *frontend.Document, parentSize bag.ScaledPoint) error {
	sty := ss.PushStyles()
	defer ss.PopStyles()
	if err := StylesToStyles(sty, fn.Styles, df, parentSize); err != nil {
		return err
	}
	applyLangAndHyphens(sty, fn.Attributes, df)
	cb.applySettings(settings, sty)
	return nil
}

// liftCaptions takes the <caption> children out of the table te and returns
// them, to be set as blocks above the table (caption-side: top) and below it
// (caption-side: bottom): the table builder reads rows only. A caption above
// keeps with the table at a break unless it declares break-after itself, one
// below avoids a break before it.
func (cb *CSSBuilder) liftCaptions(te *frontend.Text) (above, below []any) {
	rest := te.Items[:0:0]
	for _, itm := range te.Items {
		if t, ok := itm.(*frontend.Text); ok {
			if elt, _ := t.Settings[frontend.SettingDebug].(string); elt == "caption" {
				if cb.captionsBelow[t] {
					if _, ok := t.Settings[frontend.SettingPageBreakBefore]; !ok {
						t.Settings[frontend.SettingPageBreakBefore] = "avoid"
					}
					below = append(below, t)
					continue
				}
				if _, ok := t.Settings[frontend.SettingPageBreakAfter]; !ok {
					t.Settings[frontend.SettingPageBreakAfter] = "avoid"
				}
				above = append(above, t)
				continue
			}
		}
		rest = append(rest, itm)
	}
	if len(above)+len(below) > 0 {
		te.Items = rest
	}
	// The table and its captions stand in one box (CSS 2.1 §17.4): the
	// margins of the table and its forced breaks belong outside the
	// captions, a margin-top above the first caption above, a margin-bottom
	// below the last caption below. A caption's own margin collapses with
	// the table's there.
	if len(above) > 0 {
		moveOutward(te, above[0].(*frontend.Text), frontend.SettingMarginTop, frontend.SettingPageBreakBefore)
	}
	if len(below) > 0 {
		moveOutward(te, below[len(below)-1].(*frontend.Text), frontend.SettingMarginBottom, frontend.SettingPageBreakAfter)
	}
	return above, below
}

// moveOutward moves the margin and the break-before or break-after of the
// table te to its outermost caption c on that side.
func moveOutward(te, c *frontend.Text, margin, brk frontend.SettingType) {
	if m, ok := te.Settings[margin].(bag.ScaledPoint); ok {
		own, _ := c.Settings[margin].(bag.ScaledPoint)
		c.Settings[margin] = max(own, m)
		delete(te.Settings, margin)
	}
	if b, ok := te.Settings[brk]; ok {
		c.Settings[brk] = b
		delete(te.Settings, brk)
	}
}

// hyperlinkOf returns the link of an <a> element: its href, or the target
// of href="#id" or of a link attribute inside the document. ok is false for
// another element or an <a> without either.
func hyperlinkOf(item *HTMLItem) (document.Hyperlink, bool) {
	if item.Data != "a" {
		return document.Hyperlink{}, false
	}
	href, link := item.Attributes["href"], item.Attributes["link"]
	if strings.HasPrefix(href, "#") {
		link = strings.TrimPrefix(href, "#")
		href = ""
	}
	if href == "" && link == "" {
		return document.Hyperlink{}, false
	}
	return document.Hyperlink{URI: href, Local: link}, true
}

// dropElementSentinels removes the sentinels that describe an element, not
// its text, from the settings of its generated content. ::before and ::after
// resolve against the element's styles, and -bag-bookmark or
// page-break-inside on them stopped the document in the strict switch of
// BuildNodelistFromString.
func dropElementSentinels(s frontend.TypesettingSettings) {
	delete(s, settingBookmark)
	delete(s, settingPageBreakInside)
}

func collectHorizontalNodes(cb *CSSBuilder, te *frontend.Text, item *HTMLItem, ss StylesStack, currentFontsize bag.ScaledPoint, defaultFontsize bag.ScaledPoint, df *frontend.Document, anchorPages map[string]int) error {
	switch item.Typ {
	case html.TextNode:
		cs := ss.CurrentStyle()
		// text-transform comes first, small capitals are set from its
		// result (CSS Fonts 4 §6.4).
		for _, itm := range textTransformItems(cs.textTransform, language.Make(cs.language), &cb.words, item.Data) {
			switch t := itm.(type) {
			case string:
				if cs.smallCaps {
					te.Items = append(te.Items, cb.smallCapsItems(df, cs, t)...)
				} else {
					te.Items = append(te.Items, t)
				}
			case *frontend.Text:
				if cs.smallCaps {
					t.Items = cb.smallCapsItems(df, cs, t.Items[0].(string))
				}
				te.Items = append(te.Items, t)
			}
		}
	case html.ElementNode:
		// The caller's node from InlineNode goes into the line as it is.
		if n, ok := cb.inlineNode(item.Node); ok {
			te.Items = append(te.Items, n)
			return nil
		}
		// display:none removes the element and its subtree entirely,
		// mirroring the styles.Hide check in the block path. Checked
		// before anchor collection: a hidden element must not become
		// a target-counter anchor either.
		if item.Styles.Get("display") == "none" {
			return nil
		}
		// An inline-block is a block, Output makes it with its id, its
		// pseudo elements and its box, and it sits in the line as one box
		// (see formatInlineBlock). Its side margins are boxes beside it, a
		// link covers its border box.
		if isInlineBlock(item) {
			parentStyle := ss.CurrentStyle()
			own := ss.PushStyles()
			err := StylesToStyles(own, item.Styles, df, currentFontsize)
			ss.PopStyles()
			if err != nil {
				return err
			}
			align := cb.newReplacedAlign(item, own, parentStyle)
			blk, err := Output(cb, item, ss, df, anchorPages)
			if err != nil {
				return err
			}
			ml, mr := inlineBlockMargins(blk)
			if m := inlineBlockMargin(ml); m != nil {
				te.Items = append(te.Items, m)
			}
			vl := cb.newInlineBlock(blk, align)
			if hl, ok := hyperlinkOf(item); ok {
				link := frontend.NewText()
				link.Settings[frontend.SettingHyperlink] = hl
				link.Items = append(link.Items, vl)
				te.Items = append(te.Items, link)
			} else {
				te.Items = append(te.Items, vl)
			}
			if m := inlineBlockMargin(mr); m != nil {
				te.Items = append(te.Items, m)
			}
			cb.words.reset()
			return nil
		}
		childSettings := make(frontend.TypesettingSettings, 8)

		// Inline element with id="..." → record as anchor target for
		// CSS target-counter() / target-text() and plant an anchorMarker
		// in te.Items. The marker is pulled out before FormatParagraph
		// runs by extractAnchorMarkers; the page assignment happens at
		// shipout through the enclosing paragraph's _anchor_indices.
		// Block-level ids are caught by Output() instead (different
		// code path), so this only sees actually-inline elements.
		if id, ok := item.Attributes["id"]; ok && id != "" {
			childSettings[frontend.SettingDest] = id
			// The counter snapshot reflects the enclosing blocks:
			// counter-reset/-increment are block-level operations
			// (applyCounters runs in Output), inline elements never
			// modify counters themselves.
			cb.Anchors = append(cb.Anchors, AnchorEntry{
				ID:       id,
				Text:     truncateAnchorText(extractTextFromHTMLItem(item)),
				Counters: ss.CounterSnapshot(),
			})
			te.Items = append(te.Items, anchorMarker{Idx: cb.anchorCount})
			cb.anchorCount++
		}
		if m, ok := cb.setStrings(item, ss, anchorPages); ok {
			te.Items = append(te.Items, m)
		}

		if hl, ok := hyperlinkOf(item); ok {
			childSettings[frontend.SettingHyperlink] = hl
		}

		// A non-replaced inline element is a Text of its own, its inline
		// box: the text of its children goes in as strings, a child
		// element as its Text. So the margins, the padding and the
		// background of the element come once around all of its content,
		// at the start of its first line box and the end of its last
		// (CSS 2.1 §8.3, §9.4.2), not around each run. The Text of a side
		// float is the float, one box (CSS 2.1 §9.7, #83). A replaced
		// element or a leader is its own node in te, without such a Text.
		box := te
		var boxStyles *FormattingStyles
		if hasInlineBox(item) {
			box = frontend.NewText()
			boxStyles = ss.PushStyles()
			defer ss.PopStyles()
			if err := StylesToStyles(boxStyles, item.Styles, df, currentFontsize); err != nil {
				return err
			}
			applyLangAndHyphens(boxStyles, item.Attributes, df)
			applyInlineRelativeOffset(boxStyles, item.Styles)
			cb.applySettings(box.Settings, boxStyles)
			for k, v := range childSettings {
				box.Settings[k] = v
			}
			if boxStyles.floatSide != "" {
				if cb.floatGutters == nil {
					cb.floatGutters = map[*frontend.Text]bag.ScaledPoint{}
				}
				cb.floatGutters[box] = boxStyles.floatGutter
			}
			te.Items = append(te.Items, box)
		}

		// emitGeneratedContent renders the content value of a pseudo
		// element via appendGeneratedContent. In an inline box it takes
		// the element's styles and is the box's first or last content:
		// the box's edges are around it, it has none of its own. Without
		// a box it resolves the pseudo-element's style in a fresh frame
		// carrying the element's own styles. Used for both pseudo
		// elements; <li>::before goes through its own marker path
		// elsewhere.
		emitGeneratedContent := func(contentValue StyleValue) error {
			if boxStyles != nil {
				start := len(box.Items)
				appendGeneratedContent(cb, box, contentValue, boxStyles, item, ss, anchorPages)
				for _, itm := range box.Items[start:] {
					if t, ok := itm.(*frontend.Text); ok {
						dropInlineBoxSettings(t.Settings)
					}
				}
				return nil
			}
			sty := ss.PushStyles()
			if err := StylesToStyles(sty, item.Styles, df, currentFontsize); err != nil {
				ss.PopStyles()
				return err
			}
			applyLangAndHyphens(sty, item.Attributes, df)
			applyInlineRelativeOffset(sty, item.Styles)
			start := len(te.Items)
			appendGeneratedContent(cb, te, contentValue, sty, item, ss, anchorPages)
			// The generated content of a link is part of it: a cross
			// reference whose text comes from target-counter() alone is
			// clickable too. A leader is not: its pattern repeats, and
			// the link with it.
			if hl, ok := hyperlinkOf(item); ok {
				for _, itm := range te.Items[start:] {
					if t, ok := itm.(*frontend.Text); ok && t.Settings[frontend.SettingLeader] == nil {
						t.Settings[frontend.SettingHyperlink] = hl
					}
				}
			}
			ss.PopStyles()
			return nil
		}

		// ::before pseudo-element on inline elements. Renders before
		// the children. Skipped on <li> because the marker pseudo-
		// content path handles ::before there with its own gutter
		// positioning and would otherwise double-render.
		if item.Data != "li" {
			if beforeContent, ok := item.Styles["before::content"]; ok && !beforeContent.isEmpty() {
				if err := emitGeneratedContent(beforeContent); err != nil {
					return err
				}
			}
		}

		switch item.Data {
		case "svg":
			// Inline <svg>. selection.go has serialised the subtree
			// onto Attributes["_svgSource"]; parse it via svgreader and
			// either render eagerly or attach a DeferredSizer when the
			// size depends on the container width.
			src, _ := item.Attributes["_svgSource"]
			if src == "" {
				break
			}
			svgDoc, err := svgreader.Parse(strings.NewReader(src))
			if err != nil {
				return fmt.Errorf("parsing inline svg: %w", err)
			}
			// The svg element's own styles: em in its CSS size is its own
			// font size, and its color is what currentColor stands for.
			parentStyle := ss.CurrentStyle()
			svgSty := ss.PushStyles()
			if err := StylesToStyles(svgSty, item.Styles, df, currentFontsize); err != nil {
				ss.PopStyles()
				return err
			}
			cs := ss.CurrentStyle()
			family, current, transparency, transform := cs.fontfamily, cs.color, cs.transparency, cs.elementTransform()
			lengths := cs.lengths()
			lengths.rem = defaultFontsize
			dims := replacedElementDims(item, lengths)
			align := cb.newReplacedAlign(item, cs, parentStyle)
			ss.PopStyles()
			var vl *node.VList
			if dims.needsContainerWidth() {
				// Defer: create a small placeholder VList (natural
				// dimensions at zero width) and attach a sizer that
				// materializes the real geometry when the container
				// width is known.
				placeholder := createSVGNode(df, svgDoc, nil, 0, dims.ht, svgTextRenderer(df, family), current)
				vl = node.Vpack(placeholder)
				setDeferredFormatter(vl, withTransform(withOpacity(align.formatter(newInlineSVGFormatter(svgDoc, nil, dims, df, family, current)), transparency), transform))
			} else {
				// Unparseable sizes are dropped: the SVG falls back to
				// its natural size rather than stopping the render.
				wd := dims.eagerWidth(bag.ScaledPointFromFloat(svgDoc.Width), bag.ScaledPointFromFloat(svgDoc.Height))
				vl = node.Vpack(createSVGNode(df, svgDoc, nil, wd, dims.ht, svgTextRenderer(df, family), current))
				align.apply(&vl.Height, &vl.Depth)
			}
			if vl.Attributes == nil {
				vl.Attributes = node.H{}
			}
			vl.Attributes["origin"] = "inline-svg"
			setOpacityAttribute(vl.Attributes, transparency)
			setTransformAttribute(vl.Attributes, transform, vl.Width, vl.Height+vl.Depth)
			stampInlineID(vl, item)
			if alt, ok := item.Attributes["alt"]; ok {
				vl.Attributes["alt"] = alt
			}
			te.Items = append(te.Items, vl)
		case "math":
			// Inline <math>. selection.go has serialised the subtree
			// onto Attributes["_mathmlSource"]; push the element's
			// own styles so font-family/font-size from `math { ... }`
			// CSS rules become visible via CurrentStyle(), then call
			// the mathml reader, which dispatches to math.InlineMath
			// or math.DisplayMath depending on the root display
			// attribute. The engine's HList is appended directly into
			// te.Items so it sits inside the surrounding paragraph;
			// the spacing/linebreak passes treat it as one opaque box.
			src := item.Attributes["_mathmlSource"]
			if src == "" {
				break
			}
			mathSty := ss.PushStyles()
			if err := StylesToStyles(mathSty, item.Styles, df, currentFontsize); err != nil {
				ss.PopStyles()
				return err
			}
			cs := ss.CurrentStyle()
			if cs.fontfamily == nil {
				ss.PopStyles()
				return fmt.Errorf("htmlbag <math>: no font family on current style")
			}
			mathFS, err := cs.fontfamily.GetFontSource(cs.Fontweight, cs.fontstyle)
			if err != nil {
				ss.PopStyles()
				return fmt.Errorf("htmlbag <math>: %w", err)
			}
			mathFace, err := df.LoadFace(mathFS)
			if err != nil {
				ss.PopStyles()
				return fmt.Errorf("htmlbag <math>: %w", err)
			}
			mathFnt := font.NewFont(mathFace, cs.Fontsize)
			mathFnt.MissingGlyphFunc = df.MissingGlyphFunc
			hl, err := mathml.Render([]byte(src), mathFnt)
			ss.PopStyles()
			if err != nil {
				return fmt.Errorf("htmlbag <math>: %w", err)
			}
			// PDF/UA: wrap the formula in a Formula structure element
			// (ISO 14289-2 §8.x). The /Alt fallback comes from the MathML
			// alttext attribute when present, else a plain-text rendering of
			// the token content. The structure element is stashed on the
			// HList: the renderer reads "tag" to split the surrounding
			// paragraph's marked content around the formula glyphs, and
			// BuildParagraph reads "_formula_se" to link it into the
			// structure tree as a child of the containing block. The MathML
			// source rides along under "_mathml_af" for the associated-file
			// pass.
			if cb.enableTagging {
				if hl.Attributes == nil {
					hl.Attributes = node.H{}
				}
				alt := item.Attributes["alttext"]
				if alt == "" {
					alt = mathml.AltText([]byte(src))
				}
				formulaSE := newSE("Formula", cb.frontend.Doc.Format)
				formulaSE.Alt = alt
				// Attach the MathML source as an associated file (PDF 2.0
				// §14.13) so assistive technology can consume the formula's
				// semantics directly. Associated files are a PDF 2.0 feature,
				// so this is limited to PDF/UA-2; under UA-1 the /Alt fallback
				// stands alone.
				if cb.frontend.Doc.Format.IsPDFUA2() {
					formulaSE.AddAssociatedFile(document.Attachment{
						Name:        "formula.mml",
						MimeType:    "application/mathml+xml",
						Description: "MathML representation of the formula",
						Data:        []byte(ensureMathMLNamespace(src)),
					}, "Supplement")
				}
				hl.Attributes["tag"] = formulaSE
				hl.Attributes["_formula_se"] = formulaSE
			}
			te.Items = append(te.Items, hl)
		case "img":
			// Push the img element's own styles so its CSS (vertical-align,
			// font-size for relative sizing, …) is visible via CurrentStyle().
			// Without this, cs.Valign would always be the parent paragraph's
			// vertical-align, masking img-level overrides.
			parentStyle := ss.CurrentStyle()
			imgSty := ss.PushStyles()
			if err := StylesToStyles(imgSty, item.Styles, df, currentFontsize); err != nil {
				ss.PopStyles()
				return err
			}
			cs := ss.CurrentStyle()
			align := cb.newReplacedAlign(item, cs, parentStyle)
			filename := cb.imagePath(item.Attributes["src"])
			lengths := cs.lengths()
			lengths.rem = defaultFontsize
			imgDims := replacedElementDims(item, lengths)
			wd, ht, maxWd := imgDims.wd, imgDims.ht, imgDims.maxWd

			if strings.ToLower(filepath.Ext(filename)) == ".svg" {
				// SVG image via <img src=x.svg>. Same eager / deferred
				// split as the inline <svg> case: percent-width gets a
				// DeferredSizer, absolute width renders eagerly.
				f, err := os.Open(filename)
				if err != nil {
					ss.PopStyles()
					return fmt.Errorf("opening SVG %s: %w", filename, err)
				}
				svgDoc, err := svgreader.Parse(f)
				f.Close()
				if err != nil {
					ss.PopStyles()
					return fmt.Errorf("parsing SVG %s: %w", filename, err)
				}
				crop := imageCrop(item, bag.ScaledPointFromFloat(svgDoc.Width), bag.ScaledPointFromFloat(svgDoc.Height), lengths)
				if imgDims.needsContainerWidth() {
					placeholder := createSVGNode(df, svgDoc, crop, 0, ht, svgTextRenderer(df, nil), nil)
					vl := node.Vpack(placeholder)
					if vl.Attributes == nil {
						vl.Attributes = node.H{}
					}
					vl.Attributes["origin"] = "svg"
					vl.Attributes["attr"] = item.Attributes
					if alt, ok := item.Attributes["alt"]; ok {
						vl.Attributes["alt"] = alt
					}
					setOpacityAttribute(vl.Attributes, cs.transparency)
					setDeferredFormatter(vl, withTransform(withOpacity(align.formatter(newInlineSVGFormatter(svgDoc, crop, imgDims, df, nil, nil)), cs.transparency), cs.elementTransform()))
					if cs.floatSide != "" {
						vl.Attributes[attrFloat] = cs.floatSide
						vl.Attributes[attrFloatMargins] = cs.floatMargins()
					}
					te.Items = append(te.Items, vl)
				} else {
					// Absolute max-width caps eagerly against the
					// requested (or natural) width.
					naturalW, naturalH := bag.ScaledPointFromFloat(svgDoc.Width), bag.ScaledPointFromFloat(svgDoc.Height)
					if crop != nil {
						naturalW, naturalH = bag.ScaledPointFromFloat(crop.Width), bag.ScaledPointFromFloat(crop.Height)
					}
					wd = imgDims.eagerWidth(naturalW, naturalH)
					textRenderer := svgTextRenderer(df, nil)
					svgNode := createSVGNode(df, svgDoc, crop, wd, ht, textRenderer, nil)
					// Wrap in VList so the SVG is correctly positioned in
					// horizontal mode. The SVG renderer draws from (0,0)
					// downward; a VList in an HList starts output from the
					// top, which matches the SVG coordinate system.
					svgVL := node.Vpack(svgNode)
					align.apply(&svgVL.Height, &svgVL.Depth)
					svgVL.Attributes = node.H{
						"origin": "svg",
						"attr":   item.Attributes,
					}
					if alt, ok := item.Attributes["alt"]; ok {
						svgVL.Attributes["alt"] = alt
					}
					setOpacityAttribute(svgVL.Attributes, cs.transparency)
					setTransformAttribute(svgVL.Attributes, cs.elementTransform(), svgVL.Width, svgVL.Height+svgVL.Depth)
					if cs.floatSide != "" {
						svgVL.Attributes[attrFloat] = cs.floatSide
						svgVL.Attributes[attrFloatMargins] = cs.floatMargins()
					}
					te.Items = append(te.Items, svgVL)
				}
			} else {
				// Raster image (PNG, JPEG, PDF)
				imgfile, err := df.Doc.LoadImageFile(filename)
				if err != nil {
					ss.PopStyles()
					return err
				}
				imgNode := df.Doc.CreateImageNodeFromImagefile(imgfile, 1, "/MediaBox")
				intrinsicWd, intrinsicHt := imgNode.Width, imgNode.Height
				// The view box becomes the image's natural size, so all
				// sizing below works on the region.
				if crop := imageCrop(item, intrinsicWd, intrinsicHt, lengths); crop != nil {
					imgNode.Crop = crop
					intrinsicWd, intrinsicHt = bag.ScaledPointFromFloat(crop.Width), bag.ScaledPointFromFloat(crop.Height)
					imgNode.Width, imgNode.Height = intrinsicWd, intrinsicHt
				}
				imgNode.Attributes = node.H{}
				imgNode.Attributes["wd"] = wd
				imgNode.Attributes["ht"] = ht
				imgNode.Attributes["attr"] = item.Attributes
				if alt, ok := item.Attributes["alt"]; ok {
					imgNode.Attributes["alt"] = alt
				}
				setOpacityAttribute(imgNode.Attributes, cs.transparency)
				if imgDims.needsContainerWidth() {
					// Defer geometry resolution to layout time. The
					// placeholder gets a small intrinsic-size rendering
					// so debug dumps look sane; Materialize will
					// rewrite Width/Height when the real container
					// width is known.
					imgNode.Width = intrinsicWd
					imgNode.Height = intrinsicHt
					vl := node.Vpack(imgNode)
					if vl.Attributes == nil {
						vl.Attributes = node.H{}
					}
					vl.Attributes["origin"] = "img"
					vl.Attributes["attr"] = item.Attributes
					if alt, ok := item.Attributes["alt"]; ok {
						vl.Attributes["alt"] = alt
					}
					setDeferredFormatter(vl, withTransform(align.formatter(newRasterImageFormatter(imgNode, intrinsicWd, intrinsicHt, imgDims)), cs.elementTransform()))
					if cs.floatSide != "" {
						vl.Attributes[attrFloat] = cs.floatSide
						vl.Attributes[attrFloatMargins] = cs.floatMargins()
					}
					te.Items = append(te.Items, vl)
					ss.PopStyles()
					break
				}
				// Eager path: apply user-specified dimensions, preserve
				// aspect ratio when only one dimension is given.
				if wd > 0 && ht > 0 {
					imgNode.Width = wd
					imgNode.Height = ht
				} else if wd > 0 {
					imgNode.Height = bag.ScaledPoint(float64(intrinsicHt) * float64(wd) / float64(intrinsicWd))
					imgNode.Width = wd
				} else if ht > 0 {
					imgNode.Width = bag.ScaledPoint(float64(intrinsicWd) * float64(ht) / float64(intrinsicHt))
					imgNode.Height = ht
				}
				// Absolute max-width caps the result; height follows
				// the aspect ratio unless an explicit height pinned it.
				if maxWd > 0 && imgNode.Width > maxWd {
					if ht == 0 {
						imgNode.Height = bag.ScaledPoint(float64(imgNode.Height) * float64(maxWd) / float64(imgNode.Width))
					}
					imgNode.Width = maxWd
				}
				align.apply(&imgNode.Height, &imgNode.Depth)
				setTransformAttribute(imgNode.Attributes, cs.elementTransform(), imgNode.Width, imgNode.Height+imgNode.Depth)
				if cs.floatSide != "" {
					if imgNode.Attributes == nil {
						imgNode.Attributes = node.H{}
					}
					imgNode.Attributes[attrFloat] = cs.floatSide
					imgNode.Attributes[attrFloatMargins] = cs.floatMargins()
				}
				te.Items = append(te.Items, imgNode)
			}
			ss.PopStyles()
		case "barcode":
			var value, typ, eclevelStr string
			var wd, ht bag.ScaledPoint
			for k, v := range item.Attributes {
				switch k {
				case "value":
					value = v
				case "type":
					typ = v
				case "width":
					if sp, err := attrLength(v); err == nil {
						wd = sp
					} else {
						return fmt.Errorf("barcode: invalid width %q: %w", v, err)
					}
				case "height":
					if sp, err := attrLength(v); err == nil {
						ht = sp
					} else {
						return fmt.Errorf("barcode: invalid height %q: %w", v, err)
					}
				case "eclevel":
					eclevelStr = v
				}
			}
			// CSS width beats the content attribute, as for <img>.
			if v := item.Styles.Get("width"); v != "" && !strings.HasSuffix(v, "%") {
				lengths := ss.CurrentStyle().lengths()
				lengths.rem = defaultFontsize
				if l, ok := lengths.length(v); ok {
					wd = l
				}
			}
			if value == "" {
				return fmt.Errorf("barcode: missing value attribute")
			}
			if wd == 0 {
				wd = bag.MustSP("3cm")
			}
			bcType, err := parseBarcodeType(typ)
			if err != nil {
				return err
			}
			ecl := parseQRECLevel(eclevelStr)
			bcNode, err := createBarcode(bcType, value, wd, ht, df, ecl)
			if err != nil {
				return err
			}
			te.Items = append(te.Items, bcNode)
		case "input", "select", "textarea":
			parentStyle := ss.CurrentStyle()
			sty := ss.PushStyles()
			defer ss.PopStyles()
			if err := StylesToStyles(sty, item.Styles, df, currentFontsize); err != nil {
				return err
			}
			applyLangAndHyphens(sty, item.Attributes, df)
			vl, err := cb.formControlItem(item, sty, parentStyle, defaultFontsize)
			if err != nil {
				return err
			}
			if vl != nil {
				te.Items = append(te.Items, vl)
			}
			// The children are the value of the control.
			return nil
		case "br":
			te.Items = append(te.Items, node.NewHardBreak())
			cb.words.reset()
			return nil
		}

		// Handle content-generated leaders on empty elements.
		if fn, _, ok := item.Styles["content"].function(); ok && fn == "leader" {
			leaderText := frontend.NewText()
			sty := ss.PushStyles()
			if err := StylesToStyles(sty, item.Styles, df, currentFontsize); err != nil {
				ss.PopStyles()
				return err
			}
			applyLangAndHyphens(sty, item.Attributes, df)
			applyInlineRelativeOffset(sty, item.Styles)
			cb.applySettings(leaderText.Settings, sty)
			te.Items = append(te.Items, leaderText)
			ss.PopStyles()
			return nil
		}

		// lastWasHardBreak carries the “previous sibling was a <br>” flag
		// across iterations so we can swallow the leading whitespace of
		// the text node that follows. Spec-conformant browsers do the
		// same: a forced line break terminates any pending inter-word
		// whitespace in the inline flow, and the next inline content
		// starts flush with the line box rather than gaining a leading
		// glue. Without this, source like “<div>foo<br>\n  bar</div>”
		// renders bar with a one-space indent.
		lastWasHardBreak := false
		// The tab stops in force for the children: the enclosing block's,
		// unless this element sets its own.
		keepTabs := len(ss.CurrentStyle().tabStops) > 0
		if v := item.Styles.Get("-bag-tab-stops"); v != "" {
			keepTabs = v != "none"
		}
		for _, itm := range item.Children {
			effective := itm
			if lastWasHardBreak && itm.Typ == html.TextNode {
				trimmed := trimAfterBreak(itm.Data, keepTabs)
				if trimmed == "" {
					// Whitespace-only text node directly after <br> —
					// skip it entirely. Keep lastWasHardBreak true so a
					// further <br> sibling still chains correctly.
					continue
				}
				if trimmed != itm.Data {
					// Shallow-copy so we do not mutate the shared
					// HTMLItem tree (Children is []*HTMLItem; another
					// pass through could otherwise see the trimmed
					// text).
					tmp := *itm
					tmp.Data = trimmed
					effective = &tmp
				}
			}

			// Descend with this element's resolved size, not the size this
			// frame was entered with: relative values on the child
			// (font-size %, em, and the vertical-align sub/super shift)
			// resolve against the immediate parent, not the paragraph base
			// size (glu#6).
			fontsize := currentFontsize
			if boxStyles != nil {
				fontsize = boxStyles.Fontsize
			}
			switch {
			case isFootnoteElement(effective):
				// The body of a note is a paragraph of its own, set in
				// the styles of the note element.
				fn := frontend.NewText()
				if err := cb.applyFootnoteSettings(fn.Settings, effective, ss, df, fontsize); err != nil {
					return err
				}
				if err := collectHorizontalNodes(cb, fn, effective, ss, fontsize, defaultFontsize, df, anchorPages); err != nil {
					return err
				}
				box.Items = append(box.Items, insertMarker{Class: InsertFootnote, Body: fn})
			case isFloatElement(effective):
				// A top or bottom float is a paragraph of its own. It takes
				// the text styles of this element, not its box.
				fl := frontend.NewText()
				cb.applySettings(fl.Settings, ss.CurrentStyle())
				dropInlineBoxSettings(fl.Settings)
				if err := collectHorizontalNodes(cb, fl, effective, ss, fontsize, defaultFontsize, df, anchorPages); err != nil {
					return err
				}
				box.Items = append(box.Items, insertMarker{Class: floatClassFor(effective), Body: fl})
			default:
				if err := collectHorizontalNodes(cb, box, effective, ss, fontsize, defaultFontsize, df, anchorPages); err != nil {
					return err
				}
			}

			lastWasHardBreak = itm.Typ == html.ElementNode && itm.Data == "br"
		}

		// ::after pseudo-element on inline elements. Renders after the
		// children, inheriting the element's typesetting settings.
		// Skipped on <li> (marker path renders ::before through a
		// different gutter mechanism).
		if item.Data != "li" {
			if afterContent, ok := item.Styles["after::content"]; ok && !afterContent.isEmpty() {
				if err := emitGeneratedContent(afterContent); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// hasInlineBox reports whether the inline element item is a Text of its
// own, see collectHorizontalNodes. A replaced element (an image, a formula,
// an SVG, a barcode, a form control), a <br> and an element whose content is
// a leader are a node or a Text made for them instead.
func hasInlineBox(item *HTMLItem) bool {
	switch item.Data {
	case "svg", "math", "img", "barcode", "input", "select", "textarea", "br":
		return false
	}
	if fn, _, ok := item.Styles["content"].function(); ok && fn == "leader" {
		return false
	}
	return true
}

// inlineBoxSettings are the settings of an inline element's box: its
// float, its border, background, padding, margins and size.
var inlineBoxSettings = []frontend.SettingType{
	settingFloat, settingClear,
	frontend.SettingBackgroundColor,
	frontend.SettingBorderTopWidth, frontend.SettingBorderRightWidth, frontend.SettingBorderBottomWidth, frontend.SettingBorderLeftWidth,
	frontend.SettingBorderTopStyle, frontend.SettingBorderRightStyle, frontend.SettingBorderBottomStyle, frontend.SettingBorderLeftStyle,
	frontend.SettingBorderTopColor, frontend.SettingBorderRightColor, frontend.SettingBorderBottomColor, frontend.SettingBorderLeftColor,
	frontend.SettingBorderTopLeftRadius, frontend.SettingBorderTopRightRadius, frontend.SettingBorderBottomLeftRadius, frontend.SettingBorderBottomRightRadius,
	frontend.SettingPaddingTop, frontend.SettingPaddingRight, frontend.SettingPaddingBottom, frontend.SettingPaddingLeft,
	frontend.SettingMarginTop, frontend.SettingMarginRight, frontend.SettingMarginBottom, frontend.SettingMarginLeft,
	frontend.SettingWidth, frontend.SettingHeight,
}

// dropInlineBoxSettings removes the settings of a box from s, the settings
// of content inside the box, so the box is not painted or floated a second
// time.
func dropInlineBoxSettings(s frontend.TypesettingSettings) {
	for _, k := range inlineBoxSettings {
		delete(s, k)
	}
}

// openTypeFeatures is the feature list for the shaper. font-feature-settings
// comes last, so it wins over font-variant-numeric, as CSS Fonts 4 asks.
func (ih *FormattingStyles) openTypeFeatures() []string {
	return slices.Concat(ih.numericFeatures, ih.fontfeatures)
}

// cssFontFeatureSettings converts a CSS font-feature-settings value such as
// `"sups" 1, "liga" off` into HarfBuzz-style feature strings (sups=1,
// liga=0) as understood by ot.FeatureFromString. A missing value means "on".
func cssFontFeatureSettings(v string) []string {
	var out []string
	for part := range strings.SplitSeq(v, ",") {
		fields := strings.Fields(strings.TrimSpace(part))
		if len(fields) == 0 {
			continue
		}
		tag := strings.Trim(fields[0], "\"'")
		if tag == "" {
			continue
		}
		val := "1"
		if len(fields) > 1 {
			switch fields[1] {
			case "on":
				val = "1"
			case "off":
				val = "0"
			default:
				val = fields[1]
			}
		}
		out = append(out, tag+"="+val)
	}
	return out
}

// stampInlineID gives an inline replaced element's box the element's id, as
// block elements get theirs through SettingElementID, so the element can be
// found on the laid-out page.
func stampInlineID(vl *node.VList, item *HTMLItem) {
	if id := item.Attributes["id"]; id != "" {
		vl.Attributes["id"] = id
	}
}

// notePlaceholder records a data-vlist-id the HTML walk meets. Each id stands
// for one box, so a second placeholder with the same id is a caller's error.
func (cb *CSSBuilder) notePlaceholder(vlid string) {
	if cb.placeholderIDs == nil {
		cb.placeholderIDs = map[string]bool{}
	}
	if cb.placeholderIDs[vlid] {
		bag.Logger.Warn("data-vlist-id is used more than once, each id stands for one box", "id", vlid)
	}
	cb.placeholderIDs[vlid] = true
}

// warnInlinePlaceholders warns about data-vlist-id placeholders in the text of
// a paragraph: only one among blocks or in a table cell is set.
func warnInlinePlaceholders(item *HTMLItem) {
	if item.Typ != html.ElementNode {
		return
	}
	if vlid, ok := item.Attributes["data-vlist-id"]; ok {
		bag.Logger.Warn("data-vlist-id inside the text of a paragraph is not set, it has to be a block", "id", vlid)
	}
	for _, c := range item.Children {
		warnInlinePlaceholders(c)
	}
}

// noteSource records the node of the document a Text comes from: the element
// of a block, the first node of an anonymous run of text.
func (cb *CSSBuilder) noteSource(te *frontend.Text, n *html.Node) {
	if cb == nil || n == nil || cb.sourceNodes == nil {
		return
	}
	cb.sourceNodes[te] = n
}

// strutKey identifies a strut font as the frontend identifies a glyph's.
type strutKey struct {
	face    *pdf.Face
	size    bag.ScaledPoint
	metrics frontend.MetricsOverride
	slant   float64
}

// strutFont is the font the frontend sets the paragraph's glyphs in, for
// LineModelStyles.Font: its source for the weight and style under the
// paragraph's settings (font-synthesis-style), at the size, size-adjust and
// variations, with the source's metric overrides.
func (cb *CSSBuilder) strutFont(ih *FormattingStyles, settings frontend.TypesettingSettings) *font.Font {
	if ih.fontfamily == nil || ih.Fontsize <= 0 {
		return nil
	}
	fs, err := ih.fontfamily.GetFontSourceFor(ih.Fontweight, ih.fontstyle, settings)
	if err != nil || fs == nil {
		return nil
	}
	size := ih.Fontsize
	if fs.SizeAdjust != 0 {
		size = bag.ScaledPointFromFloat(size.ToPT() * (1 - fs.SizeAdjust))
	}
	var variations map[string]float64
	if len(fs.VariationSettings) > 0 || len(ih.variationSettings) > 0 {
		variations = maps.Clone(fs.VariationSettings)
		if variations == nil {
			variations = map[string]float64{}
		}
		maps.Copy(variations, ih.variationSettings)
	}
	face, err := cb.frontend.LoadFaceWithVariations(fs, variations)
	if err != nil {
		return nil
	}
	key := strutKey{face: face, size: size, metrics: frontend.MetricsOverride{Ascent: -1, Descent: -1, LineGap: -1}, slant: fs.Slant}
	if fs.Metrics != nil {
		key.metrics = *fs.Metrics
	}
	if fnt, ok := cb.strutFonts[key]; ok {
		return fnt
	}
	fnt := font.NewFont(face, size)
	fnt.Slant = fs.Slant
	if m := fs.Metrics; m != nil {
		em := size.ToPT()
		if m.Ascent >= 0 {
			fnt.Ascent = bag.ScaledPointFromFloat(em * m.Ascent)
			fnt.ContentAscent = fnt.Ascent
		}
		if m.Descent >= 0 {
			fnt.Descent = bag.ScaledPointFromFloat(em * m.Descent)
			fnt.ContentDescent = fnt.Descent
		}
		if m.LineGap >= 0 {
			fnt.LineGap = bag.ScaledPointFromFloat(em * m.LineGap)
		}
	}
	if cb.strutFonts == nil {
		cb.strutFonts = map[strutKey]*font.Font{}
	}
	cb.strutFonts[key] = fnt
	return fnt
}

// autoMargin records which of a block's side margins are auto.
type autoMargin struct {
	left, right bool
}

// autoMarginShift is how far a block of width wd moves right in a line of
// width avail when its side margins are auto (CSS 2.1 §10.3.3): both auto
// center it, margin-left auto alone moves it to the right edge. A block that
// fills the line, or is wider, does not move.
func (cb *CSSBuilder) autoMarginShift(te *frontend.Text, wd, avail bag.ScaledPoint) bag.ScaledPoint {
	am, ok := cb.autoMargins[te]
	if !ok || wd >= avail {
		return 0
	}
	switch {
	case am.left && am.right:
		return (avail - wd) / 2
	case am.left:
		return avail - wd
	}
	return 0
}

// applyBreaker sets the breaker the styles' -bag-line-breaker names, if one
// is registered under that name.
func (cb *CSSBuilder) applyBreaker(settings frontend.TypesettingSettings, ih *FormattingStyles) {
	if ih.breaker == "" {
		return
	}
	f := cb.breakers[ih.breaker]
	if f == nil {
		if !cb.warnedBreakers[ih.breaker] {
			if cb.warnedBreakers == nil {
				cb.warnedBreakers = map[string]bool{}
			}
			cb.warnedBreakers[ih.breaker] = true
			bag.Logger.Warn("-bag-line-breaker names no registered breaker, keeping Knuth-Plass", "name", ih.breaker)
		}
		return
	}
	if b := f(BreakerStyles{Name: ih.breaker, FontSize: ih.Fontsize, Language: ih.language}); b != nil {
		settings[frontend.SettingBreaker] = b
	}
}

// parseOpacity reads the value of the opacity property, a number or a
// percentage, clamped to 0..1 (CSS Color 4, section 15.1).
func parseOpacity(v string) (float64, bool) {
	v = strings.TrimSpace(v)
	scale := 1.0
	if strings.HasSuffix(v, "%") {
		v = strings.TrimSuffix(v, "%")
		scale = 100
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) {
		return 0, false
	}
	return min(max(f/scale, 0), 1), true
}
