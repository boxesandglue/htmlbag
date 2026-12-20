package htmlbag

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/frontend"
)

// renderForm renders html in the given format and returns the uncompressed
// PDF.
func renderForm(t *testing.T, format document.Format, html string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	fe, err := frontend.NewForWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	fe.Doc.CompressLevel = 0
	fe.Doc.Format = format
	cb, err := New(fe, NewCSSParserWithDefaults())
	if err != nil {
		t.Fatal(err)
	}
	if err := cb.InitPage(); err != nil {
		t.Fatal(err)
	}
	te, err := cb.HTMLToText(html)
	if err != nil {
		t.Fatal(err)
	}
	if err := cb.OutputPagesFromText(te); err != nil {
		t.Fatal(err)
	}
	err = fe.Finish()
	return buf.String(), err
}

func mustRenderForm(t *testing.T, html string) string {
	t.Helper()
	out, err := renderForm(t, document.Format{}, html)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// fieldObject returns the object of the field or group with the partial name.
func fieldObject(t *testing.T, out, name string) string {
	t.Helper()
	for _, obj := range strings.Split(out, "endobj") {
		if dictEntry(obj, "T") == "("+name+")" {
			return obj
		}
	}
	t.Fatalf("no field %q", name)
	return ""
}

// dictEntry returns the value of key in obj if it is on one line.
func dictEntry(obj, key string) string {
	m := regexp.MustCompile(`(?m)^\s*/` + key + ` (.*)$`).FindStringSubmatch(obj)
	if m == nil {
		return ""
	}
	return m[1]
}

func expectField(t *testing.T, out, name string, want map[string]string) {
	t.Helper()
	obj := fieldObject(t, out, name)
	for key, value := range want {
		if got := dictEntry(obj, key); got != value {
			t.Errorf("field %s: /%s is %q, want %q", name, key, got, value)
		}
	}
}

func TestTextControls(t *testing.T) {
	out := mustRenderForm(t, `<p><label for="i">Your name:</label>
<input id="i" name="name" value="Zoe" required maxlength="20" style="text-align: right">
<input type="password" name="pw" value="secret">
<input type="hidden" name="hidden" value="x"><input type="submit" value="Send">
<label>Note <textarea name="note" readonly>
one
two</textarea></label>
<input name="order.item.qty" disabled placeholder="Quantity"></p>`)
	expectField(t, out, "name", map[string]string{"FT": "/Tx", "V": "(Zoe)", "TU": "(Your name)", "Ff": "2", "MaxLen": "20", "Q": "2"})
	expectField(t, out, "pw", map[string]string{"FT": "/Tx", "V": "", "Ff": "8192"})
	expectField(t, out, "note", map[string]string{"FT": "/Tx", "V": `(one\ntwo)`, "TU": "(Note)", "Ff": "4097"})
	expectField(t, out, "qty", map[string]string{"TU": "(Quantity)", "Ff": "5"})
	if strings.Contains(out, "secret") {
		t.Error("the password is in the PDF")
	}
	if got := strings.Count(out, "/Subtype /Widget"); got != 4 {
		t.Errorf("%d widgets, want 4", got)
	}
}

func TestCheckControls(t *testing.T) {
	out := mustRenderForm(t, `<p><input type="checkbox" name="agree">
<input type="checkbox" name="topping" value="cheese" checked><input type="checkbox" name="topping" value="ham">
<input type="radio" name="size" value="s" checked aria-label="Small"><input type="radio" name="size" value="m" checked></p>
<fieldset><legend>Payment</legend><input type="radio" name="pay" value="card"></fieldset>`)
	expectField(t, out, "agree", map[string]string{"FT": "/Btn", "V": "/Off", "AS": "/Off"})
	// Check boxes with one name and several values are fields of their own.
	expectField(t, out, "cheese", map[string]string{"V": "/cheese", "AS": "/cheese"})
	expectField(t, out, "ham", map[string]string{"V": "/Off"})
	// Of two checked buttons the last one wins.
	expectField(t, out, "size", map[string]string{"FT": "/Btn", "V": "/m", "Subtype": ""})
	expectField(t, out, "pay", map[string]string{"V": "/Off", "TU": "(Payment)"})
	if got := strings.Count(out, "/Contents (Small)"); got != 1 {
		t.Errorf("label of a radio button is there %d times, want once", got)
	}
}

func TestSelectControls(t *testing.T) {
	out := mustRenderForm(t, `<p><select name="first"><option value="x" disabled>-</option><option value="de">Germany</option></select>
<select name="second"><optgroup label="EU"><option>Austria</option><option selected>France</option></optgroup></select>
<select name="list" multiple><option selected>a</option><option>b</option><option selected>c</option></select></p>`)
	expectField(t, out, "first", map[string]string{"FT": "/Ch", "V": "(de)", "Opt": "[ [ (x) (-) ] [ (de) (Germany) ] ]", "Ff": "131072"})
	expectField(t, out, "second", map[string]string{"V": "(France)", "Opt": "[ (Austria) (France) ]"})
	expectField(t, out, "list", map[string]string{"V": "[ (a) (c) ]", "I": "[ 0 2 ]", "Ff": "2097152"})
	// pdf.js needs a font with one byte per character in a list.
	if da := dictEntry(fieldObject(t, out, "list"), "DA"); !strings.HasPrefix(da, "(/Helv ") {
		t.Errorf("list has the font %s", da)
	}
}

func TestUnnamedControls(t *testing.T) {
	out := mustRenderForm(t, `<p><input><input id="byid"><input name="..a..b."></p>`)
	expectField(t, out, "unnamed-1", nil)
	expectField(t, out, "byid", nil)
	expectField(t, out, "b", nil)
}

// rectOf returns the width and height of the widget of a field.
func rectOf(t *testing.T, out, name string) (wd, ht float64) {
	t.Helper()
	var r [4]float64
	fields := strings.Fields(strings.Trim(dictEntry(fieldObject(t, out, name), "Rect"), "[]"))
	for i, f := range fields {
		r[i] = mustFloat(t, f)
	}
	return r[2] - r[0], r[3] - r[1]
}

// The box has the width and height of CSS with padding and border. The field
// in it reaches 2pt into the padding.
func TestFormControlSize(t *testing.T) {
	out := mustRenderForm(t, `<style>input { border: 1pt solid; padding: 5pt 10pt } div { width: 200pt }</style>
<p><input name="fixed" style="width: 100pt; height: 40pt"></p>
<div><input name="pct" style="width: 50%"></div>
<div><input name="block" style="display: block; width: 100%"></div>
<div><input name="capped" style="width: 150pt; max-width: 80pt"></div>
<table><tr><td style="width: 200pt; padding: 0"><input name="cell" style="width: 100%"></td></tr></table>`)
	for name, want := range map[string]float64{"fixed": 82, "pct": 82, "block": 182, "capped": 62, "cell": 182} {
		if got, _ := rectOf(t, out, name); got < want-.1 || got > want+.1 {
			t.Errorf("field %s is %.2fpt wide, want %.2fpt", name, got, want)
		}
	}
	if _, ht := rectOf(t, out, "fixed"); ht < 31.9 || ht > 32.1 {
		t.Errorf("field is %.2fpt high, want 32pt", ht)
	}
}

// The border and the background belong to the page: a viewer replaces all of a
// field when it is edited.
func TestFormControlBorderOnPage(t *testing.T) {
	out := mustRenderForm(t, `<p><input name="a" style="background-color: rgb(255,0,0); border: 1pt solid rgb(0,0,255)"></p>`)
	n := regexp.MustCompile(`/N (\d+) 0 R`).FindStringSubmatch(fieldObject(t, out, "a"))
	at := strings.Index(out, "\n"+n[1]+" 0 obj")
	ap := out[at : at+strings.Index(out[at:], "endobj")]
	if strings.Contains(ap, " rg") {
		t.Errorf("appearance has the colors of the box:\n%s", ap)
	}
	for _, col := range []string{"1 0 0 rg", "0 0 1 rg"} {
		if !strings.Contains(out, col) {
			t.Errorf("the color %s is missing", col)
		}
	}
}

func TestAppearanceNone(t *testing.T) {
	out := mustRenderForm(t, `<style>input { appearance: none }</style><p><input value="text"><input type="checkbox" checked></p>`)
	if strings.Contains(out, "/Widget") || strings.Contains(out, "/AcroForm") {
		t.Error("controls with appearance: none are form fields")
	}
}

// A field in the repeated head of a table is one field on every page.
func TestFormControlInTableHead(t *testing.T) {
	out := mustRenderForm(t, `<table><thead><tr><th><input name="year" value="2026"></th></tr></thead><tbody>`+
		strings.Repeat("<tr><td>row</td></tr>", 120)+`</tbody></table>`)
	kids := regexp.MustCompile(`\d+ 0 R`).FindAllString(dictEntry(fieldObject(t, out, "year"), "Kids"), -1)
	if len(kids) < 2 {
		t.Errorf("field has %d widgets, want one on each page", len(kids))
	}
}

func TestFormControlPDFUA(t *testing.T) {
	out, err := renderForm(t, document.FormatPDFUA, `<p>Name <input name="a" aria-label="Name"> end</p>`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "/S /Form") {
		t.Error("the field has no Form element")
	}
	if _, err = renderForm(t, document.FormatPDFUA, `<p><input name="a"></p>`); err == nil || !strings.Contains(err.Error(), "tooltip") {
		t.Errorf("a field without a label gives the error %v", err)
	}
}

func mustFloat(t *testing.T, s string) float64 {
	t.Helper()
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatal(err)
	}
	return f
}
