package masking

import "unicode"

// LetterSets is every character a letter of a script can become.
func LetterSets() map[*unicode.RangeTable]string {
	out := map[*unicode.RangeTable]string{}
	for _, a := range alphabets {
		out[a.script] = string(a.small) + string(a.capital)
	}
	return out
}
