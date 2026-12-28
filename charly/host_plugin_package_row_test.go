package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/opencharly/charly/charly/internal/repository"
	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
	"go.yaml.in/yaml/v4"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// needing is the document of the plugin name of an owner, which provides one capability and declares packages.
func needing(owner, name, provide, rest string) string {
	return fmt.Sprintf("plugin-%s:\n  module: github.com/%s/plugin-%s\n  provide: %s\n%s", name, owner, name, provide, rest)
}

// pluginTree is a repository of the document doc, whose module defines the words of the plugin name.
func pluginTree(name, doc, definitions string) fstest.MapFS {
	tree := maps.Clone(schemaPlugin(name, definitions).Tree.(fstest.MapFS))
	tree[spec.UnifiedFileName] = &fstest.MapFile{Data: []byte(doc)}
	return tree
}

// files are those of a tree, by name.
func files(tree fstest.MapFS) map[string]string {
	out := map[string]string{}
	for name, f := range tree {
		out[name] = string(f.Data)
	}
	return out
}

// builtInCandy is the plugin of the kind candy that the binary carries.
func builtInCandy(t *testing.T) builtinPlugin {
	t.Helper()
	i := slices.IndexFunc(builtinPlugins, func(b builtinPlugin) bool { return b.Repo == "github.com/opencharly/plugin-candy" })
	if i < 0 {
		t.Fatal("the binary carries no plugin-candy")
	}
	return builtinPlugins[i]
}

// TestThePackagesOfEveryPluginThatRuns: the answer has each plugin that D-STORE-9 names, by its repository, and none
// that nothing uses (D-PROTO-23).
func TestThePackagesOfEveryPluginThatRuns(t *testing.T) {
	carried := func(name, provide, rest, definitions string) builtinPlugin {
		return builtinPlugin{Repo: "github.com/opencharly/plugin-" + name, Rev: "b0", Tree: pluginTree(name, needing("opencharly", name, provide, rest), definitions)}
	}
	tool := func(packages string) map[string]string {
		return files(pluginTree("tool", needing("acme", "tool", "{verb: {tool: {}}}", packages), "#ToolCheck: {}\n"))
	}
	builtin := []builtinPlugin{
		carried("box", "{subcommand: {box: {}}}", "  package: [skopeo]\n  use: {api: {store: {}, nobody: {}}}\n", "// Box.\n#BoxSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: close({})}\n"),
		carried("store", "{api: {store: {}}}", "  package: [zstd]\n  use: {api: {disk: {}}}\n", "#StoreApi: {read: {input: {}, output: {}}}\n"),
		carried("disk", "{api: {disk: {}}}", "  package: [e2fsprogs]\n", "#DiskApi: {read: {input: {}, output: {}}}\n"),
		carried("cache", "{api: {cache: {}}}", "  package: [redis]\n", "#CacheApi: {read: {input: {}, output: {}}}\n"),
		carried("picture", "{kind: {picture: {}}}", "  package: [libpng]\n", "#Picture: {}\n"),
		carried("film", "{kind: {film: {}}}", "  package: [ffmpeg]\n", "#Film: {}\n"),
		carried("podman", "{driver: {podman: {}}}", "  package: [podman, crun]\n", ""),
		carried("lxc", "{driver: {lxc: {}}}", "  package: [lxc]\n", ""),
		builtInCandy(t),
	}
	src := wordSource(t, map[string]map[string]string{
		"github.com/acme/plugin-tool:v1":  tool("  package: [jq, git]\n"),
		"github.com/acme/plugin-tool:v2":  tool("  package: [jq, curl]\n"),
		"github.com/acme/plugin-plain:v1": files(pluginTree("plain", needing("acme", "plain", "{verb: {plain: {}}}", "  use: {api: {cache: {}}}\n"), "#PlainCheck: {}\n")),
	})
	local := filepath.Join(writeTree(t, map[string]string{"charly.yml": "plugin: {tool: '@github.com/acme/plugin-tool:v2'}\n"}), "charly.yml")
	root := writeTree(t, files(pluginTree("own", "repo: acme/plugin-own\nplugin: {tool: '@github.com/acme/plugin-tool:v1', plain: '@github.com/acme/plugin-plain:v1'}\n"+
		needing("acme", "own", "{verb: {own: {}}}", "  description: Its own.\n  package: [make]\n")+"logo: {picture: {}}\n", "#OwnCheck: {}\n")))

	onHost := spec.PluginPackageSet{
		"opencharly/plugin-box":    {Package: []spec.OsPackage{"skopeo"}},
		"opencharly/plugin-store":  {Package: []spec.OsPackage{"zstd"}},
		"opencharly/plugin-disk":   {Package: []spec.OsPackage{"e2fsprogs"}}, // an api of an api
		"opencharly/plugin-podman": {Package: []spec.OsPackage{"crun", "podman"}},
		"opencharly/plugin-candy":  {Package: []spec.OsPackage{"buildkit", "rootlesskit", "runc"}}, // it serves a command
		"acme/plugin-tool":         {Package: []spec.OsPackage{"curl", "jq"}},
	}
	got, err := pluginPackages("", local, []string{"arch"}, builtin, src, nil)
	if err != nil || !reflect.DeepEqual(got, onHost) {
		t.Errorf("outside a project: %v, %v", got, err)
	}
	onHost["acme/plugin-tool"] = spec.PluginPackage{Package: []spec.OsPackage{"curl", "git", "jq"}} // two revs of it run
	onHost["acme/plugin-plain"] = spec.PluginPackage{Package: []spec.OsPackage{}}
	onHost["acme/plugin-own"] = spec.PluginPackage{Package: []spec.OsPackage{"make"}}
	onHost["opencharly/plugin-cache"] = spec.PluginPackage{Package: []spec.OsPackage{"redis"}}
	onHost["opencharly/plugin-picture"] = spec.PluginPackage{Package: []spec.OsPackage{"libpng"}} // the project writes its word
	got, err = pluginPackages(root, local, []string{"arch"}, builtin, src, nil)
	if err != nil || !reflect.DeepEqual(got, onHost) {
		t.Errorf("in a project: %v, %v", got, err)
	}
}

