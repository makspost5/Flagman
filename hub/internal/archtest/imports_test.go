package archtest

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/makspost5/Flagman/hub/"

// kinds puts every package of internal/ in its place (hub/ARCHITECTURE.md, "Packages").
// A new package must be added here, and to ARCHITECTURE.md.
var kinds = map[string]string{
	"api":     "base",
	"browser": "base",
	"config":  "base",
	"fsperm":  "base",
	"metrics": "base",
	"store":   "base",
	"auth":    "feature",
	"graphs":  "feature",
	"server":  "server",
}

// allowed says which packages one may import: base packages nothing of the hub; a feature
// the base and auth (for Identity); the server anything but cmd.
func allowed(from, to string) bool {
	switch kinds[from] {
	case "base":
		return false
	case "feature":
		return kinds[to] == "base" || to == "auth"
	case "server":
		return kinds[to] == "base" || kinds[to] == "feature"
	}
	return false
}

func TestImportDirection(t *testing.T) {
	entries, err := os.ReadDir("..")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, e := range entries {
		if !e.IsDir() || e.Name() == "archtest" {
			continue
		}
		pkg := e.Name()
		if _, ok := kinds[pkg]; !ok {
			t.Errorf("internal/%s is not in the layout: add it to kinds here and to hub/ARCHITECTURE.md", pkg)
			continue
		}
		for _, imp := range imports(t, filepath.Join("..", pkg)) {
			to, ok := strings.CutPrefix(imp, module+"internal/")
			if !ok {
				if strings.HasPrefix(imp, module) {
					t.Errorf("internal/%s imports %s: internal packages import only internal ones", pkg, imp)
				}
				continue
			}
			to, _, _ = strings.Cut(to, "/")
			checked++
			if to != pkg && !allowed(pkg, to) {
				t.Errorf("internal/%s (%s) must not import internal/%s (%s); see hub/ARCHITECTURE.md",
					pkg, kinds[pkg], to, kinds[to])
			}
		}
	}
	if checked < 5 { // the walk itself must have found the hub's imports
		t.Fatalf("only %d imports checked", checked)
	}
}

// imports lists the imports of the non-test Go files in dir and below. Tests are left out on
// purpose: a test may set up whatever it needs.
func imports(t *testing.T, dir string) []string {
	seen := map[string]bool{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, s := range f.Imports {
			p, _ := strconv.Unquote(s.Path.Value)
			seen[p] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// TestRulesCatchABadImport keeps allowed honest: the cases the layout forbids.
func TestRulesCatchABadImport(t *testing.T) {
	for _, c := range [][2]string{
		{"store", "auth"}, {"api", "store"}, {"graphs", "server"}, {"auth", "graphs"}, {"auth", "server"},
	} {
		if allowed(c[0], c[1]) {
			t.Errorf("%s -> %s is allowed", c[0], c[1])
		}
	}
	for _, c := range [][2]string{{"graphs", "auth"}, {"graphs", "store"}, {"server", "graphs"}, {"auth", "api"}} {
		if !allowed(c[0], c[1]) {
			t.Errorf("%s -> %s is refused", c[0], c[1])
		}
	}
}
