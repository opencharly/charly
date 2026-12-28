package main

import (
	"context"
	"github.com/opencharly/charly/charly/internal/stage"
	"maps"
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

// TestTheVolumeOfAMountStandsWithItsDeployment (D-VOL-2, D-NEST-4, D-DEP-9): a deployment that an instance takes from
// an imported project is a node of the instance, and so is the volume of its mount.
func TestTheVolumeOfAMountStandsWithItsDeployment(t *testing.T) {
	p, _ := loadOf(t, "app: {pod: {description: d, from: lib.one}}\n", "base: {source: {url: 'https://example.com/x'}}\nweb: {description: d, from: base}\n"+
		"one: {pod: {description: d, from: web, mount: {top: {path: /t}}, side: {pod: {description: d, from: web, mount: {data: {path: /d}}}}}}\n")
	for of, key := range map[spec.Ref]string{"app": "top", "app.side": "data", "lib.one": "top", "lib.one.side": "data"} {
		volume, err := volumeNode(p, p.named[of], key, "", false)
		if err != nil || volume == nil || volume.Parent != p.named[of] || p.refs[volume] != of+"."+spec.Ref(key) {
			t.Errorf("the volume of the mount %s of %s is %+v (%v)", key, of, volume, err)
		}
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

// TestTheVolumesOfANestedDeployment (D-VOL-8): a deployment written inside another is given the directory where
// that one mounts the same volume, at the mount's own path or the box's declared mount point; a volume that would be
// realized in that one's venue is refused by name, because core derives no such venue yet.
func TestTheVolumesOfANestedDeployment(t *testing.T) {
	load, _ := loadOf(t, "web: {description: d, from: lib.base, mount: {logs: {path: /log}}}\nshared: {volume: {description: d}}\nother: {volume: {description: d}}\n"+
		"outer: {pod: {description: d, from: web, mount: {data: {path: /srv, name: shared}, logs: {name: other}},\n"+
		"  given: {pod: {description: d, from: web, mount: {data: {name: shared}, logs: {name: other}}}},\n"+
		"  own: {pod: {description: d, from: web, mount: {data: {path: /d}}}}}}\n",
		"base: {source: {url: 'https://example.com/x'}}\n")
	of := func(name string) ([]stage.Mounted, error) {
		t.Helper()
		n := load.named[spec.Ref(name)]
		in, err := load.nodeInput(t.Context(), n)
		if err != nil {
			t.Fatal(err)
		}
		return mountedFor(t.Context(), load, n, in.Body)
	}
	if _, err := of("outer.own"); err == nil || !strings.Contains(err.Error(), "the volume outer.own.data is realized where this deployment runs") {
		t.Errorf("a nested deployment's own volume: %v", err)
	}
	got, err := of("outer.given")
	if err != nil {
		t.Fatal(err)
	}
	places := map[spec.Name]spec.Directory{}
	for _, m := range got {
		if m.Place == nil {
			t.Fatalf("%s has no place: %+v", m.Mount, m)
		}
		places[m.Mount] = m.Place.Directory
	}
	if want := map[spec.Name]spec.Directory{"data": "/srv", "logs": "/log"}; !maps.Equal(places, want) {
		t.Errorf("the places the outer deployment mounts them at: %v, want %v", places, want)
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
	p, list, err := withTheVolumePlugin(t, "web: {description: d, from: lib.base, mount: {logs: {path: /log}}}\n"+
		"copy: {pod: {description: d, from: web}}\n"+
		"instance: {pod: {description: d, from: copy, mount: {extra: {path: /x}}}}\n"+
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
	// a declared mount point the map names no entry for starts as the box's content there, through a deployment it
	// is an instance of; a mount with its own path starts empty (D-VOL-7)
	for _, m := range of("instance") {
		from, _ := m.Body["from"].(string)
		switch m.Mount {
		case "logs":
			if from != "web" || m.Reference["web"].Kind != "candy" {
				t.Errorf("the box's content at its mount point: %+v", m)
			}
		case "extra":
			if from != "" || len(m.Reference) != 0 {
				t.Errorf("a mount of its own path is filled: %+v", m)
			}
		}
	}
	got := of("app")
	if len(got) != 2 || got[0].Identity != "seed" || got[0].Inner || got[0].Driver["volume"] != "volume" || got[0].Reference["lib.base"].Kind != "source" || !got[1].Inner {
		t.Errorf("the volume of a from: %+v", got)
	}
	if side := of("app.side"); len(side) != 2 || side[1].Identity != "app.side.own" || !side[1].Inner || side[1].Place != nil {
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
