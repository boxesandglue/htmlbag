package htmlbag

import (
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/net/html"

	"github.com/PuerkitoBio/goquery"
	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/htmlbag/internal/cascadia"
	scanner "github.com/speedata/css"
)

var (
	level int
	out   io.Writer

	dimen              = regexp.MustCompile(`^^[+\-]?(?:(?:0+|[1-9]\d*)(?:\.\d*)?|\.\d+)(px|mm|cm|in|pt|pc|ch|em|ex|lh|rem|0)$`)
	zeroDimen          = regexp.MustCompile(`^0+(px|mm|cm|in|pt|pc|ch|em|ex|lh|rem)?`)
	style              = regexp.MustCompile(`^none|hidden|dotted|dashed|solid|double|groove|ridge|inset|outset$`)
	toprightbottomleft = [...]string{"top", "right", "bottom", "left"}
)

func normalizespace(input string) string {
	return strings.Join(strings.Fields(input), " ")
}

// cssQuoteString wraps s in double quotes using CSS string-literal
// escaping rules (only `"` and `\` need escaping; UTF-8 byte sequences
// pass through verbatim). Critically *not* Go's %q, which escapes
// non-ASCII codepoints as ` ` — a Go-string literal that CSS
// parsers misread (CSS escapes are `\2009 `, no `u` prefix).
func cssQuoteString(s string) string {
	var sb strings.Builder
	sb.Grow(len(s) + 2)
	sb.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '"' || c == '\\' {
			sb.WriteByte('\\')
		}
		sb.WriteByte(c)
	}
	sb.WriteByte('"')
	return sb.String()
}

func stringValue(toks tokenstream) string {
	s, _ := formatValue(toks)
	return s
}

// formatValue is stringValue that also returns the tokens it had to leave out.
func formatValue(toks tokenstream) (string, tokenstream) {
	ret := []string{}
	var dropped tokenstream
	negative := false
	prevNegative := false
	for _, tok := range toks {
		prevNegative = negative
		negative = false
		switch tok.Type {
		case scanner.Ident:
			ret = append(ret, tok.Value)
		case scanner.String:
			ret = append(ret, cssQuoteString(tok.Value))
		case scanner.Number, scanner.Dimension:
			if prevNegative {
				ret = append(ret, "-"+tok.Value)
			} else {
				ret = append(ret, tok.Value)
			}
		case scanner.Percentage:
			ret = append(ret, tok.Value+"%")
		case scanner.Hash:
			ret = append(ret, "#"+tok.Value)
		case scanner.Function:
			ret = append(ret, tok.Value+"(")
		case scanner.S:
			// ret = append(ret, " ")
		case scanner.Delim:
			switch tok.Value {
			case ";":
				// ignore
			case ",", ")", "/":
				ret = append(ret, tok.Value)
			case "-":
				negative = true
			default:
				dropped = append(dropped, tok)
			}
		case scanner.URI:
			ret = append(ret, "url("+tok.Value+")")
		case scanner.Local:
			ret = append(ret, "local("+tok.Value+")")
		case scanner.Format:
			ret = append(ret, "format("+tok.Value+")")
		case scanner.Tech:
			ret = append(ret, "tech("+tok.Value+")")
		case scanner.UnicodeRange:
			ret = append(ret, tok.Value)
		default:
			dropped = append(dropped, tok)
		}
	}
	return strings.Join(ret, " "), dropped
}

// displayValues are the values of display the layout acts on. The table parts
// and list items of the default stylesheet follow from the HTML tags instead.
var displayValues = map[string]bool{
	"block": true, "inline": true, "inline-block": true, "flow-root": true, "none": true,
	"inherit": true, "initial": true, "unset": true, "revert": true,
}

// elementProperties are the properties that have an effect on an element.
// TestPropertySpecCoverage keeps Properties in step with the code.
var elementProperties = func() map[string]bool {
	known := map[string]bool{}
	for _, group := range elementGroups {
		for _, spec := range PropertiesInGroup(group) {
			for _, name := range spec.Names() {
				known[name] = true
			}
		}
	}
	return known
}()

// warnInvalidValues reports what a stylesheet asks for and does not get. It
// runs once for each stylesheet: ApplyCSS and the style resolution run for
// every text and element and would repeat a warning thousands of times. Style
// attributes come one by one, warnOnce keeps them from doing the same.
// inAtRule leaves out the check of the property names, an at-rule has
// descriptors of its own.
func (c *CSS) warnInvalidValues(block sBlock, inAtRule bool) {
	for _, r := range block.rules {
		property := stringValue(r.key)
		c.warnInvalidValue(property, r.value)
		if !inAtRule {
			c.warnUnknownProperty(property)
		}
	}
	for _, b := range block.blocks {
		c.warnInvalidValues(*b, inAtRule)
	}
	for _, b := range block.childAtRules {
		c.warnInvalidValues(*b, true)
	}
}

