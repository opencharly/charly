package main

import (
	"context"
	"errors"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/opencharly/charly/charly/internal/stage"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
	"google.golang.org/grpc"
)

// systems are the nodes that a source needs for a box on it.
const systems = "deb: {os: {description: d, family: debian, package_manager: apt, base_user: ada, init: {container: sup, system: sup}}}\n" +
	"sup: {init: {description: d, format: supervisord, unit_dir: /etc/supervisor/conf.d}}\n"

// withTheVolumePlugin is a load of root with the built-in plugins of volumes, sources and systems in their place,
// beside a stand-in pod driver, so that its kind judges and its driver makes what a test asks. Every other kind is
// the stand-in of the schema. The project that root imports as `lib` has a source, and the nodes of lib.
func withTheVolumePlugin(t *testing.T, root string, lib ...string) (*loadedProject, []builtinPlugin, error) {
	t.Helper()
	return withTheVolumePluginAnd(t, nil, root, lib...)
}

// withTheVolumePluginAnd is withTheVolumePlugin with more built-in plugins.
func withTheVolumePluginAnd(t *testing.T, extra []builtinPlugin, root string, lib ...string) (*loadedProject, []builtinPlugin, error) {
	t.Helper()
	var real []builtinPlugin
	for _, b := range builtinPlugins {
		if slices.Contains([]string{"plugin-volume", "plugin-source", "plugin-os", "plugin-init"}, path.Base(b.Repo)) {
			real = append(real, b)
		}
	}
	podman := builtinPlugin{Repo: "github.com/opencharly/plugin-podman", Rev: "b0", Tag: "v0", Tree: fstest.MapFS{
		spec.UnifiedFileName: {Data: []byte("podman:\n  module: m\n  provide: {driver: {podman: {}}}\n")},
	}}
	list := append(append([]builtinPlugin{podman}, extra...), real...)
	for _, p := range schemaScope() {
		switch p.Label {
		case "plugin-volume", "plugin-source":
		case "plugin-pod": // a pod admits a volume written in it (D-VOL-2); the stand-in of the schema does not
			list = append(list, builtinOf(schemaPlugin("pod", `#PodKind: {create: {schema.#MachineFields...}, top: ["create"], admit: ["pod", "local", "inlet", "volume"], beside: ["pod"]}`+"\n", "kind:pod")))
		default:
			list = append(list, builtinOf(p))
		}
	}
	dir := writeTree(t, map[string]string{"charly.yml": "import: {lib: {path: lib}}\n" + root, "lib/charly.yml": "repo: acme/lib\nbase: {source: {oci: 'docker.io/library/debian:slim', os: deb}}\n" + systems + strings.Join(lib, "")})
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
	if p.named["web"] != nil { // the box whose image a deployment runs and its volumes start as
		bakes(t, p)
	}
	return p, list, nil
}

// mountsOf are the volumes of the deployment n where it runs.
func mountsOf(t *testing.T, call hostCoreCall, load *loadedProject, n *linkedNode, d stage.Deployment) ([]stage.Mounted, error) {
	t.Helper()
	runs, err := load.runsIn(n)
	if err != nil {
		return nil, err
	}
	return call.mountedFor(t.Context(), load, n, runs, d)
}

