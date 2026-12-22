package htmlbag

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/color"
	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/backend/font"
	"github.com/boxesandglue/boxesandglue/backend/node"
	"github.com/boxesandglue/boxesandglue/frontend"
	"github.com/boxesandglue/boxesandglue/frontend/pdfdraw"
	"golang.org/x/net/html"
)

// The form controls <input>, <select> and <textarea> are replaced elements:
// one box each, with the border and the background of the element on the page
// and a form field of the PDF (document.FormField) in it. With appearance:
// none there is no field, and the box shows the value of the control.

// isFormControl reports whether tag is a form control. <button> is not, it is
// an inline element with its text.
func isFormControl(tag string) bool {
	switch tag {
	case "input", "select", "textarea":
		return true
	}
	return false
}

// deleteBoxSettings removes the border, the padding and the background from s.
func deleteBoxSettings(s frontend.TypesettingSettings) {
	for _, k := range []frontend.SettingType{
		frontend.SettingBackgroundColor,
		frontend.SettingPaddingTop, frontend.SettingPaddingRight, frontend.SettingPaddingBottom, frontend.SettingPaddingLeft,
		frontend.SettingBorderTopWidth, frontend.SettingBorderRightWidth, frontend.SettingBorderBottomWidth, frontend.SettingBorderLeftWidth,
		frontend.SettingBorderTopStyle, frontend.SettingBorderRightStyle, frontend.SettingBorderBottomStyle, frontend.SettingBorderLeftStyle,
		frontend.SettingBorderTopColor, frontend.SettingBorderRightColor, frontend.SettingBorderBottomColor, frontend.SettingBorderLeftColor,
		frontend.SettingBorderTopLeftRadius, frontend.SettingBorderTopRightRadius, frontend.SettingBorderBottomLeftRadius, frontend.SettingBorderBottomRightRadius,
	} {
		delete(s, k)
	}
}

// viewerTextInset is the distance from the left edge of a text field at which
// viewers start the text.
const viewerTextInset = 2 * bag.Factor

// formControl is a form control while its box is made.
type formControl struct {
	cb    *CSSBuilder
	field document.Field
	state string // the value of a check box or radio button
	desc  string // the label of a radio button
	// lines are what the control shows: the text of a text field, the
	// selected option of a dropdown, the options of a list.
	lines     []string
	marked    []int    // the selected lines of a list
	labels    []string // the options of a dropdown, for its natural width
	rows      int
	cols      int
	live      bool // the PDF gets a form field
	text      *FormattingStyles
	font      *font.Font
	lineHt    bag.ScaledPoint
	box       HTMLValues
	margin    floatMargins
	dims      imageDims
	multiline bool
}

