package htmlbag

import (
	"os"
	"path/filepath"
	"testing"
)

// @import pulls the rules of another stylesheet in at its place: before
// the rules of the importing sheet, several imports in the order they are
// written, and whatever stands before an @import (a comment, blank lines)
// does not cost the rules after it. Both entry points are tested: a
// linked stylesheet file (tokenizeCSSFile) and a style element
// (tokenizeAndApplyImport).

// importTest reads html with the CSS files in a fresh directory and
// returns the color of the first p and the size of the default @page.
func importTest(t *testing.T, files map[string]string, html string) (color, size string) {
	t.Helper()
	dir := t.TempDir()
	for name, css := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(css), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cssParser := NewCSSParserWithDefaults()
	cssParser.PushDir(dir)
	doc, err := cssParser.ProcessHTMLChunk(html)
	if err != nil {
		t.Fatal(err)
	}
	return cssParser.ComputedStyles(doc.Find("p").Nodes[0]).Get("color"), cssParser.Pages[""].Papersize
}

func TestImportOrder(t *testing.T) {
	files := map[string]string{
		"red.css":    "p { color: red }",
		"blue.css":   "p { color: blue }",
		"nested.css": "@import \"red.css\";\np { color: green }",
		"two.css":    "@import \"red.css\";\n@import \"blue.css\";\n",
		"own.css":    "@import \"red.css\";\np { color: green }",
		"deep.css":   "@import \"nested.css\";\n@import \"blue.css\";\n",
	}
	tests := []struct{ name, href, want string }{
		{"the later import wins", "two.css", "blue"},
		{"the sheet's own rules win over its imports", "own.css", "green"},
		{"a nested import keeps its place", "deep.css", "blue"},
		{"a nested sheet's own rules win over its import", "nested.css", "green"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			html := `<html><head><link rel="stylesheet" href="` + tt.href + `"></head><body><p>x</p></body></html>`
			if got, _ := importTest(t, files, html); got != tt.want {
				t.Errorf("color = %q; want %q", got, tt.want)
			}
		})
	}
	t.Run("style element", func(t *testing.T) {
		html := `<html><head><style>@import "red.css"; @import "blue.css";</style></head><body><p>x</p></body></html>`
		if got, _ := importTest(t, files, html); got != "blue" {
			t.Errorf("color = %q; want blue", got)
		}
	})
}

func TestImportKeepsFollowingAtRules(t *testing.T) {
	files := map[string]string{"red.css": "p { color: red }"}
	for _, tt := range []struct{ name, sheet string }{
		{"comment before @import", "/* a package */\n@import \"red.css\";\n@page { size: a6 }\n"},
		{"blank line before @import", "\n\n@import \"red.css\";\n@page { size: a6 }\n"},
		{"comment between imports", "@import \"red.css\";\n/* more */\n@import \"red.css\";\n@page { size: a6 }\n"},
	} {
		t.Run(tt.name+", file", func(t *testing.T) {
			files["main.css"] = tt.sheet
			color, size := importTest(t, files, `<html><head><link rel="stylesheet" href="main.css"></head><body><p>x</p></body></html>`)
			if color != "red" || size != "a6" {
				t.Errorf("color = %q, @page size = %q; want red, a6", color, size)
			}
		})
		t.Run(tt.name+", style element", func(t *testing.T) {
			color, size := importTest(t, files, `<html><head><style>`+tt.sheet+`</style></head><body><p>x</p></body></html>`)
			if color != "red" || size != "a6" {
				t.Errorf("color = %q, @page size = %q; want red, a6", color, size)
			}
		})
	}
}
