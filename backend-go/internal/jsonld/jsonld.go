// Package jsonld reads the schema.org Recipe most recipe sites (Swissmilk, Fooby, Betty Bossi, blogs) put in their
// pages into a draft, without any AI (jsonld.py). Microdata is read into the same node shape (package microdata) and
// goes through FromNode too.
package jsonld

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/categories"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/ingredients"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/recipes"
)

// MaxTags is how many tags a draft keeps.
const MaxTags = 5

// Scripts is what the page's head tells: its application/ld+json blocks, and the picture it shows when shared.
type scripts struct {
	blocks  []string
	ogImage string
}

func readScripts(page string) scripts {
	var s scripts
	z := xhtml.NewTokenizer(strings.NewReader(page))
	inside := false
	for {
		switch z.Next() {
		case xhtml.ErrorToken:
			return s
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			values := map[string]string{}
			for hasAttr {
				var key, value []byte
				key, value, hasAttr = z.TagAttr()
				values[string(key)] = string(value)
			}
			tag := string(name)
			if tag == "meta" {
				kind := values["property"]
				if kind == "" {
					kind = values["name"]
				}
				if strings.ToLower(kind) == "og:image" && s.ogImage == "" {
					s.ogImage = pytext.Strip(values["content"])
				}
			}
			// Set by every start tag, as the page's reader does
			inside = tag == "script" && strings.ToLower(values["type"]) == "application/ld+json"
			if inside {
				s.blocks = append(s.blocks, "")
			}
			if tag == "noscript" {
				z.NextIsNotRawText()
			}
		case xhtml.EndTagToken:
			if name, _ := z.TagName(); string(name) == "script" {
				inside = false
			}
		case xhtml.TextToken:
			if inside {
				s.blocks[len(s.blocks)-1] += string(z.Text())
			}
		}
	}
}

// nodes is every dict of a JSON-LD document (lists and @graph included), in the order of _nodes.
func nodes(value any, yield func(map[string]any) bool) bool {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			if !nodes(item, yield) {
				return false
			}
		}
	case map[string]any:
		if !yield(v) {
			return false
		}
		for _, key := range []string{"@graph", "mainEntity", "itemListElement"} {
			if inner, ok := v[key]; ok && !nodes(inner, yield) {
				return false
			}
		}
	}
	return true
}

func isRecipe(node map[string]any) bool {
	switch kind := node["@type"].(type) {
	case string:
		return kind == "Recipe"
	case []any:
		for _, k := range kind {
			if s, ok := k.(string); ok && s == "Recipe" {
				return true
			}
		}
	}
	return false
}

var (
	tag         = regexp.MustCompile(`<[^>]+>`)
	beforePunct = regexp.MustCompile(` ([.,;:!?])`)
)

// text is _text: plain text, entities decoded, tags dropped (sites sometimes put HTML into JSON-LD).
func text(value any) string {
	s := strings.Join(pytext.Split(tag.ReplaceAllString(html.UnescapeString(str(value)), " ")), " ")
	return beforePunct.ReplaceAllString(s, "$1")
}

// str is str(value or ""): Python's text of a JSON value.
func str(value any) string {
	if !truthy(value) {
		return ""
	}
	return repr(value, false)
}

func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case json.Number:
		f, _ := strconv.ParseFloat(string(v), 64)
		return f != 0
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return true
}

// repr is Python's str() of a value from json.loads (inside is repr() of a member).
func repr(value any, inside bool) string {
	switch v := value.(type) {
	case nil:
		return "None"
	case bool:
		if v {
			return "True"
		}
		return "False"
	case string:
		if inside {
			return quote(v)
		}
		return v
	case json.Number:
		return number(string(v))
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = repr(item, true)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = quote(k) + ": " + repr(v[k], true)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return fmt.Sprint(value)
}

// quote is Python's repr() of a str.
func quote(s string) string {
	q := byte('\'')
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		q = '"'
	}
	var b strings.Builder
	b.WriteByte(q)
	for _, r := range s {
		switch {
		case r == rune(q) || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		case unicode.IsPrint(r):
			b.WriteRune(r)
		case r < 0x100:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r < 0x10000:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			fmt.Fprintf(&b, `\U%08x`, r)
		}
	}
	b.WriteByte(q)
	return b.String()
}

