package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/spec"
)

// reported writes the documents of a project a line per entry, so that a test reads what a command is told.
func reported(t *testing.T, documents []spec.DocumentReport) string {
	t.Helper()
	if err := climodel.ValidateGenerated("#StoreValue", spec.StoreValueWire{Document: &documents}); err != nil {
		t.Errorf("the answer is none the contract has: %v", err)
	}
	var out strings.Builder
	for _, d := range documents {
		fmt.Fprintf(&out, "%s", d.File)
		if d.Error != nil {
			fmt.Fprintf(&out, " refused %s", d.Error.Code)
		}
		fmt.Fprintln(&out)
		for _, n := range d.Node {
			fmt.Fprintf(&out, "  %d:%d %s %s\n", n.Line, n.Column, n.Name, n.Kind)
		}
		if d.Reference == nil {
			continue
		}
		for _, r := range *d.Reference {
			fmt.Fprintf(&out, "  %d:%d @%s %s%s", r.Line, r.Column, r.Repo, r.Tag, r.Rev)
			if r.Override != "" {
				fmt.Fprintf(&out, " at %s", r.Override)
			}
			fmt.Fprintln(&out)
		}
	}
	return out.String()
}

func refusalOf(documents []spec.DocumentReport, file string) string {
	for _, d := range documents {
		if string(d.File) == file && d.Error != nil {
			return string(d.Error.Message)
		}
	}
	return ""
}

// documentsOf is the documents of the project of files. Its imports and its plugins are read from repos, by
// `repo:tag`; one that is not there cannot be had.
func documentsOf(t *testing.T, files map[string]string, repos map[string]map[string]string) projectDocuments {
	t.Helper()
	documents, _ := documentsAndLoad(t, files, repos)
	return documents
}

// documentsAndLoad gives the load of the project too, which costs as much again as the store.
func documentsAndLoad(t *testing.T, files map[string]string, repos map[string]map[string]string) (documents projectDocuments, load func() error) {
	t.Helper()
	dir := writeTree(t, files)
	src := wordSource(t, repos)
	src.Override = func(repo string) (string, bool, error) {
		return "/work/forge", repo == "git.example.org/acme/forge", nil
	}
	fetch := func(repo, at string) (string, string, error) {
		files, ok := repos[repo+":"+at]
		if !ok {
			return "", "", fmt.Errorf("%s has no %s", repo, at)
		}
		return writeTree(t, files), repo + "@" + at, nil
	}
	documents, err := projectDocumentsIn(t.Context(), dir, schemaBuiltins(), src, fetch)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := json.Marshal(spec.StoreValueWire{Document: &documents.Report})
	if err != nil {
		t.Fatal(err)
	}
	if err := climodel.DecodeReceivedJSON("#StoreValue", answer, new(spec.StoreValueWire)); err != nil {
		t.Fatalf("a plugin refuses the answer: %v\n%s", err, answer)
	}
	return documents, func() error {
		_, err := openProject(dir, "", schemaBuiltins(), src, fetch)
		return err
	}
}

// TestADocumentThatWritesAWordOfTwoRevsIsAnswered (D-PROTO-17, D-PLUG-8): the load refuses a word whose plugin the
// closure reaches at two revs, and a command that ends this needs the references of the very document that writes it.
func TestADocumentThatWritesAWordOfTwoRevsIsAnswered(t *testing.T) {
	t.Parallel()
	beam := func(fields string) map[string]string {
		return map[string]string{
			"charly.yml":         "it: {module: m, provide: {kind: {beam: {}}}}\n",
			"cue.mod/module.cue": "module: \"example.com/beam@v0\"\nlanguage: version: \"v0.18.0\"\n",
			"schema/a.cue":       "package schema\n\nimport \"github.com/opencharly/spec/schema\"\n\n#Beam: {description!: schema.#Text, " + fields + "}\n",
		}
	}
	reaches := func(word, at string) map[string]string {
		return map[string]string{"charly.yml": "plugin: {beam: '@github.com/opencharly/plugin-beam:" + at + "'}\n" + commandDoc(word),
			"cue.mod/module.cue": "module: \"example.com/" + word + "@v0\"\nlanguage: version: \"v0.18.0\"\n",
			"schema/a.cue":       "package schema\n\n#" + strings.ToUpper(word[:1]) + word[1:] + "Subcommand: {}\n"}
	}
	documents := documentsOf(t, map[string]string{
		"charly.yml":           "repo: acme/shop\ndiscover: [box]\nplugin: {tool: '@github.com/acme/plugin-tool:v1', other: '@github.com/acme/plugin-other:v1'}\n",
		"box/first/charly.yml": "one: {beam: {description: d, old: '@github.com/acme/old:v1'}}\n",
		"box/last/charly.yml":  "two: {beam: {description: d, new: '@github.com/acme/new:v1'}}\n",
		"box/none/charly.yml":  "four: {beam: {description: d, never: 1}}\n",
		"box/text/charly.yml":  "three: {beam: {description: d, both: '@github.com/acme/both:v1', same: '@github.com/acme/same:v1', back: '@github.com/acme/back:v1'}}\n",
	}, map[string]map[string]string{
		"github.com/acme/plugin-tool:v1":       reaches("tool", "v1"),
		"github.com/acme/plugin-other:v1":      reaches("other", "v2"),
		"github.com/opencharly/plugin-beam:v1": beam("old?: schema.#RepositoryRef, both?: schema.#Text, back?: schema.#RepositoryRef, same?: schema.#RepositoryRef"),
		"github.com/opencharly/plugin-beam:v2": beam("new?: schema.#RepositoryRef, both?: schema.#RepositoryRef, back?: schema.#Text, same?: schema.#RepositoryRef"),
	})
	want := `charly.yml
  3:16 @acme/plugin-tool v1
  3:58 @acme/plugin-other v1
box/first/charly.yml
  1:1 one beam
  1:35 @acme/old v1
box/last/charly.yml
  1:1 two beam
  1:35 @acme/new v1
box/none/charly.yml refused invalid
  1:1 four beam
box/text/charly.yml
  1:1 three beam
  1:38 @acme/both v1
  1:72 @acme/same v1
  1:106 @acme/back v1
`
	if got := reported(t, documents.Report); got != want {
		t.Errorf("the documents:\n%s\nwant:\n%s\n%s", got, want, refusalOf(documents.Report, "box/first/charly.yml"))
	}
	for _, repo := range []spec.Repo{"acme/old", "acme/new", "acme/both", "acme/same", "acme/back"} {
		if !documents.Repos[repo] {
			t.Errorf("%s is named by no document", repo)
		}
	}
}

