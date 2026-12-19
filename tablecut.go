package htmlbag

import (
	"maps"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/node"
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

// cutTable builds the two tables the cut c divides vl into. The rows that are
// repeated, the footer of the first and the header of the second, are built
// anew and untagged, so that the structure tree has them once.
func cutTable(vl *node.VList, c *tableCut) (*node.VList, *node.VList) {
	repeated := func(key string) []node.Node {
		build, ok := vl.Attributes[key].(func() ([]*node.HList, error))
		if !ok {
			return nil
		}
		built, err := build()
		if err != nil {
			bag.Logger.Error("Repeating the header or footer rows of a table failed", "error", err)
			return nil
		}
		var out []node.Node
		for _, hl := range built {
			out = append(out, hl)
		}
		return out
	}
	last := len(c.rows) - c.footer
	head := append([]node.Node(nil), c.rows[:c.end]...)
	var rest []node.Node
	if c.header > 0 {
		rest = repeated("_buildHeaders")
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
		head = append(head, repeated("_buildFooters")...)
	}
	rest = append(rest, c.rows[next:last]...)
	rest = append(rest, c.rows[last:]...)

	part := func(rows []node.Node, drop ...string) *node.VList {
		var list node.Node
		for _, r := range rows {
			r.SetPrev(nil)
			r.SetNext(nil)
		}
		for i := len(rows) - 1; i > 0; i-- {
			rows[i-1].SetNext(rows[i])
			rows[i].SetPrev(rows[i-1])
		}
		list = rows[0]
		p := node.Vpack(list)
		p.Width = vl.Width
		p.ShiftX = vl.ShiftX
		p.Attributes = maps.Clone(vl.Attributes)
		// The rows carry their anchors themselves. A part cannot be set
		// again from the table's source.
		for _, k := range append(drop, "_anchor_indices", "_tableTe", "_tableTeWidth") {
			delete(p.Attributes, k)
		}
		return p
	}
	// The footnotes go with the last rows, as in outputTableRows.
	return part(head, "inserts", "pageBreakAfter"),
		part(rest, "_heading_idx", "_anchor_idx", "pageBreakBefore")
}