// formControlItem returns the box of the form control item, or nil if the
// control is not visible. sty is the resolved style of the element, parent that
// of the element around it.
func (cb *CSSBuilder) formControlItem(item *HTMLItem, sty, parent *FormattingStyles, rootsize bag.ScaledPoint) (*node.VList, error) {
	fc := &formControl{cb: cb, rows: 1, cols: 20}
	if !fc.read(item) {
		return nil, nil
	}
	fc.live = strings.TrimSpace(item.Styles.Get("appearance")) != "none"

	settings := make(frontend.TypesettingSettings)
	ApplySettings(settings, sty)
	fc.box = settingsToHTMLValues(settings)
	fc.lineHt, _ = settings[frontend.SettingLeading].(bag.ScaledPoint)
	if fc.lineHt <= 0 {
		fc.lineHt = sty.Fontsize * 6 / 5
	}
	lengths := sty.lengths()
	lengths.rem = rootsize
	fc.dims = replacedElementDims(item, lengths)

	// What the box shows is text of its own: it inherits the font, but not
	// what places the box in the line around it.
	text := sty.Clone()
	text.yoffset, text.relativeYOffset = 0, 0
	text.hyphens, text.langPattern = "none", nil
	text.lineSnap = false
	text.TextDecorations = nil
	text.whiteSpace = frontend.WhiteSpacePre
	if fc.field.Type == document.FieldText && fc.multiline {
		text.whiteSpace = frontend.WhiteSpacePreWrap
	}
	fc.text = text
	fc.font = cb.strutFont(text, nil)

	fc.field.FontSize = sty.Fontsize
	fc.field.Color = sty.color
	if fc.font != nil {
		fc.field.FontSize = fc.font.Size
		if !fc.needsStandardFont() {
			fc.field.Face = fc.font.Face
		}
	}
	fc.field.Alignment = fieldAlignment(sty)

	// A radio button is round, as in browsers, also if the style sheet gives
	// all controls other corners. build limits the radius to half the size.
	if fc.field.Type == document.FieldRadio {
		r := bag.ScaledPoint(1 << 40)
		fc.box.BorderTopLeftRadius, fc.box.BorderTopRightRadius = r, r
		fc.box.BorderBottomLeftRadius, fc.box.BorderBottomRightRadius = r, r
	}

	// The margins of a float or a block are those of the box around it.
	if sty.floatSide == "" && item.Styles.Get("display") != "block" {
		fc.margin = sty.floatMargins()
	}

	align := cb.newReplacedAlign(item, sty, parent)
	var vl *node.VList
	if fc.dims.needsContainerWidth() {
		empty := node.NewRule()
		empty.Hide = true
		vl = node.Vpack(empty)
		vl.Attributes = node.H{}
		setDeferredFormatter(vl, withTransform(withOpacity(align.formatter(fc.build), sty.transparency), sty.elementTransform()))
	} else {
		var err error
		if vl, err = fc.build(0); err != nil {
			return nil, err
		}
		align.apply(&vl.Height, &vl.Depth)
		if vl.Attributes == nil {
			vl.Attributes = node.H{}
		}
	}
	vl.Attributes["origin"] = item.Data
	vl.Attributes["attr"] = item.Attributes
	setOpacityAttribute(vl.Attributes, sty.transparency)
	if !fc.dims.needsContainerWidth() {
		setTransformAttribute(vl.Attributes, sty.elementTransform(), vl.Width, vl.Height+vl.Depth)
	}
	if sty.floatSide != "" {
		vl.Attributes[attrFloat] = sty.floatSide
		vl.Attributes[attrFloatMargins] = sty.floatMargins()
	}
	return vl, nil
}

// fieldAlignment returns the alignment of the text a viewer sets in a field
// with the style sty.
func fieldAlignment(sty *FormattingStyles) document.FieldAlignment {
	rtl := sty.direction == "rtl"
	switch sty.Halign {
	case frontend.HAlignCenter:
		return document.FieldAlignCenter
	case frontend.HAlignRight:
		return document.FieldAlignRight
	case frontend.HAlignLeft:
		return document.FieldAlignLeft
	case frontend.HAlignEnd:
		rtl = !rtl
	}
	if rtl {
		return document.FieldAlignRight
	}
	return document.FieldAlignLeft
}

// needsStandardFont reports whether the field gets Helvetica instead of the
// font of the element. pdf.js (Firefox) draws the options of a list wrong in
// an embedded font, see document.Field.Face.
func (fc *formControl) needsStandardFont() bool {
	if fc.field.Type != document.FieldList {
		return false
	}
	for _, l := range fc.lines {
		for _, r := range l {
			if r > 0xFF {
				return false
			}
		}
	}
	return true
}