// twoRevs is a plugin of the kind word at each of its revs, by its reference, with what each says of the kind; and tools
// that reach every one of them, by the `plugin:` that names the tools.
func twoRevs(word string, revs ...string) (tools string, repos map[string]map[string]string) {
	repos = map[string]map[string]string{}
	definition := strings.ToUpper(word[:1]) + word[1:]
	for i, fields := range revs {
		role := "kind"
		if fields == "the word is a verb" {
			role, fields = "verb", ""
		}
		at, tool := fmt.Sprintf("v%d", i+1), fmt.Sprintf("%s-%d", word, i+1)
		repos["github.com/opencharly/plugin-"+word+":"+at] = map[string]string{
			"charly.yml":         "it: {module: m, provide: {" + role + ": {" + word + ": {}}}}\n",
			"cue.mod/module.cue": "module: \"example.com/" + word + "@v0\"\nlanguage: version: \"v0.18.0\"\n",
			"schema/a.cue":       "package schema\n\nimport \"github.com/opencharly/spec/schema\"\n\n#" + definition + ": {description!: schema.#Text, " + fields + "}\n",
		}
		repos["github.com/acme/plugin-"+tool+":v1"] = map[string]string{"charly.yml": "plugin: {" + word + ": '@github.com/opencharly/plugin-" + word + ":" + at + "'}\n" + commandDoc(tool),
			"cue.mod/module.cue": "module: \"example.com/" + tool + "@v0\"\nlanguage: version: \"v0.18.0\"\n", "schema/a.cue": fmt.Sprintf("package schema\n\n#%s%dSubcommand: {args!: [...string]}\n", definition, i+1)}
		tools += tool + ": '@github.com/acme/plugin-" + tool + ":v1', "
	}
	return tools, repos
}

// TestADocumentIsReadWithEveryChoiceOfRevs (D-PROTO-17, D-PLUG-8): the project can choose the rev of one plugin apart
// from that of another, and what a document writes can be right at one of these choices only.
func TestADocumentIsReadWithEveryChoiceOfRevs(t *testing.T) {
	t.Parallel()
	beams, repos := twoRevs("beam", "old?: schema.#RepositoryRef", "new?: schema.#RepositoryRef")
	rays, more := twoRevs("ray", "old?: schema.#RepositoryRef", "new?: schema.#RepositoryRef")
	maps.Copy(repos, more)
	documents := documentsOf(t, map[string]string{
		"charly.yml":         "repo: acme/shop\ndiscover: [box]\nplugin: {" + beams + rays + "}\n",
		"box/one/charly.yml": "a: {beam: {description: d, old: '@github.com/acme/a:v1'}}\nb: {ray: {description: d, new: '@github.com/acme/b:v1'}}\n",
		"box/two/charly.yml": "c: {beam: {description: d, new: '@github.com/acme/c:v1'}}\nd: {\"r\\x61y\": {description: d, old: '@github.com/acme/d:v1'}}\n",
	}, repos)
	for _, file := range []string{"box/one/charly.yml", "box/two/charly.yml"} {
		if said := refusalOf(documents.Report, file); said != "" {
			t.Errorf("%s is refused: %s", file, said)
		}
	}
	for _, repo := range []spec.Repo{"acme/a", "acme/b", "acme/c", "acme/d"} {
		if !documents.Repos[repo] {
			t.Errorf("%s is named by no document", repo)
		}
	}
}

