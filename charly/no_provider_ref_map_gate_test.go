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
				// A map[string]string whose keys are capability strings ("<class>:<word>").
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
					if capabilityKeyRE(strings.Trim(key.Value, "`\"")) {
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

// isStringKeyedMap reports whether a composite literal is a `map[string]<...>` — the shape a
// table of words takes. (A struct literal or a slice literal is not it.)
func isStringKeyedMap(v *ast.CompositeLit) bool {
	if v.Type == nil {
		return false
	}
	mt, ok := v.Type.(*ast.MapType)
	if !ok {
		return false
	}
	key, ok := mt.Key.(*ast.Ident)
	return ok && key.Name == "string"
}

// capabilityKeyRE reports whether s looks like a reserved-word capability key
// ("<class>:<word>" or the command three-segment form) — the key a word→ref map would use.
func capabilityKeyRE(s string) bool {
	i := strings.IndexByte(s, ':')
	if i <= 0 || i == len(s)-1 {
		return false
	}
	return slices.Contains(spec.ProviderClasses, s[:i]) || s[:i] == string(ClassHost)
}
