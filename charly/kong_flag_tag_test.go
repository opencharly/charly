package main

// The KONG FLAG-TAG gate — the mechanical guard against a silently-ignored flag
// rename reappearing.
//
// Kong renames a flag with `name:"..."`. The go-flags/jessevdk spelling is
// `long:"..."`, and Kong does not read it: a struct tag carrying `long:` is
// inert, so Kong falls back to deriving the flag from the FIELD NAME. Nothing
// errors. The author writes an intent the binary discards.
//
// This gate keeps every flag on `name:`: any `long:` key in any struct tag under
// charly/ fails, with the file:line and the flag Kong would ACTUALLY ship.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
)

// kongGrammarTrees are the directories, relative to the repo root, that hold
// this repo's Kong grammar structs.
var kongGrammarTrees = []string{"charly"}

// scanFloor guards against a VACUOUS pass. If the walk finds fewer than this
// many `name:`-tagged fields, it did not read the tree it reports on — a moved
// directory or a broken path would otherwise show up as a green test. charly/main.go
// holds that many.
const scanFloor = 6

func TestKongFlagTags_NoIgnoredLongTagSurvives(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "charly")); err != nil {
		t.Fatalf("repo root %s has no charly/ — the gate is not reading the tree it reports on: %v", root, err)
	}

	var offenders []string
	nameTags, filesScanned := 0, 0

	for _, tree := range kongGrammarTrees {
		base := filepath.Join(root, tree)
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if n := d.Name(); n == "vendor" || n == "node_modules" || strings.HasPrefix(n, ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") {
				return nil
			}
			filesScanned++

			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return nil // not this gate's job to report unparseable Go; the build catches it
			}
			ast.Inspect(f, func(n ast.Node) bool {
				st, ok := n.(*ast.StructType)
				if !ok || st.Fields == nil {
					return true
				}
				for _, field := range st.Fields.List {
					if field.Tag == nil {
						continue
					}
					raw, err := strconv.Unquote(field.Tag.Value)
					if err != nil {
						continue
					}
					tag := reflect.StructTag(raw)
					if _, ok := tag.Lookup("name"); ok {
						nameTags++
					}
					long, ok := tag.Lookup("long")
					if !ok {
						continue
					}
					fieldName := "<embedded>"
					if len(field.Names) > 0 {
						fieldName = field.Names[0].Name
					}
					rel, relErr := filepath.Rel(root, path)
					if relErr != nil {
						rel = path
					}
					offenders = append(offenders, strings.Join([]string{
						rel + ":" + strconv.Itoa(fset.Position(field.Tag.Pos()).Line),
						"field " + fieldName,
						`long:"` + long + `" is inert — Kong ships --` + kongFlagName(fieldName),
					}, "  "))
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", base, err)
		}
	}

	if nameTags < scanFloor {
		t.Fatalf("found only %d name:-tagged fields across %d files in %v — below the %d floor, so this gate did not read the Kong grammar and its pass would be vacuous",
			nameTags, filesScanned, kongGrammarTrees, scanFloor)
	}

	if len(offenders) > 0 {
		t.Errorf("%d struct tag(s) use go-flags `long:` syntax, which Kong ignores — Kong derives the flag from the FIELD NAME instead, so the declared intent never ships. Use `name:` (and pick the spelling deliberately: changing it renames a shipped flag).\n  %s",
			len(offenders), strings.Join(offenders, "\n  "))
	}
}

// kongFlagName asks KONG what flag a field name yields, so the failure message
// names the flag that would ACTUALLY ship rather than one this file predicts.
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