// read reads the element into fc. It reports false for a control without a
// box, such as <input type="hidden">.
func (fc *formControl) read(item *HTMLItem) bool {
	attr := item.Attributes
	has := func(name string) bool { _, ok := attr[name]; return ok }
	f := &fc.field
	info := fc.cb.formInfoFor(item.Node)
	value := attr["value"]
	switch item.Data {
	case "input":
		switch typ := strings.ToLower(strings.TrimSpace(attr["type"])); typ {
		case "hidden", "submit", "reset", "button", "image":
			return false
		case "file", "color", "range":
			bag.Logger.Warn("input type is not supported, leaving it out", "type", typ)
			return false
		case "checkbox":
			f.Type, fc.state = document.FieldCheckbox, stateValue(attr)
			if has("checked") {
				f.Value = fc.state
			}
		case "radio":
			f.Type, fc.state = document.FieldRadio, stateValue(attr)
			f.Value = info.checkedRadio[attr["name"]]
			if attr["name"] == "" && has("checked") {
				f.Value = fc.state
			}
		case "password":
			// The value must not be in the PDF, so it does not show.
			f.Flags |= document.FieldPassword
			value = ""
			fallthrough
		default:
			f.Value = strings.NewReplacer("\n", "", "\r", "").Replace(value)
			fc.lines = []string{f.Value}
			if n := positiveInt(attr["size"]); n > 0 {
				fc.cols = n
			}
		}
	case "textarea":
		fc.multiline = true
		f.Flags |= document.FieldMultiline
		f.Value = nodeText(item.Node, nil)
		fc.lines = []string{f.Value}
		fc.rows = 2
		if n := positiveInt(attr["rows"]); n > 0 {
			fc.rows = n
		}
		if n := positiveInt(attr["cols"]); n > 0 {
			fc.cols = n
		}
	case "select":
		fc.readOptions(item, has("multiple"))
	}
	if f.Type == document.FieldText {
		f.MaxLen = positiveInt(attr["maxlength"])
	}
	if has("readonly") {
		f.Flags |= document.FieldReadOnly
	}
	if has("disabled") || inDisabledFieldset(item.Node) {
		f.Flags |= document.FieldReadOnly | document.FieldNoExport
	}
	if has("required") {
		f.Flags |= document.FieldRequired
	}
	if strings.EqualFold(attr["spellcheck"], "false") {
		f.Flags |= document.FieldNoSpellCheck
	}

	f.Name = fc.cb.fieldName(item, info, fc.state)
	label := info.label(item)
	if f.Type == document.FieldRadio {
		// The label belongs to one button, the tooltip to all of them.
		fc.desc = label
		f.Tooltip = firstNonEmpty(legendOf(item.Node), f.Name)
	} else {
		f.Tooltip = label
	}
	return true
}

// readOptions reads the options of a <select>.
func (fc *formControl) readOptions(item *HTMLItem, multiple bool) {
	f := &fc.field
	size := positiveInt(item.Attributes["size"])
	f.Type = document.FieldDropdown
	if multiple || size > 1 {
		f.Type = document.FieldList
		fc.multiline = true
		fc.rows = size
		if size == 0 {
			fc.rows = 4
		}
	}
	var selected []int
	firstEnabled := -1
	eachElement(item.Node, func(n *html.Node) {
		if n.Data != "option" {
			return
		}
		label := strings.Join(strings.Fields(nodeText(n, nil)), " ")
		o := document.FieldOption{Value: label, Label: label}
		if v, ok := nodeAttr(n, "value"); ok {
			o.Value = v
		}
		if l, _ := nodeAttr(n, "label"); l != "" {
			o.Label = l
		}
		if _, ok := nodeAttr(n, "selected"); ok {
			selected = append(selected, len(f.Options))
		}
		if _, ok := nodeAttr(n, "disabled"); !ok && firstEnabled < 0 {
			firstEnabled = len(f.Options)
		}
		f.Options = append(f.Options, o)
		fc.labels = append(fc.labels, o.Label)
	})
	if !multiple && len(selected) > 1 {
		selected = selected[len(selected)-1:]
	}
	if f.Type == document.FieldList {
		fc.lines, fc.marked = fc.labels, selected
		if multiple {
			f.Flags |= document.FieldMultiSelect
			for _, i := range selected {
				f.Values = append(f.Values, f.Options[i].Value)
			}
		} else if len(selected) > 0 {
			f.Value = f.Options[selected[0]].Value
		}
		return
	}
	// A dropdown always shows an option.
	if len(selected) == 0 && firstEnabled >= 0 {
		selected = []int{firstEnabled}
	}
	if len(selected) > 0 {
		f.Value = f.Options[selected[0]].Value
		fc.lines = []string{f.Options[selected[0]].Label}
	}
}

// stateValue returns the value of a check box or radio button. The PDF has the
// name Off for the state that is not checked.
func stateValue(attr map[string]string) string {
	switch v := attr["value"]; v {
	case "":
		return "on"
	case "Off":
		return "off"
	default:
		return v
	}
}

