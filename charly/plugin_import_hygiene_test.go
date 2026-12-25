package main

import (
	goast "go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A built-in plugin requires sdk or spec directly only when its code imports it: an unused require still
// takes part in choosing the versions the binary is built with.
func TestABuiltinPluginImportsWhatItRequires(t *testing.T) {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Path}} {{.Dir}}", "all").Output()
	if err != nil {
		t.Fatalf("go list -m all: %v", err)
	}
	checked := 0
	for line := range strings.Lines(string(out)) {
		module, dir, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || !strings.HasPrefix(module, "github.com/opencharly/plugin-") {
			continue
		}
		checked++
		for _, required := range unusedContracts(t, dir) {
			t.Errorf("%s requires %s and imports nothing of it", module, required)
		}
	}
	if checked < len(builtinPlugins) {
		t.Errorf("the module list has %d plugins, and the binary carries %d", checked, len(builtinPlugins))
	}
}

// unusedContracts is which of sdk and spec the module in dir requires directly and does not import.
func unusedContracts(t *testing.T, dir string) []string {
	t.Helper()
	out, err := exec.Command("go", "mod", "edit", "-print", filepath.Join(dir, "go.mod")).Output()
	if err != nil {
		t.Fatalf("read the go.mod of %s: %v", dir, err)
	}
	var unused []string
	for line := range strings.Lines(string(out)) {
		for _, module := range []string{"github.com/opencharly/sdk", "github.com/opencharly/spec"} {
			if fields := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "require ")); len(fields) == 2 && fields[0] == module && !imports(t, dir, module) {
				unused = append(unused, module)
			}
		}
	}
	return unused
}

func imports(t *testing.T, dir, module string) bool {
	t.Helper()
	found := false
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".go" {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		found = found || slices.ContainsFunc(file.Imports, func(i *goast.ImportSpec) bool {
			p := strings.Trim(i.Path.Value, `"`)
			return p == module || strings.HasPrefix(p, module+"/")
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestUnusedContracts(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"go.mod":  "module example.org/p\n\nrequire (\n\tgithub.com/opencharly/sdk v0.1.0\n\tgithub.com/opencharly/spec v0.1.0\n)\n",
		"main.go": "package main\n\nimport _ \"github.com/opencharly/sdk/kit\"\n",
	})
	if got := unusedContracts(t, dir); !slices.Equal(got, []string{"github.com/opencharly/spec"}) {
		t.Errorf("unused: %v", got)
	}
}
