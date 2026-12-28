package main

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/grpc"

	specexec "github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// nestedDriver answers for each deployment a container of its name, which serves what serves has for it, else `exec` and
// `copy`.
type nestedDriver struct {
	changeDriver
	serves map[string]string
	via    string // what the driver itself says of the way
	asked  []string
}

func (d *nestedDriver) Venue(_ context.Context, in *pb.VenueInput, _ ...grpc.CallOption) (*pb.VenueOutput, error) {
	var header spec.CallHeader
	if err := json.Unmarshal(in.GetHeaderJson(), &header); err != nil {
		return nil, err
	}
	call, _ := hostCoreCallByID(string(header.CallID))
	d.asked = append(d.asked, call.Identity)
	access := `["exec","copy"]`
	if s := d.serves[call.Identity]; s != "" {
		access = s
	}
	return &pb.VenueOutput{Venue: []byte(`{"container":{"driver":"podman","name":"` + strings.ReplaceAll(call.Identity, ".", "--") + `"},"access":` + access + d.via + `}`)}, nil
}

// box is the venue of a container that is reached through via, as nestedDriver answers it.
func box(name string, via spec.VenueOutput) spec.VenueOutput {
	v := spec.VenueOutput{"container": map[string]any{"driver": "podman", "name": name}, "access": []any{"exec", "copy"}}
	if via != nil {
		v["via"] = map[string]any(via)
	}
	return v
}

const nestedDeployments = "a: {pod: {description: d, from: web, here: {local: {description: d}},\n" +
	"  b: {pod: {description: d, from: web, c: {pod: {description: d, from: web, in-c: {local: {description: d}}}}}}},\n" +
	"  side: {pod: {description: d, from: web}}}\n"

// TestANestedDeploymentIsRealizedThroughItsParentsVenue (D-NEST-5): its driver is given the venue of the deployment
// around it, with the way through those around that one, and the venue it answers is reached the same way.
func TestANestedDeploymentIsRealizedThroughItsParentsVenue(t *testing.T) {
	driver := &nestedDriver{}
	_, ctx, header := changeProjectOf(t, nestedDeployments, driver, opRealize, opTransition, opVenue)
	for identity, parent := range map[string]spec.VenueOutput{"a": nil, "a.side": nil, "a.b": box("a", nil), "a.b.c": box("a--b", box("a", nil))} {
		driver.realized = nil
		reply, err := hostChangeRow(ctx, opRealize, "kind:pod", []byte(`{"identity":"`+identity+`"}`), header, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := driver.realized[0].Parent; !reflect.DeepEqual(got, parent) {
			t.Errorf("%s is realized with the parent %v, want %v", identity, got, parent)
		}
		var out spec.RealizeOutput
		if err := json.Unmarshal(reply, &out); err != nil {
			t.Fatal(err)
		}
		if via, _ := out.Venue["via"].(map[string]any); !reflect.DeepEqual(spec.VenueOutput(via), parent) {
			t.Errorf("%s is reached through %v, want %v", identity, via, parent)
		}
	}
	// Only a realization needs the parent: a deployment is stopped and removed also when the one around it says nothing.
	driver.asked = nil
	if _, err := hostChangeRow(ctx, opTransition, "kind:pod", []byte(`{"identity":"a.b","to":"absent"}`), header, nil); err != nil || driver.asked != nil {
		t.Errorf("a transition asked for the venue of %q: %v", driver.asked, err)
	}
}

// TestTheWayToANestedDeployment (D-NEST-5, D-NEST-6, D-VENUE-2): `exec` goes through the venue of each deployment around
// it. A local written in another applies to that one: it has its venue and is asked nothing itself.
func TestTheWayToANestedDeployment(t *testing.T) {
	driver := &nestedDriver{}
	p, ctx, header := changeProjectOf(t, nestedDeployments, driver, opVenue, opCopy)
	a, b := box("a", nil), box("a--b", box("a", nil))
	for identity, want := range map[string]spec.VenueOutput{"a": a, "a.b": b, "a.here": a, "a.b.c": box("a--b--c", b), "a.b.c.in-c": box("a--b--c", b)} {
		if got, err := p.venueAt(ctx, p.named[spec.Ref(identity)], opExec); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("the venue of %s: %v, %v, want %v", identity, got, err, want)
		}
		way, err := specexec.VenueFromOutput(want)
		if err != nil {
			t.Fatal(err)
		}
		if _, got, err := hostVenue(ctx, spec.Ref(identity), header); err != nil || !reflect.DeepEqual(got, way) {
			t.Errorf("exec in %s runs through %+v, %v, want %+v", identity, got, err, way)
		}
	}

	// What the driver says of the way stays.
	driver.via = `,"via":{"shell":{},"access":["exec"]}`
	if got, err := p.venueAt(ctx, p.named["a.b"], opExec); err != nil || got["via"].(map[string]any)["shell"] == nil {
		t.Errorf("the driver's own way: %v, %v", got, err)
	}
	driver.via = ""

	// Each deployment on the way has to serve `exec`, and an access is that of the deployment itself.
	driver.serves = map[string]string{"a": `["copy"]`}
	if _, err := p.venueAt(ctx, p.named["a.b.c"], opExec); err == nil || !strings.Contains(err.Error(), "exec of a: the venue container does not serve exec; it serves copy") {
		t.Errorf("the way through a deployment without exec: %v", err)
	}
	if _, err := p.venueAt(ctx, p.named["a.here"], opCopy); err != nil {
		t.Errorf("a local has the accesses of the deployment around it: %v", err)
	}
	if _, err := p.venueAt(ctx, p.named["a.here"], opConsole); err == nil || !strings.Contains(err.Error(), "console of a: the venue container does not serve console") {
		t.Errorf("a local has no access that the deployment around it lacks: %v", err)
	}
	call := hostCoreCall{Context: ctx, found: &foundNode{ref: "a.b", load: p, n: p.named["a.b"]}}
	if _, _, err := servingDriver(ctx, opCopy, call, "a.b"); err == nil || !strings.Contains(err.Error(), "exec of a: the venue container does not serve exec") {
		t.Errorf("a copy to a deployment that nothing reaches: %v", err)
	}
}
