package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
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

// Grant grants every need: a machine that others are written in needs what they do (D-NEST-7).
func (d *nestedDriver) Grant(_ context.Context, in *pb.GrantInput, _ ...grpc.CallOption) (*pb.GrantOutput, error) {
	var got spec.GrantInput
	if err := json.Unmarshal(in.GetGrant(), &got); err != nil {
		return nil, err
	}
	var items []string
	for _, word := range slices.Sorted(maps.Keys(got.Need)) {
		entries, _ := got.Need[word].(map[string]any)
		if len(entries) == 0 {
			items = append(items, fmt.Sprintf(`{"type":%q,"grant":{}}`, word))
		}
		for _, name := range slices.Sorted(maps.Keys(entries)) {
			items = append(items, fmt.Sprintf(`{"type":%q,"name":%q,"grant":{}}`, word, name))
		}
	}
	return &pb.GrantOutput{Grant: []byte(`{"item":[` + strings.Join(items, ",") + `]}`)}, nil
}

// box is the venue of a container that is reached through via, as nestedDriver answers it.
func box(name string, via spec.VenueOutput) spec.VenueOutput {
	v := spec.VenueOutput{"container": map[string]any{"driver": "podman", "name": name}, "access": []any{"exec", "copy"}}
	if via != nil {
		v["via"] = map[string]any(via)
	}
	return v
}

// nestedDeployments start from a source, which a realization fetches: no box is built.
const nestedDeployments = "a: {pod: {description: d, from: lib.base, here: {local: {description: d}},\n" +
	"  b: {pod: {description: d, from: lib.base, c: {pod: {description: d, from: lib.base, in-c: {local: {description: d}}}}}}},\n" +
	"  side: {pod: {description: d, from: lib.base}}}\n" +
	"host: {local: {description: d, connect: {shell: {}}}}\n"

// TestANestedDeploymentIsRealizedThroughItsParentsVenue (D-NEST-5): its driver is given the venue of the deployment
// around it, with the way through those around that one, and the venue it answers is reached the same way.
func TestANestedDeploymentIsRealizedThroughItsParentsVenue(t *testing.T) {
	driver := &nestedDriver{}
	_, ctx, header := changeProjectOf(t, nestedDeployments+"web: {description: d, from: lib.base}\n", driver, opRealize, opTransition, opVenue, "grant")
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
		via, said := out.Venue["via"]
		way, _ := via.(map[string]any)
		if said != (parent != nil) || !reflect.DeepEqual(spec.VenueOutput(way), parent) {
			t.Errorf("%s is reached through %v, want %v", identity, via, parent)
		}
	}
	// Only a realization needs the parent: a deployment is stopped and removed also when the one around it says nothing.
	driver.asked = nil
	if _, err := hostChangeRow(ctx, opTransition, "kind:pod", []byte(`{"identity":"a.b","to":"absent"}`), header, nil); err != nil || driver.asked != nil {
		t.Errorf("a transition asked for the venue of %q: %v", driver.asked, err)
	}

	// The way that the driver itself answers stays.
	driver.venue = `{"venue":{"container":{"driver":"podman","name":"c1"},"access":["exec"],"via":{"shell":{},"access":["exec"]}}}`
	reply, err := hostChangeRow(ctx, opRealize, "kind:pod", []byte(`{"identity":"a.b"}`), header, nil)
	if err != nil || !strings.Contains(string(reply), `"via":{"access":["exec"],"shell":{}}`) {
		t.Errorf("the driver's own way: %s, %v", reply, err)
	}

	// Nothing is realized in a deployment without exec.
	driver.realized, driver.serves = nil, map[string]string{"a": `["copy"]`}
	_, err = hostChangeRow(ctx, opRealize, "kind:pod", []byte(`{"identity":"a.b.c"}`), header, nil)
	if err == nil || !strings.Contains(err.Error(), "exec of a: the venue container does not serve exec; it serves copy") || driver.realized != nil {
		t.Errorf("a realization that nothing reaches: %v, the driver was given %v", err, driver.realized)
	}
}

