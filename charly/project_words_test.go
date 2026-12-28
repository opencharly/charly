package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/opencharly/spec/spec"
)

// wordSource answers plugin repositories from trees on disk, by `repo:tag`; the rev is the tag.
func wordSource(t *testing.T, repos map[string]map[string]string) repoSource {
	t.Helper()
	dirs := map[string]string{}
	for at, files := range repos {
		dirs[at] = writeTree(t, files)
	}
	return repoSource{Read: func(repo, at string) (repoRead, error) {
		dir, ok := dirs[repo+":"+at]
		if !ok {
			return repoRead{}, os.ErrNotExist
		}
		doc, err := readRepoDocument(os.DirFS(dir), repo+":"+at)
		return repoRead{Rev: spec.Rev(at), Doc: doc, Dir: dir, Tree: os.DirFS(dir)}, err
	}}
}

func builtinCommand(word string) builtinPlugin {
	repo := "github.com/opencharly/plugin-" + word
	return builtinPlugin{Repo: repo, Rev: "b0", Tag: "v0", Tree: fstest.MapFS{"charly.yml": {Data: []byte(word + ":\n  module: " + repo + "\n  provide: {subcommand: {" + word + ": {}}}\n")}}}
}

const plugin1 = "%:\n  module: example.com/%\n  provide: {subcommand: {%: {}}}\n"

func commandDoc(word string) string { return strings.ReplaceAll(plugin1, "%", word) }

