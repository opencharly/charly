package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

func nodeKey(kinds ...spec.Word) spec.StoreKeyWire {
	return spec.StoreKeyWire{Node: &spec.NodeKey{Kind: kinds}}
}

// loadedHere makes the project in the working directory the one of this process, with no local document.
func loadedHere(t *testing.T) {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	loadedWith(t, filepath.Join(dir, "none.yml"))
}

// loadedWith is loadedHere with the local document at local.
func loadedWith(t *testing.T, local string) {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	r, err := openProject(dir, local, schemaBuiltins(), repoSource{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.load(local, nil)
	if err != nil {
		t.Fatal(err)
	}
	theProject.outcome.Store(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(nil) })
}

const copies = "{description: d, file: {/etc/a: {copy: "

// TestACommandReadsTheNodesOfTheLoad (D-PROTO-21): those of the asked kinds, inner ones and those of an import too, each
// with the files of its own repository that it names, whose contents are then in the store.
func TestACommandReadsTheNodesOfTheLoad(t *testing.T) {
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	config := t.TempDir()
	t.Setenv("CHARLY_CONFIG_HOME", config)
	// The local document is loaded, and a node it carries is none of the answer (D-PROTO-21).
	local := filepath.Join(config, "charly.yml")
	if err := os.WriteFile(local, []byte("localonly: {description: d}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	host, ctx := askingIn(t, map[string]string{
		"charly.yml":               "repo: acme/shop\ndefault: {image_registry: ghcr.io/o}\nimport: {lib: {path: lib}}\nweb:\n  description: d\n  require: [lib.base]\n  file: {/etc/a: {copy: etc/a.conf}}\n  inner: " + copies + "in/i.conf}}}\nsrc: {source: {url: 'https://example.com/x'}}\n",
		"etc/a.conf":               "root a",
		"etc/references/deep/b.md": "beside a",
		"in/i.conf":                "inner",
		"lib/charly.yml":           "repo: acme/lib\nbase: " + copies + "etc/a.conf}}}\n",
		"lib/etc/a.conf":           "lib a",
	})
	loadedWith(t, local)
	value, err := host.Get(ctx, nodeKey("candy"))
	if err != nil || value.Node == nil {
		t.Fatalf("%+v, %v", value, err)
	}
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for name, n := range *value.Node {
		for file, digest := range n.File {
			data, err := store.ReadBlob(string(digest))
			if err != nil {
				t.Errorf("%s: %s: %v", name, file, err)
			}
			got = append(got, name+" "+file+": "+string(data))
		}
	}
	slices.Sort(got)
	want := []string{"lib.base etc/a.conf: lib a", "web etc/a.conf: root a", "web etc/references/deep/b.md: beside a", "web.inner in/i.conf: inner"}
	if !slices.Equal(got, want) {
		t.Errorf("the files:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	web := (*value.Node)["web"]
	if _, local := (*value.Node)["localonly"]; local {
		t.Errorf("a node of the local document is in the answer: %+v", *value.Node)
	}
	if len(*value.Node) != 3 || web.Kind != "candy" || web.Image_registry != "ghcr.io/o" || web.Reference["lib.base"] != "lib.base" || (*value.Node)["lib.base"].Identity != "base" || web.Body["description"] != "d" {
		t.Errorf("the nodes: %+v", *value.Node)
	}
	if value, err := host.Get(ctx, nodeKey("harness")); err != nil || value.Node == nil || len(*value.Node) != 0 {
		t.Errorf("a kind without a node: %+v, %v", value, err)
	}
	if _, err := host.Get(calledAs(madeUpCall), nodeKey("candy")); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a call core did not make: %v", err)
	}
}

// TestAnEntryNamesItsRepositoryAndRev (D-PROTO-21): a rev only where the project was reached at one.
func TestAnEntryNamesItsRepositoryAndRev(t *testing.T) {
	rev := strings.Repeat("a", 40)
	const node = "\nn: {description: d}\n"
	trees := map[string]string{
		"github.com/acme/lib": "repo: acme/lib" + node, "example.org/acme/lib": "repo: example.org/acme/lib" + node,
		"github.com/acme/open": "repo: acme/open" + node}
	dir := writeTree(t, map[string]string{
		"charly.yml":         "repo: acme/shop\nimport: {lib: '@github.com/acme/lib:v1', far: '@example.org/acme/lib:v1', open: '@github.com/acme/open:v1', near: {path: at@home}}" + node,
		"at@home/charly.yml": "repo: acme/near" + node})
	r, err := parsedFrom(dir, func(repo, _ string) (string, string, error) {
		at := rev
		if repo == "github.com/acme/open" {
			at = overrideKey
		}
		return writeTree(t, map[string]string{"charly.yml": trees[repo]}), pluginKey(repo, at), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.load(filepath.Join(dir, "none.yml"), nil)
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := p.nodesOf([]spec.Word{"candy"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for name, n := range nodes {
		got[name] = string(n.Repo) + "@" + string(n.Rev)
	}
	want := map[string]string{"n": "acme/shop@", "near.n": "acme/near@", "lib.n": "acme/lib@" + rev, "far.n": "example.org/acme/lib@" + rev, "open.n": "acme/open@"}
	if !maps.Equal(got, want) {
		t.Errorf("%v\nwant %v", got, want)
	}
}

// TestTheNodesAreAllThereOrNone (D-PROTO-21): a word that is no kind, a file that cannot be read and a load with errors
// are each the error `invalid`, which says all that is wrong.
func TestTheNodesAreAllThereOrNone(t *testing.T) {
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	host, ctx := askingIn(t, map[string]string{
		"charly.yml": "repo: acme/shop\ngone: " + copies + "none.conf}}}\ndir: " + copies + "etc}}}\nout: " + copies + "out.conf}}}\nbeside: " + copies + "s/ok.conf}}}\nin: " + copies + "in.conf}}}\n",
		"etc/a.conf": "a", "s/ok.conf": "ok", "s/references/ok.md": "ok",
	})
	if err := errors.Join(os.Symlink("/etc/passwd", "out.conf"), os.Symlink("../../..", "s/references/up"), os.Symlink("etc/a.conf", "in.conf")); err != nil {
		t.Fatal(err)
	}
	refused := func(what string, key spec.StoreKeyWire, says ...string) {
		t.Helper()
		_, err := host.Get(ctx, key)
		var said *callerror.Error
		if !errors.As(callerror.Received(err, nil), &said) || said.Said.Code != "invalid" || len(said.Said.Diagnostic) != len(says) {
			t.Errorf("%s: %v", what, err)
			return
		}
		for i, text := range says {
			if !strings.Contains(said.Said.Diagnostic[i].Message, text) {
				t.Errorf("%s: %q says nothing of %q", what, said.Said.Diagnostic[i].Message, text)
			}
		}
	}
	if _, err := host.Get(ctx, nodeKey("candy")); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "not validated yet") {
		t.Errorf("before the project is validated: %v", err)
	}
	loadedHere(t)
	refused("files", nodeKey("candy"), "s/references/up", "etc", "none.conf", "out.conf")
	refused("no kind", nodeKey("box", "nope"), "box", "nope")
	theProject.outcome.Store(&loadOutcome{err: errors.Join(errors.New("a fault"), errors.New("another"))})
	refused("a load with errors", nodeKey("candy"), "a fault", "another")
	if err := os.WriteFile("charly.yml", []byte("web: {description: d}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loadedHere(t)
	refused("a project without a name", nodeKey("candy"), "its project states no `repo:`")
	theProject.outcome.Store(&loadOutcome{err: noProjectError{"/tmp"}})
	refused("outside a project", nodeKey("candy"), "outside a project")
}

// TestTheNodeStoreIsListedByItsStoreName (D-ROLE-7): a command plugin reads the node store when its candy lists the
// store word under `host:`; a plugin that lists none, or lists a method word instead, is refused.
func TestTheNodeStoreIsListedByItsStoreName(t *testing.T) {
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	for name, c := range map[string]struct {
		rows   []spec.Word
		denied bool
	}{
		"lists node": {[]spec.Word{"node"}, false},
		"lists none": {nil, true},
		"lists get":  {[]spec.Word{"get"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			at(t, writeTree(t, map[string]string{"charly.yml": "repo: acme/shop\nweb: {description: d}\n"}))
			before := builtinPlugins
			builtinPlugins = schemaBuiltins()
			t.Cleanup(func() { builtinPlugins = before })
			asker := servingPlugin{Key: "plugin-asker", Provide: []spec.Key{"subcommand:asker"}, Rows: c.rows}
			knowCaller(t, asker)
			call := fmt.Sprintf("%032x", len(t.Name())+len(name)+len(c.rows))
			recordCoreCall(call, hostCoreCall{Key: "subcommand:asker", Method: opRun, Context: inTheProject(t)})
			t.Cleanup(func() { forgetCoreCall(call) })
			host := sdk.NewInProcExecutor(overSocket(t, coreHostServerFor(asker.Key)), "")
			loadedHere(t)
			value, err := host.Get(calledAs(call), nodeKey("candy"))
			if c.denied {
				if status.Code(err) != codes.PermissionDenied {
					t.Errorf("a plugin that %s: %+v, %v; want denied", name, value, err)
				}
				return
			}
			if err != nil || value.Node == nil || len(*value.Node) != 1 {
				t.Errorf("a plugin that %s: %+v, %v", name, value, err)
			}
		})
	}
}
