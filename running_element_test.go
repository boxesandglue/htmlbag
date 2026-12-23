package htmlbag

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/frontend"
)

const runningFooterCSS = `@page {
    size: a4;
    margin: 20mm 20mm 30mm 20mm;
    @bottom-center { content: element(pagefooter); }
}
.pagefooter { position: running(pagefooter); font-size: 8pt; }
.pagefooter table { width: 100%; border-collapse: collapse; }
.pagefooter td { vertical-align: top; }`

const runningFooterHTML = `<footer class="pagefooter">
  <table>
    <tr>
      <td>Muster GmbH<br>Beispielstraße 12</td>
      <td>IBAN: DE12 3456 7890</td>
      <td>USt-ID: DE123456789</td>
    </tr>
  </table>
</footer>`

func fillerParagraphs(n int) string {
	var sb strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&sb, "<p>Absatz %d: Fließtext der über mehrere Seiten laufen soll, damit der wiederkehrende Seitenfuß auf jeder Seite geprüft werden kann.</p>\n", i)
	}
	return sb.String()
}

// footerObjectY returns the page Y coordinate of the object carrying the
// footer text, or -1 when the footer is not on the page.
func footerObjectY(pg *document.Page) bag.ScaledPoint {
	y, _ := footerObject(pg)
	return y
}

// footerObject returns the page Y coordinate and the height of the object
// carrying the footer text, y -1 when the footer is not on the page.
func footerObject(pg *document.Page) (y, height bag.ScaledPoint) {
	for _, obj := range pg.Objects {
		if obj.Vlist == nil {
			continue
		}
		var sb strings.Builder
		collectComponents(obj.Vlist.List, &sb)
		if strings.Contains(sb.String(), "IBAN") {
			return obj.Y, obj.Vlist.Height + obj.Vlist.Depth
		}
	}
	return -1, 0
}

// TestRunningElementFooter: a footer removed from the flow via
// `position: running(pagefooter)` and placed with
// `@page { @bottom-center { content: element(pagefooter) } }` must appear
// on every page of a two-page document, at the same fixed position inside
// the bottom margin band, without repeating in the body flow.
func TestRunningElementFooter(t *testing.T) {
	html := `<html><body>` + runningFooterHTML + fillerParagraphs(60) + `</body></html>`
	pages := renderHTMLPages(t, runningFooterCSS, html)
	if len(pages) < 2 {
		t.Fatalf("got %d pages, want at least 2", len(pages))
	}
	for i, pg := range pages {
		txt := pageText(pg)
		for _, needle := range []string{"MusterGmbH", "IBAN", "USt-ID"} {
			if got := strings.Count(txt, strings.ReplaceAll(needle, " ", "")); got != 1 {
				t.Errorf("page %d: footer text %q found %d times, want exactly once", i+1, needle, got)
			}
		}
	}
	// Fixed position: the footer is centered in the bottom margin band
	// (margin-bottom: 30mm) on every page, regardless of how much body
	// content the page carries; CSS Paged Media gives the bottom boxes
	// vertical-align: middle.
	band := bag.MustSP("30mm")
	for i, pg := range pages {
		y, h := footerObject(pg)
		if y == -1 {
			t.Fatalf("page %d: footer object not found", i+1)
		}
		if want := band - (band-h)/2; y != want {
			t.Errorf("page %d: footer at y=%s, want %s (centered in the bottom margin band)", i+1, y, want)
		}
	}

	// vertical-align: top puts it at the top edge of the band.
	css := strings.Replace(runningFooterCSS, "content: element(pagefooter);", "content: element(pagefooter); vertical-align: top;", 1)
	pages = renderHTMLPages(t, css, html)
	for i, pg := range pages {
		if y := footerObjectY(pg); y != band {
			t.Errorf("vertical-align: top, page %d: footer at y=%s, want %s (top edge of the band)", i+1, y, band)
		}
	}
}