// warnOnce reports whether key is new to this CSS object.
func (c *CSS) warnOnce(key string) bool {
	if c.warned[key] {
		return false
	}
	if c.warned == nil {
		c.warned = map[string]bool{}
	}
	c.warned[key] = true
	return true
}

// warnUnknownProperty reports a property without an effect. The vendor
// prefixes stay quiet, they are meant for browsers only.
func (c *CSS) warnUnknownProperty(property string) {
	if elementProperties[property] {
		return
	}
	for _, prefix := range []string{"--", "-webkit-", "-moz-", "-ms-", "-o-"} {
		if strings.HasPrefix(property, prefix) {
			return
		}
	}
	if c.warnOnce("property " + property) {
		bag.Logger.Warn("CSS property is not supported, ignoring it", "property", property)
	}
}

func (c *CSS) warnInvalidValue(property string, value tokenstream) {
	if strings.HasPrefix(property, "--") {
		// A custom property holds any tokens, they mean something only
		// where var() puts them.
		return
	}
	text, dropped := formatValue(value)
	for _, tok := range dropped {
		if c.warnOnce(fmt.Sprintf("token %s %s %d", property, tok.Value, tok.Line)) {
			bag.Logger.Warn("CSS value has an unexpected token, dropping it", "property", property, "token", tok.Value, "line", tok.Line)
		}
	}
	if containsVar(value) || cssWideKeyword(trimSpace(value)) != "" {
		return
	}
	valid := true
	switch property {
	case "display":
		valid = displayValues[text]
	case "font-variant-numeric":
		_, valid = parseFontVariantNumeric(text)
	case "text-align-last":
		_, valid = lastAlignments[strings.ToLower(text)]
	case "line-snap":
		_, valid = lineSnapValues[strings.ToLower(text)]
	case "hyphenate-character":
		_, valid = parseHyphenCharacter(text)
	case "hyphenate-limit-chars":
		_, valid = parseHyphenLimits(text)
	case "border", "border-top", "border-right", "border-bottom", "border-left", "border-style",
		"border-top-style", "border-right-style", "border-bottom-style", "border-left-style":
		for _, word := range strings.Fields(strings.ToLower(text)) {
			if solidBorderStyles[word] && c.warnOnce("border style "+word) {
				bag.Logger.Warn("border style "+word+" is not supported, drawing it solid", "value", text)
			}
		}
	case "text-transform":
		var unsupported []string
		_, unsupported, valid = parseTextTransform(text)
		for _, word := range unsupported {
			if c.warnOnce("text-transform " + word) {
				bag.Logger.Warn("text-transform: "+word+" is not supported, ignoring it", "value", text)
			}
		}
	}
	if !valid && c.warnOnce(property+" "+text) {
		bag.Logger.Warn(property+" value is not supported, ignoring it", "value", text)
	}
}

// resolveStyleAttribute recurses through the HTML tree and folds every inline
// style="..." attribute into the cascade. It runs after the stylesheet rules,
// so an inline declaration wins over any selector regardless of specificity.
func (c *CSS) resolveStyleAttribute(i int, sel *goquery.Selection) {
	if a, ok := sel.Attr("style"); ok {
		decls := declarationsFromText(a)
		for _, d := range decls {
			c.warnInvalidValue(d.property, d.value)
			c.warnUnknownProperty(d.property)
		}
		for _, node := range sel.Nodes {
			for _, d := range decls {
				c.setDeclaration(node, d.property, d.value)
			}
		}
	}
	sel.Children().Each(c.resolveStyleAttribute)
}

func isDimension(str string) (bool, string) {
	switch str {
	case "thick":
		return true, "2pt"
	case "medium":
		return true, "1pt"
	case "thin":
		return true, "0.5pt"
	}
	return dimen.MatchString(str), str
}
func isBorderStyle(str string) (bool, string) {
	return style.MatchString(str), str
}

// validateSelectors parses every selector of the block's rule blocks and
// returns an error naming the first selector that cascadia cannot parse.
// This reports broken selectors where the stylesheet is read, long before
// ApplyCSS runs on some unrelated content.
func validateSelectors(block sBlock) error {
	for _, b := range block.blocks {
		selector := selectorString(b.componentValues)
		if selector == "" {
			continue
		}
		if _, err := cascadia.ParseGroupWithPseudoElements(selector); err != nil {
			return fmt.Errorf("cannot parse CSS selector %q: %w", selector, err)
		}
	}
	return nil
}

