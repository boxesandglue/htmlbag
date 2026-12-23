package htmlbag

import (
	"maps"
	"strconv"
	"strings"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/color"
	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/backend/node"
	"github.com/boxesandglue/boxesandglue/frontend"
)

// parseColumnWidth parses a column width specification and returns a Glue node.
// Supports:
//   - fixed widths: "3cm", "50mm", "2in", "100pt"
//   - flexible widths: "*" (1 share), "2*" (2 shares), "3*" (3 shares)
func parseColumnWidth(width string, tableWidth bag.ScaledPoint) *node.Glue {
	g := node.NewGlue()
	width = strings.TrimSpace(width)

	if width == "" {
		// No width specified - auto
		g.Stretch = bag.Factor
		g.StretchOrder = 1
		return g
	}

	if strings.HasSuffix(width, "*") {
		// Flexible width: "*", "2*", "3*", etc.
		multiplier := 1.0
		prefix := strings.TrimSuffix(width, "*")
		if prefix != "" {
			if m, err := strconv.ParseFloat(prefix, 64); err == nil {
				multiplier = m
			}
		}
		g.Stretch = bag.ScaledPoint(multiplier * float64(bag.Factor))
		g.StretchOrder = 1
		return g
	}

	// Percentage of the table width
	if p, ok := strings.CutSuffix(width, "%"); ok {
		if f, err := strconv.ParseFloat(p, 64); err == nil {
			g.Width = bag.MultiplyFloat(tableWidth, f/100)
			return g
		}
	} else if sp, err := bag.SP(width); err == nil {
		// Fixed width
		g.Width = sp
		return g
	}

	// Unparsable width: fall back to auto. A rigid zero-width glue would
	// collapse the column entirely.
	g.Stretch = bag.Factor
	g.StretchOrder = 1
	return g
}

