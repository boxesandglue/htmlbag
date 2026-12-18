package htmlbag

import (
	"fmt"
	"maps"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/node"
	"github.com/boxesandglue/boxesandglue/frontend"
)

// htmlbag's private settings are stamped wherever they are declared. One that
// reached frontend stopped the document with "Unknown setting": on a block in
// a table cell (bagme#12), on an inline element and in a footnote.
func TestPrivateSettingsStayOffFrontend(t *testing.T) {
	attrs := []string{
		`lang="en"`,
		`lang="ur" dir="rtl"`,
		`style="height: 20pt"`,
		`style="break-inside: avoid"`,
		`style="-bag-bookmark: 1"`,
		`style="opacity: .5"`,
		`style="-bag-trace: boxmodel"`,
		`style="-bag-trace: linegrid"`,
		`style="float: left"`,
		`style="clear: both"`,
		`style="display: flow-root"`,
	}
	for name, format := range map[string]string{
		"paragraph in a cell":  `<table><tr><td><p %s>A</p></td></tr></table>`,
		"div in a cell":        `<table><tr><td><div %s>A</div></td></tr></table>`,
		"heading in a th":      `<table><tr><th><h2 %s>A</h2></th></tr></table>`,
		"two blocks in a cell": `<table><tr><td><p %s>A</p><p>B</p></td></tr></table>`,
		"nested table":         `<table><tr><td><table><tr><td><p %s>A</p></td></tr></table></td></tr></table>`,
		"inline in a cell":     `<table><tr><td>A <b><i %s>B</i></b></td></tr></table>`,
		"inline on the page":   `<p>A <b><i %s>B</i></b></p>`,
		"footnote":             `<p>A<span class="footnote" %s>B</span></p>`,
		"inline in a footnote": `<p>A<span class="footnote">B <i %s>C</i></span></p>`,
	} {
		t.Run(name, func(t *testing.T) {
			cb := floatBuilder(t)
			for _, attr := range attrs {
				if err := buildHTMLErr(t, cb, fmt.Sprintf(format, attr)); err != nil {
					t.Errorf("%s: %v", attr, err)
				}
			}
		})
	}
}

// tableOf builds body and returns its first table.
func tableOf(t *testing.T, cb *CSSBuilder, body string) *node.VList {
	t.Helper()
	te, err := cb.HTMLToText(`<!DOCTYPE html><html><body>` + body + `</body></html>`)
	if err != nil {
		t.Fatal(err)
	}
	vl, err := cb.CreateVlist(te, bag.MustSP(floatMeasure))
	if err != nil {
		t.Fatal(err)
	}
	var find func(n node.Node) *node.VList
	find = func(n node.Node) *node.VList {
		for ; n != nil; n = n.Next() {
			switch v := n.(type) {
			case *node.VList:
				if v.Attributes["_tableTe"] != nil {
					return v
				}
				if tbl := find(v.List); tbl != nil {
					return tbl
				}
			case *node.HList:
				if tbl := find(v.List); tbl != nil {
					return tbl
				}
			}
		}
		return nil
	}
	tbl := find(vl)
	if tbl == nil {
		t.Fatalf("no table in %s", body)
	}
	return tbl
}

// A height on a block in a cell makes room as it does on the page. The other
// settings leave the size of the table alone, also those that put the block
// into a box of its own.
func TestPrivateSettingsInACellKeepTheLayout(t *testing.T) {
	cb := floatBuilder(t)
	const cell = `<table><tr><td><p %s>A</p></td><td>B</td></tr></table>`
	plain := tableOf(t, cb, fmt.Sprintf(cell, ""))
	for _, attr := range []string{`lang="en"`, `style="opacity: .5"`, `style="break-inside: avoid"`, `style="-bag-trace: boxmodel"`} {
		got := tableOf(t, cb, fmt.Sprintf(cell, attr))
		if got.Width != plain.Width || got.Height != plain.Height || got.Depth != plain.Depth {
			t.Errorf("%s: table is %s × %s + %s, want %s × %s + %s", attr,
				got.Width, got.Height, got.Depth, plain.Width, plain.Height, plain.Depth)
		}
	}
	if got := tableOf(t, cb, fmt.Sprintf(cell, `style="height: 60pt"`)); got.Height < bag.MustSP("60pt") {
		t.Errorf("table with a block of height 60pt is %s high", got.Height)
	}
}

// The same Text is formatted again, so the private settings come back, at
// every depth, and all others stay in place throughout.
func TestCapturePrivateSettingsRestores(t *testing.T) {
	inner := frontend.NewText()
	inner.Settings[settingTransparency] = 0.5
	inner.Settings[frontend.SettingSize] = bag.MustSP("10pt")
	outer := frontend.NewText()
	outer.Settings[settingLangTag] = "en"
	outer.Settings[settingCSSHeight] = bag.MustSP("20pt")
	outer.Items = []any{"A", inner}
	wantOuter, wantInner := maps.Clone(outer.Settings), maps.Clone(inner.Settings)

	restore := capturePrivateSettings(outer)
	if len(outer.Settings) != 0 {
		t.Errorf("outer settings while captured: %v", outer.Settings)
	}
	if _, ok := inner.Settings[frontend.SettingSize]; !ok || len(inner.Settings) != 1 {
		t.Errorf("inner settings while captured: %v", inner.Settings)
	}
	restore()
	if !maps.Equal(outer.Settings, wantOuter) || !maps.Equal(inner.Settings, wantInner) {
		t.Errorf("restored %v and %v, want %v and %v", outer.Settings, inner.Settings, wantOuter, wantInner)
	}
}
