package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/opencharly/spec/spec"
)

// writeDoc writes a charly.yml into dir.
func writeDoc(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, spec.UnifiedFileName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// walked is a read project of one document, the given one, with the imports by namespace.
func walked(t *testing.T, root string, imports map[string]*project) *project {
	t.Helper()
	p := &project{Dir: "/p", Imports: imports}
	if err := p.readFiles(oneDocument(root)); err != nil {
		t.Fatal(err)
	}
	return p
}

// closureOf registers the plugins of a project, whose words a test has set, and reports its closure.
func closureOf(p *project, builtin []builtinPlugin, src repoSource) (spec.ClosureOutput, error) {
	r, err := registerProjects(p, builtin, src)
	if err != nil {
		return spec.ClosureOutput{}, err
	}
	return r.closure()
}

// TestClosureOfWalksDeclarationsUnderOverride walks a project that declares one plugin whose own
// document declares a second one, both served from working trees (D-REF-9): each plugin is one
// entry with its word, repository, override path, declaring paths and provided keys.
func TestClosureOfWalksDeclarationsUnderOverride(t *testing.T) {
	tmp := t.TempDir()
	box := filepath.Join(tmp, "plugin-box")
	foo := filepath.Join(tmp, "plugin-foo")
	writeDoc(t, box, "plugin:\n  foo: '@github.com/opencharly/plugin-foo:v2026.1.1'\nplugin-box:\n  module: github.com/opencharly/plugin-box\n  provide:\n    subcommand: {box: {}}\n")
	writeDoc(t, foo, "plugin-foo:\n  module: github.com/opencharly/plugin-foo\n  provide:\n    kind: {foo: {}}\n    verb: {foo: {}}\n")
	t.Setenv("CHARLY_REPO_OVERRIDE", "github.com/opencharly/plugin-box="+box+",github.com/opencharly/plugin-foo="+foo)

	out, err := closureOf(walked(t, "plugin:\n  box: '@github.com/opencharly/plugin-box:v2026.1.1'\n  foo: '@github.com/opencharly/plugin-foo:v2026.1.1'\n", nil), nil, gitRepoSource)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(out)
	t.Logf("closure: %s", got)
	if len(out.Plugin) != 2 {
		t.Fatalf("want 2 plugins, got %d: %s", len(out.Plugin), got)
	}
	byWord := map[spec.Name]spec.ClosurePlugin{}
	for _, p := range out.Plugin {
		byWord[p.Word] = p
	}
	if b := byWord["box"]; string(b.Override) != box || b.Rev != "" || len(b.Provide) != 1 || b.Provide[0] != "subcommand:box" {
		t.Errorf("box entry: %+v", b)
	}
	if f := byWord["foo"]; len(f.Via) != 2 || len(f.Provide) != 2 {
		t.Errorf("foo entry wants two declaring paths (project, box.foo) and two keys: %+v", f)
	}
}

// TestAnOverrideServesABuiltinWithoutAProject (D-REF-9): the project of the call cannot be read, so the built-in
// plugins stand alone. The working tree an override names serves the words of its plugin there too.
func TestAnOverrideServesABuiltinWithoutAProject(t *testing.T) {
	box := filepath.Join(t.TempDir(), "plugin-box")
	writeDoc(t, box, "plugin-box:\n  module: github.com/opencharly/plugin-box\n  provide:\n    subcommand: {box: {}}\n")
	builtin := []builtinPlugin{{Repo: "github.com/opencharly/plugin-box", Rev: revOf("box"), Tag: "v2026.001.0000", Tree: fstest.MapFS{
		"charly.yml": {Data: []byte("plugin-box:\n  module: github.com/opencharly/plugin-box\n  provide:\n    subcommand: {box: {}}\n")},
	}}}
	for override, want := range map[string]string{"": "", "github.com/opencharly/plugin-box=" + box: box} {
		t.Setenv("CHARLY_REPO_OVERRIDE", override)
		r, err := builtinsAlone(builtin)
		if err != nil {
			t.Fatal(err)
		}
		served, ok := r.commands()["box"]
		if !ok || served.Plugin.Dir != want {
			t.Errorf("override %q: box is served from %q (%v), want %q", override, served.Plugin.Dir, ok, want)
		}
	}
}

// TestClosureOfEmptyIsAnEmptyList answers a project with no plugin with an initialized empty list.
func TestClosureOfEmptyIsAnEmptyList(t *testing.T) {
	out, err := closureOf(walked(t, "", nil), nil, gitRepoSource)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(out)
	if string(got) != `{"plugin":[]}` {
		t.Fatalf("empty closure marshals as %s", got)
	}
}

// TestClosureOfWalksTheImportsUnderTheirNamespace: a plugin an import declares is in the closure,
// its declaring path led by the import's namespace.
func TestClosureOfWalksTheImportsUnderTheirNamespace(t *testing.T) {
	tmp := t.TempDir()
	box := filepath.Join(tmp, "plugin-box")
	writeDoc(t, box, "plugin-box:\n  module: github.com/opencharly/plugin-box\n  provide:\n    subcommand: {box: {}}\n")
	t.Setenv("CHARLY_REPO_OVERRIDE", "github.com/opencharly/plugin-box="+box)
	lib := walked(t, "plugin:\n  box: '@github.com/opencharly/plugin-box:v2026.1.1'\n", nil)
	out, err := closureOf(walked(t, "", map[string]*project{"lib": lib}), nil, gitRepoSource)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Plugin) != 1 || len(out.Plugin[0].Via) != 1 || len(out.Plugin[0].Via[0]) != 2 || out.Plugin[0].Via[0][0] != "lib" {
		t.Fatalf("closure = %+v", out.Plugin)
	}
}