func (cb *CSSBuilder) buildTable(te *frontend.Text, wd bag.ScaledPoint) (*node.VList, error) {
	// Capture-and-strip the settingLangTag sentinel (lang= switch on the
	// <table> element) before any cell formatting; frontend's strict
	// settings switch rejects unknown types. Restored on exit so a
	// width-change rebuild sees the same input again.
	langTag, hasLangTag := te.Settings[settingLangTag].(string)
	if hasLangTag {
		delete(te.Settings, settingLangTag)
		defer func() { te.Settings[settingLangTag] = langTag }()
	}
	tbl := &frontend.Table{}
	tbl.MaxWidth = wd
	applyTableBorderModel(tbl, te.Settings)
	if sWd, ok := te.Settings[frontend.SettingWidth]; ok {
		if wdStr, ok := sWd.(string); ok {
			if strings.HasSuffix(wdStr, "%") {
				tbl.MaxWidth = ParseRelativeSize(wdStr, wd, wd)
				tbl.Stretch = true
			} else if w, err := bag.SP(wdStr); err == nil {
				// Fixed length: the table gets exactly this width
				tbl.MaxWidth = w
				tbl.Stretch = true
			}
		}
	}

	// A cell's content that goes to BuildTable as a Text is formatted by
	// frontend, whose strict settings switch rejects htmlbag's own sentinels.
	// They are stripped where that content is collected and put back here,
	// once the table is built: a width-change rebuild has to see the
	// same input again.
	savedRestores := cb.tableRestores
	cb.tableRestores = nil
	defer func() {
		for _, restore := range cb.tableRestores {
			restore()
		}
		cb.tableRestores = savedRestores
	}()

	// Push a fresh insert-collection scope; restore on exit so nested
	// tables don't leak their inserts into the enclosing table.
	savedInserts := cb.tableInserts
	savedWidth := cb.tableInsertWidth
	savedRowAnchors := cb.tableRowAnchors
	cb.tableInserts = nil
	cb.tableInsertWidth = tbl.MaxWidth
	cb.tableRowAnchors = nil
	defer func() {
		cb.tableInserts = savedInserts
		cb.tableInsertWidth = savedWidth
		cb.tableRowAnchors = savedRowAnchors
	}()

	// Process colgroup for column specifications
	for _, itm := range te.Items {
		switch t := itm.(type) {
		case *frontend.Text:
			elt, ok := t.Settings[frontend.SettingDebug].(string)
			if !ok {
				continue
			}
			if elt == "colgroup" {
				cb.buildColgroup(t, tbl)
			}
		}
	}

	// First pass: process thead (header rows come first)
	for _, itm := range te.Items {
		switch t := itm.(type) {
		case *frontend.Text:
			elt, ok := t.Settings[frontend.SettingDebug].(string)
			if !ok {
				continue
			}
			if elt == "thead" {
				rowsBefore := len(tbl.Rows)
				cb.buildTBody(t, tbl)
				tbl.HeaderRows = len(tbl.Rows) - rowsBefore
			}
		}
	}
	// Second pass: process tbody (body rows come after header)
	for _, itm := range te.Items {
		switch t := itm.(type) {
		case *frontend.Text:
			elt, ok := t.Settings[frontend.SettingDebug].(string)
			if !ok {
				continue
			}
			if elt == "tbody" {
				cb.buildTBody(t, tbl)
			}
		}
	}
	// Third pass: process tfoot. HTML5 allows <tfoot> in any source
	// order within <table>, but it always renders at the bottom of
	// the table (after all body rows). Appending to tbl.Rows last
	// matches that visual order; tagTable later marks the trailing
	// FooterRows as TFoot in the structure tree.
	for _, itm := range te.Items {
		switch t := itm.(type) {
		case *frontend.Text:
			elt, ok := t.Settings[frontend.SettingDebug].(string)
			if !ok {
				continue
			}
			if elt == "tfoot" {
				rowsBefore := len(tbl.Rows)
				cb.buildTBody(t, tbl)
				tbl.FooterRows += len(tbl.Rows) - rowsBefore
			}
		}
	}
	// Collect source tr Texts in the same order BuildTable will emit row
	// HLists (thead first, then tbody). Capture the page-break-inside
	// sentinel off each tr's Settings before BuildTable runs, and delete
	// the sentinel from Settings so it cannot leak into FormatParagraph
	// (whose setting-type switch has a strict "unknown setting" default).
	var trPageBreakInside []any
	collectTRs := func(section *frontend.Text) {
		for _, itm := range section.Items {
			tr, ok := itm.(*frontend.Text)
			if !ok {
				continue
			}
			if elt, _ := tr.Settings[frontend.SettingDebug].(string); elt != "tr" {
				continue
			}
			v := tr.Settings[settingPageBreakInside]
			trPageBreakInside = append(trPageBreakInside, v)
			delete(tr.Settings, settingPageBreakInside)
		}
	}
	for _, itm := range te.Items {
		if t, ok := itm.(*frontend.Text); ok {
			if elt, _ := t.Settings[frontend.SettingDebug].(string); elt == "thead" {
				collectTRs(t)
			}
		}
	}
	for _, itm := range te.Items {
		if t, ok := itm.(*frontend.Text); ok {
			if elt, _ := t.Settings[frontend.SettingDebug].(string); elt == "tbody" {
				collectTRs(t)
			}
		}
	}

	vls, err := cb.frontend.BuildTable(tbl)
	if err != nil {
		return nil, err
	}

	vl := vls[0]

	// Inline ids in the cells: each row carries its own, for a table that is
	// placed row by row, and the table carries them all, for one placed whole.
	var allAnchors []int
	i := 0
	for n := vl.List; n != nil && i < len(cb.tableRowAnchors); n = n.Next() {
		hl, ok := n.(*node.HList)
		if !ok {
			continue
		}
		if idx := cb.tableRowAnchors[i]; len(idx) > 0 {
			if hl.Attributes == nil {
				hl.Attributes = node.H{}
			}
			hl.Attributes["_anchor_indices"] = idx
			allAnchors = append(allAnchors, idx...)
		}
		i++
	}
	if len(allAnchors) > 0 {
		if vl.Attributes == nil {
			vl.Attributes = node.H{}
		}
		vl.Attributes["_anchor_indices"] = allAnchors
	}

	// Propagate page-break-inside from source tr Texts onto row HList
	// Attributes. Rows are emitted in the same order we collected above,
	// so walk vl.List in parallel with trPageBreakInside.
	if len(trPageBreakInside) > 0 {
		i := 0
		for n := vl.List; n != nil && i < len(trPageBreakInside); n = n.Next() {
			hl, ok := n.(*node.HList)
			if !ok {
				continue
			}
			if v := trPageBreakInside[i]; v != nil {
				if hl.Attributes == nil {
					hl.Attributes = node.H{}
				}
				hl.Attributes["pageBreakInside"] = v
			}
			i++
		}

		// Restore the captured sentinels onto the source tr Texts so a
		// rebuild of this table at another width (page width reflow in
		// outputTableRows) propagates them again.
		i = 0
		restoreTRs := func(section *frontend.Text) {
			for _, itm := range section.Items {
				tr, ok := itm.(*frontend.Text)
				if !ok {
					continue
				}
				if elt, _ := tr.Settings[frontend.SettingDebug].(string); elt != "tr" {
					continue
				}
				if i < len(trPageBreakInside) && trPageBreakInside[i] != nil {
					tr.Settings[settingPageBreakInside] = trPageBreakInside[i]
				}
				i++
			}
		}
		for _, itm := range te.Items {
			if t, ok := itm.(*frontend.Text); ok {
				if elt, _ := t.Settings[frontend.SettingDebug].(string); elt == "thead" {
					restoreTRs(t)
				}
			}
		}
		for _, itm := range te.Items {
			if t, ok := itm.(*frontend.Text); ok {
				if elt, _ := t.Settings[frontend.SettingDebug].(string); elt == "tbody" {
					restoreTRs(t)
				}
			}
		}
	}

	// Attach all inserts collected from this table's cells. The page
	// builder will reserve space at the bottom of the page where the
	// table lands. A table that breaks across pages (outputTableRows
	// path) commits them to the page that holds its last rows.
	if len(cb.tableInserts) > 0 {
		if vl.Attributes == nil {
			vl.Attributes = node.H{}
		}
		vl.Attributes["inserts"] = cb.tableInserts
	}

	// PDF/UA: tag the table structure.
	// Repeated headers on continuation pages are left untagged
	// (the backend will wrap them as artifacts in PDF/UA mode).
	if cb.enableTagging {
		tableSE := cb.tagTable(te, vl, tbl, langTag, cb.pendingCaptions[te])
		delete(cb.pendingCaptions, te)
		if cb.tableElements == nil {
			cb.tableElements = map[*frontend.Text]*document.StructureElement{}
		}
		cb.tableElements[te] = tableSE
		id, _ := te.Settings[frontend.SettingElementID].(string)
		cb.registerDestination(id, tableSE)
	}

	// Source Text and its formatting width: lets outputTableRows rebuild
	// the remaining rows when an automatic page break switches to a page
	// with a different content width.
	if vl.Attributes == nil {
		vl.Attributes = node.H{}
	}
	vl.Attributes["_tableTe"] = te
	vl.Attributes["_tableTeWidth"] = wd

	return vl, nil
}