// paragraphY returns the page Y coordinate of the object carrying the
// given text, or -1 when it is not on the page.
func paragraphY(pg *document.Page, needle string) bag.ScaledPoint {
	for _, obj := range pg.Objects {
		if obj.Vlist == nil {
			continue
		}
		var sb strings.Builder
		collectComponents(obj.Vlist.List, &sb)
		if strings.Contains(sb.String(), needle) {
			return obj.Y
		}
	}
	return -1
}

// TestRunningElementNotInFlow: the running element must not occupy space
// or render at its source position in the normal flow. The body paragraph
// must land at exactly the Y it gets in a control render without the
// footer element.
func TestRunningElementNotInFlow(t *testing.T) {
	html := `<html><body>` + runningFooterHTML + `<p>EINZIGER ABSATZ</p></body></html>`
	pages := renderHTMLPages(t, runningFooterCSS, html)
	if len(pages) != 1 {
		t.Fatalf("got %d pages, want 1", len(pages))
	}
	txt := pageText(pages[0])
	if !strings.Contains(txt, "EINZIGERABSATZ") {
		t.Fatal("body paragraph missing")
	}
	if got := strings.Count(txt, "IBAN"); got != 1 {
		t.Errorf("footer text found %d times, want exactly once (margin box only)", got)
	}
	control := renderHTMLPages(t, runningFooterCSS, `<html><body><p>EINZIGER ABSATZ</p></body></html>`)
	wantY := paragraphY(control[0], "EINZIGERABSATZ")
	gotY := paragraphY(pages[0], "EINZIGERABSATZ")
	if wantY == -1 || gotY == -1 {
		t.Fatal("body paragraph object not found")
	}
	if gotY != wantY {
		t.Errorf("body paragraph at y=%s, control without footer has y=%s (footer must not occupy flow space)", gotY, wantY)
	}
}

// A running element in a page margin box is part of a pagination artifact
// and carries no structure tags: tagged, it put a Div with marked content
// into the artifact, which PDF/UA does not allow. It did so when the margin
// box had padding, which wraps the element in a box of its own.
func TestRunningElementUntagged(t *testing.T) {
	var buf bytes.Buffer
	fe, err := frontend.NewForWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	fe.Doc.Format = document.FormatPDFUA2
	fe.Doc.DefaultLanguageTag = "en"
	if l, err := frontend.GetLanguage("en"); err == nil {
		fe.Doc.DefaultLanguage = l
	}
	// Plain content streams, so the marked content can be counted.
	fe.Doc.CompressLevel = 0
	if err := LoadIncludedFonts(fe); err != nil {
		t.Fatal(err)
	}
	cb, err := New(fe, NewCSSParserWithDefaults())
	if err != nil {
		t.Fatal(err)
	}
	if err := cb.AddCSS(`@page { size: a5; margin: 2cm; @top-center { content: element(rh); padding-bottom: 6mm; } } .rh { position: running(rh); }`); err != nil {
		t.Fatal(err)
	}
	te, err := cb.HTMLToText(`<!DOCTYPE html><html lang="en"><body><h1>Title</h1><div class="rh">Running head</div><p>Body text.</p></body></html>`)
	if err != nil {
		t.Fatal(err)
	}
	if err := cb.OutputPagesFromText(te); err != nil {
		t.Fatal(err)
	}
	if err := fe.Finish(); err != nil {
		t.Fatal(err)
	}
	pdf := buf.String()
	if !strings.Contains(pdf, "/Artifact <</Type /Pagination>> BDC") {
		t.Fatal("no margin box artifact in the PDF")
	}
	// The heading and the paragraph of the body are the only tagged
	// content.
	if n := regexp.MustCompile(`<</MCID \d+>> BDC`).FindAllStringIndex(pdf, -1); len(n) != 2 {
		t.Errorf("%d marked content sequences with an MCID, want 2 for the heading and the paragraph", len(n))
	}
}

// runningHeadCSS shows the running element head in the top margin box with
// position pos.
func runningHeadCSS(pos string) string {
	return `@page { size: a6; margin: 2cm 1cm; @top-center { content: element(head` + pos + `) } }
.head { position: running(head) }
p { margin: 0 }`
}

