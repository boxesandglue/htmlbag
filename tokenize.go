package htmlbag

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/boxesandglue/boxesandglue/backend/bag"
	scanner "github.com/speedata/css"
)

// tokenizeAndApplyImport converts a CSS string to a Tokenstream. Also read
// linked (@import) stylesheets.
func (c *CSS) tokenizeAndApplyImport(css string) (tokenstream, error) {
	return c.applyImports(tokenizeCSSString(css), false)
}

// tokenizeCSSFile converts a CSS file into a Tokenstream and applies import
// statements. url() values are rewritten to absolute paths while the
// file's directory is on the dir stack.
func (c *CSS) tokenizeCSSFile(filename string) (tokenstream, error) {
	if filename == "" {
		return nil, fmt.Errorf("tokenizeCSSFile: no filename given")
	}
	dir, fn := filepath.Split(filename)
	c.PushDir(dir)
	defer c.PopDir()
	loc, err := c.findFile(fn)
	if err != nil {
		return nil, err
	}
	tokens, err := parseCSSBody(loc)
	if err != nil {
		return nil, err
	}
	return c.applyImports(tokens, true)
}

// applyImports replaces each @import statement by the tokens of the
// imported stylesheet. The imported rules go in front of the rules of the
// importing sheet, several imports in the order they are written, so that
// the cascade sees them in the order the CSS specification gives: earlier
// imports, later imports, then the sheet's own rules. With rewriteURIs,
// url() values are resolved against the top of the dir stack.
//
// Removing an @import leaves the whitespace around it behind, so the
// result has runs of whitespace collapsed again: consumeBlock skips a
// single whitespace token between two rules, and a second one would make
// the next at-rule (for example @page) start with whitespace instead of
// its keyword.
func (c *CSS) applyImports(tokens tokenstream, rewriteURIs bool) (tokenstream, error) {
	var imported, rest tokenstream
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		switch {
		case tok.Type == scanner.AtKeyword && tok.Value == "import":
			i++
			for i < len(tokens) && tokens[i].Type == scanner.S {
				i++
			}
			if i == len(tokens) {
				break
			}
			toks, err := c.tokenizeCSSFile(tokens[i].Value)
			if err != nil {
				return nil, err
			}
			imported = append(imported, toks...)
			imported = append(imported, &scanner.Token{Type: scanner.S, Value: "\n"})
			// Skip to the end of the statement (media queries after
			// the URL are not supported).
			for i < len(tokens) && tokens[i].Value != ";" {
				i++
			}
		case rewriteURIs && tok.Type == scanner.URI:
			fs, err := c.findFile(tok.Value)
			if err != nil {
				return nil, err
			}
			tok.Value = fs
			rest = append(rest, tok)
		default:
			rest = append(rest, tok)
		}
	}
	return collapseSpace(append(imported, rest...)), nil
}

// collapseSpace drops whitespace tokens at the start and every whitespace
// token that follows another one.
func collapseSpace(tokens tokenstream) tokenstream {
	out := tokens[:0]
	for _, tok := range tokens {
		if tok.Type == scanner.S && (len(out) == 0 || out[len(out)-1].Type == scanner.S) {
			continue
		}
		out = append(out, tok)
	}
	return out
}

func parseCSSBody(filename string) (tokenstream, error) {
	bag.Logger.Debug("parse CSS file", "filename", filename)
	b, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}

	var tokens tokenstream

	s := scanner.New(string(b))
	for {
		token := s.Next()
		if token.Type == scanner.EOF || token.Type == scanner.Error {
			break
		}
		switch token.Type {
		case scanner.Comment:
			// ignore
		case scanner.S:
			if len(tokens) > 0 && tokens[len(tokens)-1].Type == scanner.S {
				// ignore
			} else {
				tokens = append(tokens, token)
			}

		default:
			tokens = append(tokens, token)
		}
	}
	return tokens, nil
}

// tokenizeCSSString converts a string into a Tokenstream.
func tokenizeCSSString(contents string) tokenstream {
	var tokens tokenstream

	s := scanner.New(contents)
	for {
		token := s.Next()
		if token.Type == scanner.EOF || token.Type == scanner.Error {
			break
		}
		switch token.Type {
		case scanner.Comment:
			// ignore
		case scanner.S:
			if len(tokens) > 0 && tokens[len(tokens)-1].Type == scanner.S {
				// ignore
			} else {
				tokens = append(tokens, token)
			}
		default:
			tokens = append(tokens, token)
		}
	}
	return tokens
}