// ApplyCSS resolves the CSS rules against the DOM and records the cascade
// result for every matched element on the CSS object, where ComputedStyles
// reads it back. Pseudo-element declarations keep a "name::" prefix on the
// property, e.g. "before::content". The DOM itself is left untouched; the
// values never leave their parsed token form.
//
// One CSS object holds the result of one ApplyCSS run: the next call replaces
// it. Read the styles of a document (or walk it) before applying CSS to
// another one.
func (c *CSS) ApplyCSS(doc *goquery.Document) (*goquery.Document, error) {
	type selRule struct {
		selector cascadia.Sel
		rule     []qrule
	}

	rules := map[int][]selRule{}

	for _, stylesheet := range c.stylesheet {
		for _, block := range stylesheet.blocks {
			selector := selectorString(block.componentValues)
			if selector == "" {
				continue
			}
			selectors, err := cascadia.ParseGroupWithPseudoElements(selector)
			if err != nil {
				return nil, fmt.Errorf("cannot parse CSS selector %q: %w", selector, err)
			}
			for _, sel := range selectors {
				selSpecificity := sel.Specificity()
				s := selSpecificity[0]*100 + selSpecificity[1]*10 + selSpecificity[2]
				rules[s] = append(rules[s], selRule{selector: sel, rule: block.rules})
			}
		}
	}
	// sort map keys
	keys := make([]int, 0, len(rules))
	for k := range rules {
		keys = append(keys, k)
	}
	// now sorted by specificity
	sort.Ints(keys)
	c.computed = make(map[*html.Node][]declaration)
	root := doc.Get(0)
	for _, k := range keys {
		for _, r := range rules[k] {
			for _, singlerule := range r.rule {
				for _, node := range cascadia.QueryAll(root, r.selector) {
					var prefix string
					if pe := r.selector.PseudoElement(); pe != "" {
						prefix = pe + "::"
					}
					c.setDeclaration(node, prefix+stringValue(singlerule.key), singlerule.value)
				}
			}
		}
	}

	doc.Each(c.resolveStyleAttribute)
	c.resolveCustomProperties(root, nil)
	return doc, nil
}

// setDeclaration records one cascaded declaration for a node. A property that
// is already present is dropped and re-appended, so the last writer both wins
// and ends up last in the order that shorthand expansion walks.
func (c *CSS) setDeclaration(n *html.Node, property string, value tokenstream) {
	decls := c.computed[n]
	for i, d := range decls {
		if d.property == property {
			decls = append(decls[:i], decls[i+1:]...)
			break
		}
	}
	c.computed[n] = append(decls, declaration{property: property, value: value})
}

// ComputedStyles returns the computed CSS declarations of a node, with every
// shorthand expanded into its longhands. Valid until the next ApplyCSS call;
// an element no rule matched yields an empty map.
func (c *CSS) ComputedStyles(n *html.Node) StyleMap {
	return resolveDeclarations(c.computed[n])
}

// PapersizeWidthHeight converts the spec to the width and height. The parameter
// can be a known paper size (such as A4 or letter) or a one or two parameter
// string such as 20cm 20cm. The return values are in one of the units 'mm' or
// 'in'.  'mm' if the  parameter spec is one of a5, a4, a3, b5, b4, jis-b5 or
// jis-b4 and 'in' if the parameter spec is one of letter, legal or ledger.
func PapersizeWidthHeight(spec string) (string, string) {
	spec = strings.ToLower(spec)
	// A4 unless the spec names a size: it may be empty, or only an orientation.
	width, height := "210mm", "297mm"
	portrait := true
	for i, e := range strings.Fields(spec) {
		switch e {
		case "portrait":
			// good, nothing to do
		case "landscape":
			portrait = false
		case "a0":
			width = "841mm"
			height = "1189mm"
		case "a1":
			width = "594mm"
			height = "841mm"
		case "a2":
			width = "420mm"
			height = "594mm"
		case "a3":
			width = "297mm"
			height = "420mm"
		case "a4":
			width = "210mm"
			height = "297mm"
		case "a5":
			width = "148mm"
			height = "210mm"
		case "a6":
			width = "105mm"
			height = "148mm"
		case "a7":
			width = "74mm"
			height = "105mm"
		case "a8":
			width = "52mm"
			height = "74mm"
		case "b0":
			width = "1000mm"
			height = "1414mm"
		case "b1":
			width = "707mm"
			height = "1000mm"
		case "b2":
			width = "500mm"
			height = "707mm"
		case "b3":
			width = "353mm"
			height = "500mm"
		case "b4":
			width = "250mm"
			height = "353mm"
		case "b5":
			width = "176mm"
			height = "250mm"
		case "b6":
			width = "125mm"
			height = "176mm"
		case "b7":
			width = "88mm"
			height = "125mm"
		case "b8":
			width = "62mm"
			height = "88mm"
		case "jis-b5":
			width = "182mm"
			height = "257mm"
		case "jis-b4":
			width = "257mm"
			height = "364mm"
		case "letter":
			width = "8.5in"
			height = "11in"
		case "legal":
			width = "8.5in"
			height = "14in"
		case "ledger":
			width = "11in"
			height = "17in"
		default:
			if i == 0 {
				width = e
				height = e
			} else {
				height = e
			}
		}
	}

	if portrait {
		return width, height
	}
	return height, width
}
