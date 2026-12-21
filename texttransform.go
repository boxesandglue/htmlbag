package htmlbag

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/boxesandglue/boxesandglue/frontend"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// The keywords of text-transform that htmlbag applies (CSS Text 3 §2.1).
const (
	textTransformNone       = ""
	textTransformUppercase  = "uppercase"
	textTransformLowercase  = "lowercase"
	textTransformCapitalize = "capitalize"
)

// parseTextTransform reads a value of text-transform. It returns the case
// transformation, the keywords it recognizes but does not apply
// (full-width, full-size-kana), and false for a value it does not know.
func parseTextTransform(v string) (tr string, unsupported []string, ok bool) {
	for _, word := range strings.Fields(strings.ToLower(v)) {
		switch word {
		case "none":
			ok = true
		case textTransformUppercase, textTransformLowercase, textTransformCapitalize:
			if tr != textTransformNone {
				return "", nil, false
			}
			tr, ok = word, true
		case "full-width", "full-size-kana":
			unsupported = append(unsupported, word)
			ok = true
		default:
			return "", nil, false
		}
	}
	return tr, unsupported, ok
}

// wordState is what capitalize needs to know of the text before a string:
// whether the string starts inside a word. It holds the last two runes of
// the inline content so far. A word that runs across elements, such as
// <b>foo</b>bar, is one word.
type wordState struct {
	prev, prev2 rune
}

// isWordRune reports whether r is part of a word for capitalize: a letter,
// a number or a combining mark.
func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.In(r, unicode.Mn, unicode.Mc)
}

// startsWord reports whether a word rune r after the runes of ws starts a
// word. An apostrophe between letters, as in don't, does not end the word.
func (ws wordState) startsWord() bool {
	if isWordRune(ws.prev) {
		return false
	}
	if (ws.prev == '\'' || ws.prev == '’') && isWordRune(ws.prev2) {
		return false
	}
	return true
}

// add records the runes of s.
func (ws *wordState) add(s string) {
	for _, r := range s {
		ws.prev2, ws.prev = ws.prev, r
	}
}

// reset starts a new run of inline content: a block's text or the text
// after a line break begins with a word.
func (ws *wordState) reset() {
	*ws = wordState{}
}

// transformCase returns s with the case transformation tr of CSS Text 3
// §2.1 in language lang, after the text of ws, which it updates. The case
// mappings are Unicode's full, language-sensitive ones: ß becomes SS, a
// Turkish i becomes İ, a Greek sigma at the end of a word becomes ς.
func transformCase(tr string, lang language.Tag, ws *wordState, s string) string {
	defer ws.add(s)
	switch tr {
	case textTransformUppercase:
		return cases.Upper(lang).String(s)
	case textTransformLowercase:
		return cases.Lower(lang).String(s)
	case textTransformCapitalize:
		// The first letter unit of each word in titlecase, the others as
		// they are (cases.NoLower). The word goes to cases.Title as a whole, so
		// a digraph such as the Dutch ij is capitalized as one.
		title := cases.Title(lang, cases.NoLower)
		var b strings.Builder
		state := *ws
		for i := 0; i < len(s); {
			r, size := utf8.DecodeRuneInString(s[i:])
			if !isWordRune(r) || !state.startsWord() {
				b.WriteRune(r)
				state.prev2, state.prev = state.prev, r
				i += size
				continue
			}
			end := strings.IndexFunc(s[i:], func(r rune) bool { return !isWordRune(r) })
			if end < 0 {
				end = len(s) - i
			}
			word := s[i : i+end]
			if unicode.IsLetter(r) {
				b.WriteString(title.String(word))
			} else {
				// A word that starts with a digit, such as 2nd: the
				// digit is its first letter unit and has no case.
				b.WriteString(word)
			}
			state.add(word)
			i += end
		}
		return b.String()
	}
	return s
}

// isDocumentWhiteSpace reports whether r is white space in the sense of CSS
// Text 3 §4: a space, a tab or a line break.
func isDocumentWhiteSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f'
}

// textTransformItems returns the items of the text s of an element with the
// text-transform tr in language lang. A word that the transformation
// changes becomes a Text of its own with the word as SettingActualText, so
// text extraction and the tags of a PDF/UA document read the source text.
// White space and words that stay as they are remain strings. Each word is
// a span of its own, so a word space is never inside one.
func textTransformItems(tr string, lang language.Tag, ws *wordState, s string) []any {
	if tr == textTransformNone {
		ws.add(s)
		return []any{s}
	}
	var items []any
	var plain strings.Builder
	flush := func() {
		if plain.Len() > 0 {
			items = append(items, plain.String())
			plain.Reset()
		}
	}
	for len(s) > 0 {
		// The next chunk: white space or a word.
		r, _ := utf8.DecodeRuneInString(s)
		space := isDocumentWhiteSpace(r)
		end := strings.IndexFunc(s, func(r rune) bool { return isDocumentWhiteSpace(r) != space })
		if end < 0 {
			end = len(s)
		}
		chunk := s[:end]
		s = s[end:]
		if space {
			ws.add(chunk)
			plain.WriteString(chunk)
			continue
		}
		shown := transformCase(tr, lang, ws, chunk)
		if shown == chunk {
			plain.WriteString(chunk)
			continue
		}
		flush()
		t := frontend.NewText()
		t.Settings[frontend.SettingActualText] = chunk
		t.Items = []any{shown}
		items = append(items, t)
	}
	flush()
	return items
}