// applyTableBorderModel hands border-collapse and border-spacing to the
// table. In the collapsing model the table's own border goes with them, so
// that it merges into the cells on the edge instead of being drawn twice;
// in the separated model the border stays with the wrapper that draws the
// table's background and padding (see tableBorderInWrapper).
func applyTableBorderModel(tbl *frontend.Table, settings frontend.TypesettingSettings) {
	// Without a value from the style sheet the CSS initial value applies,
	// not the frontend's zero value.
	tbl.BorderModel = frontend.BorderModelSeparate
	if bm, ok := settings[frontend.SettingBorderCollapse].(frontend.BorderModel); ok {
		tbl.BorderModel = bm
	}
	if sp, ok := settings[frontend.SettingBorderSpacingHorizontal].(bag.ScaledPoint); ok {
		tbl.BorderSpacingHorizontal = sp
	}
	if sp, ok := settings[frontend.SettingBorderSpacingVertical].(bag.ScaledPoint); ok {
		tbl.BorderSpacingVertical = sp
	}
	if tbl.BorderModel == frontend.BorderModelSeparate {
		return
	}
	hv := SettingsToValues(settings)
	tbl.BorderTopWidth, tbl.BorderTopColor = hv.BorderTopWidth, hv.BorderTopColor
	tbl.BorderRightWidth, tbl.BorderRightColor = hv.BorderRightWidth, hv.BorderRightColor
	tbl.BorderBottomWidth, tbl.BorderBottomColor = hv.BorderBottomWidth, hv.BorderBottomColor
	tbl.BorderLeftWidth, tbl.BorderLeftColor = hv.BorderLeftWidth, hv.BorderLeftColor
	tbl.BorderTopStyle, tbl.BorderRightStyle = hv.BorderTopStyle, hv.BorderRightStyle
	tbl.BorderBottomStyle, tbl.BorderLeftStyle = hv.BorderBottomStyle, hv.BorderLeftStyle
}

// tableBorderInWrapper reports whether the table's own border is drawn by the
// wrapper around the table VList. That is the separated model; in the
// collapsing model the border is part of the edge cells, so the wrapper must
// not draw it a second time.
func tableBorderInWrapper(settings frontend.TypesettingSettings) bool {
	bm, ok := settings[frontend.SettingBorderCollapse].(frontend.BorderModel)
	return !ok || bm == frontend.BorderModelSeparate
}