// TestTheNearestNameOfTheHostGivesThePackages: the first name of the host's family with an override applies, and its
// packages come beside the common ones, each once (D-CANDY-6, D-SRC-2).
func TestTheNearestNameOfTheHostGivesThePackages(t *testing.T) {
	var candy yaml.Node
	if err := yaml.Unmarshal([]byte("package: [redis]\nos_override: {arch: {package: [valkey, redis]}, manjaro: {package: []}, debian: {path_append: [/opt/bin]}}\n"), &candy); err != nil {
		t.Fatal(err)
	}
	p, err := packagesOf(candy)
	if err != nil {
		t.Fatal(err)
	}
	for family, want := range map[string]string{"arch": "[redis valkey]", "cachyos arch": "[redis valkey]", "manjaro arch": "[redis]", "fedora": "[redis]", "ubuntu debian": "[redis]", "debian arch": "[redis]"} {
		if got, err := p.on(strings.Fields(family)); err != nil || fmt.Sprint(got) != want {
			t.Errorf("on %s: %v, %v, want %s", family, got, err, want)
		}
	}
}

// TestAnAnswerOfPackagesIsCompleteOrAnError: what does not load is `invalid`, and a plugin whose candy cannot be had is
// `unavailable` by its name (D-PROTO-23).
func TestAnAnswerOfPackagesIsCompleteOrAnError(t *testing.T) {
	const tool = "github.com/acme/plugin-tool"
	src := wordSource(t, map[string]map[string]string{
		tool + ":v1":                      files(pluginTree("tool", needing("acme", "tool", "{verb: {tool: {}}}", ""), "#ToolCheck: {}\n")),
		"github.com/acme/plugin-pip:v1":   files(pluginTree("pip", needing("acme", "pip", "{verb: {pip: {}}}", "  package: ['pip:black']\n"), "#PipCheck: {}\n")),
		"github.com/acme/plugin-wrong:v1": {"charly.yml": needing("acme", "wrong", "{verb: {wrong: {}}}", "  package: jq\n")},
	})
	src.Prepare = func([]repository.Reference) {}
	for name, c := range map[string]struct{ doc, code, says string }{
		"a plugin that cannot be had":        {"plugin: {gone: '@github.com/acme/plugin-gone:v1'}\n", "unavailable", "plugin gone"},
		"a document that cannot be read":     {"plugin: [\n", "invalid", "charly.yml"},
		"a field no schema has":              {"nonsense: {a: 1}\n", "invalid", "nonsense"},
		"a package of another manager":       {"plugin: {pip: '@github.com/acme/plugin-pip:v1'}\n", "invalid", "pip:black"},
		"packages that are no list of names": {"plugin: {wrong: '@github.com/acme/plugin-wrong:v1'}\n", "unavailable", "plugin-wrong"},
	} {
		file := filepath.Join(writeTree(t, map[string]string{"charly.yml": c.doc}), "charly.yml")
		inProject := writeTree(t, map[string]string{"charly.yml": "repo: github.com/acme/app\n" + c.doc})
		for where, ask := range map[string][2]string{"the local document": {"", file}, "the project": {inProject, filepath.Join(t.TempDir(), "charly.yml")}} {
			got, err := pluginPackages(ask[0], ask[1], nil, []builtinPlugin{builtInCandy(t)}, src, nil)
			var said *callerror.Error
			if !errors.As(err, &said) || got != nil || said.Said.Code != c.code || !strings.Contains(fmt.Sprint(err), c.says) {
				t.Errorf("%s in %s: %v, %v, want %s", name, where, got, err, c.code)
			}
		}
	}
}

