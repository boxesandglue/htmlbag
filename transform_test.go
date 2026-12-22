package htmlbag

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/document"
)

func matrixNear(a, b [6]float64) bool {
	for i := range a {
		if math.Abs(a[i]-b[i]) > 1e-9 {
			return false
		}
	}
	return true
}

// The functions compose from left to right, the last acts first;
// percentages of translate refer to the border box, here 100pt × 20pt.
func TestParseTransform(t *testing.T) {
	lengths := lengthContext{percent: bag.MustSP("10pt"), em: bag.MustSP("10pt"), rem: bag.MustSP("10pt")}
	wd, ht := bag.MustSP("100pt"), bag.MustSP("20pt")
	for _, tc := range []struct {
		in   string
		want [6]float64
	}{
		{"rotate(90deg)", [6]float64{0, 1, -1, 0, 0, 0}},
		{"rotate(0.25turn)", [6]float64{0, 1, -1, 0, 0, 0}},
		{"rotate(100grad)", [6]float64{0, 1, -1, 0, 0, 0}},
		{"rotateZ(90deg)", [6]float64{0, 1, -1, 0, 0, 0}},
		{"translate(10pt, 50%)", [6]float64{1, 0, 0, 1, 10, 10}},
		{"translate(1em)", [6]float64{1, 0, 0, 1, 10, 0}},
		{"translateX(10%) translateY(-5pt)", [6]float64{1, 0, 0, 1, 10, -5}},
		{"translate(10pt, 0) rotate(90deg)", [6]float64{0, 1, -1, 0, 10, 0}},
		{"rotate(90deg) translate(10pt, 0)", [6]float64{0, 1, -1, 0, 0, 10}},
		{"scale(2)", [6]float64{2, 0, 0, 2, 0, 0}},
		{"scale(2, 3)", [6]float64{2, 0, 0, 3, 0, 0}},
		{"scaleX(50%)", [6]float64{0.5, 0, 0, 1, 0, 0}},
		{"scaleY(3)", [6]float64{1, 0, 0, 3, 0, 0}},
		{"skewX(45deg)", [6]float64{1, 0, 1, 1, 0, 0}},
		{"skewY(45deg)", [6]float64{1, 1, 0, 1, 0, 0}},
		{"MATRIX(1, 2, 3, 4, 5, 6)", [6]float64{1, 2, 3, 4, 5, 6}},
		{"matrix(1 2 3 4 5 6)", [6]float64{1, 2, 3, 4, 5, 6}},
	} {
		tr, ok := parseTransform(tc.in, lengths)
		if !ok {
			t.Errorf("parseTransform(%q) failed", tc.in)
			continue
		}
		if got := tr.boxTransform(wd, ht).Matrix; !matrixNear(got, tc.want) {
			t.Errorf("parseTransform(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	for _, in := range []string{"none", "", "rotate(10)", "translate(10)", "translate3d(1pt, 2pt, 3pt)", "rotateX(10deg)", "spin(3deg)", "rotate(10deg", "rotate(1deg, 2deg)", "scale(big)"} {
		if tr, ok := parseTransform(in, lengths); ok || tr != nil {
			t.Errorf("parseTransform(%q) = %v, want nothing", in, tr)
		}
	}
}

func TestParseTransformOrigin(t *testing.T) {
	lengths := lengthContext{percent: bag.MustSP("10pt"), em: bag.MustSP("10pt"), rem: bag.MustSP("10pt")}
	wd, ht := bag.MustSP("100pt"), bag.MustSP("20pt")
	for _, tc := range []struct {
		in   string
		x, y string
	}{
		{"left top", "0pt", "0pt"},
		{"top left", "0pt", "0pt"},
		{"right", "100pt", "10pt"},
		{"bottom", "50pt", "20pt"},
		{"10pt 25%", "10pt", "5pt"},
		{"center bottom 5pt", "50pt", "20pt"},
		{"bottom right", "100pt", "20pt"},
	} {
		o, ok := parseTransformOrigin(tc.in, lengths)
		if !ok {
			t.Errorf("parseTransformOrigin(%q) failed", tc.in)
			continue
		}
		if x, y := o[0].resolve(wd), o[1].resolve(ht); x != bag.MustSP(tc.x) || y != bag.MustSP(tc.y) {
			t.Errorf("parseTransformOrigin(%q) = %s, %s, want %s, %s", tc.in, x, y, tc.x, tc.y)
		}
	}
	for _, in := range []string{"", "left right", "top bottom", "1pt 2pt 3pt 4pt", "middle"} {
		if _, ok := parseTransformOrigin(in, lengths); ok {
			t.Errorf("parseTransformOrigin(%q) succeeded", in)
		}
	}
}

// cmMatrices returns the operands of the cm operators in out that are not
// the placement of a rule or an image (no scale, skew or turn).
var cmRE = regexp.MustCompile(`q ((?:\S+ ){6})cm\n`)

func turnedCMs(out string) []string {
	var cms []string
	for _, m := range cmRE.FindAllStringSubmatch(out, -1) {
		if !strings.HasPrefix(m[1], "1 0 0 1 ") {
			cms = append(cms, strings.TrimSpace(m[1]))
		}
	}
	return cms
}

// A transform applies to blocks, also without a border or background, to
// tables, images, inline SVG and inline-blocks. An inline element is not
// transformable.
func TestTransformElements(t *testing.T) {
	for _, tc := range []struct {
		name, html string
		turned     int
	}{
		{"block", `<div style="transform: rotate(90deg)">Text</div>`, 1},
		{"block with border", `<div style="transform: rotate(90deg); border: 1pt solid black; padding: 2pt">Text</div>`, 1},
		{"table", `<table style="transform: rotate(90deg)"><tr><td>A</td></tr></table>`, 1},
		{"inline svg", `<p>a <svg width="20" height="10" style="transform: rotate(90deg)"><rect width="20" height="10"/></svg> b</p>`, 1},
		{"span", `<p>a <span style="transform: rotate(90deg)">b</span> c</p>`, 0},
		{"inline-block", `<p>a <span style="display: inline-block; transform: rotate(90deg)">b</span> c</p>`, 1},
		{"identity", `<div style="transform: rotate(0deg)">Text</div>`, 0},
		{"not inherited", `<div style="transform: rotate(90deg)"><p>a</p><p>b</p></div>`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := renderOpacityPDF(t, tc.html)
			if got := len(turnedCMs(out)); got != tc.turned {
				t.Errorf("%d transformations, want %d:\n%v", got, tc.turned, turnedCMs(out))
			}
		})
	}
}

// halfTurnFixpoint renders a 100pt × 20pt block turned by half with the
// given transform-origin and returns the point the turn keeps, (e/2, f/2)
// of its cm. Text stays text inside the transformation.
func halfTurnFixpoint(t *testing.T, origin string) (float64, float64) {
	t.Helper()
	out := renderOpacityPDF(t, `<div style="transform: rotate(180deg); `+origin+` width: 100pt; height: 20pt">Text</div>`)
	cms := turnedCMs(out)
	if len(cms) != 1 {
		t.Fatalf("transformations %v, want one", cms)
	}
	var m [6]float64
	for i, f := range strings.Fields(cms[0]) {
		v, err := strconv.ParseFloat(f, 64)
		if err != nil {
			t.Fatal(err)
		}
		m[i] = v
	}
	if m[0] != -1 || m[3] != -1 {
		t.Fatalf("cm %s is not a half turn", cms[0])
	}
	rest := out[strings.Index(out, "q "+cms[0]+" cm"):]
	end := strings.Index(rest, "\nQ\n")
	if end < 0 || !regexp.MustCompile(`T[Jj]`).MatchString(rest[:end]) {
		t.Errorf("no text inside the transformation:\n%s", rest)
	}
	return m[4] / 2, m[5] / 2
}

// The default origin is the center of the border box, transform-origin
// moves it.
func TestTransformOrigin(t *testing.T) {
	cx, cy := halfTurnFixpoint(t, "")
	lx, ly := halfTurnFixpoint(t, "transform-origin: left top;")
	if math.Abs(cx-lx-50) > 0.01 || math.Abs(ly-cy-10) > 0.01 {
		t.Errorf("center (%g, %g) is not 50pt right of and 10pt below the corner (%g, %g)", cx, cy, lx, ly)
	}
}

// An inline SVG whose width is a percentage is sized once the width of its
// paragraph is known. Its transform is then computed for that size, not for
// the placeholder it starts as: the default origin is the center of the box.
func TestTransformOfAPercentageSVG(t *testing.T) {
	vl := buildHTML(t, floatBuilder(t), `<p><svg width="50%" viewBox="0 0 20 10" style="transform: rotate(90deg)"><rect width="20" height="10"/></svg></p>`)
	svg := findSVGWrapperInVList(vl.List)
	if svg == nil {
		t.Fatal("no inline svg")
	}
	if svg.Width != bag.MustSP("100pt") {
		t.Fatalf("width %s, want 100pt", svg.Width)
	}
	tr, ok := svg.Attributes[document.Transform].(document.BoxTransform)
	if !ok {
		t.Fatal("no transform")
	}
	if tr.OriginX != svg.Width/2 || tr.OriginY != (svg.Height+svg.Depth)/2 {
		t.Errorf("origin %s, %s, want the center of %s × %s", tr.OriginX, tr.OriginY, svg.Width, svg.Height+svg.Depth)
	}
}