// TestTheVolumesOfADeploymentAreRealizedAndRemovedWithIt (D-VOL-8, D-VOL-2, D-VOL-5): core makes the volume of each
// mount with the volume driver, a named node and an implicit inner one, gives the deployment's driver the places by
// mount name, and takes only the implicit one away with the deployment.
func TestTheVolumesOfADeploymentAreRealizedAndRemovedWithIt(t *testing.T) {
	data := t.TempDir()
	t.Setenv("CHARLY_DATA_HOME", data)
	t.Setenv("CHARLY_CONFIG_HOME", writeTree(t, map[string]string{spec.UnifiedFileName: ""}))
	aStateRoot(t)
	imagesIn(t)
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	p, list, err := withTheVolumePlugin(t, "app: {pod: {description: d, from: lib.base, mount: {data: {name: shared}, cache: {path: /cache}, site: {path: /srv, name: app.site}}, site: {volume: {description: d}}}}\n"+
		"web: {description: d, from: lib.base}\nshared: {volume: {description: d}}\n")
	if err != nil {
		t.Fatal(err)
	}
	builtinPlugins = list
	deployment := &changeDriver{}
	running(t, pluginKey("github.com/opencharly/plugin-podman", "b0"), deployment, "driver:podman", opRealize, opTransition)
	theProject.outcome.Store(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(nil) })
	ctx, header := asking(t, servingPlugin{Key: "user@v1", Provide: []spec.Key{"subcommand:x"}}, "subcommand:x", "")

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
	for _, volume := range []spec.Ref{"shared", "app.cache"} {
		var place map[string]spec.GrantKey
		if _, err := recorded(volume, stage.Placed, &place); err != nil || place["at"].Identity != volume {
			t.Errorf("%s is on the host: %+v, %v", volume, place, err)
		}
	}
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
		_, volume, err := hostCoreCall{Context: t.Context()}.volumeNode(p, p.named[of], key, "", false)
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
// that one mounts the same volume, at the mount's own path or the box's declared mount point. Its own volume, and one that
// is written in another deployment beside it there, is realized where it runs; any other is refused. Where they run is what
// their state says (D-DRV-1).
func TestTheVolumesOfANestedDeployment(t *testing.T) {
	aStateRoot(t)
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	load, list, err := withTheVolumePlugin(t, "web: {description: d, from: lib.base, mount: {logs: {path: /log}}}\nshared: {volume: {description: d}}\nother: {volume: {description: d}}\n"+
		"outer: {pod: {description: d, from: web, mount: {data: {path: /srv, name: shared}, logs: {name: other}},\n"+
		"  given: {pod: {description: d, from: web, mount: {data: {name: shared}, logs: {name: other}}}},\n"+
		"  own: {pod: {description: d, from: web, mount: {data: {path: /d, name: outer.own.made}, logs: {name: other}, more: {path: /m}}, made: {volume: {description: d}}}},\n"+
		"  next: {pod: {description: d, from: web, mount: {data: {path: /d, name: outer.own.made}, logs: {name: other}}}},\n"+
		"  far: {pod: {description: d, from: web, mount: {data: {path: /d, name: spare}, logs: {name: other}}}}}}\n"+
		"spare: {volume: {description: d}}\n"+
		"top: {pod: {description: d, from: web, mount: {data: {path: /d, name: outer.own.made}}}}\n")
	if err != nil {
		t.Fatal(err)
	}
	builtinPlugins = list
	of := func(name string) ([]stage.Mounted, error) {
		t.Helper()
		n := load.named[spec.Ref(name)]
		in, err := load.nodeInput(t.Context(), n)
		if err != nil {
			t.Fatal(err)
		}
		return mountsOf(t, hostCoreCall{Context: inTheProject(t)}, load, n, stage.Deployment{Body: in.Body, Reference: in.Reference})
	}
	for name, inner := range map[string]bool{"outer.own": true, "outer.next": false} {
		if got, err := of(name); err != nil || got[0].Identity != "outer.own.made" || got[0].Place != nil || got[0].Inner != inner {
			t.Errorf("%s mounts a volume that is realized where it runs: %+v, %v", name, got, err)
		}
	}
	if got, err := of("outer.own"); err != nil || len(got) != 3 || got[2].Identity != "outer.own.more" || got[2].Place != nil {
		t.Errorf("the implicit volume of a nested deployment: %+v, %v", got, err)
	}
	for name, says := range map[string]string{
		"outer.far": "outer.far runs in outer and cannot mount the volume spare, which is realized on the host",
		"top":       "top runs on the host and cannot mount the volume outer.own.made, which is realized in outer",
	} {
		if _, err := of(name); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v, want it to say %q", name, err, says)
		}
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
	of = func(name string) ([]stage.Mounted, error) { // as its next realization does
		t.Helper()
		n := load.named[spec.Ref(name)]
		in, err := load.nodeInput(t.Context(), n)
		if err != nil {
			t.Fatal(err)
		}
		_, got, err := newStageHost(inTheProject(t), hostCoreCall{Context: inTheProject(t)}, load, n).Place(t.Context(), stage.Deployment{Identity: spec.Ref(name), Body: in.Body, Reference: in.Reference})
		return got, err
	}
	realizedAt(t, "outer.next", map[string]spec.GrantKey{"at": {Identity: "outer.next"}}) // it was realized on the host
	const says = "outer.next runs on the host and cannot mount the volume outer.own.made, which is realized in outer"
	if _, err := of("outer.next"); err == nil || !strings.Contains(err.Error(), says) {
		t.Errorf("one that runs on the host: %v, want %q", err, says)
	}
	realizedAt(t, "outer.own", map[string]spec.GrantKey{"at": {Identity: "outer.own"}})
	if got, err := of("outer.next"); err != nil || got[0].Place != nil || got[1].Place != nil {
		t.Errorf("its volumes are on the host too: %+v, %v", got, err)
	}
	for _, unread := range []spec.Ref{"outer.own", "outer.next"} { // that of the volume first
		realizedAt(t, unread, map[string]any{"at": 1})
		if _, err := of("outer.next"); err == nil || !strings.Contains(err.Error(), string(unread)+": record "+string(stage.Placed)+": ") {
			t.Errorf("the place of %s cannot be read: %v", unread, err)
		}
	}
}

