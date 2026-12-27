package main

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/opencharly/charly/charly/internal/repository"
	"github.com/opencharly/spec/spec"
)

func use(class, word string, line int) spec.WordUse {
	return spec.WordUse{Class: class, Word: spec.Word(word), Line: spec.Line(line)}
}

func serving(name, rev string, words ...spec.Key) servingPlugin {
	repo := "github.com/opencharly/plugin-" + name
	return servingPlugin{Key: pluginKey(repo, rev), Repo: repo, Words: words}
}

// TestResolveWordOrder: a word resolves to the project's own plugin candy, then its own `plugin:`
// entry, then the one rev its closure reaches, then the built-in plugin (D-PLUG-8); the rev the order
// selects serves the word or the word is an error, and two reached revs need a choice (D-VAL-25).
func TestResolveWordOrder(t *testing.T) {
	const word = spec.Key("kind:pod")
	mine := ownPlugin("/p/candy/plugin-pod", "plugin-pod", nil).stating("github.com/opencharly/plugin-pod", pluginRepoDoc{Keys: []spec.Key{word}})
	a, b, c := serving("pod", "a", word), serving("pod", "b", word), serving("pod", "c", word)
	lacks := serving("pod", "d", "kind:other")
	for _, tc := range []struct {
		name    string
		scope   wordScope
		builtin []servingPlugin
		want    string
		errs    []string
	}{
		{"own candy first", wordScope{Own: []servingPlugin{mine}, Declared: []servingPlugin{a}, Reached: []servingPlugin{a}}, []servingPlugin{c}, mine.Key, nil},
		{"two own candies", wordScope{Own: []servingPlugin{mine, ownPlugin("/p/candy/other", "other", nil).stating("github.com/opencharly/plugin-pod", pluginRepoDoc{Keys: mine.Provide})}}, nil, "", []string{mine.Key, "/p/candy/other#other"}},
		{"declared before reached", wordScope{Declared: []servingPlugin{a}, Reached: []servingPlugin{a, b}}, []servingPlugin{c}, a.Key, nil},
		{"reached before built in", wordScope{Reached: []servingPlugin{b}}, []servingPlugin{c}, b.Key, nil},
		{"built in last", wordScope{Reached: []servingPlugin{serving("box", "x", "kind:box")}}, []servingPlugin{c}, c.Key, nil},
		{"two revs, none declared", wordScope{Reached: []servingPlugin{a, b}}, []servingPlugin{c}, "", []string{a.Key, b.Key, "declare the one it uses"}},
		{"a declared rev without the word", wordScope{Declared: []servingPlugin{lacks}, Reached: []servingPlugin{lacks, b}}, []servingPlugin{c}, "", []string{"not served by " + lacks.Key}},
		{"a reached rev without the word", wordScope{Reached: []servingPlugin{lacks}}, []servingPlugin{c}, "", []string{"not served by " + lacks.Key}},
		{"served by nothing", wordScope{}, nil, "", []string{"served by no plugin"}},
	} {
		tc.scope.Docs = []documentWords{{Document: "charly.yml", Words: []spec.WordUse{use("kind", "pod", 7)}}}
		rows, err := resolveWords(tc.scope, tc.builtin)
		if tc.errs != nil {
			for _, want := range append(tc.errs, "charly.yml:7", `kind word "pod"`) {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("%s: error %v lacks %q", tc.name, err, want)
				}
			}
			continue
		}
		if err != nil || len(rows) != 1 || rows[0].Line != 7 || rows[0].Word != word || rows[0].Plugin.Key != tc.want {
			t.Errorf("%s: rows = %+v, %v, want %q", tc.name, rows, err, tc.want)
		}
	}
}