// TestManyPluginsAtTwoRevsAreRead: a document is read with the revs of the plugins it names, or twelve plugins at two revs
// would need 4096 schemas. A request that has ended is not read on.
func TestManyPluginsAtTwoRevsAreRead(t *testing.T) {
	files, repos := map[string]string{}, map[string]map[string]string{}
	var plugins string
	for i := range 12 {
		word := "beam" + string(rune('a'+i))
		tools, more := twoRevs(word, "old?: schema.#RepositoryRef", "new?: schema.#RepositoryRef")
		plugins += tools
		maps.Copy(repos, more)
		files["box/"+word+"/charly.yml"] = "is-" + word + ": {" + word + ": {description: d, new: '@github.com/acme/" + word + ":v1'}}\n"
	}
	files["charly.yml"] = "repo: acme/shop\ndiscover: [box]\nplugin: {" + plugins + "}\n"
	dir, src := writeTree(t, files), wordSource(t, repos)
	ctx, end := context.WithTimeout(t.Context(), 2*time.Minute)
	defer end()
	documents, err := projectDocumentsIn(ctx, dir, schemaBuiltins(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range documents.Report {
		if d.Error != nil {
			t.Errorf("%s is refused: %s", d.File, d.Error.Message)
		}
	}
	end()
	if _, err := projectDocumentsIn(ctx, dir, schemaBuiltins(), src, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("a request that has ended: %v", err)
	}
}

// TestADocumentWithAWordOfABrokenRevIsRefused (D-PROTO-17): whether its value is a reference there cannot be told, and an
// answer would lack it without a word.
func TestADocumentWithAWordOfABrokenRevIsRefused(t *testing.T) {
	t.Parallel()
	const whole, broken, verb = "old?: schema.#Text", "old?: schema.#NoSuchThing", "the word is a verb"
	for _, revs := range [][]string{{broken, whole}, {whole, broken}, {broken, whole, verb}, {broken, verb, whole}, {verb, broken, whole}} {
		t.Run(strings.Join(revs, ","), func(t *testing.T) {
			t.Parallel()
			tools, repos := twoRevs("beam", revs...)
			documents := documentsOf(t, map[string]string{
				"charly.yml":            "repo: acme/shop\ndiscover: [box]\nplugin: {" + tools + "}\n",
				"box/writes/charly.yml": "a: {beam: {description: d, old: '@github.com/acme/a:v1'}}\n",
				"box/other/charly.yml":  "b: {description: d}\n",
			}, repos)
			if said := refusalOf(documents.Report, "box/writes/charly.yml"); !strings.Contains(said, "NoSuchThing") {
				t.Errorf("%v: the refusal is %q", revs, said)
			}
			if got := reported(t, documents.Report); !strings.Contains(got, "box/writes/charly.yml refused invalid\n  1:1 a beam\n") {
				t.Errorf("%v: the documents:\n%s", revs, got)
			}
			if said := refusalOf(documents.Report, "box/other/charly.yml"); said != "" {
				t.Errorf("%v: a document without the word is refused: %s", revs, said)
			}
		})
	}
}

// TestADocumentSaysWhyTheKindCandyIsMissing (D-PROTO-17): the reason is that of the plugin which cannot be read.
func TestADocumentSaysWhyTheKindCandyIsMissing(t *testing.T) {
	t.Parallel()
	documents := documentsOf(t, map[string]string{
		"charly.yml": "repo: acme/shop\nplugin: {candy: '@github.com/opencharly/plugin-candy:v9'}\nweb: {description: d}\n",
	}, nil)
	if said := refusalOf(documents.Report, "charly.yml"); !strings.Contains(said, "plugin candy: file does not exist") {
		t.Errorf("the refusal is %q", said)
	}
}

// TestAReferenceAMergeKeyBringsInIsOne: the load decodes it as if it stood there, and fetches it.
func TestAReferenceAMergeKeyBringsInIsOne(t *testing.T) {
	t.Parallel()
	documents := documentsOf(t, map[string]string{
		"charly.yml": "repo: acme/shop\nimport:\n  <<: {lib: '@github.com/acme/lib:v1'}\nplugin:\n  <<: [{one: '@github.com/acme/plugin-one:v1'}, {two: '@github.com/acme/plugin-two:v1'}]\n",
	}, map[string]map[string]string{"github.com/acme/lib:v1": {"charly.yml": "repo: acme/lib\n"}})
	const want = "charly.yml\n  3:13 @acme/lib v1\n  5:14 @acme/plugin-one v1\n  5:55 @acme/plugin-two v1\n"
	if got := reported(t, documents.Report); got != want {
		t.Errorf("the document:\n%s\nwant:\n%s%s", got, want, refusalOf(documents.Report, "charly.yml"))
	}
	// What a step is can come by a merge key too.
	documents = documentsOf(t, map[string]string{
		"charly.yml": "repo: acme/shop\nwork: {description: d, step: [&s {harness_run: r, harness: a}, {<<: *s, checkout: [acme/outer]}, {<<: [*s], checkout: [acme/listed]}]}\n",
	}, nil)
	if !documents.Repos["acme/outer"] || !documents.Repos["acme/listed"] {
		t.Errorf("the repositories are %v\n%s", documents.Repos, refusalOf(documents.Report, "charly.yml"))
	}
	// One that brings in itself is no YAML a load accepts, and is refused in place of being followed for ever.
	documents = documentsOf(t, map[string]string{"charly.yml": "repo: acme/shop\nplugin: &a\n  <<: *a\n"}, nil)
	if said := refusalOf(documents.Report, "charly.yml"); !strings.Contains(said, "cyclic merge") {
		t.Errorf("a merge key that brings in itself: the refusal is %q", said)
	}
}

// TestAMergeKeyIsNoDirective: every key of a document that is no directive names a node (DESIGN's heading "Parse rules",
// step 2). So a document with a merge key at its top is refused, and lacks no reference without a word.
func TestAMergeKeyIsNoDirective(t *testing.T) {
	t.Parallel()
	for _, doc := range []string{
		"repo: acme/shop\n<<: {plugin: {tool: '@github.com/acme/plugin-tool:v1'}}\n",
		"<<: {repo: acme/shop, plugin: {tool: '@github.com/acme/plugin-tool:v1'}}\n",
	} {
		documents := documentsOf(t, map[string]string{"charly.yml": doc}, nil)
		if got := reported(t, documents.Report); !strings.HasPrefix(got, "charly.yml refused invalid\n") {
			t.Errorf("%s\nis answered:\n%s", doc, got)
		}
	}
	if root, err := projectRoot(writeTree(t, map[string]string{"charly.yml": "<<: {repo: acme/shop}\n"})); root != "" || err != nil {
		t.Errorf("its directory is the project %q, %v", root, err)
	}
}

// TestTheProjectOfADocumentThatCannotBeRead: it is the project whose document it is. One that is no document of the
// project above it may be the root of its own (D-LOAD-7).
func TestTheProjectOfADocumentThatCannotBeRead(t *testing.T) {
	top := writeTree(t, map[string]string{
		"charly.yml":           "repo: acme/shop\ndiscover: [box]\n",
		"box/bad/charly.yml":   "web: [\n",
		"other/charly.yml":     "repo: [\n",
		"box/bad/sub/note.txt": "",
	})
	if root, err := projectRoot(filepath.Join(top, "box/bad/sub")); root != top || err != nil {
		t.Errorf("below a document of the project: %q, %v", root, err)
	}
	if err := os.Mkdir(filepath.Join(top, "box/hidden"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(top, "box/hidden"), 0o755) })
	if root, err := projectRoot(filepath.Join(top, "box/bad")); root != "" || err == nil || !strings.Contains(err.Error(), "box/hidden") {
		t.Errorf("beside a directory that cannot be read: %q, %v", root, err)
	}
	if root, err := projectRoot(filepath.Join(top, "other")); root != "" || err == nil || !strings.Contains(err.Error(), "other") {
		t.Errorf("below what may be another project: %q, %v", root, err)
	}
}

// TestAnAnswerLacksNoDocument (D-PROTO-17): where core cannot tell which documents there are, the request has an error
// and no answer.
func TestAnAnswerLacksNoDocument(t *testing.T) {
	const pod = "app: {pod: {description: d, from: web}}\n"
	read := func(files map[string]string, hide string) (projectDocuments, error) {
		dir := writeTree(t, files)
		if hide != "" {
			at := filepath.Join(dir, hide)
			if err := os.Chmod(at, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(at, 0o700) }) //nolint:gosec // a directory of the test, which removes it
			if _, err := os.ReadDir(at); err == nil {
				t.Skip("this user reads everything")
			}
		}
		return projectDocumentsIn(t.Context(), dir, schemaBuiltins(), wordSource(t, nil), nil)
	}
	files := map[string]string{"charly.yml": "repo: acme/shop\ndiscover: [box]\n", "box/a/charly.yml": pod, "box/b/charly.yml": "web: {description: d}\n"}
	// Such a file may say that its directory is the root of another project, and then nothing in or below it is one of this.
	files["box/b/c/charly.yml"] = "deep: {description: d}\n"
	for _, hidden := range []string{"box/b/charly.yml", "box/b"} {
		if documents, err := read(files, hidden); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("beside %s, which cannot be read: %v\n%s", hidden, err, reported(t, documents.Report))
		}
	}
	files["charly.yml"] = "repo: acme/shop\ndiscover: [box/b/c]\n"
	if documents, err := read(files, "box/b/charly.yml"); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("below a file that cannot be read: %v\n%s", err, reported(t, documents.Report))
	}
	for wrong, said := range map[string]string{
		"discover: {box: 1}\n":                        "discover",
		"discover: [box/a]\ndiscover: [box/b]\n":      "\"discover\" is already written",
		"discover: [box/a]\n---\ndiscover: [box/b]\n": "a second document begins",
	} {
		files["charly.yml"] = "repo: acme/shop\n" + wrong
		if documents, err := read(files, ""); err == nil || !strings.Contains(err.Error(), said) {
			t.Errorf("with %q: %v\n%s", wrong, err, reported(t, documents.Report))
		}
	}
	files["charly.yml"] = "repo: acme/shop\ndiscover: [box]\nweb: {description: d}\nweb: {description: d}\n"
	if documents, err := read(files, ""); err != nil || len(documents.Report) != 4 {
		t.Errorf("a name that is written twice hides no document: %v\n%s", err, reported(t, documents.Report))
	}
	// Whatever is wrong with the `repo:` of a document, its directory is the root of another project (D-LOAD-7).
	for _, repo := range []string{"repo: [acme/other]\n", "repo:\n"} {
		documents, err := read(map[string]string{"charly.yml": "repo: acme/shop\ndiscover: [box]\n", "box/a/charly.yml": pod,
			"box/b/charly.yml": repo, "box/b/sub/charly.yml": "web: {description: d}\n"}, "")
		if err != nil || len(documents.Report) != 2 {
			t.Errorf("beside a project with %q: %v\n%s", repo, err, reported(t, documents.Report))
		}
	}
}

