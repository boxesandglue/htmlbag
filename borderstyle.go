package htmlbag

import "github.com/boxesandglue/boxesandglue/frontend"

// solidBorderStyles are the CSS border styles drawn as solid lines: a border
// in one of them is there, only plainer than asked for. The stylesheet check
// warns about them (warnInvalidValue).
var solidBorderStyles = map[string]bool{
	"double": true,
	"groove": true,
	"ridge":  true,
	"inset":  true,
	"outset": true,
}

// parseBorderStyle maps a CSS border style to the one bag draws: dashed and
// dotted are stroked, solid and the styles of solidBorderStyles are solid.
// none, hidden and a value that is no border style draw nothing.
func parseBorderStyle(v string) frontend.BorderStyle {
	switch v {
	case "dashed":
		return frontend.BorderStyleDashed
	case "dotted":
		return frontend.BorderStyleDotted
	case "solid":
		return frontend.BorderStyleSolid
	}
	if solidBorderStyles[v] {
		return frontend.BorderStyleSolid
	}
	return frontend.BorderStyleNone
}
