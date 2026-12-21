package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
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

// walked is a walked project of one document whose reserved directives are the given YAML.
func walked(directives string) spec.LoadedProject {
	return spec.LoadedProject{Docs: []spec.LoadedDoc{{Directives: []byte(directives), SrcLabel: "charly.yml"}}}
}

// TestClosureOfWalksDeclarationsUnderOverride walks a project that declares one plugin whose own
// document declares a second one, both served from working trees (D-REF-9): each plugin is one
// entry with its word, repository, override path, declaring paths and provided keys.
func TestClosureOfWalksDeclarationsUnderOverride(t *testing.T) {
	tmp := t.TempDir()
	box := filepath.Join(tmp, "plugin-box")
	foo := filepath.Join(tmp, "plugin-foo")
	writeDoc(t, box, "plugin:\n  foo: {repo: github.com/opencharly/plugin-foo, release: v2026.1.1}\nplugin-box:\n  module: github.com/opencharly/plugin-box\n  provide:\n    subcommand: {box: {}}\n")
	writeDoc(t, foo, "plugin-foo:\n  module: github.com/opencharly/plugin-foo\n  provide:\n    kind: {foo: {}}\n    verb: {foo: {}}\n")
	t.Setenv("CHARLY_REPO_OVERRIDE", "github.com/opencharly/plugin-box="+box+",github.com/opencharly/plugin-foo="+foo)

	out, err := closureOf(walked("plugin:\n  box: {repo: github.com/opencharly/plugin-box, release: v2026.1.1}\n  foo: {repo: github.com/opencharly/plugin-foo, release: v2026.1.1}\n"), nil, gitRepoSource)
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
	if b := byWord["box"]; string(b.Override) != box || b.Release != "" || len(b.Provide) != 1 || b.Provide[0] != "subcommand:box" {
		t.Errorf("box entry: %+v", b)
	}
	if f := byWord["foo"]; len(f.Via) != 2 || len(f.Provide) != 2 {
		t.Errorf("foo entry wants two declaring paths (project, box.foo) and two keys: %+v", f)
	}
}

// TestClosureOfEmptyIsAnEmptyList answers a project with no plugin with an initialized empty list.
func TestClosureOfEmptyIsAnEmptyList(t *testing.T) {
	out, err := closureOf(spec.LoadedProject{}, nil, gitRepoSource)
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
	lib := walked("plugin:\n  box: {repo: github.com/opencharly/plugin-box, release: v2026.1.1}\n")
	out, err := closureOf(spec.LoadedProject{Namespaces: []*spec.NamespaceMount{{Alias: "lib", Project: lib}}}, nil, gitRepoSource)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Plugin) != 1 || len(out.Plugin[0].Via) != 1 || len(out.Plugin[0].Via[0]) != 2 || out.Plugin[0].Via[0][0] != "lib" {
		t.Fatalf("closure = %+v", out.Plugin)
	}
}

// TestRunOfMatchesTheEmbeddedModuleRelease: a plugin runs in-process only when the binary embeds
// that exact module at that exact release (D-CORE-4).
func TestRunOfMatchesTheEmbeddedModuleRelease(t *testing.T) {
	embedded := map[string]string{"github.com/opencharly/plugin-loader/candy/plugin-loader": "v0.2026351.1423"}
	if got := runOf(embedded, "github.com/opencharly/plugin-loader", "v2026.351.1423", false); got != "in_process" {
		t.Errorf("exact match: %s", got)
	}
	if got := runOf(embedded, "github.com/opencharly/plugin-loader", "v2026.351.1424", false); got != "binary" {
		t.Errorf("another release: %s", got)
	}
	if got := runOf(embedded, "github.com/opencharly/plugin-box", "v2026.351.1423", false); got != "binary" {
		t.Errorf("not embedded: %s", got)
	}
	if got := moduleVersionOf("main"); got != "" {
		t.Errorf("a branch has no module version: %q", got)
	}
}

