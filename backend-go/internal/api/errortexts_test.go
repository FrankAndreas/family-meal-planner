package api_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// tests/test_error_texts.py: every error code the backend sends has a text in both frontend languages (else people
// read "Something went wrong").

var codeShape = regexp.MustCompile(`^[a-z]+(_[a-z]+)*$`)

// codes are the error codes in the code: what is given to apierr.New, NotFound, Refuse and Missing, and the Code of a
// Refused. The tests' own helpers (apitest, fetchtest) are not the backend.
func codes(t *testing.T) map[string]bool {
	t.Helper()
	found := map[string]bool{}
	add := func(expr ast.Expr) {
		if text, ok := expr.(*ast.BasicLit); ok && text.Kind == token.STRING {
			if value, err := strconv.Unquote(text.Value); err == nil && codeShape.MatchString(value) {
				found[value] = true
			}
		}
	}
	err := filepath.WalkDir("../..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == "apitest" || entry.Name() == "fetchtest" || entry.Name() == "testdata") {
			return filepath.SkipDir
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.CallExpr:
				if fun, ok := node.Fun.(*ast.SelectorExpr); ok {
					if pkg, ok := fun.X.(*ast.Ident); ok && pkg.Name == "apierr" && slices.Contains([]string{"New", "NotFound", "Refuse", "Missing"}, fun.Sel.Name) {
						for _, arg := range node.Args {
							add(arg)
						}
					}
				}
			case *ast.CompositeLit:
				// Refused{Code: "ai_off", ...}
				var name string
				switch typ := node.Type.(type) {
				case *ast.SelectorExpr:
					name = typ.Sel.Name
				case *ast.Ident:
					name = typ.Name
				}
				if name == "Refused" {
					for _, elt := range node.Elts {
						if pair, ok := elt.(*ast.KeyValueExpr); ok {
							if key, ok := pair.Key.(*ast.Ident); ok && key.Name == "Code" {
								add(pair.Value)
							}
						}
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// localeErrors are the keys of the `errors: {` block of a frontend locale.
func localeErrors(t *testing.T, name string) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile("../../../frontend/src/locales/" + name + ".ts")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	start := strings.Index(text, "    errors: {")
	if start < 0 {
		t.Fatalf("%s.ts has no errors block", name)
	}
	block := text[start:]
	block = block[:strings.Index(block[1:], "\n    },")+1]
	found := map[string]bool{}
	for _, match := range regexp.MustCompile(`(?m)^\s+(\w+):`).FindAllStringSubmatch(block, -1) {
		found[match[1]] = true
	}
	return found
}

func TestCodesFound(t *testing.T) {
	found := codes(t)
	for _, want := range []string{"no_access", "recipe_not_found", "entry_not_found", "ai_off", "ai_limit", "photo_unreadable"} {
		if !found[want] {
			t.Errorf("code %q not found in the code (found %q)", want, slices.Sorted(maps.Keys(found)))
		}
	}
}

func TestEveryCodeHasAText(t *testing.T) {
	found := codes(t)
	for _, name := range []string{"de", "en"} {
		texts := localeErrors(t, name)
		for _, code := range slices.Sorted(maps.Keys(found)) {
			if !texts[code] {
				t.Errorf("%s: no text for the error code %q", name, code)
			}
		}
	}
}
