package recipes

import (
	"strings"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
)

// Ingredient is one line of a recipe as pages are read into it (ingredient_parse.parse_line): the amount is nil for
// none, the unit one of units.All or nil. Fields in Python's key order.
type Ingredient struct {
	Amount *float64 `json:"amount"`
	Unit   *string  `json:"unit"`
	Name   string   `json:"name"`
	Note   string   `json:"note"`
}

// Draft is a recipe as read from a page (jsonld.draft_from_node): not saved yet, no AI involved. Fields in Python's
// key order. The importer adds the photo it fetched for ImageURL.
type Draft struct {
	Title    string  `json:"title"`
	Servings float64 `json:"servings"`
	// ServingsAreInt: Servings is the default 4, which Python holds as an int (4, not 4.0); a yield's amount it holds as
	// a float. It matters where the draft is stored as JSON.
	ServingsAreInt bool         `json:"-"`
	ServingsUnit   *string      `json:"servings_unit"`
	PrepMinutes    *int64       `json:"prep_minutes"`
	CookMinutes    *int64       `json:"cook_minutes"`
	Ingredients    []Ingredient `json:"ingredients"`
	Steps          []string     `json:"steps"`
	Tags           []string     `json:"tags"`
	Categories     []string     `json:"categories"`
	Notes          string       `json:"notes"`
	// Language is "de" or "en", nil if the page doesn't say
	Language  *string  `json:"language"`
	SourceURL string   `json:"source_url"`
	ImageURL  *string  `json:"image_url"`
	Uncertain []string `json:"uncertain"`
}

var peopleWords = map[string]bool{
	"person": true, "personen": true, "pers": true, "portion": true, "portionen": true, "people": true,
	"persons": true, "serving": true, "servings": true,
}

// PeopleUnit says whether a yield "unit" just says people (PEOPLE_WORDS): such a recipe scales by its own servings, not by
// the family size.
func PeopleUnit(unit string) bool {
	return peopleWords[strings.TrimRight(pytext.Casefold(unit), ".")]
}
