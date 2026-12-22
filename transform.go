package htmlbag

import (
	"math"
	"strconv"
	"strings"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	"github.com/boxesandglue/boxesandglue/backend/document"
	"github.com/boxesandglue/boxesandglue/backend/node"
	"github.com/boxesandglue/boxesandglue/frontend"
)

// settingTransform carries the transform of an element (*cssTransform) to the
// place where its box is built, as settingTransparency does for opacity.
const settingTransform frontend.SettingType = -15

// boxLength is a length-percentage whose percentage refers to the border box
// of the element: abs plus pct percent of the width or height.
type boxLength struct {
	abs bag.ScaledPoint
	pct float64
}

func (bl boxLength) resolve(ref bag.ScaledPoint) bag.ScaledPoint {
	return bl.abs + bag.MultiplyFloat(ref, bl.pct/100)
}

// transformStep is one function of a transform list: a fixed matrix, or a
// translation whose percentages wait for the box.
type transformStep struct {
	matrix    [6]float64
	translate bool
	tx, ty    boxLength
}

// cssTransform is the transform of an element with its transform-origin (CSS
// Transforms 1). The functions compose from left to right, the last one acts
// on the box first.
type cssTransform struct {
	steps            []transformStep
	originX, originY boxLength
}

// defaultOrigin is the initial value of transform-origin, 50% 50%.
var defaultOrigin = [2]boxLength{{pct: 50}, {pct: 50}}

// affine2D is a matrix as the operands of CSS matrix(): a point (x, y) goes
// to (a·x + c·y + e, b·x + d·y + f).
type affine2D [6]float64

// then returns the transformation that applies m first and n afterwards.
func (m affine2D) then(n affine2D) affine2D {
	return affine2D{
		m[0]*n[0] + m[1]*n[2],
		m[0]*n[1] + m[1]*n[3],
		m[2]*n[0] + m[3]*n[2],
		m[2]*n[1] + m[3]*n[3],
		m[4]*n[0] + m[5]*n[2] + n[4],
		m[4]*n[1] + m[5]*n[3] + n[5],
	}
}

// boxTransform returns the transformation of t for a border box of wd × ht.
func (t *cssTransform) boxTransform(wd, ht bag.ScaledPoint) document.BoxTransform {
	acc := affine2D{1, 0, 0, 1, 0, 0}
	for _, s := range t.steps {
		m := affine2D(s.matrix)
		if s.translate {
			m = affine2D{1, 0, 0, 1, s.tx.resolve(wd).ToPT(), s.ty.resolve(ht).ToPT()}
		}
		acc = m.then(acc)
	}
	return document.BoxTransform{
		Matrix:  acc,
		OriginX: t.originX.resolve(wd),
		OriginY: t.originY.resolve(ht),
	}
}

// setTransformAttribute sets the document.Transform of a node in attrs from t
// for a border box of wd × ht.
func setTransformAttribute(attrs node.H, t *cssTransform, wd, ht bag.ScaledPoint) {
	if t == nil || attrs == nil {
		return
	}
	attrs[document.Transform] = t.boxTransform(wd, ht)
}

// setTransform gives vl, the border box of the element, its transform.
func (hv HTMLValues) setTransform(vl *node.VList) {
	if hv.transform == nil {
		return
	}
	if vl.Attributes == nil {
		vl.Attributes = node.H{}
	}
	setTransformAttribute(vl.Attributes, hv.transform, vl.Width, vl.Height+vl.Depth)
}

// withTransform returns ftv, which formats a replaced element, so that the
// VList it makes has the transform of the element, see withOpacity.
func withTransform(ftv frontend.FormatToVList, t *cssTransform) frontend.FormatToVList {
	if t == nil {
		return ftv
	}
	return func(wd bag.ScaledPoint) (*node.VList, error) {
		vl, err := ftv(wd)
		if err == nil && vl != nil {
			if vl.Attributes == nil {
				vl.Attributes = node.H{}
			}
			setTransformAttribute(vl.Attributes, t, vl.Width, vl.Height+vl.Depth)
		}
		return vl, err
	}
}

// elementTransform returns the transform of the element with the styles ih,
// with its transform-origin, or nil.
func (ih *FormattingStyles) elementTransform() *cssTransform {
	if ih.transform == nil {
		return nil
	}
	t := *ih.transform
	origin := defaultOrigin
	if ih.transformOrigin != nil {
		origin = *ih.transformOrigin
	}
	t.originX, t.originY = origin[0], origin[1]
	return &t
}

