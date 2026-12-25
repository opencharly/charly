package main

// Kong names a flag with `name:"..."`. It does not read `long:"..."`, the spelling of other flag packages: a
// field that has it gets a flag derived from the name of the field, and nothing reports it. So any `long:` key in
// a struct tag of charly/ or of a built-in plugin fails here, with its file:line and the flag Kong gives instead.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
)

func TestKongFlagTags_NoIgnoredLongTagSurvives(t *testing.T) {
	for _, tree := range append([]string{"."}, pluginModuleGrammarTrees(t)...) {
		offenders, files := longTags(t, tree)
		if files == 0 {
			t.Errorf("%s holds no Go file, so nothing of it was read", tree)
		}
		if len(offenders) > 0 {
			t.Errorf("%d struct tag(s) use `long:`, which Kong ignores: it derives the flag from the name of the field. Write `name:`; another spelling renames the flag.\n  %s",
				len(offenders), strings.Join(offenders, "\n  "))
		}
	}
}

// TestLongTagsFindsALongTag shows that the scan reports a `long:` tag, in a directory below the one it is given,
// and reports no `name:` tag.
func TestLongTagsFindsALongTag(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	source := "package sub\n\ntype C struct {\n\tGood string `name:\"good\"`\n\tFromIn string `long:\"from-stdin\"`\n}\n"
	if err := os.WriteFile(filepath.Join(root, "sub", "c.go"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	offenders, files := longTags(t, root)
	want := filepath.Join(root, "sub", "c.go") + ":5  field FromIn  `long:\"from-stdin\"` is inert, Kong gives --from-in"
	if files != 1 || !slices.Equal(offenders, []string{want}) {
		t.Errorf("read %d file(s) and reported %q, want one file and %q", files, offenders, want)
	}
}

// longTags reads every Go file below root, and gives the struct tags with a `long:` key and the number of files.
func longTags(t *testing.T, root string) (offenders []string, files int) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		files++
		ast.Inspect(f, func(n ast.Node) bool {
			field, ok := n.(*ast.Field)
			if !ok || field.Tag == nil {
				return true
			}
			raw, err := strconv.Unquote(field.Tag.Value)
			if err != nil {
				return true
			}
			long, ok := reflect.StructTag(raw).Lookup("long")
			if !ok {
				return true
			}
			name := "<embedded>"
			if len(field.Names) > 0 {
				name = field.Names[0].Name
			}
			offenders = append(offenders, fmt.Sprintf("%s:%d  field %s  `long:%q` is inert, Kong gives --%s",
				path, fset.Position(field.Tag.Pos()).Line, name, long, kongFlagName(name)))
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("read the Go files below %s: %v", root, err)
	}
	return offenders, files
}

// kongFlagName is the flag Kong derives from the name of a field. Kong itself answers, on a struct of that one
// field, so this test holds no rule of its own for it.
func kongFlagName(field string) string {
	if field == "" || !ast.IsExported(field) {
		return "?"
	}
	t := reflect.StructOf([]reflect.StructField{{
		Name: field,
		Type: reflect.TypeOf(""),
		Tag:  reflect.StructTag(`help:"x"`),
	}})
	k, err := kong.New(reflect.New(t).Interface(), kong.Name("probe"), kong.Exit(func(int) {}))
	if err != nil {
		return "?"
	}
	for _, f := range k.Model.Flags {
		if f.Name != "help" {
			return f.Name
		}
	}
	return "?"
}

// pluginModuleGrammarTrees returns the directory of each built-in plugin's module, as `go list -m` answers it in
// this module. A module the cache does not hold is downloaded first.
func pluginModuleGrammarTrees(t *testing.T) []string {
	t.Helper()
	const pluginPrefix = "github.com/opencharly/plugin-"
	list := func() (dirs map[string]string, missing []string) {
		out, err := exec.Command("go", "list", "-m", "-f", "{{.Path}} {{.Dir}}", "all").Output()
		if err != nil {
			t.Fatalf("go list -m all: %v", err)
		}
		dirs = map[string]string{}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			path, dir, _ := strings.Cut(strings.TrimSpace(line), " ")
			if !strings.HasPrefix(path, pluginPrefix) {
				continue
			}
			if dir == "" {
				missing = append(missing, path)
				continue
			}
			dirs[path] = dir
		}
		return dirs, missing
	}
	dirs, missing := list()
	if len(missing) > 0 {
		if out, err := exec.Command("go", append([]string{"mod", "download"}, missing...)...).CombinedOutput(); err != nil {
			t.Fatalf("go mod download %v: %v\n%s", missing, err, out)
		}
		dirs, missing = list()
		if len(missing) > 0 {
			t.Fatalf("plugin modules still have no directory after go mod download: %v", missing)
		}
	}
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}