// button reports whether the control is a check box or a radio button.
func (fc *formControl) button() bool {
	return fc.field.Type == document.FieldCheckbox || fc.field.Type == document.FieldRadio
}

// build makes the box of the control. Its height is what is above the baseline
// of the line. A percentage refers to containerWidth.
func (fc *formControl) build(containerWidth bag.ScaledPoint) (*node.VList, error) {
	hv := fc.box
	frameWd := hv.PaddingLeft + hv.PaddingRight + hv.BorderLeftWidth + hv.BorderRightWidth
	frameHt := hv.PaddingTop + hv.PaddingBottom + hv.BorderTopWidth + hv.BorderBottomWidth

	// As everywhere, width and height include the padding and the border.
	natural, err := fc.naturalWidth()
	if err != nil {
		return nil, err
	}
	wd := fc.dims.resolveWidth(containerWidth, natural+frameWd, 0)
	// A table cell asks for the narrowest box, see newInlineSVGFormatter.
	if fc.dims.needsContainerWidth() && containerWidth <= bag.MustSP("5pt") {
		wd = 0
	}
	ht := fc.dims.ht
	if ht == 0 {
		ht = bag.ScaledPoint(fc.rows)*fc.lineHt + frameHt
		if fc.button() {
			ht = wd
		}
	}
	contentWd, contentHt := bag.Max(0, wd-frameWd), bag.Max(0, ht-frameHt)
	radius := bag.Min(wd, ht) / 2
	for _, r := range []*bag.ScaledPoint{&hv.BorderTopLeftRadius, &hv.BorderTopRightRadius, &hv.BorderBottomLeftRadius, &hv.BorderBottomRightRadius} {
		*r = bag.Min(*r, radius)
	}

	// The field reaches into the padding, so that the text a viewer sets
	// starts where the content does, and a line height smaller than the font
	// does not cut the text off. Above and below by the same amount, as
	// viewers center the text.
	var left, right, over bag.ScaledPoint
	if !fc.button() {
		over = bag.Min(viewerTextInset, bag.Min(hv.PaddingTop, hv.PaddingBottom))
		hv.PaddingTop -= over
		hv.PaddingBottom -= over
		left, right = bag.Min(viewerTextInset, hv.PaddingLeft), bag.Min(viewerTextInset, hv.PaddingRight)
		hv.PaddingLeft -= left
		hv.PaddingRight -= right
	}

	var content node.Node
	baseline := contentHt
	switch {
	case fc.button():
		if fc.live || fc.field.Value == fc.state {
			content = fc.mark(contentWd, contentHt)
		}
	case fc.multiline:
		content, err = fc.textLines(contentWd, contentHt, left)
	default:
		baseline = fc.baselineIn(contentHt)
		if len(fc.lines) > 0 {
			content, err = fc.textLine(fc.lines[0], contentWd, baseline, left)
		}
	}
	if err != nil {
		return nil, err
	}
	if content == nil {
		empty := node.NewRule()
		empty.Hide = true
		content = empty
	}
	if over != 0 {
		content = node.InsertBefore(content, content, kernOf(over))
	}
	field := node.Vpack(content)
	fieldHt := contentHt + 2*over
	field.Width, field.Height, field.Depth = left+contentWd+right, fieldHt, 0
	if fc.live {
		f := fc.field
		field.Attributes = node.H{document.FormField: &document.Widget{Field: &f, State: fc.state, Description: fc.desc}}
	}

	// HTMLBorder paints the background inside of the box it gets. That must
	// not be the field, or the background would go when the field is edited.
	inner := node.Vpack(field)
	inner.Width, inner.Height, inner.Depth = field.Width, fieldHt, 0
	vl := fc.cb.HTMLBorder(inner, hv)
	above := hv.BorderTopWidth + hv.PaddingTop + over + baseline
	if baseline == contentHt {
		above = ht
	}
	vl = fc.addMargins(vl, wd, ht)
	vl.Height = above + fc.margin.top
	vl.Depth = ht + fc.margin.top + fc.margin.bottom - vl.Height
	return vl, nil
}

