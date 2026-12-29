package main

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/opencharly/charly/charly/internal/hostsvc"
	"github.com/opencharly/sdk/storekit"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
	"google.golang.org/grpc"
)

// TestADeploymentRunsTheArtifactOfItsBox (D-ROLE-7, D-FORM-3, D-PROTO-22): `realize` builds the image a pod is made
// from when the store has none, gives the driver its reference, and builds nothing for a method that needs no image.
// The driver of a volume gets the image that its own `from:` starts it as (D-VOL-7).
func TestADeploymentRunsTheArtifactOfItsBox(t *testing.T) {
	store := hostStateStore
	t.Cleanup(func() { hostStateStore = store })
	hostStateStore = statestore.OpenDefault
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	driver := func(word string) builtinPlugin {
		name := "plugin-" + strings.ReplaceAll(word, "_", "-")
		return builtinPlugin{Repo: "github.com/opencharly/" + name, Rev: "b0", Tag: "v0", Tree: fstest.MapFS{
			spec.UnifiedFileName: {Data: []byte(name + ":\n  module: m\n  provide: {driver: {" + word + ": {}}}\n")},
		}}
	}
	libvirt, cluster := driver("libvirt"), driver("kind")
	builtinPlugins = append(slices.Clone(before), libvirt, cluster)
	for word, row := range map[string]string{ // no built-in plugin serves these kinds
		"vm":         `#VmKind: {create: {schema.#MachineFields...}, top: ["create"], admit: []}`,
		"kubernetes": `#KubernetesKind: {create: {}, top: ["create"], admit: ["pod"], drive: ["pod"]}`,
	} {
		p := builtinOf(schemaPlugin(word, row+"\n", spec.Key("kind:"+word)))
		builtinPlugins = append(builtinPlugins, p)
		running(t, pluginKey(p.Repo, string(p.Rev)), echoKind{}, spec.Key("kind:"+word), opResolve)
	}
	pods := &changeDriver{}
	running(t, pluginKey(libvirt.Repo, "b0"), &changeDriver{}, "driver:libvirt", opRealize)
	volumes := &changeDriver{venue: `{"volume":{"directory":"/v"}}`}
	for _, p := range before {
		if p.Repo == "github.com/opencharly/plugin-podman" {
			runs(t, pluginKey(p.Repo, string(p.Rev)), &pluginInstance{client: echoDriver{pods}, methods: map[spec.Key][]spec.Word{
				"driver:podman": {opRealize, opTransition},
			}})
		}
		if p.Repo == "github.com/opencharly/plugin-volume" {
			runs(t, pluginKey(p.Repo, string(p.Rev)), &pluginInstance{client: echoDriver{volumes}, methods: map[spec.Key][]spec.Word{
				"kind:volume": {opResolve}, "driver:volume": {opRealize, opTransition},
			}})
		}
	}
	workloads := &nestedDriver{} // a cluster's workloads are realized in its venue, which its driver answers
	running(t, pluginKey(cluster.Repo, "b0"), workloads, "driver:kind", opRealize, opVenue)

	b, load, _ := bakery(t, boxes+`app: {pod: {description: d, from: web}}
twin: {pod: {from: app}}
plain: {pod: {description: d, from: src}}
keeper: {pod: {description: d, from: web, mount: {data: {name: seed}, copy: {name: clone}, none: {path: /n}}}}
seed: {volume: {description: d, from: src}}
clone: {volume: {description: d, from: seed}}
broken: {pod: {description: d, from: nowhere}}
machine: {vm: {description: d, from: web}}
farm: {kubernetes: {description: d, work: {pod: {description: d, from: web}}}}
`)
	kind := load.named["web"].Plugin
	running(t, kind.Key, resolvingBaker{b, hostsvc.NewInProcClient(builtinServer(t, kind.Repo))}, "kind:candy", opBuild, opResolve)
	ctx, header := asking(t, servingPlugin{Key: "user@v1", Provide: []spec.Key{"subcommand:x"}}, "subcommand:x", "")
	change := func(method, kind, payload string) error {
		_, err := hostChangeRow(ctx, method, "kind:"+kind, []byte(payload), header, nil)
		return err
	}
	if err := change(opTransition, "pod", `{"identity":"app","to":"stopped"}`); err != nil || len(b.built) != 0 {
		t.Errorf("to stop a pod it built %d boxes, %v", len(b.built), err)
	}
	for _, name := range []string{"app", "twin", "plain"} {
		if err := change(opRealize, "pod", `{"identity":"`+name+`"}`); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if len(b.built) != 2 {
		t.Errorf("three pods of one box and its source built %d boxes, want base and web once", len(b.built))
	}
	at, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	for i, from := range []string{"web", "web", "src"} {
		want, err := load.imageOf(t.Context(), at, load.named[spec.Ref(from)])
		if got := pods.realized[i].Artifact; err != nil || got != want || got.Digest == "" {
			t.Errorf("%s runs %+v, want that of %s, %+v, %v", pods.realized[i].Identity, got, from, want, err)
		}
	}
	if err := change(opRealize, "pod", `{"identity":"keeper"}`); err != nil {
		t.Fatal(err)
	}
	seeded := map[spec.Ref]spec.Digest{}
	for _, in := range volumes.realized {
		seeded[in.Identity] = in.Artifact.Digest
	}
	if want := map[spec.Ref]spec.Digest{"seed": pods.realized[2].Artifact.Digest, "clone": "", "keeper.none": ""}; !maps.Equal(seeded, want) {
		t.Errorf("the volumes start as %v, want %v", seeded, want)
	}
	if err := change(opRealize, "pod", `{"identity":"farm.work"}`); err != nil || len(workloads.realized) != 1 || workloads.realized[0].Artifact != pods.realized[0].Artifact {
		t.Errorf("a pod of a cluster runs %+v, %v, want the image of web", workloads.realized, err)
	}
	if err := change(opRealize, "kubernetes", `{"identity":"farm"}`); err != nil || len(workloads.realized) != 2 || workloads.realized[1].Artifact.Digest != "" {
		t.Errorf("a cluster runs %+v, %v, want no image", workloads.realized, err)
	}
	for name, c := range map[string]struct{ kind, want string }{
		"broken":  {"pod", "nobody answers at example.org"},
		"machine": {"vm", "the driver libvirt runs a disk, and core builds none yet"},
	} {
		if err := change(opRealize, c.kind, `{"identity":"`+name+`"}`); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
	if len(pods.realized) != 4 {
		t.Errorf("a driver was asked to realize a pod without its image: %d", len(pods.realized))
	}
}

// resolvingBaker is a baker beside the methods of the plugin the binary carries.
type resolvingBaker struct {
	*baker
	carried pb.CharlyClient
}

func (r resolvingBaker) Resolve(ctx context.Context, in *pb.ResolveInput, opts ...grpc.CallOption) (*pb.ResolveOutput, error) {
	return r.carried.Resolve(ctx, in, opts...)
}

func builtinServer(t *testing.T, repo string) pb.CharlyServer {
	t.Helper()
	at := slices.IndexFunc(builtinPlugins, func(b builtinPlugin) bool { return b.Repo == repo })
	if at < 0 {
		t.Fatalf("the binary carries no %s", repo)
	}
	return builtinPlugins[at].server
}

// echoKind resolves every node to its own body.
type echoKind struct{ pb.CharlyClient }

func (echoKind) Resolve(_ context.Context, in *pb.ResolveInput, _ ...grpc.CallOption) (*pb.ResolveOutput, error) {
	var node spec.NodeInput
	if err := json.Unmarshal(in.GetResolve(), &node); err != nil {
		return nil, err
	}
	out, err := json.Marshal(spec.ResolveOutput{Value: node.Body, Digest: spec.Digest(contentDigest(in.GetResolve()))})
	return &pb.ResolveOutput{Resolve: out}, err
}

// echoDriver is a driver whose plugin serves its kind too.
type echoDriver struct{ *changeDriver }

func (echoDriver) Resolve(ctx context.Context, in *pb.ResolveInput, opts ...grpc.CallOption) (*pb.ResolveOutput, error) {
	return echoKind{}.Resolve(ctx, in, opts...)
}