// TestRunOfMatchesAReleaseBeforeTenInTheMorning: the system list names each compiled-in plugin by
// its repository release, and a release cut before 10:00 has a leading zero its module version
// does not (`v2026.351.0103` is `v0.2026351.103`), so it still runs in-process (D-CORE-4).
func TestRunOfMatchesAReleaseBeforeTenInTheMorning(t *testing.T) {
	embedded := map[string]string{
		"github.com/opencharly/plugin-harness-kind/candy/plugin-harness-kind": "v0.2026351.103",
		"github.com/opencharly/plugin-init/candy/plugin-init":                 "v0.2026350.1002",
		"github.com/opencharly/plugin-clean/candy/plugin-clean":               "v0.2026352.5",
	}
	for _, c := range []struct{ repo, release, want string }{
		{"github.com/opencharly/plugin-harness-kind", "v2026.351.0103", "in_process"},
		{"github.com/opencharly/plugin-init", "v2026.350.1002", "in_process"},
		{"github.com/opencharly/plugin-clean", "v2026.352.0005", "in_process"},
		{"github.com/opencharly/plugin-harness-kind", "v2026.351.0104", "binary"},
	} {
		if got := runOf(embedded, c.repo, c.release, false); got != c.want {
			t.Errorf("%s@%s: %s, want %s", c.repo, c.release, got, c.want)
		}
	}
	for _, tag := range []string{"v2026.351.103", "v2026.35.0103", "v2026.351.01a3", "v2026.351.0103.1"} {
		if got := moduleVersionOf(tag); got != "" {
			t.Errorf("%s is not a release tag: %q", tag, got)
		}
	}
}

// TestHostClosureRowDeniesAnotherCall: only a call serving `charly box validate` may ask for the
// closure; a core-issued call for any other key is denied (D-PROTO-12).
func TestHostClosureRowDeniesAnotherCall(t *testing.T) {
	recordCoreCall("call-closure-deny", "subcommand:doctor", "proj-deny", "")
	_, err := hostClosureRow(context.Background(), nil, []byte(`{"call_id":"call-closure-deny"}`))
	if err == nil || !strings.Contains(err.Error(), "serves subcommand:doctor, not subcommand:box") {
		t.Fatalf("err = %v", err)
	}
	_, err = hostClosureRow(context.Background(), nil, []byte(`{"call_id":"no-such-call"}`))
	if err == nil || !strings.Contains(err.Error(), "not a core-issued call") {
		t.Fatalf("unknown call: err = %v", err)
	}
}

// TestProjectClosureOfAnEmptyProject: a real project that declares no plugin and writes no plugin
// word answers an initialized empty list through the loader's word walk.
func TestProjectClosureOfAnEmptyProject(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "# a project with no plugin\n")
	out, err := projectClosure(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(out)
	t.Logf("closure: %s", got)
	if string(got) != `{"plugin":[]}` {
		t.Fatalf("closure = %s", got)
	}
}

// TestClosureOfTakesTheSystemConfigurationAsARoot: a plugin of the system configuration is in the
// closure with the `system` provenance, and the project declaring the same plugin adds its own path
// to the one entry (D-PLUG-4, D-PLUG-5).
func TestClosureOfTakesTheSystemConfigurationAsARoot(t *testing.T) {
	tmp := t.TempDir()
	box := filepath.Join(tmp, "plugin-box")
	writeDoc(t, box, "plugin-box:\n  module: github.com/opencharly/plugin-box\n  provide:\n    subcommand: {box: {}}\n")
	t.Setenv("CHARLY_REPO_OVERRIDE", "github.com/opencharly/plugin-box="+box)
	ref := spec.PluginRef{Repo: "github.com/opencharly/plugin-box", Release: "v2026.1.1"}
	out, err := closureOf(walked("plugin:\n  box: {repo: github.com/opencharly/plugin-box, release: v2026.1.1}\n"), map[string]spec.PluginRef{"box": ref}, gitRepoSource)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(out)
	t.Logf("closure: %s", got)
	if len(out.Plugin) != 1 || len(out.Plugin[0].Via) != 2 || out.Plugin[0].Via[0][0] != "system" || len(out.Plugin[0].Via[1]) != 1 {
		t.Fatalf("closure = %s", got)
	}
}