// TestADirectiveWrittenTwiceLeavesAWordOpen (D-PROTO-17): what the second one declares may serve the word, in the root
// document of the project and of an import, and a document that is answered has all its references.
func TestADirectiveWrittenTwiceLeavesAWordOpen(t *testing.T) {
	t.Parallel()
	const glow = "one: {description: d, step: [{check: lit, glow: {src: '@github.com/acme/src:v1'}}]}\n"
	for _, twice := range []string{
		"plugin: {}\nplugin: {}\n", "import: {}\nimport: {}\n", "discover: [box]\n---\nplugin: {}\n",
	} {
		documents := documentsOf(t, map[string]string{
			"charly.yml": "repo: acme/shop\ndiscover: [box]\nimport: {lib: '@github.com/acme/lib:v1'}\n", "box/charly.yml": glow,
		}, map[string]map[string]string{"github.com/acme/lib:v1": {"charly.yml": "repo: acme/lib\n" + twice}})
		if said := refusalOf(documents.Report, "box/charly.yml"); !strings.Contains(said, `import "lib"`) {
			t.Errorf("beside an import that writes %q, the document is refused with %q", twice, said)
		}
		if strings.Contains(twice, "---") {
			continue // that is no answer: TestAnAnswerLacksNoDocument
		}
		documents = documentsOf(t, map[string]string{"charly.yml": "repo: acme/shop\ndiscover: [box]\n" + twice, "box/charly.yml": glow}, nil)
		if said := refusalOf(documents.Report, "box/charly.yml"); !strings.Contains(said, "is already written") {
			t.Errorf("in a project that writes %q, the document is refused with %q", twice, said)
		}
	}
}

// TestAnImportLeavesAWordOpenOnlyByItsRootDocument (D-PROTO-17, D-PLUG-4, D-PLUG-8): `plugin:` and `import:` stand in the
// root document of a project, so no other document of an import can bring in the plugin that serves a word here.
func TestAnImportLeavesAWordOpenOnlyByItsRootDocument(t *testing.T) {
	const pod = "app: {pod: {description: d, from: web}}\n"
	for hidden, refused := range map[string]bool{"lib/box/x/charly.yml": false, "lib/box/x": false, "lib/charly.yml": true} {
		dir := writeTree(t, map[string]string{
			"charly.yml":     "repo: acme/shop\nimport: {lib: {path: lib}}\n" + pod,
			"lib/charly.yml": "repo: acme/lib\ndiscover: [box]\n", "lib/box/x/charly.yml": "web: {description: d}\n",
		})
		at := filepath.Join(dir, hidden)
		if err := os.Chmod(at, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(at, 0o700) }) //nolint:gosec // a directory of the test, which removes it
		if _, err := os.ReadFile(filepath.Join(dir, "lib/box/x/charly.yml")); err == nil && !refused {
			t.Skip("this user reads everything")
		}
		if _, err := openProject(dir, "", schemaBuiltins(), wordSource(t, nil), nil); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("the load beside %s, which cannot be read: %v", hidden, err)
		}
		documents, err := projectDocumentsIn(t.Context(), dir, schemaBuiltins(), wordSource(t, nil), nil)
		if err != nil || len(documents.Report) != 1 {
			t.Fatalf("%v\n%s", err, reported(t, documents.Report))
		}
		if said := refusalOf(documents.Report, "charly.yml"); (said != "") != refused || refused && !strings.Contains(said, `import "lib"`) {
			t.Errorf("beside %s, which cannot be read, the root document is refused with %q", hidden, said)
		}
	}
	// One that writes `plugin:` all the same declares nothing: the load refuses it (TestParseDocumentDirectives).
	documents := documentsOf(t, map[string]string{"charly.yml": "repo: acme/shop\nimport: {lib: '@github.com/acme/lib:v1'}\n" + pod}, map[string]map[string]string{
		"github.com/acme/lib:v1": {"charly.yml": "repo: acme/lib\ndiscover: [box]\n", "box/x/charly.yml": "plugin: {tool: '@github.com/acme/plugin-tool:v9'}\n"}})
	if said := refusalOf(documents.Report, "charly.yml"); said != "" {
		t.Errorf("the root document is refused with %q", said)
	}
}