// number is str() of a JSON number: an int as it is, a float as Python prints it.
func number(text string) string {
	if !strings.ContainsAny(text, ".eE") {
		if n, err := strconv.ParseInt(text, 10, 64); err == nil {
			return strconv.FormatInt(n, 10)
		}
		return text
	}
	f, _ := strconv.ParseFloat(text, 64)
	if math.IsInf(f, 0) {
		return strings.Replace(strconv.FormatFloat(f, 'g', -1, 64), "Inf", "inf", 1)
	}
	mantissa, exp, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
	e, _ := strconv.Atoi(exp)
	if e < -4 || e >= 16 {
		sign := "+"
		if e < 0 {
			sign, e = "-", -e
		}
		return fmt.Sprintf("%se%s%02d", mantissa, sign, e)
	}
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

var duration = regexp.MustCompile(`^P(?:[0-9]+D)?T?(?:([0-9]+)H)?(?:([0-9]+)M)?(?:[0-9]+S)?$`)

// minutes is _minutes: an ISO 8601 duration as minutes.
func minutes(value any) *int64 {
	m := duration.FindStringSubmatch(pytext.Strip(str(value)))
	if m == nil || m[1] == "" && m[2] == "" {
		return nil
	}
	var total int64
	if m[1] != "" {
		h, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			return nil
		}
		total = h * 60
	}
	if m[2] != "" {
		n, err := strconv.ParseInt(m[2], 10, 64)
		if err != nil {
			return nil
		}
		total += n
	}
	return &total
}

var (
	yieldStart = regexp.MustCompile(`^(\p{Nd}+(?:[.,]\p{Nd}+)?)\s*(.*)`)
	hasWord    = regexp.MustCompile(`[^\p{Nd}\s.,]`)
)

// yield is _yield: servings and the yield's unit.
func yield(value any) (servings float64, unit *string, isInt bool) {
	values, isList := value.([]any)
	if !isList {
		values = []any{value}
	}
	// The most telling entry: one with a word ("4 Personen", "1 Blech"), else the first
	var texts []string
	for _, v := range values {
		if t := text(v); t != "" {
			texts = append(texts, t)
		}
	}
	sort.SliceStable(texts, func(i, j int) bool { return hasWord.MatchString(texts[i]) && !hasWord.MatchString(texts[j]) })
	for _, t := range texts {
		m := yieldStart.FindStringSubmatch(t)
		if m == nil {
			continue
		}
		amount, err := strconv.ParseFloat(strings.ReplaceAll(asciiDigits(m[1]), ",", "."), 64)
		if err != nil {
			continue
		}
		var unit *string
		if u := pytext.Cut(pytext.Strip(m[2]), 30); u != "" && !recipes.PeopleUnit(u) {
			unit = &u
		}
		if !(0 < amount && amount <= 100) {
			// The default is the int 4 in Python, a yield's amount a float
			return 4, unit, true
		}
		return amount, unit, false
	}
	return 4, nil, true
}

// asciiDigits turns decimal digits of any script into 0-9, as float() reads them.
func asciiDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.Is(unicode.Nd, r) && r > unicode.MaxASCII {
			first := r
			for unicode.Is(unicode.Nd, first-1) {
				first--
			}
			r = '0' + (r-first)%10
		}
		b.WriteRune(r)
	}
	return b.String()
}

// splitLines is Python's str.splitlines().
func splitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch r {
		case '\n', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			out = append(out, s[start:i])
			start = i + size
		case '\r':
			out = append(out, s[start:i])
			start = i + size
			if strings.HasPrefix(s[start:], "\n") {
				start++
				size++
			}
		}
		i += size
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// steps is _steps.
func steps(value any) []string {
	if s, ok := value.(string); ok {
		var out []string
		for _, line := range splitLines(s) {
			if t := text(line); t != "" {
				out = append(out, t)
			}
		}
		return out
	}
	items, isList := value.([]any)
	if !isList {
		items = []any{value}
	}
	var out []string
	for _, item := range items {
		switch v := item.(type) {
		case string:
			out = append(out, steps(v)...)
		case map[string]any:
			if kind, _ := v["@type"].(string); kind == "HowToSection" {
				name := text(v["name"])
				inner := v["itemListElement"]
				if !truthy(inner) {
					inner = []any{}
				}
				for _, step := range steps(inner) {
					if name != "" {
						step = name + ": " + step
					}
					out = append(out, step)
				}
			} else {
				t := v["text"]
				if !truthy(t) {
					t = v["name"]
				}
				if s := text(t); s != "" {
					out = append(out, s)
				}
			}
		}
	}
	return out
}

