package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoSubstrateWordSwitchInDeployConsult: no code compares a `.Target` with the word of a deployment kind. How a
// kind behaves is what its plugin declares, read off the node (D-CORE-2). No file is exempt.
func TestNoSubstrateWordSwitchInDeployConsult(t *testing.T) {
	substrateWords := map[string]bool{
		"pod": true, "vm": true, "local": true, "kubernetes": true, "kindcluster": true, "kubevirt": true,
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	// The deploy code of the sdk is held to the same rule. It is found through the module this build resolves.
	dkDir := sdkDeploykitSourceDir(t)
	dkFiles, err := filepath.Glob(filepath.Join(dkDir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(dkFiles) == 0 {
		t.Fatalf("gate: no sdk/deploykit sources found under %q — the gate must not silently pass with zero sdk coverage", dkDir)
	}
	files = append(files, dkFiles...)
	fset := token.NewFileSet()
	var violations []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		astF, err := parser.ParseFile(fset, f, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		ast.Inspect(astF, func(n ast.Node) bool {
			be, ok := n.(*ast.BinaryExpr)
			if !ok || (be.Op != token.EQL && be.Op != token.NEQ) {
				return true
			}
			// One operand a `.Target` selector, the other a substrate-word string literal.
			isTargetSel := func(e ast.Expr) bool {
				sel, ok := e.(*ast.SelectorExpr)
				return ok && sel.Sel.Name == "Target"
			}
			wordLit := func(e ast.Expr) (string, bool) {
				lit, ok := e.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return "", false
				}
				w := strings.Trim(lit.Value, `"`)
				return w, substrateWords[w]
			}
			var word string
			var hit bool
			if isTargetSel(be.X) {
				word, hit = wordLit(be.Y)
			} else if isTargetSel(be.Y) {
				word, hit = wordLit(be.X)
			}
			if hit {
				pos := fset.Position(be.Pos())
				violations = append(violations, fmt.Sprintf("%s:%d: .Target %s %q", f, pos.Line, be.Op, word))
			}
			return true
		})
	}
	if len(violations) > 0 {
		t.Fatalf("code branches on the word of a deployment kind; read what its plugin declares instead (D-CORE-2):\n  %s", strings.Join(violations, "\n  "))
	}
}

// sdkDeploykitSourceDir is the directory of the deploykit package of the sdk this build resolves. It fails the test
// when there is none, so that the gate never passes on nothing.
func sdkDeploykitSourceDir(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/opencharly/sdk").Output()
	if err != nil {
		t.Fatalf("gate: locating the sdk module source (go list -m github.com/opencharly/sdk): %v", err)
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		t.Fatal("gate: go list -m github.com/opencharly/sdk returned an empty dir — the gate must not silently pass")
	}
	return filepath.Join(dir, "deploykit")
}