// TestHostClosureRowDeniesAnotherCall: only a call of `subcommand:box` may ask for the
// closure; a core-issued call for any other key is denied (D-PROTO-12).
func TestHostClosureRowDeniesAnotherCall(t *testing.T) {
	recordCoreCall("call-closure-deny", hostCoreCall{Key: "subcommand:doctor", Project: "proj-deny", Identity: "", Context: t.Context()})
	t.Cleanup(func() { forgetCoreCall("call-closure-deny") })
	knowCaller(t, servingPlugin{Key: "doctor@v1", Provide: []spec.Key{"subcommand:doctor"}})
	ctx := withHostCaller(t.Context(), "doctor@v1")
	_, err := hostClosureRow(ctx, nil, []byte(`{"call_id":"call-closure-deny"}`))
	if err == nil || !strings.Contains(err.Error(), "serves subcommand:doctor, not subcommand:box") {
		t.Fatalf("err = %v", err)
	}
	_, err = hostClosureRow(ctx, nil, []byte(`{"call_id":"no-such-call"}`))
	if err == nil || !strings.Contains(err.Error(), "not a core-issued call") {
		t.Fatalf("unknown call: err = %v", err)
	}
}

// TestProjectClosureOfAnEmptyProject: a real project that declares no plugin and writes no plugin
// word answers an initialized empty list through the loader's word walk.
func TestProjectClosureOfAnEmptyProject(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "# a project with no plugin\n")
	out, err := projectClosure(dir, schemaBuiltins()[:1])
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(out)
	t.Logf("closure: %s", got)
	if string(got) != `{"plugin":[]}` {
		t.Fatalf("closure = %s", got)
	}
}

// closureProject writes a plugin-box working tree served by override and a project whose charly.yml
// is body, and returns the project's root.
func closureProject(t *testing.T, body string) string {
	t.Helper()
	tmp := t.TempDir()
	box := filepath.Join(tmp, "plugin-box")
	if err := os.CopyFS(box, schemaPlugin("box", "#BoxSubcommand: {}\n").Tree); err != nil {
		t.Fatal(err)
	}
	writeDoc(t, box, "plugin-box:\n  module: github.com/opencharly/plugin-box\n  provide:\n    subcommand: {box: {}}\n")
	t.Setenv("CHARLY_REPO_OVERRIDE", "github.com/opencharly/plugin-box="+box)
	root := filepath.Join(tmp, "project")
	writeDoc(t, root, body)
	return root
}

// viaOf is the declaring paths of the closure's one plugin, as `a.b` strings.
func viaOf(t *testing.T, out spec.ClosureOutput) []string {
	t.Helper()
	got, _ := json.Marshal(out)
	t.Logf("closure: %s", got)
	if len(out.Plugin) != 1 {
		t.Fatalf("want one plugin, got %s", got)
	}
	via := make([]string, 0, len(out.Plugin[0].Via))
	for _, v := range out.Plugin[0].Via {
		via = append(via, strings.Join(namesOf(v), "."))
	}
	return via
}

// TestProjectClosureOfADeclaredPlugin: the project's own declaration is a path of one name.
func TestProjectClosureOfADeclaredPlugin(t *testing.T) {
	out, err := projectClosure(closureProject(t, "plugin:\n  box: '@github.com/opencharly/plugin-box:v2026.351.0103'\n"), schemaBuiltins()[:1])
	if err != nil {
		t.Fatal(err)
	}
	if via := viaOf(t, out); strings.Join(via, " ") != "box" {
		t.Fatalf("via = %v, want [box]", via)
	}
}