func (cb *CSSBuilder) buildColgroup(te *frontend.Text, tbl *frontend.Table) {
	for _, itm := range te.Items {
		switch t := itm.(type) {
		case *frontend.Text:
			elt, ok := t.Settings[frontend.SettingDebug].(string)
			if !ok {
				continue
			}
			if elt == "col" {
				width := ""
				if w, ok := t.Settings[frontend.SettingColumnWidth].(string); ok {
					width = w
				}
				colSpec := frontend.ColSpec{
					ColumnWidth: parseColumnWidth(width, tbl.MaxWidth),
				}
				tbl.ColSpec = append(tbl.ColSpec, colSpec)
			}
		}
	}
	// Over-constrained columns (fixed widths adding up to more than the
	// table width, e.g. 60% + 80%) scale down proportionally, like
	// specified cell widths do.
	sum := bag.ScaledPoint(0)
	for _, cs := range tbl.ColSpec {
		sum += cs.ColumnWidth.Width
	}
	if sum > tbl.MaxWidth && sum > 0 {
		r := tbl.MaxWidth.ToPT() / sum.ToPT()
		for _, cs := range tbl.ColSpec {
			cs.ColumnWidth.Width = bag.ScaledPointFromFloat(cs.ColumnWidth.Width.ToPT() * r)
		}
	}
}

func (cb *CSSBuilder) buildTBody(te *frontend.Text, tbl *frontend.Table) {
	for _, itm := range te.Items {
		switch t := itm.(type) {
		case *frontend.Text:
			elt, ok := t.Settings[frontend.SettingDebug].(string)
			if !ok {
				continue
			}
			if elt == "tr" {
				cb.buildTR(t, tbl)
			}
		}
	}
}

func (cb *CSSBuilder) buildTR(te *frontend.Text, tbl *frontend.Table) {
	// Drop the settingLangTag sentinel: frontend's table layout copies
	// row/cell settings onto text items whose strict settings switch
	// rejects unknown types. Per-row /Lang tagging is not implemented,
	// so the value has no consumer here.
	delete(te.Settings, settingLangTag)
	tr := &frontend.TableRow{}
	if v, ok := te.Settings[frontend.SettingElementID]; ok {
		tr.ID, _ = v.(string)
	}
	// CSS `height` on the row: a lower bound for the row height (CSS 2.1
	// §17.5.3). Output() stamps the resolved length as settingCSSHeight;
	// take it and drop the sentinel before the settings are copied to
	// the cell contents.
	if h, ok := te.Settings[settingCSSHeight].(bag.ScaledPoint); ok {
		tr.MinHeight = h
	}
	delete(te.Settings, settingCSSHeight)
	if h, ok := te.Settings[settingFixedHeight].(bag.ScaledPoint); ok {
		tr.FixedHeight = h
	}
	delete(te.Settings, settingFixedHeight)
	// break-inside: auto asks for a row that may break across pages; without
	// it a row stays whole, as it always has.
	if v, _ := te.Settings[settingPageBreakInside].(string); v == "auto" {
		tr.BreakInside = true
	}
	var anchors []int
	for _, itm := range te.Items {
		switch t := itm.(type) {
		case *frontend.Text:
			elt, ok := t.Settings[frontend.SettingDebug].(string)
			if !ok {
				continue
			}
			if elt == "td" || elt == "th" {
				anchors = append(anchors, cb.buildTD(t, tr, elt == "th", tbl.MaxWidth)...)
			}
		}
	}
	tbl.Rows = append(tbl.Rows, tr)
	cb.tableRowAnchors = append(cb.tableRowAnchors, anchors)
}

