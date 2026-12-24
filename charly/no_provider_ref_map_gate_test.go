package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestNoProviderRefMapInKernel: core does not know which plugin serves which word. No file holds the reference of a
// plugin candy, nor a map of strings whose keys are `<role>:<word>`.
func TestNoProviderRefMapInKernel(t *testing.T) {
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
					if strings.Contains(s, "github.com/opencharly/") && strings.Contains(s, "/candy/") {
						offenders = append(offenders, name+": candy-ref literal "+v.Value)
					}
				}
			case *ast.CompositeLit:
				// A map[string]string whose keys are capability strings ("<role>:<word>").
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
					if capabilityKey.MatchString(strings.Trim(key.Value, "`\"")) {
						offenders = append(offenders, name+": word→ref map key "+key.Value)
					}
				}
			}
			return true
		})
	}
	if len(offenders) > 0 {
		t.Errorf("charly kernel carries a word→provider fact (it belongs in the plugin's repository):\n  %s",
			strings.Join(offenders, "\n  "))
	}
}

// isStringKeyedMap reports whether a composite literal is a map with string keys.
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

// capabilityKey matches the key of a word: a role of D-ROLE-6, a colon and the word.
var capabilityKey = regexp.MustCompile(`^(kind|driver|verb|subcommand|type|api|host):.`)