// parseTransform reads the value of transform. It returns nil and false for
// none, nil and false with a warning for a value it cannot read, which CSS
// ignores as a whole. 3D functions are not supported.
func parseTransform(v string, lengths lengthContext) (*cssTransform, bool) {
	v = strings.TrimSpace(v)
	if v == "" || strings.EqualFold(v, "none") {
		return nil, false
	}
	invalid := func(msg string) (*cssTransform, bool) {
		bag.Logger.Warn(msg, "property", "transform", "value", v)
		return nil, false
	}
	t := &cssTransform{}
	rest := v
	for {
		rest = strings.TrimSpace(rest)
		if rest == "" {
			break
		}
		open := strings.IndexByte(rest, '(')
		if open <= 0 {
			return invalid("transform needs a list of functions, the value is ignored")
		}
		closing := strings.IndexByte(rest, ')')
		if closing < open {
			return invalid("transform function without a closing parenthesis, the value is ignored")
		}
		name := strings.ToLower(strings.TrimSpace(rest[:open]))
		args := splitTransformArgs(rest[open+1 : closing])
		rest = rest[closing+1:]
		step, ok, msg := transformFunction(name, args, lengths)
		if !ok {
			return invalid(msg)
		}
		t.steps = append(t.steps, step)
	}
	if len(t.steps) == 0 {
		return nil, false
	}
	return t, true
}

// splitTransformArgs splits the arguments of a transform function at commas
// or, without commas, at white space.
func splitTransformArgs(s string) []string {
	var args []string
	if strings.Contains(s, ",") {
		for a := range strings.SplitSeq(s, ",") {
			args = append(args, strings.TrimSpace(a))
		}
	} else {
		args = strings.Fields(s)
	}
	return args
}

// threeD are the functions of CSS Transforms 2 that move out of the plane.
var threeD = map[string]bool{
	"matrix3d": true, "translate3d": true, "translatez": true, "scale3d": true, "scalez": true,
	"rotate3d": true, "rotatex": true, "rotatey": true, "perspective": true,
}

// transformFunction returns the step of the function name with args. msg says
// what is wrong if ok is false.
func transformFunction(name string, args []string, lengths lengthContext) (transformStep, bool, string) {
	fail := func(msg string) (transformStep, bool, string) { return transformStep{}, false, msg }
	count := func(lo, hi int) bool { return len(args) >= lo && len(args) <= hi }
	if threeD[name] {
		return fail("3D transform functions are not supported, the transform is ignored")
	}
	switch name {
	case "matrix":
		if !count(6, 6) {
			return fail("matrix() needs six numbers, the transform is ignored")
		}
		var m [6]float64
		for i, a := range args {
			f, err := strconv.ParseFloat(a, 64)
			if err != nil {
				return fail("matrix() needs six numbers, the transform is ignored")
			}
			m[i] = f
		}
		return transformStep{matrix: m}, true, ""
	case "translate", "translatex", "translatey":
		if name == "translate" && !count(1, 2) || name != "translate" && !count(1, 1) {
			return fail("wrong number of arguments for " + name + "(), the transform is ignored")
		}
		var ls [2]boxLength
		for i, a := range args {
			l, ok := transformLength(a, lengths)
			if !ok {
				return fail("translate needs lengths or percentages, the transform is ignored")
			}
			ls[i] = l
		}
		switch name {
		case "translatex":
			return transformStep{translate: true, tx: ls[0]}, true, ""
		case "translatey":
			return transformStep{translate: true, ty: ls[0]}, true, ""
		}
		return transformStep{translate: true, tx: ls[0], ty: ls[1]}, true, ""
	case "scale", "scalex", "scaley":
		if name == "scale" && !count(1, 2) || name != "scale" && !count(1, 1) {
			return fail("wrong number of arguments for " + name + "(), the transform is ignored")
		}
		var f [2]float64
		for i, a := range args {
			n, ok := scaleFactor(a)
			if !ok {
				return fail("scale needs numbers or percentages, the transform is ignored")
			}
			f[i] = n
		}
		switch {
		case name == "scalex":
			f[1] = 1
		case name == "scaley":
			f[0], f[1] = 1, f[0]
		case len(args) == 1:
			f[1] = f[0]
		}
		return transformStep{matrix: [6]float64{f[0], 0, 0, f[1], 0, 0}}, true, ""
	case "rotate", "rotatez":
		if !count(1, 1) {
			return fail("rotate() needs one angle, the transform is ignored")
		}
		a, ok := parseAngle(args[0])
		if !ok {
			return fail("rotate() needs an angle, the transform is ignored")
		}
		sin, cos := math.Sincos(a)
		return transformStep{matrix: [6]float64{cos, sin, -sin, cos, 0, 0}}, true, ""
	case "skew", "skewx", "skewy":
		if name == "skew" && !count(1, 2) || name != "skew" && !count(1, 1) {
			return fail("wrong number of arguments for " + name + "(), the transform is ignored")
		}
		var a [2]float64
		for i, s := range args {
			r, ok := parseAngle(s)
			if !ok {
				return fail("skew needs angles, the transform is ignored")
			}
			a[i] = r
		}
		if name == "skewy" {
			a[0], a[1] = 0, a[0]
		}
		return transformStep{matrix: [6]float64{1, math.Tan(a[1]), math.Tan(a[0]), 1, 0, 0}}, true, ""
	}
	return fail("unknown transform function, the transform is ignored")
}