// TestTheDocumentsSayWhereTheyWriteThings (D-PROTO-17): every node by its identity and every repository reference, in
// a project that does not load, and nothing of an import. Columns count characters.
func TestTheDocumentsSayWhereTheyWriteThings(t *testing.T) {
	t.Parallel()
	rev := strings.Repeat("ab", 20)
	documents, load := documentsAndLoad(t, map[string]string{
		"charly.yml": `repo: acme/shop
discover: [box, nowhere]
import:
  lib: '@github.com/acme/lib:v2026.300.0100' # not '@github.com/acme/none:v1'
  über: "@github.com/acme/rev:` + rev + `"
  forge: &there '@git.example.org/acme/forge:main'
  again: *there
  tagged: !!str
    # the newest one
    '@github.com/acme/tagged:latest'
  here: {path: sibling}
plugin: {ä: '@github.com/acme/none:v1', gone: '@github.com/acme/plugin-gone:v1', short: '@acme/plugin-short:v1'}
`,
		"box/a/charly.yml": `web:
  description: "'@github.com/acme/text:v1'"
  from: nothing-has-this-name
  inner: {description: d, require: [neither-has-this]}
&key app:
  pod:
    description: d
    from: web
    side: {local: {description: d}}
  db:
    pod: {description: d, from: web}
Not A Name: {description: d}
`,
		"box/b/charly.yml":    "work: {description: d, step: [{harness_run: r, harness: a, checkout: [acme/checked-out, nonsense, github.com/acme/twice, '']}]}\n",
		"box/c/charly.yml":    "refused: {description: d, step: [{harness_run: r, harness: a, checkout: [acme/refused]}]}\nbad: 1\n",
		"box/d/charly.yml":    "foo: {description: &k bar}\n*k : {description: d}\n",
		"sibling/charly.yml":  "repo: acme/sibling\ntheirs-too: {description: d}\n",
		"unlisted/charly.yml": "no: {description: d, step: [{harness_run: r, harness: a, checkout: [acme/loose]}]}\n",
	}, map[string]map[string]string{
		"github.com/acme/lib:v2026.300.0100": {"charly.yml": "repo: acme/lib\ntheirs: {description: d}\nplugin: {of-lib: '@github.com/acme/plugin-of-lib:v1'}\n"},
		"github.com/acme/rev:" + rev:         {"charly.yml": "repo: acme/rev\n"},
		"git.example.org/acme/forge:main":    {"charly.yml": "repo: acme/forge\n"},
		"github.com/acme/tagged:latest":      {"charly.yml": "repo: acme/tagged\n"},
	})
	if load() == nil {
		t.Error("the project loads, and the test is about one that does not")
	}
	want := `charly.yml
  4:8 @acme/lib v2026.300.0100
  5:9 @acme/rev ` + rev + `
  6:17 @git.example.org/acme/forge main at /work/forge
  10:5 @acme/tagged latest
  12:13 @acme/none v1
  12:47 @acme/plugin-gone v1
box/a/charly.yml
  1:1 web 
  4:3 web.inner 
  5:6 app pod
  9:5 app.side local
  10:3 app.db pod
box/b/charly.yml
  1:1 work 
box/c/charly.yml refused invalid
  1:1 refused 
box/d/charly.yml
  1:1 foo 
  2:1 bar 
`
	if got := reported(t, documents.Report); got != want {
		t.Errorf("the documents:\n%s\nwant:\n%s\n%s", got, want, refusalOf(documents.Report, "box/a/charly.yml"))
	}
	for repo, named := range map[spec.Repo]bool{
		"acme/shop": true, "acme/lib": true, "git.example.org/acme/forge": true, "acme/checked-out": true,
		"nonsense": false, "github.com/acme/twice": false, "": false, "acme/text": false, "acme/refused": false, "acme/loose": false, "acme/plugin-of-lib": false,
	} {
		if documents.Repos[repo] != named {
			t.Errorf("%s is named by a document: %t", repo, !named)
		}
	}
}

