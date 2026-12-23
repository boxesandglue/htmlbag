package htmlbag

import (
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/document"
)

// htmlbag#142: a page float (float: top or bottom) and an element with
// position: absolute go to the page that holds their place in the flow,
// the block or line after them, not to the page where the run of body
// content they are in begins.

const flowFloatCSS = `@page { size: a6; margin: 1cm; } p { margin: 0 }
.top { float: top } .bottom { float: bottom }
.abs { position: absolute; top: 5cm; left: 5cm; width: 3cm }`

// fillers returns n one-line paragraphs marked with mark.
func fillers(mark string, n int) string {
	var b strings.Builder
	for range n {
		b.WriteString("<p>" + mark + " filler text</p>\n")
	}
	return b.String()
}

// pagesWith returns the numbers of the pages on which needle is painted,
// once per page object.
func pagesWith(pages []*document.Page, needle string) []int {
	var out []int
	for i, pg := range pages {
		for _, obj := range pg.Objects {
			if obj.Vlist == nil {
				continue
			}
			var sb strings.Builder
			collectComponents(obj.Vlist.List, &sb)
			if strings.Contains(sb.String(), needle) {
				out = append(out, i+1)
			}
		}
	}
	return out
}

// assertOnPageOf fails unless every needle is painted exactly once, on the
// page that holds ref.
func assertOnPageOf(t *testing.T, pages []*document.Page, ref string, needles ...string) {
	t.Helper()
	want := pagesWith(pages, ref)
	if len(want) == 0 {
		t.Fatalf("%s is on no page", ref)
	}
	for _, n := range needles {
		got := pagesWith(pages, n)
		if len(got) != 1 || got[0] != want[0] {
			t.Errorf("%s is on pages %v, want page %d with %s", n, got, want[0], ref)
		}
	}
}

func TestPageFloatsGoToThePageOfTheBlockAfterThem(t *testing.T) {
	html := fillers("Before", 60) +
		`<div class="top">TOPFLOAT</div><div class="abs">ABSBOX</div><div class="bottom">BOTTOMFLOAT</div>` +
		`<p>NEXTPARA</p>` + fillers("After", 30)
	pages := renderHTMLPages(t, flowFloatCSS, html)
	if got := pagesWith(pages, "NEXTPARA"); len(got) != 1 || got[0] < 2 {
		t.Fatalf("NEXTPARA on pages %v, want a page after the first", got)
	}
	assertOnPageOf(t, pages, "NEXTPARA", "TOPFLOAT", "ABSBOX", "BOTTOMFLOAT")
}

// In a box placed whole, the block after the float is not on the top level
// of the body.
func TestPageFloatsInABorderedContainer(t *testing.T) {
	html := fillers("Before", 40) +
		`<div style="border: 1pt solid black"><p>INBOX</p><div class="top">TOPFLOAT</div><div class="abs">ABSBOX</div><p>Second</p></div>` +
		fillers("After", 5)
	pages := renderHTMLPages(t, flowFloatCSS, html)
	if got := pagesWith(pages, "INBOX"); len(got) != 1 || got[0] < 2 {
		t.Fatalf("INBOX on pages %v, want a page after the first", got)
	}
	assertOnPageOf(t, pages, "INBOX", "TOPFLOAT", "ABSBOX")
}

// With no block after it, a float goes with the block before it.
func TestAPageFloatAtTheEndGoesWithTheBlockBefore(t *testing.T) {
	html := fillers("Before", 60) + `<p>LASTPARA</p><div class="top">TOPFLOAT</div><div class="abs">ABSBOX</div>`
	pages := renderHTMLPages(t, flowFloatCSS, html)
	if got := pagesWith(pages, "LASTPARA"); len(got) != 1 || got[0] < 2 {
		t.Fatalf("LASTPARA on pages %v, want a page after the first", got)
	}
	assertOnPageOf(t, pages, "LASTPARA", "TOPFLOAT", "ABSBOX")
}

