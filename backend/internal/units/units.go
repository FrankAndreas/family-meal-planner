// Package units has the units an ingredient may have (labels are in the frontend's locales). A fixed list, so a shopping
// list can add up "200 g" and "300 g"; the importer and the AI map what they read to these keys (units.py).
package units

// All is the list, in the order the frontend shows it.
var All = []string{
	"g", "kg", "ml", "dl", "l", "tsp", "tbsp", "pinch", "piece", "clove", "slice", "bunch", "can", "cup", "pack",
	"handful",
}

// Known says whether unit is one of All.
func Known(unit string) bool {
	for _, u := range All {
		if u == unit {
			return true
		}
	}
	return false
}