// TestResolveWordsIgnoresTwoRevsNoWordUses: a repository reached at two revs is an error only for a
// word that resolves to it (D-VAL-25).
func TestResolveWordsIgnoresTwoRevsNoWordUses(t *testing.T) {
	s := wordScope{
		Docs:    []documentWords{{Document: "charly.yml", Words: []spec.WordUse{use("kind", "pod", 1)}}},
		Reached: []servingPlugin{serving("pod", "a", "kind:pod"), serving("spare", "a", "verb:spare"), serving("spare", "b", "verb:spare")},
	}
	if rows, err := resolveWords(s, nil); err != nil || len(rows) != 1 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
}

// carriedBox is a built-in plugin-box.
func carriedBox() []builtinPlugin {
	const at = "v2026.001.0000"
	return []builtinPlugin{{
		Repo: "github.com/opencharly/plugin-box", Rev: revOf(at), Tag: spec.RepositoryTag(at),
		Tree: fstest.MapFS{spec.UnifiedFileName: {Data: []byte("plugin-box:\n  module: github.com/opencharly/plugin-box\n  provide: {kind: {box: {}}, subcommand: {box: {}}}\n")}},
	}}
}

// TestAnOverrideTakesTheBuiltinsWords: a word a built-in plugin would serve resolves to the working
// tree an override names for its repository, though nothing declares it, and that tree decides which
// words it serves (D-REF-9).
func TestAnOverrideTakesTheBuiltinsWords(t *testing.T) {
	builtin := carriedBox()
	for provide, ok := range map[string]bool{"kind: {box: {}}": true, "kind: {other: {}}": false} {
		src := providing(map[string]string{overrideKey: provide})
		read := src.Read
		src.Override = func(string) (string, bool, error) { return "/work/box", true, nil }
		src.Read = func(repo, at string) (repoRead, error) {
			got, err := read(repo, at)
			got.Rev, got.Dir = "", "/work/box"
			return got, err
		}
		out, err := closureOf(writing(t, "", nil), builtin, src)
		if !ok {
			if err == nil || !strings.Contains(err.Error(), "charly.yml:3") {
				t.Errorf("a tree without the word: %+v, %v", out.Plugin, err)
			}
			continue
		}
		if err != nil || len(out.Plugin) != 1 {
			t.Fatalf("closure = %+v, %v", out.Plugin, err)
		}
		if p := out.Plugin[0]; p.Override != "/work/box" || p.Run != "binary" || p.Rev != "" || len(p.Tag) != 0 || !p.Used || len(p.Via) != 0 {
			t.Errorf("entry = %+v", p)
		}
	}
}

// writing is a project of one document with the given directives that writes `kind:box` on line 3.
func writing(t *testing.T, directives string, imports map[string]*project) *project {
	t.Helper()
	p := walked(t, directives, imports)
	p.Words = []documentWords{{Document: "charly.yml", Words: []spec.WordUse{use("kind", "box", 3)}}}
	return p
}

