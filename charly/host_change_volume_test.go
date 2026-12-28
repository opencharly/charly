package main

import (
	"context"
	"github.com/opencharly/charly/charly/internal/stage"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// withTheVolumePlugin is a load of root with the built-in volume plugin in the place of the schema's volume kind,
// beside a stand-in pod driver, so that its kind judges and its driver makes what a test asks. Every other kind is
// the stand-in of the schema.
func withTheVolumePlugin(t *testing.T, root string) (*loadedProject, []builtinPlugin, error) {
	t.Helper()
	var volume builtinPlugin
	for _, b := range builtinPlugins {
		if b.Repo == "github.com/opencharly/plugin-volume" {
			volume = b
		}
	}
	podman := builtinPlugin{Repo: "github.com/opencharly/plugin-podman", Rev: "b0", Tag: "v0", Tree: fstest.MapFS{
		spec.UnifiedFileName: {Data: []byte("podman:\n  module: m\n  provide: {driver: {podman: {}}}\n")},
	}}
	list := []builtinPlugin{podman, volume}
	for _, p := range schemaScope() {
		switch p.Label {
		case "plugin-volume":
		case "plugin-pod": // a pod admits a volume written in it (D-VOL-2); the stand-in of the schema does not
			list = append(list, builtinOf(schemaPlugin("pod", `#PodKind: {create: {schema.#MachineFields...}, top: ["create"], admit: ["pod", "local", "inlet", "volume"], beside: ["pod"]}`+"\n", "kind:pod")))
		default:
			list = append(list, builtinOf(p))
		}
	}
	dir := writeTree(t, map[string]string{"charly.yml": "import: {lib: {path: lib}}\n" + root, "lib/charly.yml": "base: {source: {url: 'https://example.com/x'}}\n"})
	r, err := openProject(dir, filepath.Join(dir, "none.yml"), list, repoSource{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	asked := &askedKinds{validate: map[string]spec.ValidateInput{}, resolve: map[string]spec.NodeInput{}, say: map[string][]spec.Diagnostic{}}
	p, err := r.load(filepath.Join(dir, "none.yml"), func(ctx context.Context, plugin servingPlugin, method, kind string, identity spec.Ref, in, out any) error {
		if kind == "volume" {
			return askKind(ctx, plugin, method, kind, identity, in, out)
		}
		return asked.call(ctx, plugin, method, kind, identity, in, out)
	})
	if err != nil {
		return nil, list, err
	}
	return p, list, nil
}

// TestTheVolumesOfADeploymentAreRealizedAndRemovedWithIt (D-VOL-8, D-VOL-2, D-VOL-5): core makes the volume of each
// mount with the volume driver, a named node and an implicit inner one, gives the deployment's driver the places by
// mount name, and takes only the implicit one away with the deployment.
func TestTheVolumesOfADeploymentAreRealizedAndRemovedWithIt(t *testing.T) {
	data := t.TempDir()
	t.Setenv("CHARLY_DATA_HOME", data)
	t.Setenv("CHARLY_CONFIG_HOME", writeTree(t, map[string]string{spec.UnifiedFileName: ""}))
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	store := hostStateStore
	t.Cleanup(func() { hostStateStore = store })
	hostStateStore = statestore.OpenDefault
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	p, list, err := withTheVolumePlugin(t, "app: {pod: {description: d, from: web, mount: {data: {name: shared}, cache: {path: /cache}, site: {path: /srv, name: app.site}}, site: {volume: {description: d}}}}\n"+
		"web: {description: d, from: lib.base}\nshared: {volume: {description: d}}\n")
	if err != nil {
		t.Fatal(err)
	}
	builtinPlugins = list
	deployment := &changeDriver{}
	running(t, pluginKey("github.com/opencharly/plugin-podman", "b0"), deployment, "driver:podman", opRealize, opTransition)
	theProject.outcome.Store(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(nil) })
	ctx, header := asking(t, servingPlugin{Key: "user@v1", Provide: []spec.Key{"subcommand:x"}, Rows: []spec.Word{opRealize, opTransition}}, "subcommand:x", "")

	change := func(op, payload string) {
		t.Helper()
		if _, err := hostChangeRow(ctx, op, "kind:pod", []byte(payload), header, nil); err != nil {
			t.Fatal(err)
		}
	}
	there := func(name string, want bool) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(data, "volume", name)); (err == nil) != want {
			t.Errorf("the volume %s: %v, want it there %v", name, err, want)
		}
	}
	change(opRealize, `{"identity":"app"}`)
	there("shared", true)
	there("app--cache", true)
	there("app--site", true)
	in := deployment.realized[0]
	if len(in.Volume) != 3 || string(in.Volume["cache"].Directory) != filepath.Join(data, "volume", "app--cache") || string(in.Volume["data"].Directory) != filepath.Join(data, "volume", "shared") {
		t.Errorf("the driver was given the places %+v", in.Volume)
	}
	change(opTransition, `{"identity":"app","to":"running"}`)
	change(opTransition, `{"identity":"app","to":"stopped"}`)
	there("app--cache", true)
	change(opTransition, `{"identity":"app","to":"absent"}`)
	there("shared", true)
	there("app--cache", false)
	there("app--site", false) // a volume written inside the deployment goes with it, though its mount names it
}