// closureProject writes a plugin-box working tree served by override, a system configuration that
// declares it, and a project whose charly.yml is body, and returns the project's root.
func closureProject(t *testing.T, body string) string {
	t.Helper()
	tmp := t.TempDir()
	box := filepath.Join(tmp, "plugin-box")
	writeDoc(t, box, "plugin-box:\n  module: github.com/opencharly/plugin-box\n  provide:\n    subcommand: {box: {}}\n")
	t.Setenv("CHARLY_REPO_OVERRIDE", "github.com/opencharly/plugin-box="+box)
	system := filepath.Join(tmp, "etc", spec.UnifiedFileName)
	writeDoc(t, filepath.Dir(system), "plugin:\n  box: {repo: opencharly/plugin-box, release: v2026.351.0103}\n")
	t.Setenv("CHARLY_SYSTEM_CONFIG", system)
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

// TestProjectClosureOfASystemOnlyPlugin: a plugin only the system configuration declares has the
// one `system` path; the project that declares nothing adds none (D-PLUG-5).
func TestProjectClosureOfASystemOnlyPlugin(t *testing.T) {
	out, err := projectClosure(closureProject(t, "# a project with no plugin\n"))
	if err != nil {
		t.Fatal(err)
	}
	if via := viaOf(t, out); strings.Join(via, " ") != "system.box" {
		t.Fatalf("via = %v, want [system.box]", via)
	}
}

// TestProjectClosureOfAPluginTheProjectDeclaresToo: the project declaring the system's plugin at
// the same release keeps both paths on the one entry (D-PLUG-8).
func TestProjectClosureOfAPluginTheProjectDeclaresToo(t *testing.T) {
	out, err := projectClosure(closureProject(t, "plugin:\n  box: {repo: opencharly/plugin-box, release: v2026.351.0103}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if via := viaOf(t, out); strings.Join(via, " ") != "system.box box" {
		t.Fatalf("via = %v, want [system.box box]", via)
	}
}

// TestProjectClosureOfAPluginAnImportDeclares: a plugin an import declares is reached under the
// import's namespace, beside its system path (D-PLUG-4).
func TestProjectClosureOfAPluginAnImportDeclares(t *testing.T) {
	root := closureProject(t, "import:\n  - lib: ./lib/charly.yml\n")
	writeDoc(t, filepath.Join(root, "lib"), "plugin:\n  box: {repo: opencharly/plugin-box, release: v2026.351.0103}\n")
	out, err := projectClosure(root)
	if err != nil {
		t.Fatal(err)
	}
	if via := viaOf(t, out); strings.Join(via, " ") != "system.box lib.box" {
		t.Fatalf("via = %v, want [system.box lib.box]", via)
	}
}

// TestRunOfNeverMatchesADigestedDeclaration: a declaration that carries a digest names the release's
// image, so the plugin is pulled and runs as its own binary though the binary embeds the same module
// at the same release (D-CORE-4); any one digested declaration of it decides.
func TestRunOfNeverMatchesADigestedDeclaration(t *testing.T) {
	embedded := map[string]string{"github.com/opencharly/plugin-loader/candy/plugin-loader": "v0.2026351.1423"}
	if got := runOf(embedded, "github.com/opencharly/plugin-loader", "v2026.351.1423", false); got != "in_process" {
		t.Fatalf("undigested: %s", got)
	}
	if got := runOf(embedded, "github.com/opencharly/plugin-loader", "v2026.351.1423", true); got != "binary" {
		t.Errorf("digested: %s", got)
	}
}

// digestA and digestB are two different digests of one release's image.
var (
	digestA = "sha256:" + strings.Repeat("a", 64)
	digestB = "sha256:" + strings.Repeat("b", 64)
)

// boxOverride serves plugin-box from a working tree (D-REF-9) and returns its repository.
func boxOverride(t *testing.T, extra string) string {
	t.Helper()
	box := filepath.Join(t.TempDir(), "plugin-box")
	writeDoc(t, box, extra+"plugin-box:\n  module: github.com/opencharly/plugin-box\n  provide:\n    subcommand: {box: {}}\n")
	t.Setenv("CHARLY_REPO_OVERRIDE", "github.com/opencharly/plugin-box="+box)
	return "github.com/opencharly/plugin-box"
}

// boxTree writes plugin-box's repository document into a directory and returns the repository and
// the directory, without any override: a release the caller's source answers from that tree.
func boxTree(t *testing.T, extra string) (string, string) {
	t.Helper()
	box := filepath.Join(t.TempDir(), "plugin-box")
	writeDoc(t, box, extra+"plugin-box:\n  module: github.com/opencharly/plugin-box\n  provide:\n    subcommand: {box: {}}\n")
	return "github.com/opencharly/plugin-box", box
}

// treesSource answers each repository's document from its directory and no repository by an override,
// so the digest rules of D-PLUG-8 apply to every release it serves.
func treesSource(trees map[string]string) repoSource {
	return repoSource{Read: func(ref spec.PluginRef) (repoRead, error) {
		dir, ok := trees[string(ref.Repo)]
		if !ok {
			return repoRead{}, fmt.Errorf("no tree for %s", ref.Repo)
		}
		doc, err := repoDocumentAt(dir, string(ref.Repo), string(ref.Release))
		return repoRead{Doc: doc, Dir: dir}, err
	}}
}

func boxDecl(repo, digest string) string {
	d := ""
	if digest != "" {
		d = ", digest: " + digest
	}
	return "plugin:\n  box: {repo: " + repo + ", release: v2026.1.1" + d + "}\n"
}

// TestDeclarationWalkKeepsThePinAnyPathGives: the system names a release without a digest and the
// project names it with one; the walk yields one declaration with both paths and the digest, so the
// report and a command's dispatch read the same pinned selection (D-PLUG-8).
func TestDeclarationWalkKeepsThePinAnyPathGives(t *testing.T) {
	repo, dir := boxTree(t, "")
	src := treesSource(map[string]string{repo: dir})
	system := map[string]spec.PluginRef{"box": {Repo: spec.Repo(repo), Release: "v2026.1.1"}}
	ds, err := declarationWalk(walked(boxDecl(repo, digestA)), system, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].Ref.Digest != spec.Digest(digestA) || ds[0].Word != "box" || len(ds[0].Paths) != 2 {
		t.Fatalf("declarations = %+v", ds)
	}
	out, err := closureOf(walked(boxDecl(repo, digestA)), system, src)
	if err != nil || len(out.Plugin) != 1 || out.Plugin[0].Run != "binary" {
		t.Fatalf("closure = %+v, %v", out.Plugin, err)
	}
}

// TestDeclarationWalkCoalescesTheSameDigest: two paths that pin one release by the same digest are
// one declaration with both paths.
func TestDeclarationWalkCoalescesTheSameDigest(t *testing.T) {
	repo, dir := boxTree(t, "")
	system := map[string]spec.PluginRef{"box": {Repo: spec.Repo(repo), Release: "v2026.1.1", Digest: spec.Digest(digestA)}}
	ds, err := declarationWalk(walked(boxDecl(repo, digestA)), system, treesSource(map[string]string{repo: dir}))
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || len(ds[0].Paths) != 2 || ds[0].Ref.Digest != spec.Digest(digestA) {
		t.Fatalf("declarations = %+v", ds)
	}
}

// TestDeclarationWalkRefusesDifferentDigestsBeforeAnyFetch: two entries the walk starts from that
// pin one release by different digests are a load error naming both paths, raised before any
// repository is read — the repository here is served nowhere, so a read would fail differently
// (D-PLUG-8).
func TestDeclarationWalkRefusesDifferentDigestsBeforeAnyFetch(t *testing.T) {
	t.Setenv("CHARLY_REPO_OVERRIDE", "")
	repo := "github.com/opencharly/plugin-served-nowhere"
	system := map[string]spec.PluginRef{"box": {Repo: spec.Repo(repo), Release: "v2026.1.1", Digest: spec.Digest(digestA)}}
	_, err := declarationWalk(walked(boxDecl(repo, digestB)), system, gitRepoSource)
	if err == nil {
		t.Fatal("different digests for one release must fail")
	}
	for _, want := range []string{digestA, digestB, "at system.box and", "at box", "plugin-served-nowhere@v2026.1.1"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

// TestDeclarationWalkRefusesADigestConflictInAPluginsOwnDocument: a plugin's own `plugin:` that
// names a release the project pins by another digest is the same load error, naming the path that
// reached it through the plugin.
func TestDeclarationWalkRefusesADigestConflictInAPluginsOwnDocument(t *testing.T) {
	tmp := t.TempDir()
	foo := filepath.Join(tmp, "plugin-foo")
	writeDoc(t, foo, "plugin-foo:\n  module: github.com/opencharly/plugin-foo\n")
	box := filepath.Join(tmp, "plugin-box")
	writeDoc(t, box, "plugin:\n  foo: {repo: github.com/opencharly/plugin-foo, release: v2026.1.1, digest: "+digestB+"}\nplugin-box:\n  module: github.com/opencharly/plugin-box\n")
	trees := treesSource(map[string]string{"github.com/opencharly/plugin-box": box, "github.com/opencharly/plugin-foo": foo})
	_, err := declarationWalk(walked("plugin:\n  box: {repo: github.com/opencharly/plugin-box, release: v2026.1.1}\n  foo: {repo: github.com/opencharly/plugin-foo, release: v2026.1.1, digest: "+digestA+"}\n"), nil, trees)
	if err == nil || !strings.Contains(err.Error(), "box.foo") || !strings.Contains(err.Error(), digestA) || !strings.Contains(err.Error(), digestB) {
		t.Fatalf("error = %v", err)
	}
}

// TestDeclarationWalkReadsDocumentsThroughTheReader: the reader the caller passes resolves each
// document from the normalized declaration, with the digest any path pins known before the first
// read, and the walk reads no repository (D-PLUG-8).
func TestDeclarationWalkReadsDocumentsThroughTheReader(t *testing.T) {
	t.Setenv("CHARLY_REPO_OVERRIDE", "")
	repo := "github.com/opencharly/plugin-served-nowhere"
	var asked []spec.PluginRef
	read := repoSource{Read: func(ref spec.PluginRef) (repoRead, error) {
		asked = append(asked, ref)
		return repoRead{Doc: pluginRepoDoc{Nodes: map[string]yaml.Node{}}, Dir: "verified"}, nil
	}}
	system := map[string]spec.PluginRef{"box": {Repo: spec.Repo(repo), Release: "v2026.1.1"}}
	ds, err := declarationWalk(walked(boxDecl(repo, digestA)), system, read)
	if err != nil {
		t.Fatal(err)
	}
	want := spec.PluginRef{Repo: spec.Repo(repo), Release: "v2026.1.1", Digest: spec.Digest(digestA)}
	if len(ds) != 1 || ds[0].dir != "verified" || len(asked) != 1 || asked[0] != want {
		t.Fatalf("declarations = %+v, reader asked %+v, want %+v", ds, asked, want)
	}
}

// scopesOf returns the scope of every occurrence of one declaration, in walk order.
func scopesOf(d declaration) []scope {
	out := make([]scope, 0, len(d.Paths))
	for _, o := range d.Paths {
		out = append(out, o.Origin.Scope)
	}
	return out
}

// TestDeclarationOriginDistinguishesAnImportAliasedSystem: the system configuration and an import
// whose alias is `system` declare one plugin; the two occurrences carry the same displayed path and
// stay distinct by their typed origin, so a consumer never recovers a scope from the label.
func TestDeclarationOriginDistinguishesAnImportAliasedSystem(t *testing.T) {
	repo := boxOverride(t, "")
	system := map[string]spec.PluginRef{"box": {Repo: spec.Repo(repo), Release: "v2026.1.1"}}
	lp := spec.LoadedProject{Namespaces: []*spec.NamespaceMount{{Alias: "system", Project: walked(boxDecl(repo, ""))}}}
	ds, err := declarationWalk(lp, system, gitRepoSource)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || len(ds[0].Paths) != 2 {
		t.Fatalf("declarations = %+v", ds)
	}
	a, b := ds[0].Paths[0], ds[0].Paths[1]
	if strings.Join(namesOf(a.Via), ".") != "system.box" || strings.Join(namesOf(b.Via), ".") != "system.box" {
		t.Fatalf("the displayed paths should collide: %v %v", a.Via, b.Via)
	}
	if got := scopesOf(ds[0]); got[0] != scopeSystem || got[1] != scopeImport {
		t.Fatalf("scopes = %v, want [system import]", got)
	}
	if ns := b.Origin.Namespace; len(ns) != 1 || ns[0] != "system" {
		t.Errorf("the import's namespace = %v", ns)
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
	writeDoc(t, box, "plugin:\n  foo: {repo: github.com/opencharly/plugin-foo, release: v2026.1.1}\nplugin-box:\n  module: github.com/opencharly/plugin-box\n")
	lp := walked("plugin:\n  box: {repo: github.com/opencharly/plugin-box, release: v2026.1.1}\n")
	lp.Namespaces = []*spec.NamespaceMount{{Alias: "box", Project: walked("plugin:\n  foo: {repo: github.com/opencharly/plugin-foo, release: v2026.1.1}\n")}}
	ds, err := declarationWalk(lp, nil, treesSource(map[string]string{"github.com/opencharly/plugin-box": box, "github.com/opencharly/plugin-foo": foo}))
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
	if plug.Origin.Owner != "github.com/opencharly/plugin-box@v2026.1.1" || imp.Origin.Scope != scopeImport || len(imp.Origin.Namespace) != 1 {
		t.Fatalf("origins: plugin=%+v import=%+v", plug.Origin, imp.Origin)
	}
}

// overrideSource is a source whose repositories in over are answered by the working tree /work/tree
// (D-REF-9) and all others by a release; it counts every read.
func overrideSource(over map[string]bool, reads *[]spec.PluginRef) repoSource {
	return repoSource{
		Override: func(repo string) (string, bool, error) { return "/work/tree", over[repo], nil },
		Read: func(ref spec.PluginRef) (repoRead, error) {
			*reads = append(*reads, ref)
			return repoRead{Doc: pluginRepoDoc{Nodes: map[string]yaml.Node{}}, Dir: "/dir/" + string(ref.Release)}, nil
		},
	}
}

// TestClosurePlacementIsTheWalksRecord: whether a repository is answered by an authorized working
// tree (D-REF-9) is decided once, by the source the walk is given, and recorded on the declaration;
// the closure report reads that record and asks nothing else, so an overridden repository gives an
// override entry with no release and a release gives a release.
func TestClosurePlacementIsTheWalksRecord(t *testing.T) {
	t.Setenv("CHARLY_REPO_OVERRIDE", "")
	repo := "github.com/opencharly/plugin-served-nowhere"
	system := map[string]spec.PluginRef{"box": {Repo: spec.Repo(repo), Release: "v2026.1.1"}}
	for _, c := range []struct {
		name         string
		override     bool
		wantRelease  spec.Release
		wantOverride spec.Text
	}{
		{"working tree", true, "", "/dir/v2026.1.1"},
		{"release", false, "v2026.1.1", ""},
	} {
		var reads []spec.PluginRef
		out, err := closureOf(spec.LoadedProject{}, system, overrideSource(map[string]bool{repo: c.override}, &reads))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(out.Plugin) != 1 || out.Plugin[0].Release != c.wantRelease || out.Plugin[0].Override != c.wantOverride {
			t.Fatalf("%s: entry = %+v, want release %q override %q", c.name, out.Plugin, c.wantRelease, c.wantOverride)
		}
	}
}

// TestOverrideCollapsesEveryReleaseOfARepository: under an authorized override every reference to
// the repository resolves to the one working tree, whatever release or digest it names, so the walk
// records one declaration with every path and reads the repository once, and the digest conflict of
// D-PLUG-8 does not apply to it (D-REF-9).
func TestOverrideCollapsesEveryReleaseOfARepository(t *testing.T) {
	repo := "github.com/opencharly/plugin-box"
	lp := walked("plugin:\n  box: {repo: " + repo + ", release: v2026.1.2, digest: " + digestB + "}\n")
	system := map[string]spec.PluginRef{"box": {Repo: spec.Repo(repo), Release: "v2026.1.1", Digest: spec.Digest(digestA)}}
	var reads []spec.PluginRef
	ds, err := declarationWalk(lp, system, overrideSource(map[string]bool{repo: true}, &reads))
	if err != nil {
		t.Fatalf("an overridden repository named at two releases and digests must not conflict: %v", err)
	}
	if len(ds) != 1 || len(ds[0].Paths) != 2 || !ds[0].Override || ds[0].Ref.Release != "" || ds[0].Ref.Digest != "" || len(reads) != 1 {
		t.Fatalf("declarations = %+v, reads = %+v, want one override declaration with both paths and one read", ds, reads)
	}
}

// TestDistinctReleasesOfARepositoryStayDistinctWithoutAnOverride: with no override the two releases
// of one repository are two declarations, read separately, as D-PLUG-8 has it.
func TestDistinctReleasesOfARepositoryStayDistinctWithoutAnOverride(t *testing.T) {
	repo := "github.com/opencharly/plugin-box"
	lp := walked("plugin:\n  box: {repo: " + repo + ", release: v2026.1.2}\n")
	system := map[string]spec.PluginRef{"box": {Repo: spec.Repo(repo), Release: "v2026.1.1"}}
	var reads []spec.PluginRef
	ds, err := declarationWalk(lp, system, overrideSource(nil, &reads))
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 2 || len(reads) != 2 || ds[0].Override || ds[1].Override {
		t.Fatalf("declarations = %+v, reads = %+v, want two release declarations and two reads", ds, reads)
	}
}
