package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/charly/charly/internal/repository"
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
		"charly.yml":                   "repo: o/app\ndiscover: [candy, box]\nimport:\n  lib: '@github.com/o/lib:v1'\n  same: '@github.com/o/lib:main'\n  near: {path: near}\n  self: {path: .}\n",
		"candy/web/charly.yml":         "web: {description: d}\n",
		"candy/web/deep/er/charly.yml": "er: {description: d}\n",
		"candy/web/other.yml":          "nothing: 1\n",
		"box/charly.yml":               "box: {description: d}\n",
		"stray/charly.yml":             "nothing: 1\n",
		"near/charly.yml":              "near: {description: d}\nrepo: acme/near\n",
	})
	p, err := readProjects(app, repoSource{}, fetching(map[string][2]string{"github.com/o/lib:v1": {lib, "github.com/o/lib@r"}, "github.com/o/lib:main": {lib, "github.com/o/lib@r"}}))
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

// TestTheImportsOfAProjectArePreparedTogether: a project names all its repositories at once, before one is read.
func TestTheImportsOfAProjectArePreparedTogether(t *testing.T) {
	lib := writeTree(t, map[string]string{"charly.yml": "repo: o/lib\n"})
	app := writeTree(t, map[string]string{
		"charly.yml":      "repo: o/app\nimport:\n  a: '@github.com/o/a:v1'\n  b: '@github.com/o/b:main'\n  near: {path: near}\n",
		"near/charly.yml": "near: {description: d}\nrepo: acme/near\n",
	})
	var said []string
	src := repoSource{Prepare: func(refs []repository.Reference) {
		names := make([]string, 0, len(refs))
		for _, ref := range refs {
			names = append(names, ref.Repo+":"+ref.At)
		}
		slices.Sort(names)
		said = append(said, "prepare "+strings.Join(names, " "))
	}}
	if _, err := readProjects(app, src, func(repo, at string) (string, string, error) {
		said = append(said, "read "+repo+":"+at)
		return lib, repo + "@r", nil
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{"prepare github.com/o/a:v1 github.com/o/b:main", "read github.com/o/a:v1", "read github.com/o/b:main"}
	if !slices.Equal(said, want) {
		t.Errorf("asked = %q, want %q", said, want)
	}
}

// TestAnEntryOfDiscoverReachesTheDocumentsOfItsProject takes the sentences of D-LOAD-7 one at a time.
func TestAnEntryOfDiscoverReachesTheDocumentsOfItsProject(t *testing.T) {
	const doc, other = "x: {description: d}\n", "repo: o/other\n"
	dir := writeTree(t, map[string]string{
		"charly.yml":                      "repo: o/app\n",
		"candy/charly.yml":                doc,
		"candy/a/b/c/charly.yml":          doc,
		"candy/node_modules/x/charly.yml": doc,
		"candy/.hidden/charly.yml":        doc,
		"candy/lib/charly.yml":            other,
		"candy/lib/in/charly.yml":         doc,
		"empty/other.yml":                 doc,
		"broken/charly.yml":               "x: [\n",
	})
	for link, to := range map[string]string{"linked": "candy", "candy/linked": "../broken", "candy/a/charly.yml": "../charly.yml"} {
		if err := os.Symlink(to, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	below := []string{"candy/.hidden/charly.yml", "candy/a/b/c/charly.yml", "candy/charly.yml", "candy/node_modules/x/charly.yml"}
	for _, c := range []struct {
		name  string
		entry []string
		want  []string // none is an error naming the last entry
	}{
		{"every document at any depth", []string{"candy"}, below},
		{"once, however many entries reach it", []string{"candy", "candy/a", "./candy/"}, below},
		{"the project root", []string{"."}, append([]string{"broken/charly.yml"}, append(slices.Clone(below), "charly.yml")...)},
		{"a document the parse will refuse", []string{"broken"}, []string{"broken/charly.yml"}},
		{"the root of another project", []string{"candy/lib"}, nil},
		{"a directory of another project", []string{"candy", "candy/lib/in"}, nil},
		{"a link", []string{"linked"}, nil},
		{"a directory behind a link", []string{"linked/a"}, nil},
		{"a directory without a document", []string{"candy", "empty"}, nil},
		{"no directory", []string{"gone"}, nil},
		{"a document", []string{"candy/charly.yml"}, nil},
	} {
		got, err := discoveredDocuments(os.DirFS(dir), c.entry)
		if refused := fmt.Sprintf("discover %q: reaches no charly.yml of this project", c.entry[len(c.entry)-1]); c.want == nil && (err == nil || !strings.Contains(err.Error(), refused)) {
			t.Errorf("%s: %v, want %s", c.name, err, refused)
		}
		if c.want != nil && (err != nil || !slices.Equal(got, c.want)) {
			t.Errorf("%s: %v, %v\nwant %v", c.name, got, err, c.want)
		}
	}
}

// TestAnImportWithoutRepoKeepsItsOwnErrors: what is wrong in the document of an import is said beside its missing `repo:`.
func TestAnImportWithoutRepoKeepsItsOwnErrors(t *testing.T) {
	_, err := readProjects(writeTree(t, map[string]string{"charly.yml": "repo: o/app\nimport: {lib: {path: lib}}\n", "lib/charly.yml": "discover: [candy]\n"}), repoSource{}, nil)
	if err == nil || !strings.Contains(err.Error(), "the charly.yml of lib has no `repo:`") || !strings.Contains(err.Error(), `discover "candy"`) {
		t.Errorf("%v", err)
	}
}

// TestADocumentThatCannotBeReadIsNotBlamedForMore: of a root document that is missing or no YAML, the error says that
// and not that its `repo:` is missing too.
func TestADocumentThatCannotBeReadIsNotBlamedForMore(t *testing.T) {
	for file, body := range map[string]string{"other.yml": "base: {description: d}\n", "charly.yml": "base: [\n"} {
		_, err := readProjects(writeTree(t, map[string]string{"charly.yml": "repo: o/app\nimport: {lib: {path: lib}}\n", "lib/" + file: body}), repoSource{}, nil)
		if err == nil || !strings.Contains(err.Error(), `import "lib"`) || strings.Contains(err.Error(), "has no `repo:`") {
			t.Errorf("%s: %v", file, err)
		}
	}
}

// TestReadProjectsRefuses names the document and the entry at fault.
func TestReadProjectsRefuses(t *testing.T) {
	inner := writeTree(t, map[string]string{"charly.yml": "repo: o/lib\nimport: {near: {path: .}}\n"})
	base := writeTree(t, map[string]string{"charly.yml": "base: {description: d}\n"})
	fetch := fetching(map[string][2]string{"github.com/o/lib:v1": {inner, "github.com/o/lib@r"}, "github.com/o/base:v1": {base, "github.com/o/base@r"}})
	for body, want := range map[string]string{
		"import: {lib: '@github.com/o/lib:v1'}":       `import "near": {path: .} names a directory`,
		"import: {lib: '@github.com/o/lib:v2'}":       `import "lib": github.com/o/lib has no v2`,
		"import: {lib: o/lib}":                        `charly.yml:1: import "lib": "o/lib" is not a repository reference`,
		"import: {lib: {path: gone}}":                 `import "lib": `,
		"repo: o/app\nimport: {lib: {path: base}}":    `charly.yml:2: import "lib": the charly.yml of base has no ` + "`repo:`",
		"import: {lib: '@github.com/o/base:v1'}":      `import "lib": the charly.yml of @github.com/o/base:v1 has no ` + "`repo:`",
		"import: {lib: {dir: x}}":                     "an entry is a repository reference or {path: <directory>}",
		"import:\n- '@github.com/o/lib:v1'":           "line 2: import: ",
		"discover:\n- {path: candy, recursive: true}": "line 2: discover: ",
		"discover: [../other]":                        `discover "../other": not a path below the repository`,
	} {
		_, err := readProjects(writeTree(t, map[string]string{"charly.yml": body + "\n", "base/charly.yml": "base: {description: d}\n"}), repoSource{}, fetch)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "charly.yml") && !strings.Contains(want, "discover \"") {
			t.Errorf("%s: want %q, got %v", body, want, err)
		}
	}
}