// TestProjectClosureOfAPluginAnImportDeclares: a plugin an import declares is reached under the
// import's namespace (D-PLUG-4).
func TestProjectClosureOfAPluginAnImportDeclares(t *testing.T) {
	root := closureProject(t, "import:\n  lib: {path: lib}\n")
	writeDoc(t, filepath.Join(root, "lib"), "plugin:\n  box: '@github.com/opencharly/plugin-box:v2026.351.0103'\n")
	out, err := projectClosure(root, schemaBuiltins()[:1])
	if err != nil {
		t.Fatal(err)
	}
	if via := viaOf(t, out); strings.Join(via, " ") != "lib.box" {
		t.Fatalf("via = %v, want [lib.box]", via)
	}
}

// boxTree writes plugin-box's repository document into a directory and returns the repository and
// the directory, without any override: a release the caller's source answers from that tree.
func boxTree(t *testing.T, extra string) (string, string) {
	t.Helper()
	box := filepath.Join(t.TempDir(), "plugin-box")
	writeDoc(t, box, extra+"plugin-box:\n  module: github.com/opencharly/plugin-box\n  provide:\n    subcommand: {box: {}}\n")
	return "github.com/opencharly/plugin-box", box
}

// revOf is the rev the test sources give a tag: forty hex digits, one per distinct name.
func revOf(at string) spec.Rev { return spec.Rev(fmt.Sprintf("%040x", []byte(at))[:40]) }

// treesSource answers each repository's document from its directory and no repository by an override;
// every tag of a repository resolves to the rev revs names for it, or to a rev of its own.
func treesSource(trees, revs map[string]string) repoSource {
	return repoSource{Read: func(repo, at string) (repoRead, error) {
		dir, ok := trees[repo]
		if !ok {
			return repoRead{}, fmt.Errorf("no tree for %s", repo)
		}
		rev := revOf(at)
		if same, ok := revs[at]; ok {
			rev = revOf(same)
		}
		doc, err := repoDocumentAt(dir, repo, at)
		return repoRead{Rev: rev, Doc: doc, Dir: dir}, err
	}}
}

// projectClosure is the closure of the project at root.
func projectClosure(root string, builtin []builtinPlugin) (spec.ClosureOutput, error) {
	r, err := openProject(root, filepath.Join(root, "none.yml"), builtin, gitRepoSource, fetchProject)
	if err != nil {
		return spec.ClosureOutput{}, err
	}
	if err := r.parse(); err != nil {
		return spec.ClosureOutput{}, err
	}
	return r.closure()
}

func boxDecl(repo, at string) string { return "plugin:\n  box: '@" + repo + ":" + at + "'\n" }

// TestDeclarationWalkCoalescesByRev: entries that reach one (repo, rev) by different tags and paths
// are one plugin carrying every tag, and two revs of one repository are two (D-PLUG-8).
func TestDeclarationWalkCoalescesByRev(t *testing.T) {
	repo, dir := boxTree(t, "")
	src := treesSource(map[string]string{repo: dir}, map[string]string{"main": "v2026.001.0000"})
	importing := func(at string) *project {
		return walked(t, boxDecl(repo, at), map[string]*project{"lib": walked(t, boxDecl(repo, "v2026.001.0000"), nil)})
	}

	out, err := closureOf(importing("main"), nil, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Plugin) != 1 || len(out.Plugin[0].Via) != 2 || out.Plugin[0].Rev != revOf("v2026.001.0000") {
		t.Fatalf("one rev by two tags = %+v", out.Plugin)
	}
	if tags := out.Plugin[0].Tag; len(tags) != 2 || tags[0] != "main" || tags[1] != "v2026.001.0000" {
		t.Errorf("tags = %v, want both", tags)
	}
	if out.Plugin[0].Repo != "opencharly/plugin-box" {
		t.Errorf("repo = %q, want the name D-REF-3 writes", out.Plugin[0].Repo)
	}

	out, err = closureOf(importing("v2026.002.0000"), nil, src)
	if err != nil || len(out.Plugin) != 2 {
		t.Fatalf("two revs = %+v, %v", out.Plugin, err)
	}
}

// TestDeclarationWalkRefusesAValueThatIsNoReference: a `plugin:` value in another form fails naming
// its path (D-REF-3).
func TestDeclarationWalkRefusesAValueThatIsNoReference(t *testing.T) {
	_, err := declarationWalk(projectScopes(walked(t, "plugin:\n  box: opencharly/plugin-box\n", nil)), treesSource(nil, nil))
	if err == nil || !strings.Contains(err.Error(), "plugin box") || !strings.Contains(err.Error(), "repository reference") {
		t.Fatalf("error = %v", err)
	}
}