// TestADocumentIsRefusedForWhatItWrites (D-PROTO-17): one that is not YAML, one Parse refuses, and one with a word
// whose schema core cannot have. The others of the same project are answered in full.
func TestADocumentIsRefusedForWhatItWrites(t *testing.T) {
	t.Parallel()
	const lamp, inlet = "light: {description: d, step: [{check: lit, glow: {lit: true}}]}\n", "door: {inlet: {}}\n"
	const pod = "app: {pod: {description: d, from: web}}\n"
	root := func(repo, directives string) string {
		return "repo: " + cmp.Or(repo, "acme/shop") + "\ndiscover: [box]\n" + directives
	}
	broken := func(provide string) map[string]string {
		return map[string]string{"charly.yml": "it: {module: m, provide: {" + provide + "}}\n", "cue.mod/module.cue": "module: \"example.com/it@v0\"\nlanguage: version: \"v0.18.0\"\n", "schema/a.cue": "#A: {\n"}
	}
	for name, c := range map[string]struct {
		own   string // the project's repository, `acme/shop` when none is given
		root  string
		repos map[string]map[string]string
		docs  map[string]string
		files map[string]string // what else the project holds
		want  map[string]string // what the refusal of a document says; every other document is answered in full
	}{
		"no YAML": {
			docs: map[string]string{"bad": "web: [\n", "good": pod}, want: map[string]string{"bad": "yaml"},
		},
		"no document": {
			docs: map[string]string{"list": "- web\n", "word": "web: {pods: 1}\n", "good": pod},
			want: map[string]string{"list": "a document is a mapping", "word": "is no field of the kind candy"},
		},
		"a name two documents define": {
			docs: map[string]string{"one": "app: {description: d}\n", "two": pod, "good": lamp},
			want: map[string]string{"one": "is defined at", "two": "is defined at"},
		},
		"a plugin that is not there": {
			root: "plugin: {pod: '@github.com/opencharly/plugin-pod:v9'}\n",
			docs: map[string]string{"writes": pod, "good": lamp}, want: map[string]string{"writes": "plugin pod: file does not exist"},
		},
		"an entry that is no reference": {
			root: "plugin: {pod: opencharly/plugin-pod}\n",
			docs: map[string]string{"writes": pod, "good": lamp}, want: map[string]string{"writes": "is not a repository reference"},
		},
		"a plugin of a plugin that is not there": {
			root:  "plugin: {tool: '@github.com/acme/plugin-tool:v1'}\n",
			repos: map[string]map[string]string{"github.com/acme/plugin-tool:v1": {"charly.yml": "plugin: {pod: '@github.com/opencharly/plugin-pod:v9'}\n" + commandDoc("tool")}},
			docs:  map[string]string{"writes": pod, "good": lamp}, want: map[string]string{"writes": "plugin tool.pod: file does not exist"},
		},
		"a plugin of another owner with the same name": {
			root: "plugin: {pod: '@github.com/acme/plugin-pod:v9'}\n",
			docs: map[string]string{"writes": pod, "good": lamp},
		},
		"a kind of a plugin that is not there": {
			root: "plugin: {tool: '@github.com/acme/plugin-tool:v9'}\n",
			docs: map[string]string{"writes": "x: {tool.box: {description: d}}\n", "beside": "y: {pod: {description: d, from: web}, tool.box: {}}\n", "good": pod},
			want: map[string]string{"writes": "plugin tool: file does not exist", "beside": "plugin tool: file does not exist"},
		},
		"a first-party kind of a plugin that is not there": {
			root: "plugin: {beam: '@github.com/opencharly/plugin-beam:v9'}\n",
			docs: map[string]string{"writes": "x: {beam: {description: d}}\n", "good": "web: {description: d, inner: {description: d}}\n"},
			want: map[string]string{"writes": "plugin beam: file does not exist"},
		},
		"an entry that is no text": {
			root: "plugin: {pod: [1]}\n",
			docs: map[string]string{"writes": pod, "good": lamp}, want: map[string]string{"writes": `"[1]" is not a repository reference`},
		},
		"a `plugin:` that is no mapping": {
			root: "plugin: 7\n",
			docs: map[string]string{"writes": pod, "good": "web: {description: d}\n"}, want: map[string]string{"writes": "plugin: "},
		},
		"a plugin that may not list what it lists": {
			root:  "plugin: {tool: '@github.com/acme/plugin-tool:v1'}\n",
			repos: map[string]map[string]string{"github.com/acme/plugin-tool:v1": {"charly.yml": "it: {module: m, need: {host: {secret: {}}}, provide: {subcommand: {tool: {}}}}\n"}},
			docs:  map[string]string{"good": pod},
		},
		"the project's own plugin in a document that is no YAML": {
			own:  "opencharly/plugin-beam",
			docs: map[string]string{"bad": "it: [\n", "writes": "x: {beam: {description: d}}\n", "good": pod},
			want: map[string]string{"bad": "yaml", "writes": "yaml"},
		},
		"the project's own plugin beside a document that is no YAML": {
			own:  "opencharly/plugin-beam",
			docs: map[string]string{"bad": "it: [\n", "door": "it: {description: d, module: m, provide: {verb: {beam: {}}}}\n", "writes": strings.ReplaceAll(lamp, "glow", "beam")},
			want: map[string]string{"bad": "yaml", "writes": "it holds no CUE module"},
		},
		"the project's own plugin in one document, and another that is no YAML": {
			own: "opencharly/plugin-beam",
			docs: map[string]string{
				"bad": "it: [\n", "good": strings.ReplaceAll(lamp, "glow", "beam"),
				"door": "it: {description: d, module: example.com/beam, provide: {verb: {beam: {}}}}\n",
			},
			files: map[string]string{
				"box/door/cue.mod/module.cue": "module: \"example.com/beam@v0\"\nlanguage: version: \"v0.18.0\"\n",
				"box/door/schema/a.cue":       "package schema\n\n#BeamCheck: {lit!: bool}\n",
			},
			want: map[string]string{"bad": "yaml"},
		},
		"a rev the project chooses, without the word": {
			root: "plugin: {tool: '@github.com/acme/plugin-tool:v1', other: '@github.com/acme/plugin-other:v1'}\n",
			repos: map[string]map[string]string{
				"github.com/acme/plugin-tool:v1":  {"charly.yml": commandDoc("tool")},
				"github.com/acme/plugin-other:v1": {"charly.yml": "plugin: {tool: '@github.com/acme/plugin-tool:v2'}\n" + commandDoc("other")},
				"github.com/acme/plugin-tool:v2":  {"charly.yml": "it: {module: m, provide: {verb: {shine: {}}}}\n"},
			},
			docs: map[string]string{"good": strings.ReplaceAll(lamp, "glow", "tool.shine")},
		},
		"an import without a document in it": {
			root:  "import: {lib: '@github.com/acme/lib:v1'}\n",
			repos: map[string]map[string]string{"github.com/acme/lib:v1": {"charly.yml": "~\n"}},
			docs:  map[string]string{"good": pod},
		},
		"an import that is not there": {
			root: "import: {lib: '@github.com/acme/lib:v9'}\n",
			docs: map[string]string{"writes": pod, "good": "web: {description: d}\n"}, want: map[string]string{"writes": `import "lib": github.com/acme/lib has no v9`},
		},
		"an import of an import that is not there": {
			root:  "import: {lib: '@github.com/acme/lib:v1'}\n",
			repos: map[string]map[string]string{"github.com/acme/lib:v1": {"charly.yml": "repo: acme/lib\nimport: {far: '@github.com/acme/far:v9'}\n"}},
			docs:  map[string]string{"writes": pod, "good": "web: {description: d}\n"}, want: map[string]string{"writes": "github.com/acme/far has no v9"},
		},
		"an import whose other documents cannot be found": {
			root:  "import: {lib: '@github.com/acme/lib:v1'}\n",
			repos: map[string]map[string]string{"github.com/acme/lib:v1": {"charly.yml": "repo: acme/lib\ndiscover: [nowhere]\n"}},
			docs:  map[string]string{"good": pod},
		},
		"an import whose `plugin:` is no mapping": {
			root:  "import: {lib: '@github.com/acme/lib:v1'}\n",
			repos: map[string]map[string]string{"github.com/acme/lib:v1": {"charly.yml": "repo: acme/lib\nplugin: 7\n"}},
			docs:  map[string]string{"writes": pod, "good": "web: {description: d, inner: {description: d}}\n", "dotted": "x: {tool.box: {description: d}}\n", "plain": "y: {beam: {description: d}}\n", "field": "z: {description: d, tool.box: {description: d}}\n", "hyphen": "v: {my-inner: {description: d}}\n"},
			want:  map[string]string{"writes": `import "lib": line 2: plugin:`, "plain": `import "lib": line 2: plugin:`, "field": `import "lib": line 2: plugin:`, "dotted": `import "lib": line 2: plugin:`},
		},
		"a root that writes a name twice": {
			root: "web: {description: d}\nweb: {description: d}\n",
			docs: map[string]string{"good": pod}, want: map[string]string{"charly.yml": "is already written at line"},
		},
		"a schema that does not compile": {
			root:  "plugin: {lamp: '@github.com/acme/plugin-lamp:v1'}\n", // it stands before the candy's
			repos: map[string]map[string]string{"github.com/acme/plugin-lamp:v1": broken("verb: {glow: {}}")},
			docs:  map[string]string{"writes": strings.ReplaceAll(lamp, "glow", "lamp.glow"), "good": pod, "door": inlet},
			want:  map[string]string{"writes": "plugin github.com/acme/plugin-lamp@v1"},
		},
		"a candy whose schema does not compile": {
			root:  "plugin: {candy: '@github.com/opencharly/plugin-candy:v1'}\n",
			repos: map[string]map[string]string{"github.com/opencharly/plugin-candy:v1": broken("kind: {candy: {}}")},
			docs:  map[string]string{"bad": pod},
			want:  map[string]string{"bad": "plugin-candy@v1: its schema", "charly.yml": "plugin-candy@v1: its schema"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{"charly.yml": root(c.own, c.root)}
			for doc, data := range c.docs {
				files["box/"+doc+"/charly.yml"] = data
			}
			all := len(files)
			maps.Copy(files, c.files)
			documents := documentsOf(t, files, c.repos)
			reported(t, documents.Report)
			if len(documents.Report) != all {
				t.Errorf("%d documents of %d", len(documents.Report), all)
			}
			for _, d := range documents.Report {
				doc := strings.TrimSuffix(strings.TrimPrefix(string(d.File), "box/"), "/charly.yml")
				said := refusalOf(documents.Report, string(d.File))
				if want := c.want[doc]; want == "" && said != "" || !strings.Contains(said, want) {
					t.Errorf("%s is refused with %q; want %q", doc, said, want)
				}
				if (d.Reference == nil) != (d.Error != nil) || doc != "bad" && doc != "list" && doc != "charly.yml" && len(d.Node) == 0 {
					t.Errorf("%s: %+v", doc, d)
				}
			}
		})
	}
}