// addMargins puts the margins around the box vl of the size wd × ht.
func (fc *formControl) addMargins(vl *node.VList, wd, ht bag.ScaledPoint) *node.VList {
	m := fc.margin
	if m.left == 0 && m.right == 0 && m.top == 0 && m.bottom == 0 {
		return vl
	}
	// Hpack and Vpack would take the part below the baseline apart.
	vl.Height, vl.Depth = ht, 0
	var line node.Node = vl
	if m.left != 0 {
		line = node.InsertBefore(line, vl, kernOf(m.left))
	}
	if m.right != 0 {
		line = node.InsertAfter(line, vl, kernOf(m.right))
	}
	hl := node.Hpack(line)
	var head node.Node = hl
	if m.top != 0 {
		head = node.InsertBefore(head, hl, kernOf(m.top))
	}
	outer := node.Vpack(head)
	outer.Width = m.left + wd + m.right
	return outer
}

func kernOf(wd bag.ScaledPoint) *node.Kern {
	k := node.NewKern()
	k.Kern = wd
	return k
}

// naturalWidth is the width of the content of a control without a width.
func (fc *formControl) naturalWidth() (bag.ScaledPoint, error) {
	switch fc.field.Type {
	case document.FieldDropdown, document.FieldList:
		var wd bag.ScaledPoint
		for _, l := range fc.labels {
			_, info, err := fc.format(l, bag.MaxSP, frontend.HAlignLeft)
			if err != nil {
				return 0, err
			}
			if info != nil && len(info.Widths) > 0 {
				wd = bag.Max(wd, slices.Max(info.Widths))
			}
		}
		// Room for the arrow or the scroll bar of the viewer.
		return wd + fc.text.Fontsize*3/2, nil
	case document.FieldCheckbox, document.FieldRadio:
		return fc.text.Fontsize * 4 / 5, nil
	default:
		// 0.6 em has room for a digit in most fonts.
		return bag.ScaledPoint(fc.cols) * fc.text.Fontsize * 3 / 5, nil
	}
}

// format sets s as a paragraph of the width wd.
func (fc *formControl) format(s string, wd bag.ScaledPoint, align frontend.HorizontalAlignment) (*node.VList, *frontend.ParagraphInfo, error) {
	if s == "" {
		return nil, nil, nil
	}
	te := frontend.NewText()
	fc.cb.applySettings(te.Settings, fc.text)
	dropElementSentinels(te.Settings)
	te.Settings[frontend.SettingHAlign] = align
	te.Items = append(te.Items, s)
	vl, info, err := fc.cb.frontend.FormatParagraph(te, wd)
	if err != nil {
		return nil, nil, fmt.Errorf("form field %q: %w", fc.field.Name, err)
	}
	return vl, info, nil
}

// baselineIn returns the distance from the top of a line of the height ht to
// its baseline, with the content area of the font in the middle. Viewers place
// the text of a field that way.
func (fc *formControl) baselineIn(ht bag.ScaledPoint) bag.ScaledPoint {
	ascent, descent := fc.text.Fontsize*4/5, fc.text.Fontsize/5
	if fc.font != nil {
		ascent, descent = fc.font.ContentAscent, fc.font.ContentDescent
	}
	return (ht-ascent-descent)/2 + ascent
}

// textLine sets s in one line whose baseline is at baseline from the top, with
// the distance left in front of it.
func (fc *formControl) textLine(s string, wd, baseline, left bag.ScaledPoint) (node.Node, error) {
	align := []frontend.HorizontalAlignment{frontend.HAlignLeft, frontend.HAlignCenter, frontend.HAlignRight}[fc.field.Alignment]
	vl, _, err := fc.format(s, wd, align)
	if err != nil || vl == nil {
		return nil, err
	}
	above := kernOf(baseline - vl.Height)
	k := kernOf(left)
	return node.InsertAfter(above, above, node.Hpack(node.InsertAfter(k, k, vl))), nil
}