// TestDeclarationOriginDistinguishesAnImportFromAPluginsOwnDocument: an import aliased as a plugin's
// word declares a plugin that plugin's own document also declares; both read `box.foo`, and the
// origin tells the import from the plugin and names the plugin that declared it.
func TestDeclarationOriginDistinguishesAnImportFromAPluginsOwnDocument(t *testing.T) {
	tmp := t.TempDir()
	foo := filepath.Join(tmp, "plugin-foo")
	writeDoc(t, foo, "plugin-foo:\n  module: github.com/opencharly/plugin-foo\n")
	box := filepath.Join(tmp, "plugin-box")
	writeDoc(t, box, "plugin:\n  foo: '@github.com/opencharly/plugin-foo:v2026.1.1'\nplugin-box:\n  module: github.com/opencharly/plugin-box\n")
	p := walked(t, "plugin:\n  box: '@github.com/opencharly/plugin-box:v2026.1.1'\n", map[string]*project{
		"box": walked(t, "plugin:\n  foo: '@github.com/opencharly/plugin-foo:v2026.1.1'\n", nil),
	})
	ds, err := declarationWalk(projectScopes(p), treesSource(map[string]string{"github.com/opencharly/plugin-box": box, "github.com/opencharly/plugin-foo": foo}, nil))
	if err != nil {
		t.Fatal(err)
	}
	var fooDecl declaration
	for _, d := range ds {
		if d.Word == "foo" {
			fooDecl = d
		}
	}
	if len(fooDecl.Paths) != 2 {
		t.Fatalf("foo = %+v", fooDecl)
	}
	var plug, imp occurrence
	for _, o := range fooDecl.Paths {
		if strings.Join(namesOf(o.Via), ".") != "box.foo" {
			t.Fatalf("the displayed paths should collide: %v", o.Via)
		}
		switch o.Origin.Scope {
		case scopePlugin:
			plug = o
		case scopeImport:
			imp = o
		}
	}
	if plug.Origin.Owner != "github.com/opencharly/plugin-box@"+string(revOf("v2026.1.1")) || imp.Origin.Scope != scopeImport || len(imp.Origin.Namespace) != 1 {
		t.Fatalf("origins: plugin=%+v import=%+v", plug.Origin, imp.Origin)
	}
}

// overrideSource is a source whose repositories in over are answered by the working tree /work/tree
// (D-REF-9) and all others by a rev; it records every read.
func overrideSource(over map[string]bool, reads *[]string) repoSource {
	return repoSource{
		Override: func(repo string) (string, bool, error) { return "/work/tree", over[repo], nil },
		Read: func(repo, at string) (repoRead, error) {
			*reads = append(*reads, repo+":"+at)
			got := repoRead{Doc: pluginRepoDoc{}, Dir: "/dir/" + at}
			if !over[repo] {
				got.Rev = revOf(at)
			}
			return got, nil
		},
	}
}

// TestClosurePlacementIsTheWalksRecord: whether a repository is answered by an authorized working
// tree (D-REF-9) is decided once, by the source the walk is given, and recorded on the declaration;
// the closure report reads that record, so an overridden repository gives an override entry with no
// rev and no tag.
func TestClosurePlacementIsTheWalksRecord(t *testing.T) {
	repo := "github.com/opencharly/plugin-box"
	for _, c := range []struct {
		name         string
		override     bool
		wantRev      spec.Rev
		wantTags     int
		wantOverride spec.Text
	}{
		{"working tree", true, "", 0, "/dir/override"},
		{"rev", false, revOf("v2026.1.1"), 1, ""},
	} {
		var reads []string
		out, err := closureOf(walked(t, boxDecl(repo, "v2026.1.1"), nil), nil, overrideSource(map[string]bool{repo: c.override}, &reads))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(out.Plugin) != 1 || out.Plugin[0].Rev != c.wantRev || len(out.Plugin[0].Tag) != c.wantTags || out.Plugin[0].Override != c.wantOverride {
			t.Fatalf("%s: entry = %+v", c.name, out.Plugin)
		}
	}
}

// TestOverrideCollapsesEveryReferenceToARepository: under an authorized override every reference to
// the repository resolves to the one working tree, whatever it names (D-REF-9): one declaration with
// every path, read once.
func TestOverrideCollapsesEveryReferenceToARepository(t *testing.T) {
	repo := "github.com/opencharly/plugin-box"
	var reads []string
	p := walked(t, boxDecl(repo, "v2026.1.2"), map[string]*project{"lib": walked(t, boxDecl(repo, "v2026.1.1"), nil)})
	ds, err := declarationWalk(projectScopes(p), overrideSource(map[string]bool{repo: true}, &reads))
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || len(ds[0].Paths) != 2 || !ds[0].Override || ds[0].Rev != "" || len(ds[0].Tags) != 0 || len(reads) != 1 {
		t.Fatalf("declarations = %+v, reads = %v", ds, reads)
	}
}
