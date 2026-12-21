package htmlbag

import (
	"strconv"
	"strings"
	"sync"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/frontend"
	"github.com/boxesandglue/textshape/ot"
)

// fontUnits are the font-relative units ex and ch of a face as fractions of
// its em (CSS Values 4 §6.1.1): the x-height and the advance of the digit
// zero.
type fontUnits struct {
	ex, ch float64
}

// defaultFontUnits are what CSS Values 4 §6.1.1 assumes when the measure is
// impossible or impractical to determine: half an em for both.
var defaultFontUnits = fontUnits{ex: 0.5, ch: 0.5}

// measureFontUnits returns the ex and ch of face. The x-height is the one
// the font declares in its OS/2 table (version 2 and later), else the height
// of the glyph "x". The ch is the advance of the glyph "0". A measure the
// face cannot give is the default. A variable font gives the measures of
// its default instance.
func measureFontUnits(face *ot.Face) fontUnits {
	u := defaultFontUnits
	if face == nil || face.Upem() == 0 {
		return u
	}
	upem := float64(face.Upem())
	glyph := func(r rune) (ot.GlyphID, bool) {
		cmap := face.Cmap()
		if cmap == nil {
			return 0, false
		}
		return cmap.Lookup(ot.Codepoint(r))
	}
	if xh, ok := declaredXHeight(face); ok {
		u.ex = float64(xh) / upem
	} else if gid, ok := glyph('x'); ok {
		if bb, ok := face.GlyphExtents(gid); ok && bb.YMax > 0 {
			u.ex = float64(bb.YMax) / upem
		}
	}
	if gid, ok := glyph('0'); ok {
		if adv := face.HorizontalAdvance(gid); adv > 0 {
			u.ch = float64(adv) / upem
		}
	}
	return u
}

// declaredXHeight returns the sxHeight of the OS/2 table of face, which the
// table has from version 2 on. ot.Face.XHeight cannot tell it from its
// fallback, half the ascender.
func declaredXHeight(face *ot.Face) (int16, bool) {
	if face.Font == nil {
		return 0, false
	}
	data, err := face.Font.TableData(ot.TagOS2)
	if err != nil {
		return 0, false
	}
	os2, err := ot.ParseOS2(data)
	if err != nil || os2.Version < 2 || os2.SxHeight <= 0 {
		return 0, false
	}
	return os2.SxHeight, true
}

// newFontUnits returns a function that measures ex and ch of the first
// available font of an element, the face that family has for weight and
// style. The face is loaded at the first call, so only an element with an
// ex or a ch length loads it, and the result is kept for later calls.
func newFontUnits(df *frontend.Document, family *frontend.FontFamily, weight frontend.FontWeight, style frontend.FontStyle) func() fontUnits {
	return sync.OnceValue(func() fontUnits {
		if df == nil || family == nil {
			return defaultFontUnits
		}
		fs, err := family.GetFontSource(weight, style)
		if err != nil {
			bag.Logger.Warn("cannot find the face for ex and ch, using half an em", "family", family.Name, "error", err)
			return defaultFontUnits
		}
		face, err := df.LoadFace(fs)
		if err != nil {
			bag.Logger.Warn("cannot load the face for ex and ch, using half an em", "family", family.Name, "error", err)
			return defaultFontUnits
		}
		return measureFontUnits(face.OTFace())
	})
}

// lengthContext is what the relative lengths of a value refer to.
type lengthContext struct {
	// percent is the base of a percentage.
	percent bag.ScaledPoint
	// em is the font size an em refers to, rem the one of the root
	// element.
	em, rem bag.ScaledPoint
	// units gives ex and ch of the font, as fractions of em. Without it
	// they are half an em.
	units func() fontUnits
}

// fontUnits returns ex and ch of the font of lc.
func (lc lengthContext) fontUnits() fontUnits {
	if lc.units == nil {
		return defaultFontUnits
	}
	return lc.units()
}