// transformLength reads a length or a percentage of the border box. A
// number without a unit is a length only if it is zero.
func transformLength(v string, lengths lengthContext) (boxLength, bool) {
	if num, ok := strings.CutSuffix(v, "%"); ok {
		f, err := strconv.ParseFloat(num, 64)
		return boxLength{pct: f}, err == nil
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		return boxLength{}, f == 0
	}
	l, ok := lengths.length(v)
	return boxLength{abs: l}, ok
}

// scaleFactor reads a number or a percentage.
func scaleFactor(v string) (float64, bool) {
	if num, ok := strings.CutSuffix(v, "%"); ok {
		f, err := strconv.ParseFloat(num, 64)
		return f / 100, err == nil
	}
	f, err := strconv.ParseFloat(v, 64)
	return f, err == nil
}

// parseAngle reads an angle in deg, grad, rad or turn, or a plain 0, and
// returns it in radians.
func parseAngle(v string) (float64, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	// grad before rad: "1grad" ends in "rad" as well.
	for _, u := range []struct {
		unit   string
		factor float64
	}{{"deg", math.Pi / 180}, {"grad", math.Pi / 200}, {"rad", 1}, {"turn", 2 * math.Pi}} {
		if num, ok := strings.CutSuffix(v, u.unit); ok {
			f, err := strconv.ParseFloat(num, 64)
			return f * u.factor, err == nil
		}
	}
	f, err := strconv.ParseFloat(v, 64)
	return 0, err == nil && f == 0
}

// parseTransformOrigin reads the value of transform-origin: one or two
// keywords, lengths or percentages for x and y, and a z length, which is
// ignored. ok is false with a warning for a value it cannot read.
func parseTransformOrigin(v string, lengths lengthContext) ([2]boxLength, bool) {
	fields := strings.Fields(strings.ToLower(v))
	invalid := func() ([2]boxLength, bool) {
		bag.Logger.Warn("cannot read transform-origin, the value is ignored", "value", v)
		return defaultOrigin, false
	}
	if len(fields) == 0 || len(fields) > 3 {
		return invalid()
	}
	keyword := map[string]boxLength{
		"left": {pct: 0}, "center": {pct: 50}, "right": {pct: 100},
		"top": {pct: 0}, "bottom": {pct: 100},
	}
	vertical := func(s string) bool { return s == "top" || s == "bottom" }
	horizontal := func(s string) bool { return s == "left" || s == "right" }
	value := func(s string) (boxLength, bool) {
		if k, ok := keyword[s]; ok {
			return k, true
		}
		return transformLength(s, lengths)
	}
	xy := fields
	if len(xy) == 3 {
		xy = xy[:2]
	}
	if len(xy) == 1 {
		if vertical(xy[0]) {
			xy = []string{"center", xy[0]}
		} else {
			xy = []string{xy[0], "center"}
		}
	}
	// Keywords may come in either order: "top left".
	if vertical(xy[0]) || horizontal(xy[1]) {
		xy = []string{xy[1], xy[0]}
	}
	if vertical(xy[0]) || horizontal(xy[1]) {
		return invalid()
	}
	x, okX := value(xy[0])
	y, okY := value(xy[1])
	if !okX || !okY {
		return invalid()
	}
	return [2]boxLength{x, y}, true
}
