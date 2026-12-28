package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
	"google.golang.org/grpc"

	pb "github.com/opencharly/spec/proto"
)

// volumeDriver is the stand-in for the volume driver: it answers each volume's place and records what it is asked.
type volumeDriver struct {
	pb.CharlyClient
	asked []string
}

func (d *volumeDriver) Realize(_ context.Context, in *pb.RealizeInput, _ ...grpc.CallOption) (pb.Charly_RealizeClient, error) {
	var got spec.RealizeInput
	if err := json.Unmarshal(in.GetRealize(), &got); err != nil {
		return nil, err
	}
	d.asked = append(d.asked, "realize "+string(got.Identity))
	reply := `{"volume":{"directory":"/v/` + string(got.Identity) + `"}}`
	return &logStream{frames: []*pb.StreamFrame{{ReplyJson: []byte(reply)}}}, nil
}

func (d *volumeDriver) Transition(_ context.Context, in *pb.TransitionInput, _ ...grpc.CallOption) (*pb.TransitionOutput, error) {
	var got spec.TransitionInput
	if err := json.Unmarshal(in.GetTransition(), &got); err != nil {
		return nil, err
	}
	d.asked = append(d.asked, got.To+" "+string(got.Identity))
	return &pb.TransitionOutput{Transition: []byte(`{}`)}, nil
}

// TestTheVolumesOfADeploymentAreRealizedAndRemovedWithIt (D-VOL-8, D-VOL-5): before admit and realize core makes
// the volume of each mount and sets it running, gives the driver the places by mount name, sets them running before
// a start, and takes only the implicit inner ones away with the deployment.
func TestTheVolumesOfADeploymentAreRealizedAndRemovedWithIt(t *testing.T) {
	t.Setenv("CHARLY_CONFIG_HOME", writeTree(t, map[string]string{spec.UnifiedFileName: ""}))
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	store := hostStateStore
	t.Cleanup(func() { hostStateStore = store })
	hostStateStore = statestore.OpenDefault
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	podman := builtinPlugin{Repo: "github.com/opencharly/plugin-podman", Rev: "b0", Tag: "v0", Tree: fstest.MapFS{
		spec.UnifiedFileName: {Data: []byte("podman:\n  module: m\n  provide: {driver: {podman: {}}}\n")},
	}}
	scope := schemaScope() // the volume plugin of the schema serves the driver too, as plugin-volume does
	builtinPlugins = append(make([]builtinPlugin, 0, 1+len(scope)), podman)
	for _, p := range scope {
		if p.Label == "plugin-volume" {
			p.Keys = append(p.Keys, "driver:volume")
		}
		builtinPlugins = append(builtinPlugins, builtinOf(p))
	}
	deployment, volumes := &changeDriver{}, &volumeDriver{}
	running(t, pluginKey(podman.Repo, "b0"), deployment, "driver:podman", opRealize, opTransition)
	running(t, pluginKey("github.com/opencharly/plugin-volume", string(revOf("plugin-volume"))), volumes, "driver:volume", opRealize, opTransition)

	p, _ := loadOf(t, "app: {pod: {description: d, from: web, mount: {data: {name: shared}, cache: {path: /cache}}}}\n"+
		"web: {description: d, from: lib.base}\nshared: {volume: {description: d}}\n", "base: {source: {url: 'https://example.com/x'}}\n")
	theProject.outcome.Store(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(nil) })
	ctx, header := asking(t, servingPlugin{Key: "user@v1", Provide: []spec.Key{"subcommand:x"}, Rows: []spec.Word{opRealize, opTransition}}, "subcommand:x", "")

	change := func(op, payload string) {
		t.Helper()
		if _, err := hostChangeRow(ctx, op, "kind:pod", []byte(payload), header, nil); err != nil {
			t.Fatal(err)
		}
	}
	asked := func(want ...string) {
		t.Helper()
		if !slices.Equal(volumes.asked, want) {
			t.Errorf("the volume driver was asked %q, want %q", volumes.asked, want)
		}
		volumes.asked = nil
	}
	change(opRealize, `{"identity":"app"}`)
	asked("realize app.cache", "running app.cache", "realize shared", "running shared")
	in := deployment.realized[0]
	if len(in.Volume) != 2 || in.Volume["cache"].Directory != "/v/app.cache" || in.Volume["data"].Directory != "/v/shared" {
		t.Errorf("the driver was given the places %+v", in.Volume)
	}
	change(opTransition, `{"identity":"app","to":"running"}`)
	asked("running app.cache", "running shared")
	change(opTransition, `{"identity":"app","to":"stopped"}`)
	asked()
	change(opTransition, `{"identity":"app","to":"absent"}`)
	asked("absent app.cache")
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
