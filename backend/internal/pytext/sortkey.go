package pytext

import (
	"strings"

	"golang.org/x/text/unicode/norm"
)

// SortKey is text.sort_key: the text without case and accents, so "Älplermagronen" sorts next to "Apfelwähe" and a search
// for "alpler" finds it. NFKD of the casefolded text without its combining characters.
func SortKey(text string) string {
	decomposed := norm.NFKD.String(Casefold(text))
	var out strings.Builder
	for _, r := range decomposed {
		// unicodedata.combining(c): the canonical combining class
		if norm.NFKD.PropertiesString(string(r)).CCC() == 0 {
			out.WriteRune(r)
		}
	}
	return out.String()
}