// TestTwoImplicitVolumesAtOnePlaceAreRefused (D-VOL-2, D-VAL-18): the implicit volume of a mount is a node, so the
// kind judges it beside the others.
func TestTwoImplicitVolumesAtOnePlaceAreRefused(t *testing.T) {
	t.Setenv("CHARLY_CONFIG_HOME", writeTree(t, map[string]string{spec.UnifiedFileName: ""}))
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	p, list, err := withTheVolumePlugin(t, "a: {pod: {description: d, from: web, mount: {data: {path: /d, host: '~/shop'}}}}\n"+
		"b: {pod: {description: d, from: web, mount: {data: {path: /d, host: '~/shop'}}}}\nweb: {description: d, from: lib.base}\n")
	if err != nil {
		t.Fatal(err)
	}
	builtinPlugins = list
	err = p.validate(t.Context(), nil)
	if err == nil || !strings.Contains(err.Error(), "a.data") || !strings.Contains(err.Error(), "b.data") {
		t.Errorf("two mounts at one place: %v", err)
	}
}

// TestAMountNamedLikeAWrittenInnerNodeIsRefused (D-NEST-4): the implicit volume of a mount takes the mount's name
// under the deployment, so no written node there can have it.
func TestAMountNamedLikeAWrittenInnerNodeIsRefused(t *testing.T) {
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	_, _, err := withTheVolumePlugin(t, "web: {description: d, from: lib.base}\n"+
		"a: {pod: {description: d, from: web, mount: {side: {path: /d}}, side: {pod: {description: d, from: web}}}}\n")
	if err == nil || !strings.Contains(err.Error(), "have one name") {
		t.Errorf("a mount named like an inner node: %v", err)
	}
}

// TestTheVolumesOfANestedDeploymentAreRefused (D-VOL-8): a deployment written inside another realizes its volumes
// in that one's venue, which core does not derive yet, so it is refused before anything is realized.
func TestTheVolumesOfANestedDeploymentAreRefused(t *testing.T) {
	load, _ := loadOf(t, "web: {description: d, from: lib.base}\n"+
		"outer: {pod: {description: d, from: web, inner: {pod: {description: d, from: web, mount: {data: {path: /d}}}}}}\n",
		"base: {source: {url: 'https://example.com/x'}}\n")
	n := load.named["outer.inner"]
	in, err := load.nodeInput(t.Context(), n)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mountedFor(t.Context(), load, n, in.Body); err == nil || !strings.Contains(err.Error(), "no volume of a nested one") {
		t.Errorf("a nested deployment's volumes: %v", err)
	}
}

// TestTheVolumesOfAMountCarryWhatTheyReference (D-DEF-3, D-DRV-1, D-VOL-7): a volume with a `from:` reaches its
// driver with what that names and with the driver the host selects for volumes, a beside deployment is its own root
// and has its volumes, and a mount named for a volume that no node is yet is refused (D-VOL-2).
func TestTheVolumesOfAMountCarryWhatTheyReference(t *testing.T) {
	t.Setenv("CHARLY_CONFIG_HOME", writeTree(t, map[string]string{spec.UnifiedFileName: ""}))
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	p, list, err := withTheVolumePlugin(t, "web: {description: d, from: lib.base}\n"+
		"seed: {volume: {description: d, from: lib.base}}\n"+
		"app: {pod: {description: d, from: web, mount: {data: {name: seed}}}, side: {pod: {description: d, from: web, mount: {own: {path: /o}}}}}\n")
	if err != nil {
		t.Fatal(err)
	}
	builtinPlugins = list
	of := func(name string) []stage.Mounted {
		t.Helper()
		n := p.named[spec.Ref(name)]
		in, err := p.nodeInput(t.Context(), n)
		if err != nil {
			t.Fatal(err)
		}
		got, err := mountedFor(t.Context(), p, n, in.Body)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := of("app")
	if len(got) != 1 || got[0].Identity != "seed" || got[0].Inner || got[0].Driver["volume"] != "volume" || got[0].Reference["lib.base"].Kind != "source" {
		t.Errorf("the volume of a from: %+v", got)
	}
	if side := of("app.side"); len(side) != 1 || side[0].Identity != "app.side.own" || !side[0].Inner {
		t.Errorf("the volume of a beside deployment: %+v", side)
	}
	n := p.named["app"]
	in, err := p.nodeInput(t.Context(), n)
	if err != nil {
		t.Fatal(err)
	}
	in.Body["mount"] = map[string]any{"data": map[string]any{"name": "later"}}
	if _, err := mountedFor(t.Context(), p, n, in.Body); err == nil || !strings.Contains(err.Error(), `the volume "later", which no node is yet`) {
		t.Errorf("a name that is no node yet: %v", err)
	}
}
