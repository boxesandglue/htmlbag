package htmlbag

import (
	"bytes"
	"strings"
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/frontend"
	"github.com/boxesandglue/textshape/ot"
)

// TestLengthUnits checks htmlbag#130: ex and ch are font-relative units
// (CSS Values 4 §6.1.1), half an em without a font, and an unknown unit is
// no length and gets a warning instead of becoming one em.
func TestLengthUnits(t *testing.T) {
	pt := bag.MustSP
	font := lengthContext{percent: pt("30pt"), em: pt("20pt"), rem: pt("12pt"),
		units: func() fontUnits { return fontUnits{ex: 0.4, ch: 0.6} }}
	noFont := font
	noFont.units = nil
	for _, tc := range []struct {
		name  string
		lc    lengthContext
		value string
		want  bag.ScaledPoint
		ok    bool
		warns bool
	}{
		{"ex", font, "0.5ex", pt("4pt"), true, false},
		{"negative ex", font, "-0.5ex", pt("-4pt"), true, false},
		{"ch", font, "2ch", pt("24pt"), true, false},
		{"ex without a font", noFont, "1ex", pt("10pt"), true, false},
		{"ch without a font", noFont, "1ch", pt("10pt"), true, false},
		{"em", font, "1.5em", pt("30pt"), true, false},
		{"rem", font, "2rem", pt("24pt"), true, false},
		{"percentage", font, "50%", pt("15pt"), true, false},
		{"absolute", font, "10pt", pt("10pt"), true, false},
		{"unknown unit", font, "3foo", 0, false, true},
		{"unreadable number", font, "1.2.3ex", 0, false, true},
		{"keyword", font, "auto", 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, restore := captureLog()
			defer restore()
			got, ok := tc.lc.length(tc.value)
			if ok != tc.ok || !near(got, tc.want) {
				t.Errorf("length(%q) = %s, %v, want %s, %v", tc.value, got, ok, tc.want, tc.ok)
			}
			if warned := strings.Contains(log.String(), "level=WARN"); warned != tc.warns {
				t.Errorf("warning %v, want %v: %s", warned, tc.warns, log)
			}
		})
	}
	// ParseRelativeSize keeps its result for a value it cannot read, but
	// no longer reads ex as one em.
	if got := ParseRelativeSize("-0.5ex", pt("20pt"), pt("12pt")); got != pt("-5pt") {
		t.Errorf("ParseRelativeSize(-0.5ex) = %s, want -5pt", got)
	}
}

// includedFace returns the regular face of a family of the bundled fonts.
func includedFace(t *testing.T, fe *frontend.Document, family string) *ot.Face {
	t.Helper()
	fs, err := fe.FindFontFamily(family).GetFontSource(400, frontend.FontStyleNormal)
	if err != nil {
		t.Fatal(err)
	}
	face, err := fe.LoadFace(fs)
	if err != nil {
		t.Fatal(err)
	}
	return face.OTFace()
}

// TestMeasureFontUnits checks the measures of the bundled fonts: the
// x-height they declare and the advance of the zero.
func TestMeasureFontUnits(t *testing.T) {
	fe, err := frontend.NewForWriter(&bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if err := LoadIncludedFonts(fe); err != nil {
		t.Fatal(err)
	}
	for family, want := range map[string]fontUnits{
		"serif":     {ex: 425.0 / 1024, ch: 579.0 / 1024},
		"sans":      {ex: 0.524, ch: 0.556},
		"monospace": {ex: 0.49, ch: 0.55},
	} {
		face := includedFace(t, fe, family)
		got := measureFontUnits(face)
		if got.ex != want.ex || got.ch != want.ch {
			t.Errorf("%s: %+v, want %+v", family, got, want)
		}
		// The height of the x, which a font without an x-height in its
		// OS/2 table gives, is close to the declared one.
		gid, _ := face.Cmap().Lookup('x')
		bb, _ := face.GlyphExtents(gid)
		if ratio := float64(bb.YMax) / float64(face.Upem()) / got.ex; ratio < 0.97 || ratio > 1.04 {
			t.Errorf("%s: the x is %.3f times the declared x-height", family, ratio)
		}
	}
	if got := measureFontUnits(nil); got != defaultFontUnits {
		t.Errorf("no face: %+v, want %+v", got, defaultFontUnits)
	}
}

// TestExInStyles checks that ex and ch refer to the element's first
// available font, and in font-size to the parent's.
func TestExInStyles(t *testing.T) {
	fe, err := frontend.NewForWriter(&bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if err := LoadIncludedFonts(fe); err != nil {
		t.Fatal(err)
	}
	pt := bag.MustSP
	serif := fe.FindFontFamily("serif")
	parent := &FormattingStyles{DefaultFontSize: pt("10pt"), Fontsize: pt("20pt"), fontfamily: serif, Fontweight: 400}
	parent.fontUnits = newFontUnits(fe, serif, 400, frontend.FontStyleNormal)

	ih := parent.Clone()
	if err := StylesToStyles(ih, resolveCSSText("vertical-align: -0.5ex; margin-left: 2ch; margin-right: 3foo"), fe, parent.Fontsize); err != nil {
		t.Fatal(err)
	}
	// CrimsonPro: x-height 425, zero 579 of 1024 units.
	if want := pt("-4.150390625pt"); !near(ih.yoffset, want) {
		t.Errorf("vertical-align: -0.5ex gives %s, want %s", ih.yoffset, want)
	}
	if want := pt("22.6171875pt"); !near(ih.marginLeft, want) {
		t.Errorf("margin-left: 2ch gives %s, want %s", ih.marginLeft, want)
	}
	if ih.marginRight != 0 {
		t.Errorf("margin-right: 3foo gives %s, want it ignored", ih.marginRight)
	}

	// A font of its own: ex in font-size is the parent's (serif), in the
	// margin the element's (sans, x-height 0.524 em).
	ih = parent.Clone()
	if err := StylesToStyles(ih, resolveCSSText("font-family: sans-serif; font-size: 2ex; margin-top: 1ex"), fe, parent.Fontsize); err != nil {
		t.Fatal(err)
	}
	if want := pt("16.6015625pt"); !near(ih.Fontsize, want) {
		t.Errorf("font-size: 2ex gives %s, want %s", ih.Fontsize, want)
	}
	if want := bag.MultiplyFloat(ih.Fontsize, 0.524); !near(ih.marginTop, want) {
		t.Errorf("margin-top: 1ex gives %s, want %s", ih.marginTop, want)
	}
}

// TestExLowersInlineText is the case of htmlbag#130, the E of the TeX logo
// lowered by half an ex.
func TestExLowersInlineText(t *testing.T) {
	cb := floatBuilder(t)
	te, err := cb.HTMLToText(`<!DOCTYPE html><html><body style="font-size: 20pt"><p>T<span style="vertical-align: -0.5ex">E</span>X</p></body></html>`)
	if err != nil {
		t.Fatal(err)
	}
	var shift bag.ScaledPoint
	var find func(te *frontend.Text)
	find = func(te *frontend.Text) {
		for _, itm := range te.Items {
			if c, ok := itm.(*frontend.Text); ok {
				if len(c.Items) == 1 && c.Items[0] == "E" {
					shift, _ = c.Settings[frontend.SettingYOffset].(bag.ScaledPoint)
				}
				find(c)
			}
		}
	}
	find(te)
	// The default serif, CrimsonPro, has an x-height of 425/1024 em.
	if want := bag.MustSP("-4.150390625pt"); !near(shift, want) {
		t.Errorf("the E is shifted by %s, want %s", shift, want)
	}
}