// buildTD converts a <td>/<th> Text into a TableCell. tableWidth is the
// table's maximum width and resolves a percentage `width` on the cell. It
// returns the AnchorEntry indices of the inline ids in the cell.
func (cb *CSSBuilder) buildTD(te *frontend.Text, row *frontend.TableRow, isHeader bool, tableWidth bag.ScaledPoint) []int {
	// See buildTR: the sentinel must not reach frontend's settings switch.
	delete(te.Settings, settingLangTag)
	td := &frontend.TableCell{}
	td.IsHeader = isHeader
	// CSS `height` on the cell, same lower-bound semantics as on the row.
	if h, ok := te.Settings[settingCSSHeight].(bag.ScaledPoint); ok {
		td.MinHeight = h
	}
	delete(te.Settings, settingCSSHeight)

	// Extract colspan and rowspan
	settings := te.Settings

	if v, ok := settings[frontend.SettingElementID]; ok {
		td.ID, _ = v.(string)
	}

	// CSS `width` on the cell. The table layout treats it as a lower
	// bound for the column (CSS 2.1 §17.5.2.2), so `width: 50%` on both
	// cells of a two-column row splits the table evenly instead of
	// letting the columns shrink to their content.
	if v, ok := settings[frontend.SettingWidth]; ok {
		if wdStr, ok := v.(string); ok && wdStr != "" && wdStr != "auto" {
			if w := ParseRelativeSize(wdStr, tableWidth, tableWidth); w > 0 {
				td.SpecifiedWidth = w
			}
		}
	}
	if v, ok := settings[frontend.SettingColspan]; ok && v != nil {
		if colspan, ok := v.(int); ok && colspan > 1 {
			td.ExtraColspan = colspan - 1
		}
	}
	if v, ok := settings[frontend.SettingRowspan]; ok && v != nil {
		if rowspan, ok := v.(int); ok && rowspan > 1 {
			td.ExtraRowspan = rowspan - 1
		}
	}

	// Extract border settings from CSS
	if v, ok := settings[frontend.SettingBorderTopWidth]; ok && v != nil {
		td.BorderTopWidth = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingBorderBottomWidth]; ok && v != nil {
		td.BorderBottomWidth = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingBorderLeftWidth]; ok && v != nil {
		td.BorderLeftWidth = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingBorderRightWidth]; ok && v != nil {
		td.BorderRightWidth = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingBorderTopColor]; ok && v != nil {
		td.BorderTopColor = v.(*color.Color)
	}
	if v, ok := settings[frontend.SettingBorderBottomColor]; ok && v != nil {
		td.BorderBottomColor = v.(*color.Color)
	}
	if v, ok := settings[frontend.SettingBorderLeftColor]; ok && v != nil {
		td.BorderLeftColor = v.(*color.Color)
	}
	if v, ok := settings[frontend.SettingBorderRightColor]; ok && v != nil {
		td.BorderRightColor = v.(*color.Color)
	}
	// A dashed or dotted border is stroked; the width alone decides
	// whether the cell has one.
	td.BorderTopStyle, _ = settings[frontend.SettingBorderTopStyle].(frontend.BorderStyle)
	td.BorderBottomStyle, _ = settings[frontend.SettingBorderBottomStyle].(frontend.BorderStyle)
	td.BorderLeftStyle, _ = settings[frontend.SettingBorderLeftStyle].(frontend.BorderStyle)
	td.BorderRightStyle, _ = settings[frontend.SettingBorderRightStyle].(frontend.BorderStyle)
	// CSS vertical-align (top/middle/bottom) maps to TableCell.VAlign.
	// Without this propagation cells default to middle, which mid-aligns
	// short labels next to multi-line bodies in a hanging-indent layout.
	if v, ok := settings[frontend.SettingVAlign]; ok && v != nil {
		if va, ok := v.(frontend.VerticalAlignment); ok {
			td.VAlign = va
		}
	}
	// Extract padding settings
	if v, ok := settings[frontend.SettingPaddingTop]; ok && v != nil {
		td.PaddingTop = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingPaddingBottom]; ok && v != nil {
		td.PaddingBottom = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingPaddingLeft]; ok && v != nil {
		td.PaddingLeft = v.(bag.ScaledPoint)
	}
	if v, ok := settings[frontend.SettingPaddingRight]; ok && v != nil {
		td.PaddingRight = v.(bag.ScaledPoint)
	}
	// Extract background color
	if v, ok := settings[frontend.SettingBackgroundColor]; ok && v != nil {
		td.BackgroundColor = v.(*color.Color)
	}
	if v, ok := settings[settingBackgroundBelow].([]*color.Color); ok {
		td.BackgroundBelow = v
	}

	// If this cell references a pre-rendered VList, use it directly as content.
	if vlid, ok := settings[frontend.SettingPrerenderedVListID].(string); ok {
		if vl, vlOK := cb.PendingVLists[vlid]; vlOK {
			td.Contents = append(td.Contents, frontend.FormatToVList(func(wd bag.ScaledPoint) (*node.VList, error) {
				return vl, nil
			}))
		}
	}

	// A cell is a block container: its text-box-trim reaches the first and
	// last line through its contents, as on the page.
	cb.passTrimDown(te)

	var anchors []int
	for _, itm := range te.Items {
		switch t := itm.(type) {
		case blockInsert:
			// A positioned or running element among the blocks of the
			// cell: the table brings it to the page of its last rows, as
			// it does the footnotes of its cells.
			cb.tableInserts = append(cb.tableInserts, t.ins)
		case *frontend.Text:
			// A placeholder among the cell's contents stands for a
			// pre-rendered VList, set in its place.
			if vlid, ok := t.Settings[frontend.SettingPrerenderedVListID].(string); ok {
				if vl, vlOK := cb.PendingVLists[vlid]; vlOK {
					td.Contents = append(td.Contents, frontend.FormatToVList(func(bag.ScaledPoint) (*node.VList, error) {
						return vl, nil
					}))
					continue
				}
			}
			// PDF/UA: the element of the cell owns all of its content, so
			// each image with an alt text in it, also in a block, is a
			// Figure of its own below the cell (tagTable).
			if cb.enableTagging {
				if figs := cb.tagInlineFigures(t); len(figs) > 0 {
					if cb.cellFigures == nil {
						cb.cellFigures = map[*frontend.TableCell][]*document.StructureElement{}
					}
					cb.cellFigures[td] = append(cb.cellFigures[td], figs...)
				}
			}
			// Pull any insertMarkers out of this cell's text tree before
			// it reaches FormatParagraph / BuildTable. Footnote markers
			// become in-text superscript calls; float markers become
			// empty placeholders. Bodies are collected on the CSSBuilder
			// for attachment to the table VList; the page builder then
			// dispatches each by class.
			fns, err := cb.extractFootnotes(t, cb.tableInsertWidth)
			if err == nil && len(fns) > 0 {
				for _, fn := range fns {
					fn.table = true
				}
				cb.tableInserts = append(cb.tableInserts, fns...)
			}
			topFls, err := cb.extractFloats(t, cb.tableInsertWidth, InsertFloatTop, false)
			if err == nil && len(topFls) > 0 {
				cb.tableInserts = append(cb.tableInserts, topFls...)
			}
			bottomFls, err := cb.extractFloats(t, cb.tableInsertWidth, InsertFloatBottom, false)
			if err == nil && len(bottomFls) > 0 {
				cb.tableInserts = append(cb.tableInserts, bottomFls...)
			}
			// As in a paragraph, the inline-id markers must not reach
			// Mknodes. Put back with the private settings, for a rebuild.
			idx, restore := takeAnchorMarkers(t)
			anchors = append(anchors, idx...)
			cb.tableRestores = append(cb.tableRestores, restore)
			// Formatted as the cell's plain text, a paragraph keeps its
			// padding but loses its side margins, which only a block applies
			// to its children. Wrap it in one, as on the page. The block
			// would apply its vertical margins too, which a cell's plain
			// paragraph never had, so the copy it wraps goes without them.
			// Its background and borders are the same: only a block draws a
			// child's, so a shaded paragraph in a cell came out plain. So are
			// its height and opacity, see hasBoxSetting. The
			// cell's own text run carries the cell's decoration but no tag,
			// and the cell already draws that.
			_, hasTag := t.Settings[frontend.SettingDebug]
			if isBox, _ := t.Settings[frontend.SettingBox].(bool); !isBox && (hasSideMargin(t) || hasTag && (hasVisibleDecoration(t.Settings) || hasBoxSetting(t.Settings))) {
				p := &frontend.Text{Settings: maps.Clone(t.Settings), Items: t.Items}
				delete(p.Settings, frontend.SettingMarginTop)
				delete(p.Settings, frontend.SettingMarginBottom)
				box := frontend.NewText()
				box.Settings[frontend.SettingBox] = true
				box.Items = []any{p}
				if trim := cb.trims[t]; trim != (textBoxTrim{}) {
					cb.addTrim(p, trim)
				}
				t = box
			}
			// Anything but a box reaches frontend as a Text and is formatted
			// there, so htmlbag's private settings have to come off first: what
			// is left of them has no effect in a cell. A box goes through
			// CreateVlist, which handles them, and can still float what is
			// inside it.
			if isBox, _ := t.Settings[frontend.SettingBox].(bool); !isBox {
				cb.tableRestores = append(cb.tableRestores, capturePrivateSettings(t))
			}

			// For box elements (ul, ol, div, etc.), create a FormatToVList function
			// that uses CreateVlist - this ensures the same code path as outside tables
			if isBox, ok := t.Settings[frontend.SettingBox]; ok && isBox.(bool) {
				textCopy := t
				ftv := func(wd bag.ScaledPoint) (*node.VList, error) {
					// The table runs this for every measurement, and the
					// structure element of the cell owns its content. Tagged
					// here, each pass would leave a copy of the elements in
					// the cell behind, in the place of the table.
					tagging := cb.enableTagging
					cb.enableTagging = false
					vl, err := cb.CreateVlist(textCopy, wd)
					cb.enableTagging = tagging
					if err != nil {
						return nil, err
					}
					// Margin-bottom may have been propagated from a child
					// through a borderless parent (CSS margin collapsing).
					// In a table cell, materialize it as a kern.
					if mb, ok := textCopy.Settings[frontend.SettingMarginBottom]; ok {
						if mbSP, ok := mb.(bag.ScaledPoint); ok && mbSP > 0 {
							k := node.NewKern()
							k.Kern = mbSP
							k.Attributes = node.H{"origin": "margin-bottom"}
							vl.List = node.InsertAfter(vl.List, node.Tail(vl.List), k)
							vl.Height += mbSP
						}
					}
					return vl, nil
				}
				td.Contents = append(td.Contents, frontend.FormatToVList(ftv))
			} else if vl := singleDeferredFormattedVListInText(t); vl != nil {
				// The Text contains exactly one VList carrying a
				// deferred FormatToVList closure and no other content.
				// FormatParagraph in the cell pipeline mishandles
				// inline-VList-only paragraphs (the linebreaker
				// produces empty lines and drops the VList), so
				// short-circuit: hand the closure straight to the
				// cell builder. The cell builder will call it at the
				// final paraWidth.
				ftv := getDeferredFormatter(vl)
				if fig, ok := vl.Attributes["tag"].(*document.StructureElement); ok {
					ftv = figureInLine(ftv, fig)
				}
				td.Contents = append(td.Contents, ftv)
			} else if hasDeferredFormatterInTextTree(t) {
				// Mixed inline content with a deferred closure somewhere
				// inside — e.g. paragraph text + inline SVG. Resolve
				// the closures against the real cell width, then run
				// FormatParagraph.
				tCaptured := t
				td.Contents = append(td.Contents, frontend.FormatToVList(func(wd bag.ScaledPoint) (*node.VList, error) {
					resolveDeferredSizing(tCaptured.Items, wd)
					vl, _, err := cb.frontend.FormatParagraph(tCaptured, wd)
					if err == nil {
						trimLines(vl, cb.trims[tCaptured])
					}
					return vl, err
				}))
			} else if trim := cb.trims[t]; trim != (textBoxTrim{}) {
				// frontend formats a plain Text in the cell, where nothing
				// trims its lines. Format it here, at the width the table
				// settles on, and trim it as a paragraph on the page is.
				tCaptured := t
				td.Contents = append(td.Contents, frontend.FormatToVList(func(wd bag.ScaledPoint) (*node.VList, error) {
					vl, _, err := cb.frontend.FormatParagraph(tCaptured, wd)
					if err == nil {
						trimLines(vl, trim)
					}
					return vl, err
				}))
			} else {
				td.Contents = append(td.Contents, itm)
			}
		default:
			// frontend.BuildTable's TableCell pipeline only recognises
			// *Text and FormatToVList in cell Contents — a raw
			// *node.VList is silently dropped from the cell during
			// build. Wrap any pre-built VList (typical carriers:
			// inline-svg wrappers from collectHorizontalNodes, raster
			// <img width=…%> wrappers from the deferred-sizing path)
			// in a FormatToVList closure so the cell can include them.
			// The closure is also the canonical materialization site
			// for any DeferredSizer attached to the VList: it fires at
			// the exact cell content width, after frontend.BuildTable
			// has settled column widths.
			if vl, ok := itm.(*node.VList); ok {
				if ftv := getDeferredFormatter(vl); ftv != nil {
					td.Contents = append(td.Contents, ftv)
				} else {
					// Bare *node.VList without deferred-sizing marker —
					// wrap in a passthrough closure so the cell
					// builder doesn't drop it.
					vlCaptured := vl
					td.Contents = append(td.Contents, frontend.FormatToVList(func(_ bag.ScaledPoint) (*node.VList, error) {
						return vlCaptured, nil
					}))
				}
			} else {
				td.Contents = append(td.Contents, itm)
			}
		}
	}
	row.Cells = append(row.Cells, td)
	return anchors
}