// shortParagraphs are n paragraphs of text that names no running head.
func shortParagraphs(n int) string {
	return strings.Repeat("<p>Filler text</p>\n", n)
}

// headsOnPages returns for each page which of the names it shows, "" for
// none, "?" for more than one.
func headsOnPages(pages []*document.Page, names ...string) []string {
	var out []string
	for _, pg := range pages {
		txt := pageText(pg)
		got := ""
		for _, n := range names {
			if strings.Contains(txt, n) {
				if got != "" {
					got = "?"
					break
				}
				got = n
			}
		}
		out = append(out, got)
	}
	return out
}

// A running element comes to the page that holds its place in the flow: each
// page shows the one assigned on it, else the last one before it (#143).
func TestRunningElementPerPage(t *testing.T) {
	html := `<html><body>
<div class="head">Report <span style="color: red">HeadOne</span></div>
` + shortParagraphs(40) + `
<div class="head">Report <span style="color: red">HeadTwo</span></div>
<p style="break-before: page">StartTwo</p>
` + shortParagraphs(40) + `</body></html>`
	pages := renderHTMLPages(t, runningHeadCSS(""), html)
	two := pageOf(pages, "StartTwo")
	if two < 2 || two >= len(pages) {
		t.Fatalf("chapter two starts on page %d of %d, want a page in between", two, len(pages))
	}
	for i, got := range headsOnPages(pages, "HeadOne", "HeadTwo") {
		want := "HeadOne"
		if i+1 >= two {
			want = "HeadTwo"
		}
		if got != want {
			t.Errorf("page %d shows %q, want %q", i+1, got, want)
		}
	}
}

// element(name, position) chooses among the running elements of a page as
// string(name, position) does among named strings. Page 1 has none, page 2
// HeadOne at its top and HeadTwo below it, page 3 none.
func TestRunningElementPositions(t *testing.T) {
	html := `<html><body>` + shortParagraphs(3) + `
<div class="head">HeadOne</div>
<p style="break-before: page">Chapter</p>` + shortParagraphs(3) + `
<div class="head">HeadTwo</div>` + shortParagraphs(3) + `
<p style="break-before: page">Last</p>
</body></html>`
	cases := []struct {
		pos  string
		want []string
	}{
		{"", []string{"", "HeadOne", "HeadTwo"}},
		{", first", []string{"", "HeadOne", "HeadTwo"}},
		{", start", []string{"", "HeadOne", "HeadTwo"}},
		{", last", []string{"", "HeadTwo", "HeadTwo"}},
		{", first-except", []string{"", "", "HeadTwo"}},
	}
	for _, c := range cases {
		t.Run(strings.TrimPrefix(c.pos, ", "), func(t *testing.T) {
			pages := renderHTMLPages(t, runningHeadCSS(c.pos), html)
			got := headsOnPages(pages, "HeadOne", "HeadTwo")
			if !slices.Equal(got, c.want) {
				t.Errorf("pages show %q, want %q", got, c.want)
			}
		})
	}
}

// start shows the entry value on a page whose first running element is not
// at its very top.
func TestRunningElementStartNotAtTop(t *testing.T) {
	html := `<html><body><div class="head">HeadOne</div>` + shortParagraphs(3) + `
<p style="break-before: page">Chapter</p>` + shortParagraphs(2) + `
<div class="head">HeadTwo</div>` + shortParagraphs(2) + `</body></html>`
	pages := renderHTMLPages(t, runningHeadCSS(", start"), html)
	if got, want := headsOnPages(pages, "HeadOne", "HeadTwo"), []string{"HeadOne", "HeadOne"}; !slices.Equal(got, want) {
		t.Errorf("pages show %q, want %q", got, want)
	}
}

