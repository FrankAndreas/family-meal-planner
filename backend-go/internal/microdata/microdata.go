// Package microdata reads recipes marked up as schema.org microdata (itemscope / itemprop in the page itself, e.g.
// swissmilk.ch) into the same shape as JSON-LD, so jsonld.FromNode makes the draft (microdata.py). Nothing on the page
// is run or followed.
package microdata

import (
	"strings"

	xhtml "golang.org/x/net/html"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/jsonld"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/recipes"
)

// Elements that never have content or an end tag
var void = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true, "input": true,
	"link": true, "meta": true, "source": true, "track": true, "wbr": true,
}

// Their value is an attribute, not their text
var valueAttribute = map[string]string{
	"meta": "content", "img": "src", "link": "href", "a": "href", "source": "src", "time": "datetime",
}

// Properties that are lists in a recipe; the others take their first value
var lists = map[string]bool{"recipeIngredient": true, "recipeInstructions": true, "image": true}

func isRecipeType(itemtype string) bool {
	for _, t := range pytext.Split(itemtype) {
		if strings.HasSuffix(strings.TrimRight(t, "/"), "schema.org/Recipe") {
			return true
		}
	}
	return false
}

type element struct {
	tag   string
	attrs map[string]string
	// The item this element opens (itemscope), and the item its itemprop belongs to
	scope, owner *scope
	// inside is the innermost item this element is in (its own, if it opens one): looked up once, so a page of many
	// nested elements costs no more than a flat one
	inside *scope
	// from is where this element's text starts in the reader's chunks
	from int
}

type scope struct {
	isRecipe bool
	// props in the order they were first seen
	names []string
	props map[string][]string
}

type reader struct {
	keepIngredient func(map[string]string) bool
	stack          []*element
	// open counts the open elements by tag, so an end tag with nothing to close costs nothing
	open   map[string]int
	recipe *scope
	// chunks is the text of the page so far: an element's text is what came after it opened, a child's text set apart by
	// spaces. No element copies its children's text into its own, so deep nesting costs no more than flat.
	chunks []string
}

func (r *reader) currentScope() *scope {
	if len(r.stack) == 0 {
		return nil
	}
	return r.stack[len(r.stack)-1].inside
}

func (r *reader) start(tag string, attrs map[string]string) {
	outer := r.currentScope()
	var owner, opened *scope
	if _, ok := attrs["itemprop"]; ok {
		owner = outer
	}
	if _, ok := attrs["itemscope"]; ok {
		opened = &scope{isRecipe: isRecipeType(attrs["itemtype"]), props: map[string][]string{}}
		if opened.isRecipe && r.recipe == nil {
			r.recipe = opened
		}
	}
	if void[tag] {
		// A void element's value is its attribute
		if attribute, ok := valueAttribute[tag]; ok && owner != nil {
			r.add(owner, attrs, attrs[attribute])
		}
		return
	}
	inside := outer
	if opened != nil {
		inside = opened
	}
	// The child's text is set apart from the parent's own
	r.chunks = append(r.chunks, " ")
	r.stack = append(r.stack, &element{tag: tag, attrs: attrs, scope: opened, owner: owner, inside: inside, from: len(r.chunks)})
	r.open[tag]++
}

func (r *reader) end(tag string) {
	// Close up to the matching element; pages with unclosed tags are common
	if r.open[tag] == 0 {
		return
	}
	for len(r.stack) > 0 {
		e := r.stack[len(r.stack)-1]
		r.stack = r.stack[:len(r.stack)-1]
		r.open[e.tag]--
		if e.owner != nil && e.owner == r.recipe {
			value := strings.Join(pytext.Split(strings.Join(r.chunks[e.from:], "")), " ")
			if attribute, ok := valueAttribute[e.tag]; ok && e.attrs[attribute] != "" {
				value = e.attrs[attribute]
			}
			r.add(e.owner, e.attrs, value)
		}
		r.chunks = append(r.chunks, " ")
		if e.tag == tag {
			break
		}
	}
	if len(r.stack) == 0 {
		r.chunks = r.chunks[:0]
	}
}

func (r *reader) data(text string) {
	if len(r.stack) > 0 {
		r.chunks = append(r.chunks, text)
	}
}

func (r *reader) add(owner *scope, attrs map[string]string, value string) {
	// Only the recipe's own properties: a video's or a rating's name is not the recipe's
	if owner != r.recipe || pytext.Strip(value) == "" {
		return
	}
	for _, name := range pytext.Split(attrs["itemprop"]) {
		if name == "recipeIngredient" && !r.keepIngredient(attrs) {
			continue
		}
		if _, seen := owner.props[name]; !seen {
			owner.names = append(owner.names, name)
		}
		owner.props[name] = append(owner.props[name], strings.Join(pytext.Split(value), " "))
	}
}

// RecipeNode is recipe_node: the page's first schema.org Recipe as a JSON-LD-like node (lists as []any of strings, the
// other properties their first value), or nil. keepIngredient gets the attributes of each recipeIngredient element (a
// site can tell real ingredients from equipment); nil keeps all.
func RecipeNode(page string, keepIngredient func(attrs map[string]string) bool) map[string]any {
	if keepIngredient == nil {
		keepIngredient = func(map[string]string) bool { return true }
	}
	r := &reader{keepIngredient: keepIngredient, open: map[string]int{}}
	z := xhtml.NewTokenizer(strings.NewReader(page))
	for {
		kind := z.Next()
		switch kind {
		case xhtml.ErrorToken:
			if r.recipe == nil {
				return nil
			}
			node := map[string]any{}
			for _, name := range r.recipe.names {
				values := r.recipe.props[name]
				if lists[name] {
					list := make([]any, len(values))
					for i, v := range values {
						list[i] = v
					}
					node[name] = list
				} else {
					node[name] = values[0]
				}
			}
			if len(node) == 0 {
				return nil
			}
			return node
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			attrs := map[string]string{}
			for hasAttr {
				var key, value []byte
				key, value, hasAttr = z.TagAttr()
				attrs[string(key)] = string(value)
			}
			tag := string(name)
			r.start(tag, attrs)
			if kind == xhtml.SelfClosingTagToken {
				r.end(tag)
			}
			// Only script, style, xmp, iframe, noembed and noframes hold raw text (title and textarea hold text)
			if tag == "noscript" {
				z.NextIsNotRawText()
			}
		case xhtml.EndTagToken:
			name, _ := z.TagName()
			r.end(string(name))
		case xhtml.TextToken:
			r.data(string(z.Text()))
		}
	}
}

// Recipe is the recipe the page's microdata holds.
func Recipe(page fetch.Page) (recipes.Draft, bool) { return FromHTML(page.Text(), page.URL, nil) }

// FromHTML is recipe_from_html.
func FromHTML(page, pageURL string, keepIngredient func(map[string]string) bool) (recipes.Draft, bool) {
	node := RecipeNode(page, keepIngredient)
	if node == nil {
		return recipes.Draft{}, false
	}
	return jsonld.FromNode(node, pageURL)
}
