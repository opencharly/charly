package main

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/spec/spec"
)

// realDirectives is the schema of a project that brings no plugin of its own.
func realDirectives(t *testing.T) kindTable {
	t.Helper()
	r, err := openProject(writeTree(t, map[string]string{"charly.yml": "repo: acme/x\n"}), "", schemaBuiltins(), repoSource{}, nil)
	if err == nil {
		err = r.parse()
	}
	if err != nil {
		t.Fatal(err)
	}
	return r.Scopes[0].Project.kinds
}

func directives(t *testing.T, text string) parsedDocument {
	t.Helper()
	doc, _, err := topLevel([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	d := parsedDocument{File: "charly.yml", Directives: map[string]*yaml.Node{}}
	for word, value := range doc {
		d.Directives[word] = &value
	}
	return d
}

// TestEveryDirectiveShowsItsForm (D-SCH-5): an error shows a person the form to write, so each directive of the schema
// has one, and the schema takes it.
func TestEveryDirectiveShowsItsForm(t *testing.T) {
	table := realDirectives(t)
	if have, want := slices.Sorted(maps.Keys(directiveForms)), slices.Sorted(maps.Keys(table.Directives)); !slices.Equal(have, want) {
		t.Errorf("forms of %v, and the schema has %v", have, want)
	}
	for word, form := range directiveForms {
		d := directives(t, form)
		if _, ok := d.Directives[word]; !ok || len(d.Directives) != 1 {
			t.Errorf("the form of %s writes %v", word, slices.Collect(maps.Keys(d.Directives)))
		}
		if err := d.judge(table); err != nil {
			t.Errorf("the schema refuses the form of %s: %v", word, err)
		}
	}
}

// TestADirectiveInAnotherFormSaysWhatToWrite (D-SCH-5): the error names the line and the form, and no type of the program.
// The head of a document is read before there is a schema, and the schema judges the rest.
func TestADirectiveInAnotherFormSaysWhatToWrite(t *testing.T) {
	said := func(t *testing.T, err error, word, want string) {
		t.Helper()
		if err == nil {
			t.Fatal("it is taken")
		}
		form := "write `" + word + ":` in this form:\n  " + strings.ReplaceAll(directiveForms[word], "\n", "\n  ")
		for _, part := range []string{want, form, "in this form:"} {
			if strings.Count(err.Error(), part) != 1 {
				t.Errorf("%q is not there once in:\n%v", part, err)
			}
		}
		if strings.Contains(err.Error(), "!!") || strings.Contains(err.Error(), "main.") {
			t.Errorf("it names a type of the program: %v", err)
		}
	}
	read := func(t *testing.T, text string) error {
		p, err := readProjects(writeTree(t, map[string]string{"charly.yml": text}), repoSource{}, nil)
		if err != nil {
			return err
		}
		_, lost := declarationWalk([]*projectScope{{Project: p}}, repoSource{})
		if len(lost) != 1 {
			t.Fatalf("lost %v", lost)
		}
		return lost[0].Err
	}
	for text, want := range map[string]string{
		"import:\n- lib: '@github.com/o/lib:v1'\n":   "line 2: import: it is not of its form",
		"import:\n  lib: github.com/o/lib\n":         `charly.yml:2: import "lib": "github.com/o/lib" is not a repository reference`,
		"import:\n  lib:\n    dir: x\n":              "line 3: import: an entry is a repository reference or {path: <directory>}",
		"import:\n  lib: [x]\n":                      "line 2: import: an entry is a repository reference or {path: <directory>}",
		"discover:\n  candy: {recursive: true}\n":    "line 2: discover: it is not of its form",
		"discover:\n- x\n- {path: candy}\n":          "line 3: discover: an entry is a directory of the project",
		"repo: [acme/shop]\n":                        "line 1: repo: it is not of its form",
		"import:\n  [a]: x\n":                        "line 2: import: it is not of its form",
		"import:\n  lib: {path: a, dir: b}\n":        "line 2: import: an entry is a repository reference or {path: <directory>}",
		"import:\n  lib: {path: a, dir: [b]}\n":      "line 2: import: an entry is a repository reference or {path: <directory>}",
		"discover: candy\n":                          "line 1: discover: it is not of its form",
		"plugin: 7\n":                                "line 1: plugin: it is not of its form",
		"repo: acme/x\nplugin:\n  tool: acme/tool\n": `charly.yml:3: closure: plugin tool: "acme/tool" is not a repository reference`,
	} {
		word := strings.TrimPrefix(text, "repo: acme/x\n")
		word = word[:strings.IndexByte(word, ':')]
		t.Run(text, func(t *testing.T) { said(t, read(t, text), word, want) })
	}
	table := realDirectives(t)
	for text, want := range map[string]string{
		"\ndefault: [a]\n":                "charly.yml:2: default: ",
		"default: [a]\nrepo: acme/shop\n": "charly.yml:1: default: ", // the right one after it shows nothing
		"driver: podman\n":                "charly.yml:1: driver: ",
		"driver: {pod: nonesuch}\n":       "charly.yml:1: driver.pod: ",
		"port_range: 2000-3000\n":         "charly.yml:1: port_range: ",
		"port_range: {from: a, to: b}\n":  "charly.yml:1: port_range.to: ",
		"repo: github.com/acme/shop\n":    "charly.yml:1: repo: ",
		"local_install: {a: 1}\n":         "charly.yml:1: local_install: ",
	} {
		word := strings.TrimSpace(text[:strings.IndexByte(text, ':')])
		t.Run(text, func(t *testing.T) { d := directives(t, text); said(t, d.judge(table), word, want) })
	}
}

// TestAWrongEntryLeavesTheOthers: what is unread may give a word or hold a document, so the head says that some is.
func TestAWrongEntryLeavesTheOthers(t *testing.T) {
	head, err := readHead([]byte("import: {lib: '@github.com/acme/lib:v1', old: [x]}\ndiscover: [{path: a}, candy]\n"))
	if len(head.Import) != 1 || head.Import["lib"].Ref == "" || !slices.Equal(head.Discover, []string{"candy"}) {
		t.Errorf("it reads %+v", head)
	}
	if err == nil || len(head.Open) != 1 || !strings.Contains(err.Error(), head.Open[0].Error()) || len(head.Hidden) != 1 || !strings.Contains(err.Error(), head.Hidden[0].Error()) {
		t.Errorf("open %v, hidden %v, and the error is %v", head.Open, head.Hidden, err)
	}
}

// TestAnEmptyDirectiveNamesNothing: a key without a value is no other form.
func TestAnEmptyDirectiveNamesNothing(t *testing.T) {
	head, err := readHead([]byte("repo:\nplugin:\nimport:\ndiscover:\n"))
	if err != nil || head.Repo != "" || len(head.Plugin)+len(head.Import)+len(head.Discover) != 0 {
		t.Errorf("%+v, %v", head, err)
	}
	if head, err = readHead([]byte("plugin: &p\n  tool: &r '@github.com/acme/plugin-tool:v1'\nimport: {lib: *r}\ndiscover: [&d candy, *d]\n")); err != nil ||
		head.Import["lib"].Ref != spec.RepositoryRef("@github.com/acme/plugin-tool:v1") || !slices.Equal(head.Discover, []string{"candy", "candy"}) {
		t.Errorf("an alias is what it names: %+v, %v", head, err)
	}
}
