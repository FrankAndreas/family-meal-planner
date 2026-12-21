// Package ingredients reads ingredient lines as recipe pages write them ("200 g Mehl", "1–2 Zwiebeln, fein gehackt")
// into amount, unit, name and note (ingredient_parse.py). Units are mapped to units.All; anything else stays in the
// name.
package ingredients

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/recipes"
)

type unit struct {
	key    string
	factor float64
}

// unitWords: a word (lowercase, without a trailing dot) to its unit key and factor.
var unitWords = func() map[string]unit {
	words := map[string]unit{"kg": {"kg", 1}, "ml": {"ml", 1}, "cl": {"ml", 10}, "dl": {"dl", 1}}
	for key, list := range map[string][]string{
		"g":       {"g", "gr", "gramm", "gram", "grams"},
		"l":       {"l", "liter", "litre", "liters"},
		"tsp":     {"tl", "tsp", "teaspoon", "teaspoons"},
		"tbsp":    {"el", "tbsp", "tablespoon", "tablespoons"},
		"pinch":   {"prise", "prisen", "pinch"},
		"piece":   {"stk", "stück", "piece", "pieces", "pc", "pcs"},
		"clove":   {"zehe", "zehen", "clove", "cloves"},
		"slice":   {"scheibe", "scheiben", "slice", "slices"},
		"bunch":   {"bund", "bunch"},
		"can":     {"dose", "dosen", "can", "cans"},
		"cup":     {"becher", "pot"},
		"pack":    {"pck", "packung", "päckchen", "pack"},
		"handful": {"handvoll", "handful"},
	} {
		for _, w := range list {
			words[w] = unit{key, 1}
		}
	}
	return words
}()

// Lengths: "2 cm Ingwer" is a piece of ginger, the length kept as a note
var lengthWords = map[string]bool{"cm": true, "mm": true}

var vulgar = map[rune]float64{'½': 0.5, '¼': 0.25, '¾': 0.75, '⅓': 1.0 / 3, '⅔': 2.0 / 3}

// \d of Python's str patterns is any decimal digit
const amountPattern = `(?:\p{Nd}+\s+\p{Nd}+/\p{Nd}+|\p{Nd}+/\p{Nd}+|\p{Nd}*[½¼¾⅓⅔]|\p{Nd}+(?:[.,]\p{Nd}+)?)`

var line = regexp.MustCompile(`^(` + amountPattern + `)(?:\s*(?:–|-|bis)\s*(` + amountPattern + `))?\s*(.*)$`)
var inner = regexp.MustCompile(`\(([^)]*)\)`)
var parenthesis = regexp.MustCompile(`\s*\([^)]*\)`)

// digits reads a run of decimal digits of any script (Python's int()).
func digits(s string) (int64, bool) {
	var n int64
	for _, r := range s {
		d, ok := digit(r)
		if !ok || n > math.MaxInt64/10-10 {
			return 0, false
		}
		n = n*10 + d
	}
	return n, s != ""
}

// digit is the value of a decimal digit: Unicode's digit runs are always ten long.
func digit(r rune) (int64, bool) {
	if !unicode.Is(unicode.Nd, r) {
		return 0, false
	}
	first := r
	for unicode.Is(unicode.Nd, first-1) {
		first--
	}
	return int64(r-first) % 10, true
}

// ascii turns decimal digits of any script into 0-9, as float() reads them.
func ascii(s string) string {
	var b strings.Builder
	for _, r := range s {
		if d, ok := digit(r); ok {
			r = rune('0' + d)
		}
		b.WriteRune(r)
	}
	return b.String()
}

// value is _value; ok is false for what Python raises ValueError or ZeroDivisionError on.
func value(text string) (float64, bool) {
	text = pytext.Strip(text)
	if strings.Contains(text, " ") {
		parts := pytext.Split(text)
		if len(parts) != 2 {
			return 0, false
		}
		whole, ok := digits(parts[0])
		fraction, ok2 := value(parts[1])
		return float64(whole) + fraction, ok && ok2
	}
	if top, bottom, found := strings.Cut(text, "/"); found {
		a, ok := digits(top)
		b, ok2 := digits(bottom)
		if !ok || !ok2 || b == 0 {
			return 0, false
		}
		return float64(a) / float64(b), true
	}
	last, size := lastRune(text)
	if v, isVulgar := vulgar[last]; isVulgar {
		whole := text[:len(text)-size]
		if whole == "" {
			return v, true
		}
		n, ok := digits(whole)
		return float64(n) + v, ok
	}
	f, err := strconv.ParseFloat(strings.ReplaceAll(ascii(text), ",", "."), 64)
	if err != nil && !math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func lastRune(s string) (rune, int) {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i]&0xC0 != 0x80 {
			r := []rune(s[i:])[0]
			return r, len(s) - i
		}
	}
	return 0, 0
}

// round4 is Python's round(x, 4): the exactly rounded decimal.
func round4(x float64) float64 {
	r, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 4, 64), 64)
	return r
}

func trimDots(s string) string { return strings.TrimRight(strings.ToLower(s), ".") }

// Parse is parse_line.
func Parse(text string) recipes.Ingredient {
	text = strings.Join(pytext.Split(text), " ")
	var notes []string
	var amount *float64
	var unitKey *string
	if m := line.FindStringSubmatchIndex(text); m != nil {
		group := func(n int) string {
			if m[2*n] < 0 {
				return ""
			}
			return text[m[2*n]:m[2*n+1]]
		}
		if v, ok := value(group(1)); ok {
			amount = &v
		}
		before := text
		if group(2) != "" {
			// "1–2 Zwiebeln": the lower amount, the range kept as a note
			notes = append(notes, pytext.Strip(text[:m[6]]))
		}
		text = group(3)
		first, rest, _ := strings.Cut(text, " ")
		if known, ok := unitWords[trimDots(first)]; ok && amount != nil && rest != "" {
			v := round4(*amount * known.factor)
			amount = &v
			key := known.key
			unitKey = &key
			text = rest
		} else if lengthWords[trimDots(first)] && amount != nil && rest != "" {
			if group(2) != "" {
				notes = notes[:len(notes)-1] // the range is in the length note
			}
			notes = append(notes, pytext.Strip(before[:m[6]])+" "+first)
			one, piece := 1.0, "piece"
			amount, unitKey, text = &one, &piece, rest
		}
	}
	// Parentheses and what follows a comma are notes: "Hörnli (z. B. Barilla)", "Kartoffeln, festkochend"
	for _, found := range inner.FindAllStringSubmatch(text, -1) {
		notes = append(notes, pytext.Strip(found[1]))
	}
	text = parenthesis.ReplaceAllString(text, "")
	name, after, comma := strings.Cut(text, ",")
	if comma && pytext.Strip(after) != "" {
		notes = append(notes, pytext.Strip(after))
	}
	var kept []string
	for _, n := range notes {
		if n != "" {
			kept = append(kept, n)
		}
	}
	return recipes.Ingredient{Amount: amount, Unit: unitKey, Name: pytext.Strip(name), Note: strings.Join(kept, ", ")}
}

// IsUnitWord says whether a word (any case, trailing dots dropped) is one of the unit words: "Stk." and "EL" are, "Zwiebel"
// is not (UNIT_WORDS of Python).
func IsUnitWord(word string) bool {
	_, ok := unitWords[trimDots(word)]
	return ok
}