// figureInLine returns a closure that formats the box of an image with ftv,
// gives it the Figure fig and sets it in a line of its own. A box in a line
// interrupts the marked-content sequence of the cell for its own; a box set
// straight into the cell would sit inside the cell's sequence.
func figureInLine(ftv frontend.FormatToVList, fig *document.StructureElement) frontend.FormatToVList {
	return func(wd bag.ScaledPoint) (*node.VList, error) {
		vl, err := ftv(wd)
		if err != nil || vl == nil {
			return vl, err
		}
		if vl.Attributes == nil {
			vl.Attributes = node.H{}
		}
		vl.Attributes["tag"] = fig
		return node.Vpack(node.Hpack(vl)), nil
	}
}

// hasSideMargin reports whether t has a left or right margin.
func hasSideMargin(t *frontend.Text) bool {
	for _, k := range []frontend.SettingType{frontend.SettingMarginLeft, frontend.SettingMarginRight} {
		if v, ok := t.Settings[k].(bag.ScaledPoint); ok && v != 0 {
			return true
		}
	}
	return false
}

// hasBoxSetting reports whether settings has a private setting that only the
// box of a block draws or makes room for: a height, an opacity, a transform
// or the box model trace.
func hasBoxSetting(settings frontend.TypesettingSettings) bool {
	for _, k := range []frontend.SettingType{settingCSSHeight, settingTransparency, settingTransform, settingTraceBoxModel} {
		if _, ok := settings[k]; ok {
			return true
		}
	}
	return false
}

