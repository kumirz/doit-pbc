package core_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The core (and what it depends on) may import only canonical types and
// the ports, never an adapter: that is what keeps vendor payloads out.
func TestCoreImportsOnlyAllowedPackages(t *testing.T) {
	allowed := map[string][]string{
		"core":      {"doit-pbc/canonical", "doit-pbc/ports", "doit-pbc/store", "doit-pbc/clock"},
		"store":     {"doit-pbc/canonical"},
		"canonical": {},
		"ports":     {"doit-pbc/canonical"},
	}
	for dir, ok := range allowed {
		files, _ := filepath.Glob(filepath.Join("..", dir, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			pf, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range pf.Imports {
				path, _ := strconv.Unquote(imp.Path.Value)
				if !strings.HasPrefix(path, "doit-pbc/") {
					continue
				}
				permitted := false
				for _, a := range ok {
					permitted = permitted || path == a
				}
				if !permitted {
					t.Errorf("%s imports %s; %s may import only %v", f, path, dir, ok)
				}
			}
		}
	}
}