// textLines sets the text of a <textarea> or the options of a list.
func (fc *formControl) textLines(wd, ht, left bag.ScaledPoint) (node.Node, error) {
	if fc.field.Type == document.FieldText {
		align := []frontend.HorizontalAlignment{frontend.HAlignLeft, frontend.HAlignCenter, frontend.HAlignRight}[fc.field.Alignment]
		vl, _, err := fc.format(fc.lines[0], wd, align)
		if err != nil || vl == nil {
			return nil, err
		}
		k := kernOf(left)
		return node.Hpack(node.InsertAfter(k, k, vl)), nil
	}
	var head, tail node.Node
	for i, l := range fc.lines {
		// The viewer shows the rest when the reader scrolls.
		if bag.ScaledPoint(i+1)*fc.lineHt > ht+fc.lineHt/10 {
			break
		}
		line, err := fc.textLine(l, wd, fc.baselineIn(fc.lineHt), left)
		if err != nil {
			return nil, err
		}
		if slices.Contains(fc.marked, i) {
			r := node.NewRule()
			r.Hide = true
			r.Pre = pdfdraw.NewStandalone().Save().ColorNonstroking(color.Color{Space: color.ColorGray, G: 0.85}).
				Rect(0, 0, left+wd, -fc.lineHt).Fill().Restore().String()
			if line == nil {
				line = r
			} else {
				line = node.InsertBefore(line, line, r)
			}
		}
		if line == nil {
			line = kernOf(0)
		}
		row := node.Vpack(line)
		row.Height, row.Depth = fc.lineHt, 0
		head = node.InsertAfter(head, tail, row)
		tail = row
	}
	return head, nil
}

// mark draws the check mark or the dot of a button into a box of wd × ht.
func (fc *formControl) mark(wd, ht bag.ScaledPoint) node.Node {
	col := color.Color{Space: color.ColorGray}
	if c := fc.text.color; c != nil {
		col = *c
	}
	size := bag.Min(wd, ht)
	at := func(x, y float64) (bag.ScaledPoint, bag.ScaledPoint) {
		return (wd-size)/2 + bag.MultiplyFloat(size, x), -(ht-size)/2 - bag.MultiplyFloat(size, y)
	}
	draw := pdfdraw.NewStandalone().Save()
	if fc.field.Type == document.FieldRadio {
		x, y := at(0.5, 0.5)
		r := bag.MultiplyFloat(size, 0.28)
		draw.ColorNonstroking(col).Circle(x, y, r, r).Fill()
	} else {
		draw.ColorStroking(col).LineWidth(bag.MultiplyFloat(size, 0.14))
		draw.Moveto(at(0.18, 0.52)).Lineto(at(0.42, 0.76)).Lineto(at(0.84, 0.24)).Stroke()
	}
	r := node.NewRule()
	r.Hide = true
	r.Pre = draw.Restore().String()
	return r
}

// formInfo is what the controls of a document need to know about each other.
type formInfo struct {
	labels       map[string]string // id of a control -> text of its <label for>
	checkedRadio map[string]string // name of a group -> value of the checked button
	// checkboxes are the values of the check boxes with the same name.
	checkboxes map[string]map[string]bool
}

// formInfoFor returns the formInfo of the document n is in.
func (cb *CSSBuilder) formInfoFor(n *html.Node) *formInfo {
	root := n
	for root != nil && root.Parent != nil {
		root = root.Parent
	}
	if info, ok := cb.formInfos[root]; ok {
		return info
	}
	info := &formInfo{labels: map[string]string{}, checkedRadio: map[string]string{}, checkboxes: map[string]map[string]bool{}}
	eachElement(root, func(n *html.Node) {
		attr := func(name string) string { v, _ := nodeAttr(n, name); return v }
		switch n.Data {
		case "label":
			if id := attr("for"); id != "" && info.labels[id] == "" {
				info.labels[id] = labelText(n)
			}
		case "input":
			state := stateValue(map[string]string{"value": attr("value")})
			switch strings.ToLower(strings.TrimSpace(attr("type"))) {
			case "radio":
				// The last one wins, as in a browser.
				if _, ok := nodeAttr(n, "checked"); ok {
					info.checkedRadio[attr("name")] = state
				}
			case "checkbox":
				values := info.checkboxes[attr("name")]
				if values == nil {
					values = map[string]bool{}
					info.checkboxes[attr("name")] = values
				}
				values[state] = true
			}
		}
	})
	if cb.formInfos == nil {
		cb.formInfos = map[*html.Node]*formInfo{}
	}
	cb.formInfos[root] = info
	return info
}