// TestAnErrorOfAProjectIsSaidOnce: whatever else is wrong with the project, each error is in the answer, and none twice.
func TestAnErrorOfAProjectIsSaidOnce(t *testing.T) {
	t.Parallel()
	_, load := documentsAndLoad(t, map[string]string{
		"charly.yml":       "repo: acme/shop\ndiscover: [box]\nimport: {lib: '@github.com/acme/lib:v9'}\nplugin: {tool: '@github.com/acme/plugin-tool:v1', pod: [1]}\nweb: {description: d}\nweb: {description: d}\n",
		"box/a/charly.yml": "a: [\n",
		"box/b/charly.yml": "b: {description: d}\nb: {description: d}\n",
	}, map[string]map[string]string{
		"github.com/acme/plugin-tool:v1": {"charly.yml": "it: {module: m, need: {host: {secret: {}}}, provide: {subcommand: {tool: {}}}}\n"},
	})
	err := load()
	if err == nil {
		t.Fatal("the project opens")
	}
	for _, part := range []string{"lib has no v9", "lists the row secret", `"[1]" is not a repository reference`, `"web" is already written`, `"b" is already written`, filepath.Join("box", "a", "charly.yml")} {
		if got := strings.Count(err.Error(), part); got != 1 {
			t.Errorf("%q is said %d times in:\n%v", part, got, err)
		}
	}
}

// TestAPlaceIsTheSameWhateverEndsALine (D-PROTO-17).
func TestAPlaceIsTheSameWhateverEndsALine(t *testing.T) {
	t.Parallel()
	const doc = "repo: acme/shop\nplugin:\n  none: !!str \n\n    '@github.com/acme/none:v1'\n"
	for _, end := range []string{"\n", "\r\n", "\r", "\u0085", "\u2028", "\u2029"} {
		text := strings.ReplaceAll(doc, "\n", end)
		documents := documentsOf(t, map[string]string{"charly.yml": text}, nil)
		if got := reported(t, documents.Report); got != "charly.yml\n  5:5 @acme/none v1\n" {
			t.Errorf("%q: %s", text, got)
		}
	}
	// The tag `!` is no part of what it stands before, and a byte order mark is no column.
	documents := documentsOf(t, map[string]string{"charly.yml": "\uFEFFplugin: {none: &a '@github.com/acme/none:v1', more: ! '@github.com/acme/more:v1'}\nrepo: acme/shop\n! web: {description: d}\n"}, nil)
	if got := reported(t, documents.Report); got != "charly.yml\n  3:3 web \n  1:19 @acme/none v1\n  1:55 @acme/more v1\n" {
		t.Error(got)
	}
}

// TestAnOverrideThatIsWrongIsSaidOnce (D-REF-9): whatever it stands in the way of, and the store gives it in place of an answer.
func TestAnOverrideThatIsWrongIsSaidOnce(t *testing.T) {
	dir := writeTree(t, map[string]string{"charly.yml": "repo: acme/shop\nplugin: {candy: '@github.com/opencharly/plugin-candy:v1'}\n"})
	for _, value := range []string{"nonsense", "opencharly/plugin-candy=/nowhere"} {
		t.Setenv("CHARLY_REPO_OVERRIDE", value)
		_, err := openProject(dir, "", schemaBuiltins(), gitRepoSource(t.Context()), fetchProject(t.Context()))
		if err == nil || strings.Count(err.Error(), "CHARLY_REPO_OVERRIDE") != 1 {
			t.Errorf("%s: %v", value, err)
		}
		// No document is wrong, and where the reference leads cannot be told.
		documents, err := projectDocumentsIn(t.Context(), dir, schemaBuiltins(), gitRepoSource(t.Context()), fetchProject(t.Context()))
		if err == nil || strings.Count(err.Error(), "CHARLY_REPO_OVERRIDE") != 1 || documents.Report != nil {
			t.Errorf("%s: the documents are %v, %v", value, documents.Report, err)
		}
	}
}

// verbPlugin is a plugin whose verb takes a repository reference and a repository.
func verbPlugin() map[string]string {
	return map[string]string{
		"charly.yml":         "glow:\n  module: example.com/glow\n  provide: {verb: {glow: {}}}\n",
		"cue.mod/module.cue": "module: \"example.com/glow@v0\"\nlanguage: version: \"v0.18.0\"\n",
		"schema/a.cue":       "package schema\n\nimport \"github.com/opencharly/spec/schema\"\n\n#GlowCheck: {src?: schema.#RepositoryRef, from?: schema.#Repo, sub?: {a?: schema.#RepositoryRef, n?: int}}\n",
	}
}

// TestAVerbNamesRepositories (D-PROTO-17, D-PROTO-18): what stands in the input of a verb counts like what stands in a kind,
// also when a merge key brings the verb in. A value under a name the schema does not have is no reference, whatever the
// fields beside it are.
func TestAVerbNamesRepositories(t *testing.T) {
	t.Parallel()
	documents := documentsOf(t, map[string]string{
		"charly.yml":           "repo: acme/shop\ndiscover: [box]\nplugin: {glow: '@github.com/opencharly/plugin-glow:v1'}\n",
		"box/plain/charly.yml": "one: {description: d, step: [{check: lit, glow: {src: '@github.com/acme/src:v1', from: acme/from}}]}\n",
		"box/merge/charly.yml": "two: {description: d, step: [{check: lit, <<: {glow: {src: '@github.com/acme/merged:v1'}}}, {<<: {check: lit, glow: {from: acme/all}}}]}\n",
		"box/other/charly.yml": "three: {description: d, step: [{check: lit, glow: {sub: {zzz: '@github.com/acme/not:v1'}}}]}\n",
	}, map[string]map[string]string{"github.com/opencharly/plugin-glow:v1": verbPlugin()})
	got := reported(t, documents.Report)
	for _, line := range []string{"  1:55 @acme/src v1\n", " @acme/merged v1\n"} {
		if !strings.Contains(got, line) {
			t.Errorf("the documents lack %q:\n%s", line, got)
		}
	}
	for repo, named := range map[spec.Repo]bool{"acme/src": true, "acme/from": true, "acme/merged": true, "acme/all": true, "acme/not": false} {
		if documents.Repos[repo] != named {
			t.Errorf("%s is named by a document: %t\n%s", repo, !named, got)
		}
	}
	// Without the plugin, a merged verb refuses its document as a written one does.
	documents = documentsOf(t, map[string]string{
		"charly.yml":           "repo: acme/shop\ndiscover: [box]\nplugin: {glow: '@github.com/opencharly/plugin-glow:v9'}\n",
		"box/plain/charly.yml": "one: {description: d, step: [{check: lit, glow: {}}]}\n",
		"box/merge/charly.yml": "two: {description: d, step: [{check: lit, <<: {glow: {}}}]}\n",
		"box/all/charly.yml":   "three: {description: d, step: [{<<: {check: lit, glow: {}}}]}\n",
	}, nil)
	for _, file := range []string{"box/plain/charly.yml", "box/merge/charly.yml", "box/all/charly.yml"} {
		if said := refusalOf(documents.Report, file); !strings.Contains(said, "plugin glow") {
			t.Errorf("%s: the refusal is %q", file, said)
		}
	}
}