// TestTheWayToANestedDeployment (D-NEST-5, D-NEST-6, D-VENUE-2): `exec` goes through the venue of each deployment around
// it. A local written in another applies to that one: it has its venue and is asked nothing itself.
func TestTheWayToANestedDeployment(t *testing.T) {
	driver := &nestedDriver{}
	p, ctx, header := changeProjectOf(t, nestedDeployments+"web: {description: d, from: lib.base}\n", driver, opVenue, opCopy, "grant")
	call := hostCoreCall{Context: ctx}
	a, b := box("a", nil), box("a--b", box("a", nil))
	for identity, want := range map[string]spec.VenueOutput{"a": a, "a.b": b, "a.here": a, "a.b.c": box("a--b--c", b), "a.b.c.in-c": box("a--b--c", b)} {
		if got, err := call.venueAt(ctx, p, p.named[spec.Ref(identity)], opExec); err != nil || !reflect.DeepEqual(got, want) {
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
	if got, err := call.venueAt(ctx, p, p.named["a.b"], opExec); err != nil || got["via"].(map[string]any)["shell"] == nil {
		t.Errorf("the driver's own way: %v, %v", got, err)
	}
	driver.via = ""

	// Each deployment on the way has to serve `exec`, and an access is that of the deployment itself.
	driver.serves = map[string]string{"a": `["copy"]`}
	if _, err := call.venueAt(ctx, p, p.named["a.b.c"], opExec); err == nil || !strings.Contains(err.Error(), "exec of a: the venue container does not serve exec; it serves copy") {
		t.Errorf("the way through a deployment without exec: %v", err)
	}
	if _, err := call.venueAt(ctx, p, p.named["a.here"], opCopy); err != nil {
		t.Errorf("a local has the accesses of the deployment around it: %v", err)
	}
	if _, err := call.venueAt(ctx, p, p.named["a.here"], opConsole); err == nil || !strings.Contains(err.Error(), "console of a: the venue container does not serve console") {
		t.Errorf("a local has no access that the deployment around it lacks: %v", err)
	}
	call.found = &foundNode{ref: "a.b", load: p, n: p.named["a.b"]}
	if _, _, err := servingDriver(ctx, opCopy, call, "a.b"); err == nil || !strings.Contains(err.Error(), "exec of a: the venue container does not serve exec") {
		t.Errorf("a copy to a deployment that nothing reaches: %v", err)
	}

	// One in no deployment is entered itself.
	if n, err := p.entered(p.named["host"]); err != nil || n != p.named["host"] {
		t.Errorf("a local in no deployment has the venue of %s, %v", p.refs[n], err)
	}

	// The way is that to the place where each was realized, wherever the documents have it now (D-DRV-1).
	driver.serves = nil
	realizedAt(t, "a.b", map[string]spec.GrantKey{"at": {Identity: "a.b"}})
	for identity, want := range map[string]spec.VenueOutput{"a.b": box("a--b", nil), "a.b.c.in-c": box("a--b--c", box("a--b", nil))} {
		if got, err := call.venueAt(ctx, p, p.named[spec.Ref(identity)], opExec); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("the venue of %s, and a.b runs on the host: %v, %v, want %v", identity, got, err, want)
		}
	}
	realizedAt(t, "a.here", map[string]any{"at": 1})
	call.found = &foundNode{ref: "a.here", load: p, n: p.named["a.here"]}
	_, _, copied := servingDriver(ctx, opCopy, call, "a.here")
	_, entered := call.venueAt(ctx, p, p.named["a.here"], opExec)
	for row, err := range map[string]error{"copy": copied, "exec": entered} {
		if err == nil || !strings.HasPrefix(err.Error(), row+": a.here: record inside: ") {
			t.Errorf("%s: a place that cannot be read: %v", row, err)
		}
	}
}

// TestALocalInADeploymentIsReachedByThatOnesDriver (D-NEST-6, D-VENUE-2, D-VENUE-5): the driver of the deployment around
// it serves the rows of its venue, for that deployment, since the driver of a `local` declares no access.
func TestALocalInADeploymentIsReachedByThatOnesDriver(t *testing.T) {
	driver := &terminalDriver{venue: aVenue("copy", "console", "log")}
	_, host, header, id := terminalProject(t, driver, opVenue, opCopy, opConsole, opLog)
	header = []byte(strings.Replace(string(header), "kind:pod", "kind:local", 1))
	copied := openCopy(t, host, header, id, `{"identity":"app.here","from":"/etc/hostname"}`)
	console := openConsole(t, t.Context(), host, header, id, `{"identity":"app.here"}`)
	if err := errors.Join(copied.CloseSend(), endOf(copied), console.CloseSend(), endOf(console)); err != nil {
		t.Fatal(err)
	}
	log, err := host.Log(t.Context(), &pb.LogInput{Log: []byte(`{"identity":"app.here","follow":false}`), HeaderJson: header})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.Recv(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(driver.calledFor)
	if want := []string{"console of app", "copy of app", "log of app"}; !slices.Equal(driver.calledFor, want) {
		t.Errorf("the driver was called for %q, want %q", driver.calledFor, want)
	}
	if driver.copies[0].Identity != "app" || driver.consoles[0].Identity != "app" {
		t.Errorf("the driver was given %q and %q", driver.copies[0].Identity, driver.consoles[0].Identity)
	}
}