// A running element inside a paragraph comes to the page of its line, and one
// that is the only child of a container to the page of the container, which
// stands before the break here.
func TestRunningElementInlineAndInContainer(t *testing.T) {
	html := `<html><body>
<h1>Chapter one <span class="head">HeadOne</span></h1>` + shortParagraphs(3) + `
<h1 style="break-before: page">Chapter two <span class="head">HeadTwo</span></h1>` + shortParagraphs(3) + `
<section><div class="head">HeadThree</div></section>
<p style="break-before: page">Three</p>` + shortParagraphs(3) + `</body></html>`
	pages := renderHTMLPages(t, runningHeadCSS(""), html)
	got := headsOnPages(pages, "HeadOne", "HeadTwo", "HeadThree")
	if want := []string{"HeadOne", "HeadTwo", "HeadThree"}; !slices.Equal(got, want) {
		t.Errorf("pages show %q, want %q", got, want)
	}
	for i, pg := range pages {
		if n := strings.Count(pageText(pg), "Head"); n != 1 {
			t.Errorf("page %d shows a running head %d times, want once", i+1, n)
		}
	}
	pages = renderHTMLPages(t, runningHeadCSS(", last"), html)
	got = headsOnPages(pages, "HeadOne", "HeadTwo", "HeadThree")
	if want := []string{"HeadOne", "HeadThree", "HeadThree"}; !slices.Equal(got, want) {
		t.Errorf("with last, pages show %q, want %q", got, want)
	}
}

// A running element and a positioned element in a table cell, directly among
// its blocks or inside one, come with the table to its page. Among the
// blocks of a cell they reached the table builder, which stopped.
func TestRunningElementInTableCell(t *testing.T) {
	for _, cell := range []string{
		`cell<div class="head">HeadT</div><div class="abs">AbsT</div>`,
		`<div>cell<div class="head">HeadT</div><div class="abs">AbsT</div></div>`,
	} {
		html := `<html><body><table><tr><td>` + cell + `</td></tr></table>
<p style="break-before: page">Next</p><div class="head">HeadEnd</div></body></html>`
		pages := renderHTMLPages(t, runningHeadCSS(", last")+`.abs { position: absolute; top: 3cm; left: 1cm; width: 3cm }`, html)
		if got, want := headsOnPages(pages, "HeadT", "HeadEnd"), []string{"HeadT", "HeadEnd"}; !slices.Equal(got, want) {
			t.Errorf("%s: pages show %q, want %q", cell, got, want)
		}
		if p := pageOf(pages, "AbsT"); p != 1 {
			t.Errorf("%s: positioned element on page %d, want 1", cell, p)
		}
	}
}

// A running element or positioned element at the start of a body whose child
// is set in columns stood alone before the first block, which spans the
// columns, and went to no page.
func TestRunningElementBeforeSpanner(t *testing.T) {
	html := `<html><body><div class="head">HeadOne</div><div class="abs">AbsOne</div><h1>Title</h1>
<div class="cols">` + shortParagraphs(120) + `</div></body></html>`
	css := runningHeadCSS("") + `.cols { column-count: 2 } .abs { position: absolute; top: 3cm; left: 1cm; width: 3cm }`
	pages := renderHTMLPages(t, css, html)
	if len(pages) < 2 {
		t.Fatalf("got %d pages, want at least 2", len(pages))
	}
	for i, got := range headsOnPages(pages, "HeadOne") {
		if got != "HeadOne" {
			t.Errorf("page %d shows %q, want HeadOne", i+1, got)
		}
	}
	if p := pageOf(pages, "AbsOne"); p != 1 {
		t.Errorf("positioned element on page %d, want 1", p)
	}
}

// A running element before a forced break to a page side goes with the block
// after the break, and the side still holds: the group starts with the
// running element now, which has no break of its own.
func TestRunningElementBeforeBreakRight(t *testing.T) {
	html := `<html><body><p>One</p><div class="head">HeadTwo</div><h1 style="break-before: right">Two</h1></body></html>`
	pages := renderHTMLPages(t, runningHeadCSS(""), html)
	if len(pages) != 3 || pageOf(pages, "Two") != 3 {
		t.Fatalf("got %d pages with Two on page %d, want 3 pages with Two on page 3", len(pages), pageOf(pages, "Two"))
	}
	if got, want := headsOnPages(pages, "HeadTwo"), []string{"", "", "HeadTwo"}; !slices.Equal(got, want) {
		t.Errorf("pages show %q, want %q", got, want)
	}
}