// TestAWordResolvesBeforeAnyDocumentIsJudged: a command resolves to the project's own candy, then to its
// declaration, then to the built-in copy (D-PLUG-8), and a document no schema accepts is in no way of it.
func TestAWordResolvesBeforeAnyDocumentIsJudged(t *testing.T) {
	src := wordSource(t, map[string]map[string]string{
		"github.com/opencharly/plugin-box:v1":  {"charly.yml": "discover: [candy]\n", "candy/plugin-box/charly.yml": commandDoc("box")},
		"github.com/acme/plugin-tool:v1":       {"charly.yml": "tool:\n  module: example.com/tool\n  provide: {subcommand: {tool: {}, extra: {}}}\n"},
		"github.com/opencharly/plugin-port:v1": {"charly.yml": commandDoc("port")},
		"github.com/opencharly/plugin-port:v2": {"charly.yml": commandDoc("port")},
		"github.com/acme/plugin-a:v1":          {"charly.yml": "plugin: {port: '@github.com/opencharly/plugin-port:v1'}\n" + commandDoc("a")},
		"github.com/acme/plugin-b:v1":          {"charly.yml": "plugin: {port: '@github.com/opencharly/plugin-port:v2'}\n" + commandDoc("b")},
	})
	builtin := []builtinPlugin{builtinCommand("box"), builtinCommand("command"), builtinCommand("own")}
	dir := writeTree(t, map[string]string{"charly.yml": `repo: github.com/opencharly/plugin-own
discover: [candy]
plugin:
  box: '@github.com/opencharly/plugin-box:v1'
  tool: '@github.com/acme/plugin-tool:v1'
  a: '@github.com/acme/plugin-a:v1'
  b: '@github.com/acme/plugin-b:v1'
broken: {no_such_kind: {}}
`, "candy/plugin-own/charly.yml": commandDoc("own")})
	r, err := openProject(dir, filepath.Join(t.TempDir(), "charly.yml"), builtin, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	commands := r.commands()
	for word, want := range map[string]struct{ key, dir, err string }{
		"box":        {key: "github.com/opencharly/plugin-box@v1", dir: "candy/plugin-box"},
		"command":    {key: "github.com/opencharly/plugin-command@b0"},
		"own":        {key: filepath.Join(dir, "candy/plugin-own") + "#own", dir: "candy/plugin-own"},
		"tool.tool":  {key: "github.com/acme/plugin-tool@v1", dir: "."},
		"tool.extra": {key: "github.com/acme/plugin-tool@v1", dir: "."},
		"port":       {err: "plugin-port@v1 and github.com/opencharly/plugin-port@v2"},
	} {
		got, ok := commands[word]
		switch {
		case !ok:
			t.Errorf("%s is no command", word)
		case want.err != "":
			if got.Err == nil || !strings.Contains(got.Err.Error(), want.err) {
				t.Errorf("%s: %v", word, got.Err)
			}
		case got.Err != nil || got.Plugin.Key != want.key:
			t.Errorf("%s: %s, %v", word, got.Plugin.Key, got.Err)
		case (want.dir == "") != (got.Plugin.Dir == ""):
			t.Errorf("%s: Dir = %q", word, got.Plugin.Dir)
		case want.dir != "":
			if _, err := os.Stat(filepath.Join(got.Plugin.Dir, "charly.yml")); err != nil || !strings.HasSuffix(filepath.Join(got.Plugin.Dir, "."), strings.TrimPrefix(filepath.Join("/", want.dir), "/")) {
				t.Errorf("%s: Dir = %q, %v", word, got.Plugin.Dir, err)
			}
		}
	}
	if len(commands) != 8 {
		t.Errorf("%d commands: %v", len(commands), commands)
	}
	if _, err := r.serving("verb:absent"); err == nil {
		t.Error("a word nothing serves resolved")
	}
}

// TestAWordIsServedByThePluginOfTheProjectThatWritesIt: an import that declares another release of a plugin than its
// importer has its own words served by that release (D-REF-6).
func TestAWordIsServedByThePluginOfTheProjectThatWritesIt(t *testing.T) {
	src := wordSource(t, map[string]map[string]string{
		"github.com/opencharly/plugin-port:v1": {"charly.yml": commandDoc("port")},
		"github.com/opencharly/plugin-port:v2": {"charly.yml": commandDoc("port")},
	})
	dir := writeTree(t, map[string]string{
		"charly.yml":     "repo: acme/shop\nimport: {lib: {path: lib}}\nplugin: {port: '@github.com/opencharly/plugin-port:v1'}\n",
		"lib/charly.yml": "repo: acme/lib\nplugin: {port: '@github.com/opencharly/plugin-port:v2'}\n",
	})
	r, err := openProject(dir, filepath.Join(t.TempDir(), "charly.yml"), nil, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for at, want := range []string{"github.com/opencharly/plugin-port@v1", "github.com/opencharly/plugin-port@v2"} {
		if got, err := r.servingIn(r.Scopes[at].Project, "subcommand:port"); err != nil || got.Key != want {
			t.Errorf("project %d: %s, %v, want %s", at, got.Key, err, want)
		}
	}
	if _, err := r.servingIn(r.Scopes[1].Project, "verb:absent"); err == nil {
		t.Error("a word nothing serves resolved")
	}
}

// TestAHostWithoutAProjectUsesItsLocalDocument (D-PLUG-5): its `plugin:` chooses, its imports are left
// out, and without the document every built-in command is there.
func TestAHostWithoutAProjectUsesItsLocalDocument(t *testing.T) {
	src := wordSource(t, map[string]map[string]string{"github.com/opencharly/plugin-box:v1": {"charly.yml": commandDoc("box")}})
	builtin := []builtinPlugin{builtinCommand("box")}
	local := filepath.Join(writeTree(t, map[string]string{"charly.yml": "plugin: {box: '@github.com/opencharly/plugin-box:v1'}\nimport: {gone: '@github.com/o/gone:v1'}\n"}), "charly.yml")
	for name, c := range map[string]struct{ local, key string }{
		"the local document": {local, "github.com/opencharly/plugin-box@v1"},
		"none":               {filepath.Join(t.TempDir(), "charly.yml"), "github.com/opencharly/plugin-box@b0"},
	} {
		r, err := openProject("", c.local, builtin, src, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := r.commands()["box"]; got.Err != nil || got.Plugin.Key != c.key {
			t.Errorf("%s: %s, %v", name, got.Plugin.Key, got.Err)
		}
	}
	broken := writeTree(t, map[string]string{"charly.yml": "import: {gone: {path: gone}}\n"})
	if _, err := openProject(broken, local, builtin, src, nil); err == nil {
		t.Error("a project whose import is missing was taken for no project")
	}
}

// TestAFaultOfTheLocalDocumentNamesItsFile.
func TestAFaultOfTheLocalDocumentNamesItsFile(t *testing.T) {
	file := filepath.Join(writeTree(t, map[string]string{"charly.yml": "plugin: [\n"}), "charly.yml")
	if _, err := localProject(file); err == nil || !strings.Contains(err.Error(), file) {
		t.Errorf("%v", err)
	}
}

// A `plugin:` entry is named for its repository (D-PLUG-4), and a project's own plugin for the project's.
func TestAPluginIsNamedForItsRepository(t *testing.T) {
	src := wordSource(t, map[string]map[string]string{"github.com/acme/plugin-tool:v1": {"charly.yml": commandDoc("tool")}})
	for doc, want := range map[string]string{
		"repo: github.com/acme/app\nplugin: {other: '@github.com/acme/plugin-tool:v1'}\n": "is written `tool:`",
		commandDoc("own"): "states no `repo:`",
	} {
		dir := writeTree(t, map[string]string{"charly.yml": doc})
		if _, err := openProject(dir, filepath.Join(dir, "none.yml"), nil, src, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", doc, err)
		}
	}
}
