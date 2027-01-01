// Package shopping combines the week's ingredients into a shopping list (spec 2026-11-06) (shopping.py). Pure
// functions: the API feeds them the scaled ingredients of the ticked meals and the free items.
package shopping

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strconv"
	"strings"
	"unicode"

	"github.com/frankandreas/family-meal-planner/backend/internal/bring"
	"github.com/frankandreas/family-meal-planner/backend/internal/db/stored"
	"github.com/frankandreas/family-meal-planner/backend/internal/pantry"
	"github.com/frankandreas/family-meal-planner/backend/internal/pytext"
	"github.com/frankandreas/family-meal-planner/backend/internal/scaling"
)

// Part is an amount and its unit ("" is none). IsInt: Python holds the amount as an int, not a float (which only shows
// in the list's version, see Version).
type Part struct {
	Amount float64
	Unit   string
	IsInt  bool
}

// Source is an ingredient of a ticked meal, scaled; Amount nil is no amount.
type Source struct {
	Name   string
	Amount *float64
	Unit   string
	Meal   string
}

// Extra is a free item: its name and the amount text.
type Extra struct {
	Name   string
	Amount string
}

// Line is one thing to buy.
type Line struct {
	Key     string
	Name    string
	Amounts []Part
	Extras  []string
	Meals   []string
	Staple  bool
	// Describing words the recipes had ("mehligkochende"): Bring! shows them under the item (issue #70)
	Details []string
	// The names the rules gave, each once: what a parent's correction of this line is kept for
	Origins []Origin
}

// Origin is a name as the rules give it (bring.ShoppingName) and its line key. Corrected: a parent's name took its place.
type Origin struct {
	Key, Name string
	Corrected bool
}

// origin adds a name the rules gave to the line, once.
func (l *Line) origin(o Origin) {
	for _, known := range l.Origins {
		if known.Key == o.Key {
			return
		}
	}
	l.Origins = append(l.Origins, o)
}

// corrected is the line key and name of what the rules call name, with the parents' corrections (one step: a corrected
// name isn't corrected again).
func corrected(name string, names map[string]string) (string, string, Origin) {
	o := Origin{Key: key(name), Name: name}
	if to, ok := names[o.Key]; ok {
		o.Corrected = true
		return key(to), to, o
	}
	return o.Key, name, o
}

// Units that add up with each other, in their base unit
var (
	mass   = map[string]float64{"g": 1, "kg": 1000}
	volume = map[string]float64{"ml": 1, "dl": 100, "l": 1000}
	// Amounts too small to shop for: a line with only these (or with no amount) is probably at home
	small = map[string]bool{"tsp": true, "tbsp": true, "pinch": true}
	// Things counted, not weighed (scaling.COUNTED)
	counted = map[string]bool{"": true, "piece": true, "clove": true, "slice": true, "bunch": true, "can": true, "cup": true, "pack": true, "handful": true}
)

// LineKey is line_key: equal for the names one Bring! item stands for: "Schalotte" and "Schalotten", "Peterli" and
// "Petersilie".
func LineKey(name string) string { return key(bring.ShoppingName(name).Name) }

// CorrectedKey is the key of the line a name goes to with the parents' corrections.
func CorrectedKey(name string, names map[string]string) string {
	k, _, _ := corrected(bring.ShoppingName(name).Name, names)
	return k
}

// isDigit is Python's str.isdigit for one character: decimal digits, and the superscript, subscript and circled digits.
func isDigit(r rune) bool {
	switch {
	case unicode.IsDigit(r):
		return true
	case r == 0xb2 || r == 0xb3 || r == 0xb9 || r == 0x2070 || r >= 0x2074 && r <= 0x2079 || r >= 0x2080 && r <= 0x2089:
		return true
	case r >= 0x2460 && r <= 0x2468 || r >= 0x2474 && r <= 0x247c || r >= 0x2488 && r <= 0x2490 || r == 0x24ea:
		return true
	case r >= 0x24f5 && r <= 0x24fd || r == 0x24ff || r >= 0x2776 && r <= 0x277e || r >= 0x2780 && r <= 0x2788 || r >= 0x278a && r <= 0x2792:
		return true
	}
	return false
}

// key is _key. canonical() reads letters only: a name with a number ("Zutat 3", "Gewürzmischung Nr. 5") keeps it, so it
// stays apart from its neighbours, and one of no letters ("1") has no canonical form at all.
func key(name string) string {
	if strings.IndexFunc(name, isDigit) >= 0 {
		return pytext.SortKey(pytext.Strip(name))
	}
	if c := pantry.Canonical(name); c != "" {
		return c
	}
	return pytext.SortKey(pytext.Strip(name))
}

func onlySmall(l Line) bool {
	if len(l.Extras) > 0 {
		return false
	}
	for _, a := range l.Amounts {
		if !small[a.Unit] {
			return false
		}
	}
	return true
}

// round is Python's round(x, digits) of a float.
func round(x float64, digits int) float64 {
	r, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', digits, 64), 64)
	return r
}

// rounded is scaling.round_amount, with whether Python's result is an int. _nearest is round(floor(v / step + 0.5) * step, 4):
// an int when the step is an int, which is g and ml (steps 1, 5, 10, 50) and pinch (step 1; max(int, 1) is an int too). The
// other units have float steps, and an unknown unit gives the amount as it came.
func rounded(amount float64, unit string) Part {
	return Part{Amount: scaling.RoundAmount(amount, unit), Unit: unit, IsInt: unit == "g" || unit == "ml" || unit == "pinch"}
}