// TestCoreAnswersEachStoreOrSaysWhichItDoesNot: a store the contract gains fails here until core answers it, and one
// core learns to answer has to leave the list (D-PROTO-12).
func TestCoreAnswersEachStoreOrSaysWhichItDoesNot(t *testing.T) {
	_, ctx := askingIn(t, map[string]string{"charly.yml": "repo: acme/shop\n"})
	t.Setenv("CHARLY_CONFIG_HOME", t.TempDir())
	knowCaller(t, servingPlugin{Key: "plugin-asker", Provide: []spec.Key{"subcommand:asker"}, Tree: schemaPlugin("asker", "").Tree})
	store, err := statestore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if theProject.registered, err = builtinsAlone(builtinPlugins); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { theProject.registered = nil })
	server := coreHostServerFor("plugin-asker")
	store = withContentStore(store, storekit.OpenStoreDir(t.TempDir()), nil)
	server.Store = func() (*statestore.Store, error) { return store, nil }
	server.OnSecret = func(context.Context, spec.Name, []byte) (spec.Base64, error) { return "", nil }
	host := sdk.NewInProcExecutor(overSocket(t, server), "")
	empty := &struct{}{}
	keys := map[string]spec.StoreKeyWire{
		"artifact":       {Artifact: spec.Digest("sha256:" + strings.Repeat("0", 64))},
		"command":        {Command: empty},
		"config":         {Config: empty},
		"content":        {Content: spec.Digest("sha256:" + strings.Repeat("0", 64))},
		"document":       {Document: empty},
		"grant":          {Grant: &spec.GrantKey{Identity: "web"}},
		"host_path":      {HostPath: "~/shop"},
		"local_document": {LocalDocument: empty},
		"node":           {Node: &spec.NodeKey{Kind: []spec.Word{"box"}}},
		"plugin_package": {PluginPackage: empty},
		"publication":    {Publication: &spec.GrantKey{Identity: "web"}},
		"record":         {Record: "last"},
		"release":        {Release: "acme/shop"},
		"secret":         {Secret: "token"},
		"state":          {State: &spec.StateKey{Identity: "web", Name: "last"}},
	}
	var unanswered []string
	for i := range reflect.TypeFor[spec.StoreKeyWire]().NumField() {
		store, _, _ := strings.Cut(reflect.TypeFor[spec.StoreKeyWire]().Field(i).Tag.Get("json"), ",")
		key, ok := keys[store]
		if !ok {
			t.Errorf("no key to ask the store %s with", store)
			continue
		}
		if _, err := host.Get(ctx, key); err != nil && strings.Contains(err.Error(), "is not served by this host") {
			unanswered = append(unanswered, store)
		}
	}
	for _, call := range []string{otherCall, madeUpCall} {
		if _, err := host.Get(calledAs(call), keys["plugin_package"]); status.Code(err) != codes.InvalidArgument {
			t.Errorf("the packages in the call %s: %v", call, err)
		}
	}
	slices.Sort(unanswered)
	if want := []string{"artifact", "grant", "publication"}; !slices.Equal(unanswered, want) {
		t.Errorf("core does not answer %v, want %v", unanswered, want)
	}
}

// TestTheOwnNameOfTheHostComesFirst: before the names the system derives from (D-CANDY-6).
func TestTheOwnNameOfTheHostComesFirst(t *testing.T) {
	host, err := hostenv.DetectHostDistro()
	if err != nil {
		t.Skip(err)
	}
	if got, err := hostFamily(); err != nil || len(got) != 1+len(host.IDLike) || got[0] != host.ID {
		t.Errorf("%v, %v, want %s first", got, err, host.ID)
	}
}
