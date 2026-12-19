package htmlbag

import (
	"bytes"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/boxesandglue/boxesandglue/frontend"
)

// With ImageDir set, a relative image path is looked up there and not in the
// working directory. Without it, and whatever stylesheet directories are on
// the stack of the CSS parser, it is relative to the working directory.
func TestImageDir(t *testing.T) {
	images := figureImages(t)
	empty := t.TempDir()
	for _, name := range []string{"photo.png", "box.svg"} {
		for _, c := range []struct {
			name, cwd, imageDir, src string
			found                    bool
		}{
			{"in the image directory", empty, images, name, true},
			{"only in the working directory", images, empty, name, false},
			{"no image directory", images, "", name, true},
			{"absolute path", empty, empty, filepath.Join(images, name), true},
		} {
			t.Run(name+" "+c.name, func(t *testing.T) {
				t.Chdir(c.cwd)
				fe, err := frontend.NewForWriter(&bytes.Buffer{})
				if err != nil {
					t.Fatal(err)
				}
				if err := LoadIncludedFonts(fe); err != nil {
					t.Fatal(err)
				}
				css := NewCSSParserWithDefaults()
				css.PushDir(empty)
				cb, err := New(fe, css)
				if err != nil {
					t.Fatal(err)
				}
				cb.ImageDir = c.imageDir
				_, err = cb.HTMLToText(`<p><img src="` + c.src + `"></p>`)
				if c.found && err != nil {
					t.Error(err)
				}
				if !c.found && !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("error %v, want that the file does not exist", err)
				}
			})
		}
	}
}
