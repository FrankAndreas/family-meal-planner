package api_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// tests/test_architecture.py: internal/api (the routes), internal/auth (the login guards) and cmd are the HTTP
// layer; everything else is used by them and knows nothing of HTTP, so it also works outside a request (the importer
// runs in a goroutine of its own).
const module = "github.com/frankandreas/family-meal-planner/backend-go"

// httpHelpers are packages of the HTTP layer besides api and auth, each for its reason.
var httpHelpers = map[string]string{
	"apierr":    "http_errors.py: the routes' error answers",
	"opt":       "the request value that tells 'not sent' from null: a Huma schema type",
	"apitest":   "the tests' world: a fake hub, a route of its own",
	"fetchtest": "the link fetcher's tests' fake web server",
}

// clients talk to other servers with net/http's client; nothing of Huma or a server.
var clients = map[string]bool{"fetch": true, "ai": true, "bring": true, "swissmilk": true}

func isHTTPLayer(name string) bool {
	_, helper := httpHelpers[name]
	return name == "api" || name == "auth" || name == "cmd" || helper
}

// packageImports are the imports of each package (its folder under internal/, the folder of cmd's), without the
// tests, and the net/http names its code uses besides a status code or a method.
type packageImports struct {
	imports map[string]bool
	// names of net/http used, e.g. "Server" for http.Server, other than Status*/Method*
	httpNames map[string]bool
}

func read(t *testing.T, root string) map[string]*packageImports {
	t.Helper()
	found := map[string]*packageImports{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		name := filepath.Base(filepath.Dir(path))
		if strings.Contains(path, "/cmd/") {
			name = "cmd"
		}
		pkg := found[name]
		if pkg == nil {
			pkg = &packageImports{imports: map[string]bool{}, httpNames: map[string]bool{}}
			found[name] = pkg
		}
		for key, value := range scan(t, string(source)) {
			if strings.HasPrefix(key, "net/http.") {
				pkg.httpNames[strings.TrimPrefix(key, "net/http.")] = value
			} else {
				pkg.imports[key] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// scan returns the paths a file imports (any form: aliased, blank, dot) and, as "net/http.Name", the names it uses of
// net/http, whatever the file calls the package.
func scan(t *testing.T, source string) map[string]bool {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "x.go", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	local := ""
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		found[path] = true
		if path == "net/http" {
			local = "http"
			if spec.Name != nil {
				local = spec.Name.Name
			}
			if local == "." || local == "_" {
				found["net/http."+local] = true // used as it is: counted as a use
			}
		}
	}
	if local != "" {
		ast.Inspect(file, func(node ast.Node) bool {
			if sel, ok := node.(*ast.SelectorExpr); ok {
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == local {
					found["net/http."+sel.Sel.Name] = true
				}
			}
			return true
		})
	}
	return found
}

func TestImportsSeenInEveryForm(t *testing.T) {
	source := `package x
import (
	"net/http"
	h "net/http/httptest"
	_ "github.com/danielgtaylor/huma/v2"
	"` + module + `/internal/api"
)
func later() { _ = http.StatusOK; _ = http.Server{} }
`
	got := scan(t, source)
	for _, want := range []string{"net/http", "net/http/httptest", "github.com/danielgtaylor/huma/v2", module + "/internal/api", "net/http.StatusOK", "net/http.Server"} {
		if !got[want] {
			t.Errorf("%q not seen in %q", want, slices.Sorted(maps.Keys(got)))
		}
	}
}

func TestNoPackageUsesTheRoutes(t *testing.T) {
	wrong := map[string]bool{}
	for name, pkg := range read(t, "../..") {
		// apitest is the tests' world: it builds the app, as Python's tests/ do with main
		if name != "cmd" && name != "apitest" && pkg.imports[module+"/internal/api"] {
			wrong[name] = true
		}
	}
	if len(wrong) > 0 {
		t.Errorf("only cmd uses internal/api, but also %q", slices.Sorted(maps.Keys(wrong)))
	}
}

// A status code or a method is only a name for a number or a word: it is no net/http server type.
func serverNames(pkg *packageImports) []string {
	var names []string
	for name := range pkg.httpNames {
		if !strings.HasPrefix(name, "Status") && !strings.HasPrefix(name, "Method") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func TestOnlyAPIKnowsHTTP(t *testing.T) {
	wrong := map[string][]string{}
	for name, pkg := range read(t, "../..") {
		if isHTTPLayer(name) {
			continue
		}
		var found []string
		for path := range pkg.imports {
			if strings.HasPrefix(path, "github.com/danielgtaylor/huma") || path == "net/http/httptest" || strings.HasPrefix(path, "net/http/httputil") {
				found = append(found, path)
			}
		}
		if names := serverNames(pkg); len(names) > 0 && !clients[name] {
			found = append(found, "net/http: "+strings.Join(names, ", "))
		}
		if clients[name] {
			// a client may use net/http's client, never Huma or a server
			found = slices.DeleteFunc(found, func(s string) bool { return strings.HasPrefix(s, "net/http:") })
			if slices.ContainsFunc(serverNames(pkg), func(n string) bool {
				return n == "Server" || n == "ServeMux" || n == "Handler" || n == "HandlerFunc" || n == "ListenAndServe"
			}) {
				found = append(found, "net/http server types")
			}
		}
		if len(found) > 0 {
			slices.Sort(found)
			wrong[name] = found
		}
	}
	if len(wrong) > 0 {
		t.Errorf("packages that know HTTP without being the HTTP layer: %v", wrong)
	}
}

// Python's second assertion: nothing outside the HTTP layer imports a module of it. apierr is the exception (it holds
// Refused, errors.py, which knows nothing of HTTP but a status); apitest builds the app for the tests.
func TestNothingBelowTheHTTPLayerImportsIt(t *testing.T) {
	forbidden := []string{"api", "auth", "opt", "apitest", "fetchtest"}
	wrong := map[string][]string{}
	for name, pkg := range read(t, "../..") {
		if isHTTPLayer(name) {
			continue
		}
		for _, layer := range forbidden {
			if pkg.imports[module+"/internal/"+layer] || pkg.imports[module+"/internal/fetch/"+layer] {
				wrong[name] = append(wrong[name], layer)
			}
		}
	}
	if len(wrong) > 0 {
		t.Errorf("packages below the HTTP layer import it: %v", wrong)
	}
}
