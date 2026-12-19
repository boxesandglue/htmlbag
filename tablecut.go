package htmlbag

import (
	"maps"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/node"
	"github.com/boxesandglue/boxesandglue/frontend"
)

// isTable reports whether n is a table as buildTable returns it.
func isTable(n node.Node) bool {
	vl, ok := n.(*node.VList)
	if !ok || vl.Attributes == nil {
		return false
	}
	o, _ := vl.Attributes["origin"].(string)
	return o == "table"
}

// rowsOfTable returns the rows of the table vl and how many of them are header
// and footer rows, which every page repeats. Without header rows, the footer
// rows are placed once at the end and count as body rows.
func rowsOfTable(vl *node.VList) (rows []node.Node, header, footer int) {
	for n := vl.List; n != nil; n = n.Next() {
		rows = append(rows, n)
	}
	header, _ = vl.Attributes["_headerCount"].(int)
	if header > 0 {
		footer, _ = vl.Attributes["_footerCount"].(int)
	}
	return rows, header, footer
}

// tableCut is a cut through a table inside a block that is split, the
// counterpart of outputTableRows there: the part before the cut ends with the
// body rows before end and first, the part of the row at end that still fits.
// The header and footer rows are on both parts.
type tableCut struct {
	rows           []node.Node
	header, footer int
	end            int
	first, rest    *node.HList
}

// planTableCut plans a cut through the table vl, which does not fit in room as
// a whole, as outputTableRows would break it: between two rows that no rowspan
// joins, or through a row that breaks inside. It returns nil when no body row
// fits. With must set, the cut is made all the same, after one row at least
// and through a group of joined rows if need be, as an empty page does not
// hold more.
func planTableCut(vl *node.VList, room bag.ScaledPoint, must bool) *tableCut {
	rows, header, footer := rowsOfTable(vl)
	c := &tableCut{rows: rows, header: header, footer: footer, end: header}
	last := len(rows) - footer
	room -= childrenHeight(rows[:header]) + childrenHeight(rows[last:])
	for c.end < last {
		next := c.end + 1
		for next < last && keepsWithNext(rows[next-1]) {
			next++
		}
		h := childrenHeight(rows[c.end:next])
		if h > room || next == last {
			break
		}
		room -= h
		c.end = next
	}
	if c.end == last {
		return nil
	}
	if split := rowSplitterOf(rows[c.end]); split != nil && room > 0 {
		if first, rest, ok := split(room); ok {
			c.first, c.rest = first, rest
			return c
		}
	}
	if c.end > header {
		return c
	}
	if !must {
		return nil
	}
	for c.end < last-1 && (c.end == header || vlistNodeHeight(rows[c.end]) <= room) {
		room -= vlistNodeHeight(rows[c.end])
		c.end++
	}
	if c.end == header {
		return nil
	}
	return c
}

// repeatedRows builds the rows every page repeats, the header or the footer
// rows depending on key, without the tags of the original ones.
func repeatedRows(vl *node.VList, key string) []node.Node {
	build, ok := vl.Attributes[key].(func() ([]*node.HList, error))
	if !ok {
		return nil
	}
	built, err := build()
	if err != nil {
		bag.Logger.Error("Repeating the header or footer rows of a table failed", "error", err)
		return nil
	}
	var rows []node.Node
	for _, hl := range built {
		rows = append(rows, hl)
	}
	return rows
}