// TestTheOrderOfTheRevsSaysNothing (D-PROTO-17): a word that is a verb at one rev and a kind at the other is a kind, whichever
// of them the project reaches first.
func TestTheOrderOfTheRevsSaysNothing(t *testing.T) {
	t.Parallel()
	const verb, kind, broken = "the word is a verb", "", "x: {"
	for _, revs := range [][]string{{verb, kind}, {broken, kind, verb}} {
		tools, repos := twoRevs("beam", revs...)
		documents := documentsOf(t, map[string]string{
			"charly.yml":       "repo: acme/shop\ndiscover: [box]\nplugin: {" + tools + "}\n",
			"box/a/charly.yml": "a: {beam: {description: d}}\n",
			"box/b/charly.yml": "b: {beam: {description: d}}\nbad: 1\n",
			"box/c/charly.yml": "c: {beam: {description: d, more: 1}}\n",
		}, repos)
		if got := reported(t, documents.Report); !strings.Contains(got, "  1:1 a beam\n") || !strings.Contains(got, "  1:1 b beam\n") || strings.Contains(got, ".beam") ||
			!slices.Contains(revs, broken) && !strings.Contains(refusalOf(documents.Report, "box/c/charly.yml"), "no field of the kind beam") {
			t.Errorf("%q: the documents:\n%s", revs, got)
		}
	}
}

// TestTheKindOfANodeHasNoNamespace (D-PROTO-17, D-PLUG-7): a kind of another owner's plugin is written with one, and the
// answer has the word alone, as the store of the nodes does.
func TestTheKindOfANodeHasNoNamespace(t *testing.T) {
	t.Parallel()
	documents := documentsOf(t, map[string]string{
		"charly.yml": "repo: acme/shop\nplugin: {strata: '@github.com/acme/plugin-strata:v1'}\nw: {strata.status: {description: d}}\n",
	}, map[string]map[string]string{"github.com/acme/plugin-strata:v1": {
		"charly.yml":         "it: {module: m, provide: {kind: {status: {}}}}\n",
		"cue.mod/module.cue": "module: \"example.com/strata@v0\"\nlanguage: version: \"v0.18.0\"\n",
		"schema/a.cue":       "package schema\n\nimport \"github.com/opencharly/spec/schema\"\n\n#Status: {description!: schema.#Text}\n",
	}})
	if got := reported(t, documents.Report); refusalOf(documents.Report, "charly.yml") != "" || !strings.Contains(got, "  3:1 w status\n") {
		t.Errorf("the documents:\n%s", got)
	}
}

// TestTwoAnswersWithAsManyKindsAreOne: which of them comes first makes no difference to the nodes.
func TestTwoAnswersWithAsManyKindsAreOne(t *testing.T) {
	t.Parallel()
	answer := func(kind spec.Word) documentAnswer {
		return documentAnswer{Report: spec.DocumentReport{Node: []spec.NodePlace{{Name: "a", Kind: kind}}, Reference: &[]spec.ReferencePlace{}}}
	}
	one, other := answer("beam"), answer("glow")
	if a, b := one.or(other).Report.Node, other.or(one).Report.Node; !slices.Equal(a, b) {
		t.Errorf("the nodes are %v or %v", a, b)
	}
}

// TestADocumentIsTheOnlyOneOfItsFile: a second one is refused, because nothing reads it.
func TestADocumentIsTheOnlyOneOfItsFile(t *testing.T) {
	t.Parallel()
	documents := documentsOf(t, map[string]string{
		"charly.yml":       "---\nrepo: acme/shop\ndiscover: [box]\n",
		"box/a/charly.yml": "a: {description: d}\n---\nb: {description: d}\n",
	}, nil)
	if said := refusalOf(documents.Report, "box/a/charly.yml"); !strings.Contains(said, "a second document begins") {
		t.Errorf("two documents: the refusal is %q", said)
	}
	if said := refusalOf(documents.Report, "charly.yml"); said != "" {
		t.Errorf("one document after its mark is refused: %s", said)
	}
}

// TestAWrongDiscoverHidesNoDocument (D-PROTO-17, D-LOAD-7): an entry that goes through a file reaches nothing, and the
// documents of the other entries are answered.
func TestAWrongDiscoverHidesNoDocument(t *testing.T) {
	t.Parallel()
	documents, load := documentsAndLoad(t, map[string]string{
		"charly.yml": "repo: acme/shop\ndiscover: [note.txt/x, box]\n", "note.txt": "n", "box/a/charly.yml": "a: {description: d}\n",
	}, nil)
	if got := reported(t, documents.Report); !strings.Contains(got, "  1:1 a \n") {
		t.Errorf("the documents:\n%s", got)
	}
	if err := load(); err == nil || !strings.Contains(err.Error(), "discover \"note.txt/x\": reaches no charly.yml") {
		t.Errorf("the load says %v", err)
	}
}

// TestAnOverrideIsAnAbsolutePath (D-PROTO-17), however it was typed.
func TestAnOverrideIsAnAbsolutePath(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("tool", 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHARLY_REPO_OVERRIDE", "acme/plugin-tool=tool")
	dir, overridden, err := repoOverrideRootFor("github.com/acme/plugin-tool")
	if err != nil || !overridden || !filepath.IsAbs(dir) || filepath.Base(dir) != "tool" {
		t.Errorf("the override is %q, %t, %v", dir, overridden, err)
	}
}