// TestClosureReportsAUsedBuiltinWithNoPath: a word nothing declares is served by the built-in plugin,
// which the report lists with no declaring path (D-PLUG-6); one no word uses is not listed.
func TestClosureReportsAUsedBuiltinWithNoPath(t *testing.T) {
	builtin := carriedBox()
	out, err := closureOf(writing(t, "", nil), builtin, treesSource(nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Plugin) != 1 {
		t.Fatalf("closure = %+v", out.Plugin)
	}
	if p := out.Plugin[0]; p.Word != "box" || p.Via == nil || len(p.Via) != 0 || !p.Used || p.Run != "in_process" || p.Rev != revOf("v2026.001.0000") {
		t.Errorf("entry = %+v", p)
	}
	if out, err = closureOf(walked(t, "", nil), builtin, treesSource(nil, nil)); err != nil || len(out.Plugin) != 0 {
		t.Errorf("an unused built-in plugin is listed: %+v, %v", out.Plugin, err)
	}
}

// TestADeclaredVersionRunsInPlaceOfTheBuiltin: an entry at the built-in plugin's tag or rev is that
// copy, read without the source; an entry at another version is its own plugin and runs as a binary
// (D-CORE-4).
func TestADeclaredVersionRunsInPlaceOfTheBuiltin(t *testing.T) {
	repo := "github.com/opencharly/plugin-box"
	builtin := carriedBox()
	for _, at := range []string{"v2026.001.0000", string(revOf("v2026.001.0000"))} {
		out, err := closureOf(writing(t, boxDecl(repo, at), nil), builtin, treesSource(nil, nil))
		if err != nil || len(out.Plugin) != 1 || out.Plugin[0].Run != "in_process" || !out.Plugin[0].Used || len(out.Plugin[0].Via) != 1 {
			t.Errorf("at %s: %+v, %v", at, out.Plugin, err)
		}
	}
	src := providing(map[string]string{"v2026.002.0000": "kind: {box: {}}"})
	out, err := closureOf(writing(t, boxDecl(repo, "v2026.002.0000"), nil), builtin, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Plugin) != 1 || out.Plugin[0].Run != "binary" || out.Plugin[0].Rev != revOf("v2026.002.0000") {
		t.Fatalf("another version: %+v", out.Plugin)
	}
}

// TestABuiltinIsNotPrepared: of the repositories of a level, that of a built-in plugin at its rev or its tag
// asks no host (D-CORE-4).
func TestABuiltinIsNotPrepared(t *testing.T) {
	const tag, other = "v2026.001.0000", "v2026.002.0000"
	builtin := carriedBox()
	repo := builtin[0].Repo
	var got []repository.Reference
	src := withBuiltins(repoSource{Prepare: func(refs []repository.Reference) { got = refs }}, builtin)
	src.Prepare([]repository.Reference{
		{Repo: repo, At: tag}, {Repo: repo, At: string(revOf(tag))}, {Repo: repo, At: other}, {Repo: "github.com/o/x", At: tag},
	})
	if want := []repository.Reference{{Repo: repo, At: other}, {Repo: "github.com/o/x", At: tag}}; !slices.Equal(got, want) {
		t.Errorf("prepared %v, want %v", got, want)
	}
}

// TestAnImportResolvesItsOwnWords: an import's word resolves by the import's own `plugin:`, not the
// importer's (D-REF-6, D-PLUG-8), and an importer that writes the word chooses for itself.
func TestAnImportResolvesItsOwnWords(t *testing.T) {
	repo := "github.com/opencharly/plugin-box"
	src := providing(map[string]string{"v2026.001.0000": "kind: {box: {}}", "v2026.002.0000": "kind: {other: {}}"})
	root := walked(t, boxDecl(repo, "v2026.002.0000"), map[string]*project{"lib": writing(t, boxDecl(repo, "v2026.001.0000"), nil)})
	out, err := closureOf(root, nil, src)
	if err != nil {
		t.Fatalf("the import's word resolves by the import's entry: %v", err)
	}
	for _, p := range out.Plugin {
		if want := p.Rev == revOf("v2026.001.0000"); p.Used != want {
			t.Errorf("%s used = %v, want %v", p.Rev, p.Used, want)
		}
	}
	root.Words = root.Imports["lib"].Words
	if _, err := closureOf(root, nil, src); err == nil || !strings.Contains(err.Error(), "charly.yml:3") {
		t.Fatalf("the importer's own entry lacks the word: %v", err)
	}
}

// TestAProjectTwoNamespacesReachServesBoth: a project that another import reaches as well brings its
// plugins to both.
func TestAProjectTwoNamespacesReachServesBoth(t *testing.T) {
	repo := "github.com/opencharly/plugin-box"
	src := providing(map[string]string{"v2026.001.0000": "kind: {box: {}}"})
	shared := walked(t, boxDecl(repo, "v2026.001.0000"), nil)
	user := writing(t, "", map[string]*project{"s": shared})
	root := walked(t, "", map[string]*project{"shared": shared, "user": user})
	if out, err := closureOf(root, nil, src); err != nil || len(out.Plugin) != 1 || !out.Plugin[0].Used || len(out.Plugin[0].Via) != 1 {
		t.Fatalf("closure = %+v, %v", out.Plugin, err)
	}
}

// TestTheProjectsOwnPluginServesItsWords: a plugin candy below a `discover:` directory serves the
// project's words, one outside its repository's name under the namespace (D-VAL-16, D-PLUG-7).
func TestTheProjectsOwnPluginServesItsWords(t *testing.T) {
	p := &project{Dir: "/p"}
	if err := p.readFiles(fstest.MapFS{
		"charly.yml":         {Data: []byte("repo: opencharly/plugin-box\ndiscover: [candy]\n")},
		"candy/x/charly.yml": {Data: []byte("plugin-box: {module: m, provide: {kind: {box: {}}, verb: {ghost: {}}}}\n")},
	}); err != nil {
		t.Fatal(err)
	}
	for word, ok := range map[string]bool{"box": true, "box.ghost": true, "ghost": false} {
		class := "verb"
		if word == "box" {
			class = "kind"
		}
		p.Words = []documentWords{{Document: "candy/x/charly.yml", Words: []spec.WordUse{use(class, word, 9)}}}
		out, err := closureOf(p, nil, treesSource(nil, nil))
		if ok && (err != nil || len(out.Plugin) != 0) {
			t.Errorf("%s: %+v, %v", word, out.Plugin, err)
		}
		if !ok && (err == nil || !strings.Contains(err.Error(), `candy/x/charly.yml:9: verb word "ghost"`)) {
			t.Errorf("%s: %v", word, err)
		}
	}
}

// TestAServingPluginKeepsWhatItsDocumentStates: whether a plugin is the project's own, one of its closure,
// a built-in copy or a working tree, it carries the module and the keys its document writes, which its
// handshake is compared with (D-PROTO-5), beside the keys a project writes for them (D-PLUG-7).
func TestAServingPluginKeepsWhatItsDocumentStates(t *testing.T) {
	const box = "github.com/opencharly/plugin-box"
	doc := "plugin-box: {module: " + box + ", provide: {kind: {box: {}}, verb: {ghost: {}}}}\n"
	dir := t.TempDir()
	writeDoc(t, dir, doc)
	src := treesSource(map[string]string{box: dir}, nil)
	own := &project{Dir: "/p"}
	if err := own.readFiles(fstest.MapFS{"charly.yml": {Data: []byte("repo: opencharly/plugin-box\n" + doc)}}); err != nil {
		t.Fatal(err)
	}
	carried := []builtinPlugin{{Repo: box, Tree: oneDocument(doc)}}
	tree := repoSource{Read: src.Read, Override: func(string) (string, bool, error) { return "/work/box", true, nil }}
	for name, c := range map[string]struct {
		root    *project
		builtin []builtinPlugin
		src     repoSource
		pick    func(r *projectRegistry) []servingPlugin
	}{
		"own":          {own, nil, src, func(r *projectRegistry) []servingPlugin { return r.Scopes[0].Words.Own }},
		"closure":      {walked(t, boxDecl(box, "v2026.001.0000"), nil), nil, src, func(r *projectRegistry) []servingPlugin { return r.Reached }},
		"built in":     {walked(t, "", nil), carried, repoSource{}, (*projectRegistry).builtins},
		"working tree": {walked(t, "", nil), carried, tree, (*projectRegistry).builtins},
	} {
		r, err := registerProjects(c.root, c.builtin, c.src)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := c.pick(r)
		if len(got) != 1 || got[0].Module != box ||
			!slices.Equal(got[0].Provide, []spec.Key{"kind:box", "verb:ghost"}) ||
			!slices.Equal(got[0].Words, []spec.Key{"kind:box", "verb:box.ghost"}) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// TestAPluginAPluginDeclaresIsUsed: its declarer uses it, whatever words the project writes; a plugin
// only the project declares and no word uses is reported unused (D-PLUG-6).
func TestAPluginAPluginDeclaresIsUsed(t *testing.T) {
	repo, box := boxTree(t, "plugin:\n  foo: '@github.com/opencharly/plugin-foo:v2026.001.0000'\n")
	foo := t.TempDir()
	writeDoc(t, foo, "plugin-foo:\n  module: m\n")
	out, err := closureOf(walked(t, boxDecl(repo, "v2026.001.0000"), nil), nil, treesSource(map[string]string{repo: box, "github.com/opencharly/plugin-foo": foo}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Plugin) != 2 || out.Plugin[0].Used || !out.Plugin[1].Used {
		t.Fatalf("closure = %+v, want box unused and foo used", out.Plugin)
	}
}

// providing answers plugin-box at each tag with a document providing the given keys.
func providing(at map[string]string) repoSource {
	return repoSource{Read: func(repo, tag string) (repoRead, error) {
		doc, err := readRepoDocument(oneDocument("plugin-box:\n  module: m\n  provide:\n    "+at[tag]+"\n"), repo)
		return repoRead{Rev: revOf(tag), Doc: doc}, err
	}}
}

// TestManifestStatesModuleAndKeys: a plugin's module and keys are the ones its document states, in
// the declaration of a fetched repository and in a built-in copy alike, and never made from the name
// of its repository (D-PROTO-5).
func TestManifestStatesModuleAndKeys(t *testing.T) {
	const box = "github.com/opencharly/plugin-box"
	for name, c := range map[string]struct {
		doc    string
		module spec.Module
		words  []spec.Key
		err    string
	}{
		"module and provide": {"box:\n  module: " + box + "\n  provide: {subcommand: {box: {}}}\n", box, []spec.Key{"subcommand:box"}, ""},
		// The form a plugin states itself in is DESIGN's one (D-LAW-1), so a nested one states nothing.
		"a nested plugin": {"box:\n  candy: {plugin: {source: " + box + "/candy/plugin-box, providers: ['subcommand:box']}}\n", "", nil, ""},
		"no module":       {"box:\n  candy: {}\n", "", nil, ""},
		"two modules":     {"a: {module: example.com/a}\nb: {module: example.com/b}\n", "", nil, "a repository holds one plugin"},
	} {
		served, unread := serveBuiltins([]builtinPlugin{{Repo: box, Tree: oneDocument(c.doc)}}, repoSource{})
		if c.err != "" {
			if len(unread) != 1 || !strings.Contains(unread[0].Err.Error(), c.err) {
				t.Errorf("%s: %v", name, unread)
			}
			continue
		}
		if unread != nil || len(served) != 1 || served[0].Module != c.module || !slices.Equal(served[0].Words, c.words) {
			t.Errorf("%s: a built-in copy = %+v, %v", name, served, unread)
		}
		doc, err := readRepoDocument(oneDocument(c.doc), box)
		if err != nil {
			t.Fatal(err)
		}
		src := repoSource{Read: func(string, string) (repoRead, error) { return repoRead{Rev: revOf("v2026.001.0000"), Doc: doc}, nil }}
		tree := repoSource{Read: src.Read, Override: func(string) (string, bool, error) { return "/work/box", true, nil }}
		served, unread = serveBuiltins([]builtinPlugin{{Repo: box}}, tree)
		if unread != nil || len(served) != 1 || served[0].Module != c.module {
			t.Errorf("%s: a working tree in place of the copy = %+v, %v", name, served, unread)
		}
		decls, lost := declarationWalk(projectScopes(walked(t, boxDecl(box, "v2026.001.0000"), nil)), src)
		if lost != nil || len(decls) != 1 || decls[0].Module != c.module {
			t.Errorf("%s: a declaration = %+v, %v", name, decls, lost)
		}
	}
}

// TestOnlyThePluginSpeaksForItself: what another node of its repository provides, needs or reads gives the plugin no
// word and no permission (D-PROTO-5, D-ROLE-7).
func TestOnlyThePluginSpeaksForItself(t *testing.T) {
	const helper = "%s:\n  provide: {type: {endpoint: {}}}\n  need: {api: {push: {}}, host: {build: {}}}\n  use: {secret: {token: {src: /run/token}}}\n"
	doc, err := readRepoDocument(oneDocument(fmt.Sprintf(helper, "a-helper")+
		"box:\n  module: example.com/box\n  provide: {subcommand: {box: {}}}\n  need: {api: {sign: {}}, host: {exec: {}}}\n"+fmt.Sprintf(helper, "z-helper")), "box")
	want := pluginRepoDoc{Dir: ".", Module: "example.com/box", Keys: []spec.Key{"subcommand:box"}, APIs: []spec.Word{"sign"}, Rows: []spec.Word{"exec"}}
	if err != nil || !reflect.DeepEqual(doc, want) {
		t.Errorf("%+v, %v; want %+v", doc, err, want)
	}
}

// oneDocument is a repository of a root document alone.
func oneDocument(doc string) fstest.MapFS {
	return fstest.MapFS{spec.UnifiedFileName: {Data: []byte(doc)}}
}

// TestRepositoryDocumentsAreTheDiscoveredOnesToo: a repository that keeps its plugin below a
// directory its `discover:` names is read there, for a built-in copy as for a fetched one.
func TestRepositoryDocumentsAreTheDiscoveredOnesToo(t *testing.T) {
	const manifest = "x:\n  module: example.com/x\n  provide: {verb: {x: {}}}\n"
	for name, c := range map[string]struct {
		files map[string]string
		words []spec.Key
		err   string
	}{
		"below the directory":     {map[string]string{"charly.yml": "discover: [candy]\n", "candy/a/x/charly.yml": manifest}, []spec.Key{"verb:x"}, ""},
		"in the directory itself": {map[string]string{"charly.yml": "discover: [candy]\n", "candy/charly.yml": manifest}, []spec.Key{"verb:x"}, ""},
		"a scan with settings":    {map[string]string{"charly.yml": "discover: [{path: candy, recursive: true}]\n", "candy/x/charly.yml": manifest}, nil, "decoding its discover"},
		"two documents in a file": {map[string]string{"charly.yml": "discover: [candy]\n", "candy/x/charly.yml": "s: {skill: {}}\n---\n" + manifest}, nil, "a second document begins"},
		"not named by a scan":     {map[string]string{"charly.yml": "discover: [candy]\n", "candy/charly.yml": "s: {skill: {}}\n", "other/x/charly.yml": manifest}, nil, ""},
		"a build directory":       {map[string]string{"charly.yml": "discover: [candy]\n", "candy/.build/x/charly.yml": manifest}, []spec.Key{"verb:x"}, ""},
		"two scans of one place":  {map[string]string{"charly.yml": "discover: [candy, candy/x]\n", "candy/x/charly.yml": manifest}, []spec.Key{"verb:x"}, ""},
		"the whole repository":    {map[string]string{"charly.yml": "discover: ['.']\n" + manifest}, []spec.Key{"verb:x"}, ""},
		"a missing directory":     {map[string]string{"charly.yml": "discover: [box, candy]\n", "candy/x/charly.yml": manifest}, nil, `discover "box": reaches no charly.yml of this project`},
		"outside the repository":  {map[string]string{"charly.yml": "discover: [../x]\n"}, nil, `discover "../x": not a path below the repository`},
		"a name twice, no plugin": {map[string]string{"charly.yml": "discover: [candy]\nsite: {box: {}}\n" + manifest, "candy/x/testdata/charly.yml": "site: {box: {}}\n"}, []spec.Key{"verb:x"}, ""},
		"two plugins":             {map[string]string{"charly.yml": "discover: [candy]\n" + manifest, "candy/y/charly.yml": "y: {module: example.com/y}\n"}, nil, "a repository holds one plugin"},
	} {
		tree := fstest.MapFS{}
		for p, data := range c.files {
			tree[p] = &fstest.MapFile{Data: []byte(data)}
		}
		doc, err := builtinPlugin{Repo: "example.com/x", Tree: tree}.document()
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err != nil || !slices.Equal(doc.Keys, c.words) {
			t.Errorf("%s: %v, %v", name, doc.Keys, err)
		}
	}
}

// Only a word of charly's own plugin of that name is written bare (D-PLUG-7).
func TestWrittenKeys(t *testing.T) {
	for _, tc := range []struct {
		repo       string
		keys, want []spec.Key
	}{
		{"github.com/opencharly/plugin-kernel-param", []spec.Key{"api:read", "verb:kernel_param"}, []spec.Key{"api:read", "verb:kernel_param"}},
		{"github.com/acme/plugin-pod", []spec.Key{"api:read", "kind:pod"}, []spec.Key{"api:pod.read", "kind:pod.pod"}},
		{"github.com/opencharly/plugin-strata", []spec.Key{"api:read", "verb:status"}, []spec.Key{"api:strata.read", "verb:strata.status"}},
	} {
		if got := writtenKeys(tc.repo, tc.keys); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.repo, got, tc.want)
		}
	}
}

// A word written without the namespace of the plugin that serves it is refused by the word to write (D-PLUG-7).
func TestABareWordNamesThePluginThatServesIt(t *testing.T) {
	strata := servingPlugin{Repo: "github.com/opencharly/plugin-strata", Key: "strata@1", Words: []spec.Key{"verb:strata.status", "kind:strata.status"}}
	_, err := resolveWord(wordScope{Reached: []servingPlugin{strata}}, nil, "verb:status")
	if err == nil || !strings.Contains(err.Error(), `strata@1 serves "strata.status"`) {
		t.Errorf("a word of a reached plugin: %v", err)
	}
	if _, err := resolveWord(wordScope{Reached: []servingPlugin{strata}}, nil, "verb:tatus"); err == nil || strings.Contains(err.Error(), "strata") {
		t.Errorf("a word nothing serves: %v", err)
	}
}

// TestOnlyFirstPartyListsTheHostsOwnStores (D-SEC-4, D-DOC-4, D-PROTO-25): a command that lists one of these rows
// reaches every secret, the whole local document, or every command, so a plugin of another owner that lists one does not
// load.
func TestOnlyFirstPartyListsTheHostsOwnStores(t *testing.T) {
	const doc = "ask:\n  module: m\n  provide: {subcommand: {ask: {}}}\n  use: {host: {%s: {}}}\n"
	for _, row := range []string{"secret", "local_document", "run", "node", "exec"} {
		files := map[string]string{"charly.yml": fmt.Sprintf(doc, row)}
		src := wordSource(t, map[string]map[string]string{"github.com/acme/plugin-ask:v1": files, "github.com/opencharly/plugin-ask:v1": files})
		for owner, refused := range map[string]bool{"acme": row == "secret" || row == "local_document" || row == "run", "opencharly": false} {
			for form, project := range map[string]map[string]string{
				"declared": {"charly.yml": "plugin: {ask: '@github.com/" + owner + "/plugin-ask:v1'}\n"},
				"its own":  {"charly.yml": "repo: " + owner + "/plugin-ask\n" + files["charly.yml"]},
			} {
				_, err := openProject(writeTree(t, project), "", nil, src, nil)
				if (err != nil) != refused || refused && (!strings.Contains(err.Error(), "ask") || !strings.Contains(err.Error(), row)) {
					t.Errorf("%s of %s that lists %s, %s: %v", "plugin-ask", owner, row, form, err)
				}
			}
		}
	}
}