// tagsAndCategories are the page's keywords and categories: the ones that name one of the app's categories become that
// category (spec 2026-11-05), the others tags.
func tagsAndCategories(node map[string]any) (tags, found []string) {
	tags = []string{}
	seen := map[string]bool{}
	for _, key := range []string{"keywords", "recipeCategory"} {
		value := node[key]
		var items []any
		if list, ok := value.([]any); ok {
			items = list
		} else {
			for _, part := range strings.Split(str(value), ",") {
				items = append(items, part)
			}
		}
		for _, item := range items {
			t := text(item)
			if t != "" && !seen[pytext.Casefold(t)] {
				t = pytext.Cut(t, 40)
				tags = append(tags, t)
				seen[pytext.Casefold(t)] = true
			}
		}
	}
	found, rest := categories.FromWords(tags)
	if len(rest) > MaxTags {
		rest = rest[:MaxTags]
	}
	return rest, found
}

// image is _image: the first web address among the image values.
func image(value any) (string, bool) {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			if s, ok := image(item); ok {
				return s, true
			}
		}
		return "", false
	case map[string]any:
		inner := v["url"]
		if !truthy(inner) {
			inner = v["contentUrl"]
		}
		return image(inner)
	}
	s := pytext.Strip(str(value))
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return s, true
	}
	return "", false
}

// parse is json.loads: one JSON document, and nothing after it.
func parse(block string) (any, bool) {
	decoder := json.NewDecoder(strings.NewReader(block))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		return nil, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return document, true
}

// Recipe is the recipe the page's JSON-LD holds.
func Recipe(page fetch.Page) (recipes.Draft, bool) { return FromHTML(page.Text(), page.URL) }

// FromHTML is recipe_from_html.
func FromHTML(page, pageURL string) (recipes.Draft, bool) {
	for _, block := range readScripts(page).blocks {
		document, ok := parse(block)
		if !ok {
			continue
		}
		var node map[string]any
		nodes(document, func(n map[string]any) bool {
			if isRecipe(n) {
				node = n
				return false
			}
			return true
		})
		if node == nil {
			continue
		}
		if draft, ok := FromNode(node, pageURL); ok {
			return draft, true
		}
	}
	return recipes.Draft{}, false
}

// FromNode is draft_from_node: a recipe draft from schema.org Recipe data (JSON-LD, or microdata read into the same
// shape).
func FromNode(node map[string]any, pageURL string) (recipes.Draft, bool) {
	if text(node["name"]) == "" {
		return recipes.Draft{}, false
	}
	servings, unit, servingsAreInt := yield(node["recipeYield"])
	prep, cook := minutes(node["prepTime"]), minutes(node["cookTime"])
	if prep == nil && cook == nil {
		cook = minutes(node["totalTime"])
	}
	var language *string
	if l := strings.ToLower(pytext.Cut(str(node["inLanguage"]), 2)); l == "de" || l == "en" {
		language = &l
	}
	lines := []string{}
	switch v := node["recipeIngredient"].(type) {
	case []any:
		for _, line := range v {
			lines = append(lines, text(line))
		}
	case string:
		for _, r := range v {
			lines = append(lines, text(string(r)))
		}
	}
	list := []recipes.Ingredient{}
	for _, line := range lines {
		if i := ingredients.Parse(line); i.Name != "" && len(list) < 100 {
			list = append(list, i)
		}
	}
	instructions := node["recipeInstructions"]
	if !truthy(instructions) {
		instructions = []any{}
	}
	stepList := steps(instructions)
	if len(stepList) > 60 {
		stepList = stepList[:60]
	}
	if stepList == nil {
		stepList = []string{}
	}
	tags, found := tagsAndCategories(node)
	draft := recipes.Draft{
		Title: pytext.Cut(text(node["name"]), 200), Servings: servings, ServingsAreInt: servingsAreInt, ServingsUnit: unit, PrepMinutes: prep, CookMinutes: cook,
		Ingredients: list, Steps: stepList, Tags: tags, Categories: found, Notes: "", Language: language,
		SourceURL: pageURL, Uncertain: []string{},
	}
	if img, ok := image(node["image"]); ok {
		draft.ImageURL = &img
	}
	return draft, true
}

// PageImage is page_image: the picture a page shows when it's shared (og:image), else its recipe's picture, as an
// absolute address.
func PageImage(page, pageURL string) (string, bool) {
	found := readScripts(page).ogImage
	if found == "" {
		if draft, ok := FromHTML(page, pageURL); ok && draft.ImageURL != nil {
			found = *draft.ImageURL
		}
	}
	if found == "" {
		return "", false
	}
	joined, ok := fetch.Join(pageURL, html.UnescapeString(found))
	if !ok {
		return "", false
	}
	return image(joined)
}