// TestAVolumeStaysWhereItWasRealized (D-VOL-8), also when a document moves the deployment in the tree that it is written
// in, and when the one that had it made is gone. When it is absent it has no place of its own any more.
func TestAVolumeStaysWhereItWasRealized(t *testing.T) {
	const mounts = "{pod: {description: d, from: web, mount: {data: {path: /d, name: a.own.made}}}}"
	const own = "own: {pod: {description: d, from: web, made: {volume: {description: d}}}}"
	tree := func(within, beside string) string {
		return "a: {pod: {description: d, from: web, in: " + mounts + within + "}" + beside + "}\nuser: " + mounts + "\nuser2: " + mounts + "\nweb: {description: d, from: lib.base}\n"
	}
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	for name, c := range map[string]struct{ was, is, mounts, not, says string }{
		"on the host": {tree("", ", "+own), tree(", "+own, ""), "user2", "a.in", "a.in runs in a and cannot mount the volume a.own.made, which is realized on the host"},
		"in another":  {tree(", "+own, ""), tree("", ", "+own), "a.in", "user2", "user2 runs on the host and cannot mount the volume a.own.made, which is realized in a"},
	} {
		t.Run(name, func(t *testing.T) {
			aStateRoot(t)
			load := func(tree string) *loadedProject {
				p, list, err := withTheVolumePlugin(t, tree)
				if err != nil {
					t.Fatal(err)
				}
				builtinPlugins = list
				return p
			}
			call := hostCoreCall{Context: inTheProject(t)}
			of := func(p *loadedProject, identity spec.Ref) ([]stage.Mounted, error) {
				return mountsOf(t, call, p, p.named[identity], stage.Deployment{Body: spec.Opaque{"mount": map[string]any{"data": map[string]any{"path": "/d", "name": "a.own.made"}}}})
			}
			was, is := load(c.was), load(c.is)
			made, err := of(was, spec.Ref(c.mounts))
			if err != nil || len(made) != 1 {
				t.Fatalf("%+v, %v", made, err)
			}
			if got, err := of(is, spec.Ref(c.not)); err != nil {
				t.Errorf("nothing is realized, so the document says where it is: %+v, %v", got, err)
			}
			realizedAt(t, "a.own.made", map[string]spec.GrantKey{"at": made[0].At})
			if got, err := of(is, spec.Ref(c.mounts)); err != nil || got[0].Place != nil {
				t.Errorf("where it was realized: %+v, %v", got, err)
			}
			if _, err := of(is, spec.Ref(c.not)); err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("elsewhere: %v, want %q", err, c.says)
			}
			if err := (&stageHost{}).Record("a.own.made", stage.DriverRecord, spec.SelectedDriver{}); err != nil {
				t.Fatal(err)
			}
			if got, err := of(is, spec.Ref(c.not)); err != nil {
				t.Errorf("it is absent: %+v, %v", got, err)
			}
			for _, name := range []spec.Name{stage.Placed, "volumes"} {
				if err := (&stageHost{}).Record("a.own.made", name, map[string]any{"at": 1, "item": 1}); err != nil {
					t.Fatal(err)
				}
				if _, err := of(is, spec.Ref(c.mounts)); err == nil || !strings.Contains(err.Error(), "a.own.made: record "+string(name)+": ") {
					t.Errorf("its record %s cannot be read: %v", name, err)
				}
			}
		})
	}
}

