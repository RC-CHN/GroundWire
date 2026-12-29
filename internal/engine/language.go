package engine

import (
	"sort"
	"unicode"

	"github.com/RC-CHN/GroundWire/internal/web"
	"golang.org/x/text/language"
)

// A small script preference breaks near ties before fetching. It cannot
// determine a document's language or distinguish two Latin-script languages.
func preferScript(list []candidate, tag string) {
	t, err := language.Parse(tag)
	if err != nil {
		return
	}
	script, _ := t.Script()
	for i := range list {
		c := &list[i]
		var han, kana, hangul, latin, letters int
		for _, r := range c.Title + " " + web.Clip(c.Evidence, 240) {
			if !unicode.IsLetter(r) {
				continue
			}
			letters++
			switch {
			case unicode.In(r, unicode.Han):
				han++
			case unicode.In(r, unicode.Hiragana, unicode.Katakana):
				kana++
			case unicode.In(r, unicode.Hangul):
				hangul++
			case unicode.In(r, unicode.Latin):
				latin++
			}
		}
		match := false
		switch script.String() {
		case "Hant", "Hans":
			match = han >= 3 && kana+hangul == 0
		case "Jpan":
			match = kana >= 2
		case "Kore":
			match = hangul >= 2
		case "Latn":
			match = letters >= 4 && latin*10 >= letters*9
		}
		if match {
			c.Score *= 1.025
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Score > list[j].Score })
}
