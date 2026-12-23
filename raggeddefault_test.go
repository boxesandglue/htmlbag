package htmlbag

import (
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/frontend"
)

// Ragged text gets finite edge stretch by default, 2em of its own font, and
// a hyphen penalty of 500, so it evens out its edge and hyphenates where a
// line would leave a hole. none, hyphens: none and justified text keep the
// infinite stretch and TeX's hyphen penalty.
func TestRaggedStretchDefault(t *testing.T) {
	for _, tc := range []struct {
		name, css string
		stretch   any // nil: not set
		penalty   any // nil: not set
	}{
		{"default", `p { font-size: 10pt }`, bag.MustSP("20pt"), raggedHyphenPenalty},
		{"em of the paragraph", `body { font-size: 10pt } p { font-size: 20pt }`, bag.MustSP("40pt"), raggedHyphenPenalty},
		{"auto", `body { -bag-ragged-stretch: 1cm } p { font-size: 10pt; -bag-ragged-stretch: auto }`, bag.MustSP("20pt"), raggedHyphenPenalty},
		{"length", `p { -bag-ragged-stretch: 30pt }`, bag.MustSP("30pt"), raggedHyphenPenalty},
		{"centered", `p { font-size: 10pt; text-align: center }`, bag.MustSP("20pt"), raggedHyphenPenalty},
		{"declared penalty wins", `p { font-size: 10pt; -bag-linebreak-hyphen-penalty: 100 }`, bag.MustSP("20pt"), 100},
		{"none", `p { -bag-ragged-stretch: none }`, nil, nil},
		{"hyphens none", `p { hyphens: none }`, nil, nil},
		{"hyphens manual", `p { font-size: 10pt; hyphens: manual }`, bag.MustSP("20pt"), raggedHyphenPenalty},
		{"justified", `p { text-align: justify }`, nil, nil},
		{"justified last line", `p { text-align-last: justify }`, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, te := hscaleText(t, tc.css, "text")
			p := holderOf(te, "text")
			if p == nil {
				t.Fatal("no Text holds the paragraph's string")
			}
			st := p.Settings[frontend.SettingRaggedStretch]
			pen := p.Settings[frontend.SettingHyphenPenalty]
			if st != tc.stretch || pen != tc.penalty {
				t.Errorf("ragged stretch %v, hyphen penalty %v; want %v, %v", st, pen, tc.stretch, tc.penalty)
			}
		})
	}
}

// holderOf returns the deepest Text that holds the string s as an item: the
// paragraph's own settings, unlike an ancestor's.
func holderOf(te *frontend.Text, s string) *frontend.Text {
	var found *frontend.Text
	for _, itm := range te.Items {
		switch v := itm.(type) {
		case string:
			if v == s {
				found = te
			}
		case *frontend.Text:
			if f := holderOf(v, s); f != nil {
				found = f
			}
		}
	}
	return found
}