// A float in a paragraph goes with its line, also in the part of the
// paragraph on a later page.
func TestAnInlineFloatGoesWithItsLine(t *testing.T) {
	words := strings.Repeat("word ", 500)
	html := `<p>` + words + `<span class="top">INLINEFLOAT</span> MARKWORD ` + words + `</p>`
	pages := renderHTMLPages(t, flowFloatCSS, html)
	if got := pagesWith(pages, "MARKWORD"); len(got) != 1 || got[0] < 2 {
		t.Fatalf("MARKWORD on pages %v, want a page after the first", got)
	}
	assertOnPageOf(t, pages, "MARKWORD", "INLINEFLOAT")
}

// A positioned element inside another goes to the page of the outer one.
func TestANestedPositionedElementGoesWithItsParent(t *testing.T) {
	html := fillers("Before", 60) +
		`<div class="abs">OUTER<div style="position: absolute; top: 1cm; left: 1cm">INNER</div></div><p>NEXTPARA</p>`
	pages := renderHTMLPages(t, flowFloatCSS, html)
	assertOnPageOf(t, pages, "NEXTPARA", "OUTER", "INNER")
}

// An element in a positioned element takes the page it is painted on.
func TestAPositionedElementGivesItsIdAndStringItsPage(t *testing.T) {
	html := fillers("Before", 60) +
		`<div class="abs" id="box" style="string-set: x content()">ABSBOX</div><p>NEXTPARA</p>`
	pages, cb := renderHTMLPagesCB(t, flowFloatCSS, html)
	want := pagesWith(pages, "NEXTPARA")
	if len(want) != 1 || want[0] < 2 {
		t.Fatalf("NEXTPARA on pages %v, want a page after the first", want)
	}
	for _, a := range cb.Anchors {
		if a.ID == "box" && a.Page != want[0] {
			t.Errorf("anchor box on page %d, want %d", a.Page, want[0])
		}
	}
	if got := cb.namedString("x", "first", 1); got != "" {
		t.Errorf("string x on page 1: %q, want none", got)
	}
	if got := cb.namedString("x", "first", want[0]); got != "ABSBOX" {
		t.Errorf("string x on page %d: %q, want ABSBOX", want[0], got)
	}
}

// The rest of a group rebuilt for a page of another width keeps the float
// that stands before the block the rebuild starts with.
func TestAPageFloatSurvivesAPageWidthRebuild(t *testing.T) {
	css := flowFloatCSS + ` @page :first { margin: 1cm 2cm }`
	html := fillers("Before", 30) + `<div class="top">TOPFLOAT</div><div class="abs">ABSBOX</div><p>NEXTPARA</p>` + fillers("After", 5)
	pages := renderHTMLPages(t, css, html)
	if got := pagesWith(pages, "NEXTPARA"); len(got) != 1 || got[0] != 2 {
		t.Fatalf("NEXTPARA on pages %v, want page 2", got)
	}
	assertOnPageOf(t, pages, "NEXTPARA", "TOPFLOAT", "ABSBOX")
}

// A block that holds only positioned elements has nothing inside to carry
// them: it keeps them itself.
func TestPositionedElementsInABlockOfTheirOwn(t *testing.T) {
	html := `<div style="height: 5cm"><div class="abs">ABSBOX</div></div><p style="break-before: page">NEXTPAGE</p>`
	pages := renderHTMLPages(t, flowFloatCSS, html)
	if got := pagesWith(pages, "ABSBOX"); len(got) != 1 || got[0] != 1 {
		t.Errorf("ABSBOX on pages %v, want page 1", got)
	}
}

// An element with position: absolute in a running element belongs to it
// and comes on every page that shows it.
func TestAPositionedElementInARunningElement(t *testing.T) {
	css := flowFloatCSS + ` @page { @top-center { content: element(head) } } .head { position: running(head) }`
	html := `<div class="head">Head<div class="abs">RUNABS</div></div>` + fillers("Body", 60)
	pages := renderHTMLPages(t, css, html)
	got := pagesWith(pages, "RUNABS")
	if len(pages) < 2 || len(got) != len(pages) {
		t.Errorf("RUNABS on pages %v of %d, want on every page", got, len(pages))
	}
}