// bakes makes a baker the running plugin of the boxes of a project.
func bakes(t *testing.T, p *loadedProject) {
	t.Helper()
	kind := p.named["web"].Plugin
	knowCaller(t, kind)
	running(t, kind.Key, &baker{t: t, key: kind.Key}, "kind:candy", opBuild)
}

// TestTheVolumesOfAMountCarryWhatTheyReference (D-DEF-3, D-DRV-1, D-VOL-7): a volume with a `from:` reaches its
// driver with what that names and with the driver the host selects for volumes, and a beside deployment is its own root
// and has its volumes.
func TestTheVolumesOfAMountCarryWhatTheyReference(t *testing.T) {
	t.Setenv("CHARLY_CONFIG_HOME", writeTree(t, map[string]string{spec.UnifiedFileName: ""}))
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	imagesIn(t)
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
		got, err := mountsOf(t, hostCoreCall{Context: inTheProject(t)}, p, n, stage.Deployment{Body: in.Body, Reference: in.Reference})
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
	if len(got) != 2 || got[0].Identity != "seed" || got[0].Inner || got[0].Reference["lib.base"].Kind != "source" || !got[1].Inner {
		t.Errorf("the volume of a from: %+v", got)
	}
	if side := of("app.side"); len(side) != 2 || side[1].Identity != "app.side.own" || !side[1].Inner || side[1].Place != nil {
		t.Errorf("the volume of a beside deployment: %+v", side)
	}
}