// tagTable walks the table VList and creates Table/TR/TH/TD structure
// elements, and returns the Table element. langTag is a language switch
// declared on the <table> element itself (empty if none); it becomes /Lang
// on the Table element and is inherited by the whole subtree. captions are
// the Caption elements of the table's <caption>, set above it as blocks of
// their own; they become the Table's first children (ISO 32005).
func (cb *CSSBuilder) tagTable(te *frontend.Text, tableVL *node.VList, tbl *frontend.Table, langTag string, captions []*document.StructureElement) *document.StructureElement {
	elem := func(canonical, part string, row, cell int) *document.StructureElement {
		return cb.structElem(structKey{source: te, part: part, row: row, cell: cell}, canonical)
	}
	tableSE := elem("Table", "", 0, 0)
	tableSE.Lang = langTag
	addChild(cb.structureCurrent, tableSE)
	for _, c := range captions {
		addChild(tableSE, c)
	}

	// Create THead/TBody/TFoot grouping SEs. PDF/UA-1 §7.5 maps these
	// directly to the HTML element names; TFoot is added in source
	// order after TBody, matching both the painted order on the page
	// and the reading order expected by AT.
	var theadSE, tbodySE, tfootSE *document.StructureElement
	if tbl.HeaderRows > 0 {
		theadSE = elem("THead", "THead", 0, 0)
		addChild(tableSE, theadSE)
	}
	tbodySE = elem("TBody", "TBody", 0, 0)
	addChild(tableSE, tbodySE)
	if tbl.FooterRows > 0 {
		tfootSE = elem("TFoot", "TFoot", 0, 0)
		addChild(tableSE, tfootSE)
	}
	footerStart := len(tbl.Rows) - tbl.FooterRows

	// Walk rows: each child of the table VList is an HList (row)
	rowIdx := 0
	for cur := tableVL.List; cur != nil; cur = cur.Next() {
		rowHL, ok := cur.(*node.HList)
		if !ok {
			continue
		}
		if rowIdx >= len(tbl.Rows) {
			break
		}

		// Determine parent: THead for header rows, TFoot for trailing
		// footer rows, TBody for everything in between.
		rowParent := tbodySE
		if theadSE != nil && rowIdx < tbl.HeaderRows {
			rowParent = theadSE
		} else if tfootSE != nil && rowIdx >= footerStart {
			rowParent = tfootSE
		}

		trSE := elem("TR", "TR", rowIdx, 0)
		addChild(rowParent, trSE)

		// Walk cells in this row
		row := tbl.Rows[rowIdx]
		cellIdx := 0
		for cellCur := rowHL.List; cellCur != nil; cellCur = cellCur.Next() {
			cellVL, ok := cellCur.(*node.VList)
			if !ok {
				continue
			}
			if cellIdx >= len(row.Cells) {
				break
			}

			cell := row.Cells[cellIdx]
			canonical := "TD"
			if cell.IsHeader {
				canonical = "TH"
			}
			cellSE := elem(canonical, "cell", rowIdx, cellIdx)
			// Set Scope for TH cells
			if cell.IsHeader {
				if rowIdx < tbl.HeaderRows {
					cellSE.Scope = "Column"
				} else {
					cellSE.Scope = "Row"
				}
			}
			// The /ActualText of the cell would hide the /Alt of its
			// images.
			if figs := cb.cellFigures[cell]; len(figs) > 0 {
				for _, fig := range figs {
					addChild(cellSE, fig)
				}
				delete(cb.cellFigures, cell)
			} else {
				cellSE.ActualText = extractCellText(cell)
			}
			addChild(trSE, cellSE)
			tagVList(cellVL, cellSE)
			cellIdx++
		}
		rowIdx++
	}
	return tableSE
}

// extractCellText extracts text content from a table cell's contents.
func extractCellText(cell *frontend.TableCell) string {
	var b strings.Builder
	for _, cc := range cell.Contents {
		switch t := cc.(type) {
		case *frontend.Text:
			b.WriteString(extractTextContent(t))
		}
	}
	return b.String()
}
