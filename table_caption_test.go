package htmlbag

import (
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/bag"
)

// A <caption> is set as a block above its table; it was dropped before.
func TestTableCaption(t *testing.T) {
	html := `<html><body><table><caption>Thecaption</caption><tr><td>Cell</td></tr></table></body></html>`
	pages, _ := renderHTMLPagesCB(t, `@page { size: a6; margin: 1cm }`, html)
	texts := pageTexts(pages[0])
	if len(texts) < 2 {
		t.Fatalf("texts on the page: %v, want the caption and the cell", texts)
	}
	if texts[0].text != "Thecaption" || texts[0].y <= texts[1].y {
		t.Errorf("first text %q at %s, then %q at %s; want the caption above the table", texts[0].text, texts[0].y, texts[1].text, texts[1].y)
	}
}

// A caption keeps with its table: at the foot of a page it moves on with it.
func TestTableCaptionKeepsWithTable(t *testing.T) {
	filler := strings.Repeat("<p>Filler text for the page.</p>", 28)
	html := `<html><body>` + filler + `<table><caption>Thecaption</caption><tr><td>Cell</td></tr><tr><td>Cell</td></tr></table></body></html>`
	pages, _ := renderHTMLPagesCB(t, `@page { size: a6; margin: 1cm } p { margin: 0 }`, html)
	caption, cell := pageOf(pages, "Thecaption"), pageOf(pages, "Cell")
	if caption == 0 || caption != cell {
		t.Errorf("the caption is on page %d, the table starts on page %d", caption, cell)
	}
}

// caption-side: bottom sets the caption below the table, also when the table
// sets it for its captions, which inherit it (htmlbag#140).
func TestTableCaptionBottom(t *testing.T) {
	for _, css := range []string{"caption { caption-side: bottom }", "table { caption-side: bottom }"} {
		html := `<html><body><table><caption>Thecaption</caption><tr><td>Cell</td></tr></table><p>After</p></body></html>`
		pages, _ := renderHTMLPagesCB(t, `@page { size: a6; margin: 1cm }`+css, html)
		texts := pageTexts(pages[0])
		var got []string
		for _, pt := range texts {
			got = append(got, pt.text)
		}
		if strings.Join(got, " ") != "Cell Thecaption After" {
			t.Errorf("%s: texts from the top %q, want the caption between the table and the paragraph", css, got)
		}
	}
}

// A caption below the table is the last child of the Table element.
func TestTableCaptionBottomStructure(t *testing.T) {
	root := renderForStructTree(t, `<!DOCTYPE html><html><head><style>caption { caption-side: bottom }</style></head><body><table><caption>The caption</caption><tr><td>Cell</td></tr></table></body></html>`)
	if got := roles(root); !sameRoles(got, "Table") {
		t.Fatalf("document children %v, want Table", got)
	}
	if got := roles(root.Children()[0]); len(got) < 2 || got[len(got)-1] != "Caption" || got[0] == "Caption" {
		t.Errorf("table children %v, want Caption last", got)
	}
}

// The margins of a table and its forced breaks belong outside its captions,
// which stand in one box with it (CSS 2.1 §17.4).
func TestTableCaptionInsideTheMargins(t *testing.T) {
	css := `@page { size: a6; margin: 1cm } p { margin: 0 } table { margin: 30pt 0 } caption { margin: 0 }`
	y := func(texts []placedText, s string) bag.ScaledPoint {
		for _, pt := range texts {
			if pt.text == s {
				return pt.y
			}
		}
		t.Fatalf("%s not on the page", s)
		return 0
	}
	for _, side := range []string{"top", "bottom"} {
		html := `<html><body><p>Before</p><table style="caption-side: ` + side + `"><caption>Thecaption</caption><tr><td>Cell</td></tr></table><p>After</p></body></html>`
		pages, _ := renderHTMLPagesCB(t, css, html)
		texts := pageTexts(pages[0])
		first, last := "Thecaption", "Cell"
		if side == "bottom" {
			first, last = last, first
		}
		if gap := y(texts, first) - y(texts, last); gap >= bag.MustSP("30pt") {
			t.Errorf("caption-side: %s: %s between table and caption, want no table margin there", side, gap)
		}
		if gap := y(texts, "Before") - y(texts, first); gap < bag.MustSP("30pt") {
			t.Errorf("caption-side: %s: %s above, want the margin-top", side, gap)
		}
		if gap := y(texts, last) - y(texts, "After"); gap < bag.MustSP("30pt") {
			t.Errorf("caption-side: %s: %s below, want the margin-bottom", side, gap)
		}
	}
	html := `<html><body><p>Before</p><table style="break-before: page"><caption>Thecaption</caption><tr><td>Cell</td></tr></table></body></html>`
	pages, _ := renderHTMLPagesCB(t, css, html)
	if caption, cell := pageOf(pages, "Thecaption"), pageOf(pages, "Cell"); caption != 2 || cell != 2 {
		t.Errorf("caption on page %d, table on page %d, want both on page 2", caption, cell)
	}
}