// TestAMountFindsTheVolumeOfTheLocalDocument (D-VOL-2, D-ROLE-9, D-DOC-4): a name that is no node of the project is the
// top-level volume of the local document, also for a deployment written inside one that mounts it. Until `deploy add`
// writes it, the deployment is not realized; one that runs is still taken away when the volume is no node any more.
func TestAMountFindsTheVolumeOfTheLocalDocument(t *testing.T) {
	data, config := t.TempDir(), writeTree(t, map[string]string{spec.UnifiedFileName: ""})
	t.Setenv("CHARLY_DATA_HOME", data)
	t.Setenv("CHARLY_CONFIG_HOME", config)
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	imagesIn(t)
	store := hostStateStore
	t.Cleanup(func() { hostStateStore = store })
	hostStateStore = statestore.OpenDefault
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	p, list, err := withTheVolumePlugin(t, "app: {pod: {description: d, from: web, mount: {data: {name: later, path: /d}},\n"+
		"  in: {pod: {description: d, from: web, mount: {own: {name: later, path: /o}}}}}}\nweb: {description: d, from: lib.base}\n")
	if err != nil {
		t.Fatal(err)
	}
	builtinPlugins = list
	deployment := &changeDriver{}
	running(t, pluginKey("github.com/opencharly/plugin-podman", "b0"), deployment, "driver:podman", opRealize, opTransition)
	running(t, hostPlugin(t, "kind:source").Key, pickyKind{}, "kind:source", "validate")
	theProject.outcome.Store(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(nil) })
	ctx, header := asking(t, servingPlugin{Key: "user@v1", Provide: []spec.Key{"subcommand:x"}}, "subcommand:x", "")
	for _, c := range []struct{ local, op, payload, refused string }{
		{"", opRealize, `{"identity":"app"}`, `names the volume "later", which no node is yet`},
		{"later: {source: {description: d, oci: 'docker.io/library/debian:slim'}}\n", opRealize, `{"identity":"app"}`, `names the volume "later", which is of the kind source`},
		{"later: {volume: {description: d}}\n", opRealize, `{"identity":"app"}`, ""},
		{"later: {volume: {description: d}}\n", opTransition, `{"identity":"app","to":"stopped"}`, ""},
		{"later: {source: {description: d, oci: 'docker.io/library/debian:slim'}}\n", opTransition, `{"identity":"app","to":"stopped"}`, ""},
		{"", opTransition, `{"identity":"app","to":"absent"}`, ""},
	} {
		if err := os.WriteFile(filepath.Join(config, spec.UnifiedFileName), []byte(c.local), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := hostChangeRow(ctx, c.op, "kind:pod", []byte(c.payload), header, nil)
		if c.refused == "" && err != nil || c.refused != "" && (err == nil || !strings.Contains(err.Error(), c.refused)) {
			t.Errorf("%s with %q: %v, want %q", c.op, c.local, err, c.refused)
		}
	}
	if len(deployment.realized) != 1 || len(deployment.moved) != 3 {
		t.Fatalf("realized %d times, moved %d times", len(deployment.realized), len(deployment.moved))
	}
	for i, want := range []spec.Word{"volume", "", ""} { // every method is given the volume while there is one
		if got := deployment.moved[i].Reference["later"].Kind; got != want {
			t.Errorf("transition %d was given the reference later of the kind %q, want %q", i, got, want)
		}
	}
	at := filepath.Join(data, "volume", "later")
	in := deployment.realized[0]
	if string(in.Volume["data"].Directory) != at || in.Reference["later"].Kind != "volume" {
		t.Errorf("the driver was given %+v and %+v, want %s", in.Volume, in.Reference, at)
	}
	if _, err := os.Stat(at); err != nil {
		t.Errorf("the volume of the local document goes with a deployment that mounts it: %v", err)
	}
	if err := os.WriteFile(filepath.Join(config, spec.UnifiedFileName), []byte("later: {volume: {description: d}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	call, n := hostCoreCall{Context: inTheProject(t)}, p.named["app.in"]
	call.found = &foundNode{ref: "app", load: p, n: p.named["app"]}
	if _, asked, err := call.driven(ctx, p, call.found.n); err != nil || asked.Reference["later"].Kind != "volume" {
		t.Errorf("exec asks the driver about %+v (%v)", asked.Reference, err)
	}
	reader := &readDriver{answer: `{"state":"running"}`}
	running(t, pluginKey("github.com/opencharly/plugin-podman", "b0"), reader, "driver:podman", "status")
	if _, err := askDriver(ctx, call, "status"); err != nil || !strings.Contains(strings.Join(reader.asked, ""), `"later":{`) {
		t.Errorf("status asks the driver about %s (%v)", reader.asked, err)
	}
	body, err := p.nodeInput(t.Context(), n)
	if err != nil {
		t.Fatal(err)
	}
	inner, err := mountsOf(t, call, p, n, stage.Deployment{Body: body.Body, Reference: body.Reference})
	if err != nil || len(inner) != 1 || inner[0].Place == nil || inner[0].Place.Directory != "/d" {
		t.Errorf("the volume in the deployment inside: %+v (%v)", inner, err)
	}
}

// unresolvedKind is a kind whose nodes have no value.
type unresolvedKind struct{ pickyKind }

func (unresolvedKind) Resolve(context.Context, *pb.ResolveInput, ...grpc.CallOption) (*pb.ResolveOutput, error) {
	return nil, errors.New("no value")
}

// TestADeploymentWhoseVolumesAreUnknownIsNotRealized (D-VOL-2, D-ROLE-9): an error on the way to a reference ends the
// change, and the local document is read only for a mount that names what the project does not have.
func TestADeploymentWhoseVolumesAreUnknownIsNotRealized(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CHARLY_CONFIG_HOME", config)
	t.Setenv("CHARLY_DATA_HOME", t.TempDir())
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	p, list, err := withTheVolumePlugin(t, "app: {pod: {description: d, from: web, mount: {data: {name: later}, more: {name: other}}}}\nweb: {description: d, from: lib.base}\n"+
		"unnamed: {pod: {description: d, from: web, mount: {own: {path: /o}}}}\nshared: {volume: {description: d, from: lib.base}}\n",
		"shared: {volume: {description: d}}\nout: {pod: {description: d, from: base, mount: {at: {name: shared}}}}\n")
	if err != nil {
		t.Fatal(err)
	}
	builtinPlugins = list
	deployment := &changeDriver{}
	running(t, pluginKey("github.com/opencharly/plugin-podman", "b0"), deployment, "driver:podman", opRealize)
	theProject.outcome.Store(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(nil) })
	call := hostCoreCall{Context: inTheProject(t)}
	local := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(config, spec.UnifiedFileName), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	local("later: {volume: {description: d}}\nother: {volume: {description: d}}\n")
	in, err := call.nodeInput(t.Context(), p, p.named["app"])
	if err != nil || in.Reference["later"].Kind != "volume" || in.Reference["other"].Kind != "volume" {
		t.Errorf("both volumes are references: %+v, %v", in.Reference, err)
	}
	of, err := p.nodeInput(t.Context(), p.named["lib.out"])
	if err != nil {
		t.Fatal(err)
	}
	if in, err := call.nodeInput(t.Context(), p, p.named["lib.out"]); err != nil || !reflect.DeepEqual(in, of) {
		t.Errorf("a mount in an import names the volume there: %+v, %v; want %+v", in, err, of)
	}

	refused := func(node, want string) {
		t.Helper()
		ctx, header := asking(t, servingPlugin{Key: "user@v1", Provide: []spec.Key{"subcommand:x"}}, "subcommand:x", "")
		if _, err := hostChangeRow(ctx, opRealize, "kind:pod", []byte(`{"identity":"`+node+`"}`), header, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("realize %s: %v, want %q", node, err, want)
		}
		if len(deployment.realized) > 0 {
			t.Errorf("%s was realized", node)
		}
	}
	local("mine: [\n")
	refused("app", "the local document does not load")
	if _, err := call.nodeInput(t.Context(), p, p.named["app"]); err == nil {
		t.Error("the mount `later` was looked up in a document that does not load")
	}
	if _, err := call.deployedInput(t.Context(), p, p.named["app"]); err == nil || !strings.Contains(err.Error(), "the local document does not load") {
		t.Errorf("the input of a deployed one: %v", err)
	}
	if _, _, err := call.volumeNode(p, p.named["app"], "data", "later", true); err == nil || !strings.Contains(err.Error(), "the local document does not load") {
		t.Errorf("the volume later: %v", err)
	}
	if _, err := call.nodeInput(t.Context(), p, p.named["unnamed"]); err != nil {
		t.Errorf("a mount without a name needs no local document: %v", err)
	}
	local("later: {volume: {description: e}}\nother: {volume: {description: e}}\n")
	running(t, hostPlugin(t, "kind:volume").Key, unresolvedKind{}, "kind:volume", "validate", "resolve")
	refused("app", "no value")
	builtinPlugins = before
	if p, builtinPlugins, err = withTheVolumePlugin(t, "app: {pod: {description: d, from: lib.base}}\n"); err != nil {
		t.Fatal(err)
	}
	p.ask = func(context.Context, servingPlugin, string, string, spec.Ref, any, any) error {
		return errors.New("no box")
	}
	theProject.outcome.Store(&loadOutcome{project: p})
	refused("app", "no box")
}

// TestAVolumeStartsAsTheContentOfABoxAlone (D-VOL-7): the implicit volume of a mount without a path is made from the
// box of its deployment, and from nothing when the deployment runs a source.
func TestAVolumeStartsAsTheContentOfABoxAlone(t *testing.T) {
	for from, want := range map[string]string{"web": "web", "lib.base": ""} {
		p, _, err := withTheVolumePlugin(t, "app: {pod: {description: d, from: "+from+", mount: {data: {}}}}\nweb: {description: d, from: lib.base, mount: {data: {path: /data}}}\n")
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if of := field(p.named["app.data"].Resolved, "from"); of != nil {
			got = of.Value
		}
		if got != want {
			t.Errorf("the volume of a pod from %s starts as %q, want %q", from, got, want)
		}
	}
}