// label returns the text that describes the control: its aria-label, its
// <label>, its title or its placeholder.
func (info *formInfo) label(item *HTMLItem) string {
	around := ""
	for n := item.Node; n != nil; n = n.Parent {
		if n.Type == html.ElementNode && n.Data == "label" {
			around = labelText(n)
			break
		}
	}
	return firstNonEmpty(
		strings.TrimSpace(item.Attributes["aria-label"]),
		info.labels[item.Attributes["id"]],
		around,
		strings.TrimSpace(item.Attributes["title"]),
		strings.TrimSpace(item.Attributes["placeholder"]),
	)
}

// fieldName returns the name of the PDF field for the control item: its name or
// its id. Periods in it make groups in the PDF. Check boxes that share a name
// but not the value are fields of their own, so they get their value, state, as
// the last part of the name.
func (cb *CSSBuilder) fieldName(item *HTMLItem, info *formInfo, state string) string {
	name := item.Attributes["name"]
	checkbox := item.Data == "input" && strings.EqualFold(strings.TrimSpace(item.Attributes["type"]), "checkbox")
	if checkbox && name != "" && len(info.checkboxes[name]) > 1 {
		name += "." + strings.ReplaceAll(state, ".", "_")
	}
	parts := strings.Split(firstNonEmpty(name, item.Attributes["id"]), ".")
	parts = slices.DeleteFunc(parts, func(s string) bool { return s == "" })
	if len(parts) > 0 {
		return strings.Join(parts, ".")
	}
	if n, ok := cb.unnamedFields[item.Node]; ok {
		return n
	}
	if cb.unnamedFields == nil {
		cb.unnamedFields = map[*html.Node]string{}
	}
	n := "unnamed-" + strconv.Itoa(len(cb.unnamedFields)+1)
	cb.unnamedFields[item.Node] = n
	return n
}

// legendOf returns the text of the <legend> of the <fieldset> around n.
func legendOf(n *html.Node) string {
	for ; n != nil; n = n.Parent {
		if n.Type != html.ElementNode || n.Data != "fieldset" {
			continue
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && c.Data == "legend" {
				return labelText(c)
			}
		}
	}
	return ""
}

// inDisabledFieldset reports whether a <fieldset> around n is disabled.
func inDisabledFieldset(n *html.Node) bool {
	for ; n != nil; n = n.Parent {
		if n.Type == html.ElementNode && n.Data == "fieldset" {
			if _, ok := nodeAttr(n, "disabled"); ok {
				return true
			}
		}
	}
	return false
}

// labelText returns the text of a <label> or <legend> on one line, without the
// text of the controls in it and without a colon at its end.
func labelText(n *html.Node) string {
	s := strings.Join(strings.Fields(nodeText(n, func(c *html.Node) bool {
		return isFormControl(c.Data) || c.Data == "script" || c.Data == "style"
	})), " ")
	return strings.TrimSpace(strings.TrimSuffix(s, ":"))
}

// nodeText returns the text in n without the elements skip returns true for.
func nodeText(n *html.Node, skip func(*html.Node) bool) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			switch {
			case c.Type == html.TextNode:
				b.WriteString(c.Data)
			case c.Type == html.ElementNode && (skip == nil || !skip(c)):
				walk(c)
			}
		}
	}
	walk(n)
	return b.String()
}

// eachElement calls f for n and the elements in it in document order.
func eachElement(n *html.Node, f func(*html.Node)) {
	if n == nil {
		return
	}
	if n.Type == html.ElementNode {
		f(n)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		eachElement(c, f)
	}
}

func nodeAttr(n *html.Node, name string) (string, bool) {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == name {
			return a.Val, true
		}
	}
	return "", false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// positiveInt returns the number in s, or 0 if there is none.
func positiveInt(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return 0
	}
	return n
}
