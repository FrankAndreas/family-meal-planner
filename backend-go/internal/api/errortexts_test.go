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

// codes are the error codes in the code: what is given to apierr.New, NotFound, Refuse and Missing, valueError (Python's
// ValueError), the Code of a Refused, the Detail of an apierr.Error, an Err* variable made with errors.New, the bring
// package's constants, a variable named code; and any string that is a key of a locale's errors. The tests' own helpers (apitest, fetchtest) are not the backend.
func codes(t *testing.T) map[string]bool {
	t.Helper()
	found := map[string]bool{}
	keys := map[string]map[string]bool{"de": localeErrors(t, "de"), "en": localeErrors(t, "en")}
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
			// Whatever the spelling: a string that is a text's key in a locale is a code
			if text, ok := node.(*ast.BasicLit); ok && text.Kind == token.STRING {
				if value, err := strconv.Unquote(text.Value); err == nil && (keys["de"][value] || keys["en"][value]) && value != "generic" && value != "network" {
					found[value] = true
				}
			}
			switch node := node.(type) {
			case *ast.CallExpr:
				if fun, ok := node.Fun.(*ast.SelectorExpr); ok {
					// bad.valueError("not_a_web_link", ...): Python's ValueError("not_a_web_link")
					if fun.Sel.Name == "valueError" && len(node.Args) > 0 {
						add(node.Args[0])
					}
					if pkg, ok := fun.X.(*ast.Ident); ok && pkg.Name == "apierr" && slices.Contains([]string{"New", "NotFound", "Refuse", "Missing"}, fun.Sel.Name) {
						for _, arg := range node.Args {
							add(arg)
						}
					}
				}
			case *ast.ValueSpec:
				// var ErrStapleEmpty = errors.New("staple_empty") (Python's ValueError("staple_empty")); the bring
				// package's constants of a Failed's codes
				for i, name := range node.Names {
					if i >= len(node.Values) {
						break
					}
					switch value := node.Values[i].(type) {
					case *ast.CallExpr:
						if fun, ok := value.Fun.(*ast.SelectorExpr); ok && strings.HasPrefix(name.Name, "Err") && fun.Sel.Name == "New" && len(value.Args) == 1 {
							add(value.Args[0])
						}
					case *ast.BasicLit:
						if file.Name.Name == "bring" {
							add(value)
						}
					}
				}
			case *ast.AssignStmt:
				// code := "nothing_found"; code = "swissmilk_unreadable"
				for i, left := range node.Lhs {
					if name, ok := left.(*ast.Ident); ok && name.Name == "code" && i < len(node.Rhs) {
						add(node.Rhs[i])
					}
				}
			case *ast.CompositeLit:
				// Refused{Code: "ai_off", ...}; apierr.Error{Detail: "not_logged_in", ...}
				var name string
				switch typ := node.Type.(type) {
				case *ast.SelectorExpr:
					name = typ.Sel.Name
				case *ast.Ident:
					name = typ.Name
				}
				for _, elt := range node.Elts {
					if pair, ok := elt.(*ast.KeyValueExpr); ok {
						if key, ok := pair.Key.(*ast.Ident); ok && (name == "Refused" && key.Name == "Code" || name == "Error" && key.Name == "Detail") {
							add(pair.Value)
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
	for _, want := range []string{"no_access", "recipe_not_found", "entry_not_found", "ai_off", "ai_limit", "photo_unreadable",
		"not_logged_in", "staple_empty", "not_a_web_link", "recipe_or_note", "unknown_unit", "bring_login_expired", "bring_login_failed", "bring_list_gone", "bring_failed", "nothing_found", "swissmilk_unreadable"} {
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
