package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestNoProviderRefMapInKernel: which plugin serves a word is said by the plugin's own candy and resolved
// in a scope (D-PLUG-8), so no code of core says it. It refuses two shapes outside the tests: the
// repository of a plugin in a string, and a map whose keys are registry keys (`verb:command`).
func TestNoProviderRefMapInKernel(t *testing.T) {
	const generated = "plugins_generated.go" // the imports of the built-in plugins

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	var offenders []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if name == generated {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.BasicLit:
				if v.Kind == token.STRING {
					s := strings.Trim(v.Value, "`\"")
					if strings.Contains(s, "opencharly/plugin-") {
						offenders = append(offenders, name+": the repository of a plugin "+v.Value)
					}
				}
			case *ast.CompositeLit:
				// A map whose keys are registry keys ("<role>:<word>").
				if !isStringKeyedMap(v) {
					return true
				}
				for _, elt := range v.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					key, ok := kv.Key.(*ast.BasicLit)
					if !ok || key.Kind != token.STRING {
						continue
					}
					if isRegistryKey(strings.Trim(key.Value, "`\"")) {
						offenders = append(offenders, name+": a map keyed by "+key.Value)
					}
				}
			}
			return true
		})
	}
	if len(offenders) > 0 {
		t.Errorf("core says which plugin serves a word:\n  %s",
			strings.Join(offenders, "\n  "))
	}
}

// isStringKeyedMap reports whether a composite literal is a map from strings, or from the contract's registry keys.
func isStringKeyedMap(v *ast.CompositeLit) bool {
	mt, ok := v.Type.(*ast.MapType)
	if !ok {
		return false
	}
	switch key := mt.Key.(type) {
	case *ast.Ident:
		return key.Name == "string"
	case *ast.SelectorExpr:
		return key.Sel.Name == "Key"
	}
	return false
}

// TestAMapFromStringsOrKeysIsSeen.
func TestAMapFromStringsOrKeysIsSeen(t *testing.T) {
	for text, want := range map[string]bool{
		`map[string]int{"a": 1}`:   true,
		`map[spec.Key]int{"a": 1}`: true,
		`map[int]int{1: 1}`:        false,
		`[]string{"a"}`:            false,
	} {
		e, err := parser.ParseExpr(text)
		if err != nil {
			t.Fatal(err)
		}
		if got := isStringKeyedMap(e.(*ast.CompositeLit)); got != want {
			t.Errorf("%s: %t", text, got)
		}
	}
}

// isRegistryKey reports whether s is a registry key: a role of the contract, a colon and a word.
func isRegistryKey(s string) bool {
	i := strings.IndexByte(s, ':')
	if i <= 0 || i == len(s)-1 {
		return false
	}
	return slices.Contains(spec.ProviderClasses, s[:i]) || s[:i] == string(ClassHost)
}