// length reads a CSS length: a percentage, a length in em, rem, ex or ch, an
// absolute length, a plain number (a multiple of the em) or a keyword of
// font-size. ok is false for anything else, which CSS ignores (CSS Syntax 3
// §8). A value that starts like a number but has an unknown unit, or a
// number that cannot be read, is logged as a warning.
func (lc lengthContext) length(v string) (bag.ScaledPoint, bool) {
	v = strings.TrimSpace(v)
	// The bit sizes and the arithmetic are those ParseRelativeSize always
	// had, so the output of a length without ex or ch stays the same to the
	// last scaled point.
	factor := func(num string, bitSize int, msg string) (float64, bool) {
		f, err := strconv.ParseFloat(num, bitSize)
		if err != nil {
			bag.Logger.Warn(msg, "value", v)
			return 0, false
		}
		return f, true
	}
	if num, ok := strings.CutSuffix(v, "%"); ok {
		f, ok := factor(num, 64, "cannot read a percentage, the value is ignored")
		return bag.MultiplyFloat(lc.percent, f/100), ok
	}
	// rem before em: "1rem" ends in "em" as well.
	for _, unit := range []string{"rem", "em", "ex", "ch"} {
		num, ok := strings.CutSuffix(v, unit)
		if !ok {
			continue
		}
		f, ok := factor(num, 32, "cannot read the number of a length, the value is ignored")
		if !ok {
			return 0, false
		}
		switch unit {
		case "rem":
			return bag.ScaledPoint(float64(lc.rem) * f), true
		case "em":
			return bag.ScaledPoint(float64(lc.em) * f), true
		case "ex":
			return bag.ScaledPoint(float64(lc.em) * f * lc.fontUnits().ex), true
		default:
			return bag.ScaledPoint(float64(lc.em) * f * lc.fontUnits().ch), true
		}
	}
	if sp, err := bag.SP(v); err == nil {
		return sp, true
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		return bag.ScaledPointFromFloat(lc.em.ToPT() * f), true
	}
	switch v {
	case "larger":
		return bag.ScaledPointFromFloat(lc.em.ToPT() * 1.2), true
	case "smaller":
		return bag.ScaledPointFromFloat(lc.em.ToPT() / 1.2), true
	case "xx-small":
		return bag.ScaledPointFromFloat(tenptflt / 1.2 / 1.2 / 1.2), true
	case "x-small":
		return bag.ScaledPointFromFloat(tenptflt / 1.2 / 1.2), true
	case "small":
		return bag.ScaledPointFromFloat(tenptflt / 1.2), true
	case "medium":
		return tenpt, true
	case "large":
		return bag.ScaledPointFromFloat(tenptflt * 1.2), true
	case "x-large":
		return bag.ScaledPointFromFloat(tenptflt * 1.2 * 1.2), true
	case "xx-large":
		return bag.ScaledPointFromFloat(tenptflt * 1.2 * 1.2 * 1.2), true
	case "xxx-large":
		return bag.ScaledPointFromFloat(tenptflt * 1.2 * 1.2 * 1.2 * 1.2), true
	}
	if v != "" && strings.ContainsRune("+-.0123456789", rune(v[0])) {
		bag.Logger.Warn("unknown unit in a length, the value is ignored", "value", v)
	}
	return 0, false
}

// isFontRelative reports whether the length v depends on the font, so it
// has to be resolved while the font of its element is known.
func isFontRelative(v string) bool {
	for _, unit := range []string{"em", "ex", "ch"} {
		if strings.HasSuffix(v, unit) {
			return true
		}
	}
	return false
}

// lengths returns the context of the lengths of the element with the
// styles ih: em and a percentage refer to its font size, ex and ch to its
// first available font.
func (ih *FormattingStyles) lengths() lengthContext {
	return lengthContext{percent: ih.Fontsize, em: ih.Fontsize, rem: ih.DefaultFontSize, units: ih.fontUnits}
}
