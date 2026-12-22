package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeTree writes the files of a tree below a new directory.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir, err := realDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		at := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// fetching answers `repo:at` from trees; a value is the directory and the key of the project.
func fetching(trees map[string][2]string) projectFetch {
	return func(repo, at string) (string, string, error) {
		got, ok := trees[repo+":"+at]
		if !ok {
			return "", "", fmt.Errorf("%s has no %s", repo, at)
		}
		return got[0], got[1], nil
	}
}

// TestReadProjectsReadsEveryDocumentAndImport: the documents are the root and those below its `discover:`
// directories, and entries that reach one rev are one project, also through a circle (D-REF-6).
func TestReadProjectsReadsEveryDocumentAndImport(t *testing.T) {
	lib := writeTree(t, map[string]string{"charly.yml": "repo: o/lib\nimport: {again: '@github.com/o/lib:v1'}\n"})
	app := writeTree(t, map[string]string{
		"charly.yml":                   "repo: o/app\ndiscover: [candy, box, absent]\nimport:\n  lib: '@github.com/o/lib:v1'\n  same: '@github.com/o/lib:main'\n  near: {path: near}\n  self: {path: .}\n",
		"candy/web/charly.yml":         "web: {description: d}\n",
		"candy/web/deep/er/charly.yml": "er: {description: d}\n",
		"candy/web/other.yml":          "nothing: 1\n",
		"candy/.git/charly.yml":        "nothing: 1\n",
		"box/charly.yml":               "box: {description: d}\n",
		"stray/charly.yml":             "nothing: 1\n",
		"near/charly.yml":              "near: {description: d}\n",
	})
	p, _, err := readProjects(app, fetching(map[string][2]string{"github.com/o/lib:v1": {lib, "github.com/o/lib@r"}, "github.com/o/lib:main": {lib, "github.com/o/lib@r"}}))
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(p.Files))
	for _, f := range p.Files {
		names = append(names, f.Name)
	}
	if want := []string{"charly.yml", "box/charly.yml", "candy/web/charly.yml", "candy/web/deep/er/charly.yml"}; !slices.Equal(names, want) {
		t.Errorf("documents = %v, want %v", names, want)
	}
	if p.Imports["lib"] != p.Imports["same"] || p.Imports["lib"].Imports["again"] != p.Imports["lib"] || p.Imports["self"] != p || p.Imports["lib"].Key != "github.com/o/lib@r" {
		t.Errorf("one rev is not one project: %+v", p.Imports)
	}
	if near := p.Imports["near"]; near.Key != filepath.Join(app, "near") || len(near.Files) != 1 {
		t.Errorf("near = %+v", near)
	}
}

// TestReadProjectsRefuses names the document and the entry at fault.
func TestReadProjectsRefuses(t *testing.T) {
	inner := writeTree(t, map[string]string{"charly.yml": "repo: o/lib\nimport: {near: {path: .}}\n"})
	fetch := fetching(map[string][2]string{"github.com/o/lib:v1": {inner, "github.com/o/lib@r"}})
	for body, want := range map[string]string{
		"import: {lib: '@github.com/o/lib:v1'}":       `import "near": {path: .} names a directory`,
		"import: {lib: '@github.com/o/lib:v2'}":       `import "lib": github.com/o/lib has no v2`,
		"import: {lib: o/lib}":                        `import "lib": "o/lib" is not a repository reference`,
		"import: {lib: {path: gone}}":                 `import "lib": `,
		"import: {lib: {dir: x}}":                     "an import is a repository reference or {path: <directory>}",
		"import:\n- '@github.com/o/lib:v1'":           "line 2: import: ",
		"discover:\n- {path: candy, recursive: true}": "line 2: discover: ",
		"discover: [../other]":                        `discover "../other": not a path below the repository`,
	} {
		_, _, err := readProjects(writeTree(t, map[string]string{"charly.yml": body + "\n"}), fetch)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "charly.yml") && !strings.Contains(want, "discover \"") {
			t.Errorf("%s: want %q, got %v", body, want, err)
		}
	}
}