// cutTable builds the two tables the cut c divides vl into. The rows that are
// repeated, the footer of the first and the header of the second, are built
// anew and untagged, so that the structure tree has them once.
func cutTable(vl *node.VList, c *tableCut) (*node.VList, *node.VList) {
	last := len(c.rows) - c.footer
	head := append([]node.Node(nil), c.rows[:c.end]...)
	var rest []node.Node
	if c.header > 0 {
		rest = repeatedRows(vl, "_buildHeaders")
	}
	next := c.end
	if c.first != nil {
		// The parts of a split row are new; its anchors are on the first.
		if idx := anchorIndicesOn(c.rows[c.end]); len(idx) > 0 {
			c.first.SetAttribute("_anchor_indices", idx)
		}
		head = append(head, c.first)
		rest = append(rest, c.rest)
		next++
	}
	if c.footer > 0 {
		head = append(head, repeatedRows(vl, "_buildFooters")...)
	}
	rest = append(rest, c.rows[next:last]...)
	rest = append(rest, c.rows[last:]...)

	placed, _ := vl.Attributes[attrRowsPlaced].(int)
	a, b := tableWithRows(vl, head), tableWithRows(vl, rest)
	// The footnotes go with the last rows, as in outputTableRows.
	for _, k := range []string{"inserts", "pageBreakAfter"} {
		delete(a.Attributes, k)
	}
	for _, k := range []string{"_heading_idx", "_anchor_idx", "pageBreakBefore"} {
		delete(b.Attributes, k)
	}
	b.Attributes[attrRowsPlaced] = placed + c.end - c.header
	b.Attributes[attrRowRest] = c.first != nil
	return a, b
}

// tableWithRows returns a table of rows with the width, the shift and the
// attributes of vl.
func tableWithRows(vl *node.VList, rows []node.Node) *node.VList {
	for i, r := range rows {
		r.SetPrev(nil)
		r.SetNext(nil)
		if i > 0 {
			rows[i-1].SetNext(r)
			r.SetPrev(rows[i-1])
		}
	}
	t := node.Vpack(rows[0])
	t.Width = vl.Width
	t.ShiftX = vl.ShiftX
	t.Attributes = maps.Clone(vl.Attributes)
	// The rows carry their anchors themselves.
	delete(t.Attributes, "_anchor_indices")
	return t
}

const (
	// attrTableBox marks the box with the border and background of a table,
	// whose only child is the table.
	attrTableBox = "_tableBox"
	// attrRowsPlaced is how many body rows of a table came before the cut
	// this one is the rest of, and attrRowRest whether its first body row is
	// the rest of a row that was cut.
	attrRowsPlaced = "_rowsPlaced"
	attrRowRest    = "_rowRest"
)

// rebuildTable sets vl, a table or the rest of one after a cut, again at a
// width changed by delta, as outputTableRows does on a page with another
// content width. The rest of a cut row keeps its width. It returns nil when
// the table cannot be set again.
func (cb *CSSBuilder) rebuildTable(vl *node.VList, delta bag.ScaledPoint) *node.VList {
	te, _ := vl.Attributes["_tableTe"].(*frontend.Text)
	width, _ := vl.Attributes["_tableTeWidth"].(bag.ScaledPoint)
	if te == nil || width+delta <= 0 {
		return nil
	}
	saved := cb.reflowRebuild
	cb.reflowRebuild = true
	built, err := cb.buildTable(te, width+delta)
	cb.reflowRebuild = saved
	if err != nil || built == nil {
		bag.Logger.Debug("width reflow of a split table failed", "error", err)
		return nil
	}
	old, header, _ := rowsOfTable(vl)
	rows, _, _ := rowsOfTable(built)
	placed, _ := vl.Attributes[attrRowsPlaced].(int)
	if len(rows)-placed != len(old) {
		bag.Logger.Debug("width reflow of a split table failed: row count mismatch", "old", len(old), "new", len(rows)-placed)
		return nil
	}
	cut, _ := vl.Attributes[attrRowRest].(bool)
	body := rows[header+placed:]
	// The anchors were taken from the source by the first build.
	for i, r := range body {
		if idx := anchorIndicesOn(old[header+i]); len(idx) > 0 && len(anchorIndicesOn(r)) == 0 {
			r.SetAttribute("_anchor_indices", idx)
		}
	}
	if cut {
		body[0] = old[header]
	}
	if placed > 0 || cut {
		rows = append(repeatedRows(built, "_buildHeaders"), body...)
	}
	t := tableWithRows(built, rows)
	for k, v := range vl.Attributes {
		if _, ok := t.Attributes[k]; !ok {
			t.Attributes[k] = v
		}
	}
	return t
}