// shown is _shown: a sum in base units, in the unit people would write it.
func shown(total float64, kind string) Part {
	if kind == "mass" {
		unit := "g"
		if total >= 1000 {
			unit = "kg"
		}
		return rounded(total/mass[unit], unit)
	}
	unit := "l"
	switch {
	case total < 100:
		unit = "ml"
	case total < 1000:
		unit = "dl"
	}
	return rounded(total/volume[unit], unit)
}

// AddUp is add_up: amounts that can be added are added (g with kg, ml with dl and l, the same unit); the rest stay side
// by side, in the order they first appear.
func AddUp(parts []Part) []Part {
	totals := map[string]float64{}
	var order []string
	for _, part := range parts {
		kind := "unit:" + part.Unit
		switch {
		case mass[part.Unit] != 0:
			kind = "mass"
		case volume[part.Unit] != 0:
			kind = "volume"
		}
		base := part.Amount
		if part.Unit != "" {
			factor := mass[part.Unit]
			if factor == 0 {
				factor = volume[part.Unit]
			}
			if factor == 0 {
				factor = 1
			}
			base = part.Amount * factor
		}
		if _, seen := totals[kind]; !seen {
			order = append(order, kind)
		}
		totals[kind] += base
	}
	result := []Part{}
	for _, kind := range order {
		if kind == "mass" || kind == "volume" {
			result = append(result, shown(totals[kind], kind))
			continue
		}
		unit := strings.TrimPrefix(kind, "unit:")
		total := totals[kind]
		// Bought whole: 1½ bunches are 2, ½ lemon is 1 (rounded first, so 2.0000001 stays 2)
		if counted[unit] {
			total = math.Ceil(round(total, 6))
		}
		result = append(result, rounded(total, unit))
	}
	return result
}

// Combine is combine: one line per food as Bring! names it (plurals, synonyms, describing words, case and accents
// ignored), recipe lines first in the order they appear, then the free items that match no recipe line. A free item with a
// recipe line's name joins that line. Lines with only spoonfuls or no amount start as probably at home.
// names are the parents' corrections: the key of a name the rules gave → what the family calls it.
func Combine(sources []Source, extras []Extra, staples []string, names map[string]string) []Line {
	index := map[string]int{}
	var lines []*Line
	parts := map[string][]Part{}
	for _, source := range sources {
		named := bring.ShoppingName(source.Name)
		k, name, from := corrected(named.Name, names)
		i, ok := index[k]
		if !ok {
			i = len(lines)
			index[k] = i
			lines = append(lines, &Line{Key: k, Name: name})
		}
		line := lines[i]
		line.origin(from)
		if source.Amount != nil {
			unit := source.Unit
			if unit == "" {
				unit = named.Unit
			}
			parts[k] = append(parts[k], Part{Amount: *source.Amount, Unit: unit})
		}
		if named.Detail != "" && !contains(line.Details, named.Detail) {
			line.Details = append(line.Details, named.Detail)
		}
		if !contains(line.Meals, source.Meal) {
			line.Meals = append(line.Meals, source.Meal)
		}
	}
	for _, line := range lines {
		line.Amounts = AddUp(parts[line.Key])
		line.Staple = pantry.Covered(line.Name, staples, false) || onlySmall(*line)
	}
	for _, extra := range extras {
		k, name, from := corrected(bring.ShoppingName(extra.Name).Name, names)
		i, ok := index[k]
		if !ok {
			i = len(lines)
			index[k] = i
			lines = append(lines, &Line{Key: k, Name: name})
		}
		lines[i].origin(from)
		lines[i].Extras = append(lines[i].Extras, extra.Amount)
	}
	out := make([]Line, len(lines))
	for i, l := range lines {
		out[i] = *l
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Version is what a send carries: the first 32 characters of the SHA-256 of the lines as Python's
// json.dumps(lines, default=str, sort_keys=True) writes them, so Python and Go agree on a list's version. buy says
// whether each line is bought.
func Version(lines []Line, buy []bool) (string, error) {
	type amount struct {
		Amount any     `json:"amount"`
		Unit   *string `json:"unit"`
	}
	type item struct {
		Amounts []amount `json:"amounts"`
		Buy     bool     `json:"buy"`
		Details []string `json:"details"`
		Extras  []string `json:"extras"`
		Key     string   `json:"key"`
		Meals   []string `json:"meals"`
		Name    string   `json:"name"`
		Staple  bool     `json:"staple"`
	}
	items := make([]item, len(lines))
	for i, l := range lines {
		amounts := make([]amount, len(l.Amounts))
		for j, a := range l.Amounts {
			amounts[j].Amount = a.Amount
			if a.IsInt {
				amounts[j].Amount = int64(a.Amount)
			}
			if a.Unit != "" {
				unit := a.Unit
				amounts[j].Unit = &unit
			}
		}
		items[i] = item{amounts, buy[i], l.Details, l.Extras, l.Key, l.Meals, l.Name, l.Staple}
	}
	content, err := stored.Dumps(items)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])[:32], nil
}
