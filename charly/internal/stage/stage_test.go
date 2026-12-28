package stage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/lock"
	"github.com/opencharly/spec/spec"
)

// call is one call the host received.
type call struct {
	key    spec.Key
	method string
	input  any
}

// fakeHost writes down each call it receives and keeps the state records in a map.
type fakeHost struct {
	served       map[spec.Key]map[string]bool
	outputs      map[string]json.RawMessage
	fail         map[string]error   // by method of a Call
	failKey      map[spec.Key]error // by the key of a Call
	failServes   map[string]error   // by method, of a plugin that does not start
	failLock     error
	failRecorded error
	failRecord   error
	failOnly     spec.Name // the one record that failRecord is for, or none for each
	failReady    error
	failClaim    error
	failEnd      error
	releaseErr   error
	arms         map[string][][]byte // the arms a streaming method sends, as #Stream JSON
	calls        []call
	asked        []string   // the key of each Serves, and the node that writes its word
	by           []spec.Ref // of each Call, the node that writes the word of its key
	claims       [][]spec.GrantItem
	ends         []string
	records      map[spec.Name]json.RawMessage
	locked       int
	unlocked     int
	ready        int
}

func newHost() *fakeHost {
	return &fakeHost{
		served: map[spec.Key]map[string]bool{
			"kind:pod": {"grant": true, "admit": true, "realize": true, "activate": true, "transition": true},
			"type:env": {"bind": true, "unbind": true},
			"type:net": {"bind": true, "unbind": true},
		},
		outputs: map[string]json.RawMessage{
			"bind":    json.RawMessage(`{"binding":{"env":"A=1"}}`),
			"admit":   json.RawMessage(`{"revision":"sha256:abcd","diagnostic":[]}`),
			"realize": json.RawMessage(`{"venue":{"address":"10.0.0.2"}}`),
		},
		fail:    map[string]error{},
		failKey: map[spec.Key]error{},
		records: map[spec.Name]json.RawMessage{},
	}
}

func (f *fakeHost) Serves(key spec.Key, by spec.Ref, method string) (bool, error) {
	f.asked = append(f.asked, string(key)+" "+string(by))
	return f.served[key][method], f.failServes[method]
}

func (f *fakeHost) Call(_ context.Context, key spec.Key, by spec.Ref, method string, _ spec.Ref, input any) (json.RawMessage, error) {
	f.calls, f.by = append(f.calls, call{key, method, input}), append(f.by, by)
	if err := f.fail[method]; err != nil {
		return nil, err
	}
	if err := f.failKey[key]; err != nil {
		return nil, err
	}
	if out, ok := f.outputs[method]; ok {
		return out, nil
	}
	return json.RawMessage(`{}`), nil
}

func (f *fakeHost) Arms(ctx context.Context, key spec.Key, method string, identity spec.Ref, input any, send func(arm []byte) error) (json.RawMessage, error) {
	raw, err := f.Call(ctx, key, identity, method, identity, input)
	if err != nil {
		return nil, err
	}
	for _, arm := range f.arms[method] {
		if send == nil {
			continue
		}
		if err := send(arm); err != nil {
			return nil, err
		}
	}
	return raw, nil
}

// Await is the lock of a volume, which these tests treat as the lock of a deployment.
func (f *fakeHost) Await(id spec.Ref) (func() error, error) { return f.Lock(id) }

func (f *fakeHost) Lock(spec.Ref) (func() error, error) {
	if f.failLock != nil {
		return nil, f.failLock
	}
	f.locked++
	return func() error { f.unlocked++; return f.releaseErr }, nil
}

func (f *fakeHost) Claim(_ context.Context, _ spec.Ref, items []spec.GrantItem) error {
	f.calls = append(f.calls, call{key: "lease", method: "claim"})
	if f.failClaim != nil {
		return f.failClaim
	}
	f.claims = append(f.claims, items)
	return nil
}

func (f *fakeHost) End(_ context.Context, _ spec.Ref, outcome string) error {
	f.calls = append(f.calls, call{key: "lease", method: "end"})
	if f.failEnd != nil {
		return f.failEnd
	}
	f.ends = append(f.ends, outcome)
	return nil
}

func (f *fakeHost) Ready(_ context.Context, _ spec.Ref, _ spec.VenueOutput) error {
	f.ready++
	return f.failReady
}

func (f *fakeHost) Record(_ spec.Ref, name spec.Name, value any) error {
	if f.failRecord != nil && (f.failOnly == "" || f.failOnly == name) {
		return f.failRecord
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f.records[name] = raw
	return nil
}

func (f *fakeHost) Recorded(_ spec.Ref, name spec.Name, into any) (bool, error) {
	if f.failRecorded != nil {
		return false, f.failRecorded
	}
	raw, ok := f.records[name]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, into)
}

func (f *fakeHost) methods() []string {
	out := make([]string, 0, len(f.calls))
	for _, c := range f.calls {
		out = append(out, c.method)
	}
	return out
}

func (f *fakeHost) record(t *testing.T, recorded map[spec.Name]held) {
	t.Helper()
	raw, err := json.Marshal(recorded)
	if err != nil {
		t.Fatal(err)
	}
	f.records[bindings] = raw
}

// grantWithLease makes grant answer one granted item that holds a lease.
func grantWithLease(f *fakeHost) {
	f.outputs["grant"] = json.RawMessage(`{"item":[{"need":"gpu","grant":{"card":0},"lease":{"resource":"gpu0","mode":"exclusive"}}]}`)
}

func deployment() Deployment {
	return Deployment{
		Key:      "kind:pod",
		Identity: "web",
		Body:     spec.Opaque{"description": "The web."},
		Reference: map[string]spec.Resolved{
			"box": {Kind: "candy", Digest: "sha256:box"},
		},
		Bind: []Bind{{
			Key:   "type:env",
			Node:  "lib.tool",
			Input: spec.BindInput{Need: spec.BindNeed{Type: "env", Name: "PATH"}, Deployment: "web"},
		}},
	}
}

func TestARealizationRunsTheStagesInTheirOrder(t *testing.T) {
	host := newHost()
	cmd := &Command{Host: host, Deployment: deployment()}
	out, rev, err := cmd.Realize(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if rev != "sha256:abcd" {
		t.Errorf("the revision is %q", rev)
	}
	if out.Venue["address"] != "10.0.0.2" {
		t.Errorf("the answer is %#v, want the venue", out)
	}
	want := []string{"grant", "bind", "admit", "realize", "activate"}
	if got := host.methods(); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("the calls are %v, want %v", got, want)
	}
	if host.ready != 1 {
		t.Errorf("the ready checks ran %d times", host.ready)
	}
	if host.locked != 1 || host.unlocked != 1 {
		t.Errorf("the lock was taken %d times and released %d times", host.locked, host.unlocked)
	}
	if _, ok := host.records[bindings]; !ok {
		t.Errorf("the bindings were not recorded: %v", host.records)
	}
}

func TestTheDerivedInputsAreTheLoads(t *testing.T) {
	host := newHost()
	d := deployment()
	d.Artifact = spec.WireArtifactRef{Form: "image", Digest: "sha256:aa"}
	d.Ir = []spec.Action{{"file": map[string]any{"/a": "b"}}}
	d.Parent = spec.VenueOutput{"address": "10.0.0.1"}
	d.Driver = spec.SelectedDriver{"driver": "podman"}
	d.Need = spec.Need{"gpu": map[string]any{"count": 1}}
	d.Use = spec.Use{"net": map[string]any{"name": "shop"}}
	host.outputs["grant"] = json.RawMessage(`{"item":[{"need":"gpu","grant":{"card":0}}]}`)
	cmd := &Command{Host: host, Deployment: d}
	if _, _, err := cmd.Realize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	wantGrant := spec.GrantInput{Identity: d.Identity, Body: d.Body, Reference: d.Reference, Need: d.Need, Use: d.Use}
	if got, ok := host.calls[0].input.(spec.GrantInput); !ok || !reflect.DeepEqual(got, wantGrant) {
		t.Errorf("grant got %#v, want %#v", host.calls[0].input, wantGrant)
	}
	wantRealize := spec.RealizeInput{
		Artifact: d.Artifact, Identity: d.Identity, Body: d.Body, Ir: d.Ir, Parent: d.Parent, Driver: d.Driver,
		Binding: []spec.Binding{{"env": "A=1"}}, Reference: d.Reference,
	}
	if got, ok := host.calls[2].input.(spec.AdmitInput); !ok || !reflect.DeepEqual(got, spec.AdmitInput(wantRealize)) {
		t.Errorf("admit got %#v, want %#v", host.calls[2].input, spec.AdmitInput(wantRealize))
	}
	if got, ok := host.calls[3].input.(spec.RealizeInput); !ok || !reflect.DeepEqual(got, wantRealize) {
		t.Errorf("realize got %#v, want %#v", host.calls[3].input, wantRealize)
	}
	wantActivate := spec.ActivateInput{Identity: d.Identity, Revision: "sha256:abcd"}
	if got, ok := host.calls[4].input.(spec.ActivateInput); !ok || !reflect.DeepEqual(got, wantActivate) {
		t.Errorf("activate got %#v, want %#v", host.calls[4].input, wantActivate)
	}
	host.calls = nil
	if err := cmd.Transition(context.Background(), "running"); err != nil {
		t.Fatal(err)
	}
	wantTransition := spec.TransitionInput{Identity: d.Identity, Body: d.Body, Reference: d.Reference, To: "running"}
	if got, ok := host.calls[0].input.(spec.TransitionInput); !ok || !reflect.DeepEqual(got, wantTransition) {
		t.Errorf("transition got %#v, want %#v", host.calls[0].input, wantTransition)
	}
}

func TestAnErrorDiagnosticOfAdmitStopsItBeforeAnyEffect(t *testing.T) {
	host := newHost()
	host.outputs["admit"] = json.RawMessage(`{"revision":"sha256:abcd","diagnostic":[{"severity":"error","message":"the port is taken"}]}`)
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "the port is taken") {
		t.Fatalf("the error is %v", err)
	}
	if got := strings.Join(host.methods(), " "); got != "grant bind admit unbind" {
		t.Errorf("the calls are %s, want the realized binding ended and nothing after admit", got)
	}
	if _, ok := host.records[bindings]; ok {
		t.Errorf("the bindings were recorded although admit refused")
	}
}

func TestANonErrorDiagnosticDoesNotStopTheRealization(t *testing.T) {
	host := newHost()
	host.outputs["admit"] = json.RawMessage(`{"revision":"sha256:abcd","diagnostic":[{"severity":"warning","message":"the image is old"}]}`)
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "grant bind admit realize activate" {
		t.Errorf("the calls are %s, want the realization to go on after a warning", got)
	}
}

func TestAMethodNotServedIsNeverCalled(t *testing.T) {
	host := newHost()
	host.served["kind:pod"] = map[string]bool{"realize": true}
	host.outputs["realize"] = json.RawMessage(`{"volume":{"directory":"/srv/box"}}`)
	cmd := &Command{Host: host, Deployment: Deployment{Key: "kind:pod", Identity: "web"}}
	_, rev, err := cmd.Realize(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "realize" {
		t.Errorf("the calls are %v, want realize alone", host.methods())
	}
	encoded, _ := json.Marshal(spec.RealizeInput{Identity: "web", Binding: []spec.Binding{}})
	if rev != digest(encoded) {
		t.Errorf("without admit the revision is %q, want the digest of the input %q", rev, digest(encoded))
	}
	if host.ready != 0 {
		t.Errorf("the ready checks ran for an answer that is no venue")
	}
}

func TestARealizationWithoutRealizeIsRefused(t *testing.T) {
	host := newHost()
	delete(host.served["kind:pod"], "realize")
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "no such method") {
		t.Fatalf("the error is %v, want unmet", err)
	}
	for _, m := range host.methods() {
		if m == "activate" {
			t.Errorf("activate ran although realize is not served: %v", host.methods())
		}
	}
}

func TestARealizationWithNeedsAndNoGrantIsRefused(t *testing.T) {
	host := newHost()
	delete(host.served["kind:pod"], "grant")
	d := deployment()
	d.Need = spec.Need{"gpu": map[string]any{"count": 1}}
	cmd := &Command{Host: host, Deployment: d}
	if _, _, err := cmd.Realize(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "no such method") {
		t.Fatalf("the error is %v, want unmet", err)
	}
	if len(host.calls) != 0 {
		t.Errorf("the calls are %v, want none before grant", host.methods())
	}
}

func TestANeedWithoutAGrantedItemIsUnmetBeforeAnyEffect(t *testing.T) {
	host := newHost()
	d := deployment()
	d.Need = spec.Need{"gpu": map[string]any{"count": 1}}
	cmd := &Command{Host: host, Deployment: d}
	if _, _, err := cmd.Realize(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "no granted item") {
		t.Fatalf("the error is %v, want unmet", err)
	}
	if got := strings.Join(host.methods(), " "); got != "grant" {
		t.Errorf("the calls are %s, want grant alone", got)
	}
	if _, ok := host.records[grants]; ok {
		t.Errorf("the granted items were recorded although a need was not granted")
	}
}

func TestAUsesOnlyDeploymentWithoutGrantGoesWithout(t *testing.T) {
	host := newHost()
	delete(host.served["kind:pod"], "grant")
	d := deployment()
	d.Use = spec.Use{"net": map[string]any{"name": "shop"}}
	cmd := &Command{Host: host, Deployment: d}
	if _, _, err := cmd.Realize(context.Background(), nil); err != nil {
		t.Fatalf("a use that nothing grants goes without (D-CAP-1), got %v", err)
	}
	if got := strings.Join(host.methods(), " "); got != "bind admit realize activate" {
		t.Errorf("the calls are %s, want no grant call", got)
	}
	if _, ok := host.records[grants]; !ok || string(host.records[grants]) != `{"item":[]}` {
		t.Errorf("the granted record is %s, want the empty object", host.records[grants])
	}
}

func TestTheGrantedItemsAreClaimedAfterGrantAndBeforeAdmit(t *testing.T) {
	host := newHost()
	grantWithLease(host)
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	want := "grant claim bind admit realize activate"
	if got := strings.Join(host.methods(), " "); got != want {
		t.Errorf("the calls are %s, want %s", got, want)
	}
	if len(host.claims) != 1 || len(host.claims[0]) != 1 || host.claims[0][0].Lease.Resource != "gpu0" {
		t.Errorf("the claimed items are %#v", host.claims)
	}
	if len(host.ends) != 0 {
		t.Errorf("the leases were ended on success: %v", host.ends)
	}
	var granted struct {
		Item []spec.GrantItem `json:"item"`
	}
	if err := json.Unmarshal(host.records[grants], &granted); err != nil || len(granted.Item) != 1 || granted.Item[0].Need != "gpu" {
		t.Errorf("the granted items recorded are %s (%v), want one object with the one item", host.records[grants], err)
	}
}

func TestARefusedClaimEndsTheLeases(t *testing.T) {
	host := newHost()
	grantWithLease(host)
	boom := errors.New("boom")
	host.failClaim = boom
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); !errors.Is(err, boom) {
		t.Fatalf("the error is %v, want boom", err)
	}
	if got := strings.Join(host.methods(), " "); got != "grant claim end" {
		t.Errorf("the calls are %s, want the claim refused and the leases ended", got)
	}
	if len(host.ends) != 1 || host.ends[0] != "failure" {
		t.Errorf("the ends are %v, want one failure", host.ends)
	}
}

func TestAFailureAfterTheClaimEndsTheLeasesWithFailure(t *testing.T) {
	boom := errors.New("boom")
	for name, tc := range map[string]struct {
		set func(*fakeHost)
	}{
		"bind":     {func(h *fakeHost) { h.fail["bind"] = boom }},
		"admit":    {func(h *fakeHost) { h.fail["admit"] = boom }},
		"realize":  {func(h *fakeHost) { h.fail["realize"] = boom }},
		"activate": {func(h *fakeHost) { h.fail["activate"] = boom }},
	} {
		t.Run(name, func(t *testing.T) {
			host := newHost()
			grantWithLease(host)
			tc.set(host)
			cmd := &Command{Host: host, Deployment: deployment()}
			if _, _, err := cmd.Realize(context.Background(), nil); !errors.Is(err, boom) {
				t.Fatalf("the error is %v, want boom", err)
			}
			if len(host.ends) != 1 || host.ends[0] != "failure" {
				t.Errorf("the ends are %v, want one failure", host.ends)
			}
		})
	}
}

func TestABindTypeWithoutBindIsSkipped(t *testing.T) {
	host := newHost()
	host.served["type:env"] = map[string]bool{"unbind": true} // bind not served
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "grant admit realize activate" {
		t.Errorf("the calls are %s, want no bind for a type that does not serve it", got)
	}
	var recorded map[spec.Name]held
	if err := json.Unmarshal(host.records[bindings], &recorded); err != nil || len(recorded) != 0 {
		t.Errorf("the recorded bindings are %s (%v), want none", host.records[bindings], err)
	}
	if got := string(host.records[without]); got != `{"use":[{"type":"env","name":"PATH","node":"lib.tool"}]}` {
		t.Errorf("the uses that go without are %s, want the env PATH of lib.tool (D-CAP-3)", got)
	}
}

// TestANeedWhoseTypeNobodyBindsStopsTheRealization (D-CAP-1): before admit, with the bindings already made ended.
func TestANeedWhoseTypeNobodyBindsStopsTheRealization(t *testing.T) {
	host := newHost()
	d := deployment()
	d.Bind = append(d.Bind, Bind{Key: "type:lost", Needed: true, Input: spec.BindInput{Need: spec.BindNeed{Type: "lost", Name: "thing"}, Deployment: "web"}})
	_, _, err := (&Command{Host: host, Deployment: d}).Realize(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "it needs the lost thing, and no plugin binds that type") {
		t.Errorf("the error is %v", err)
	}
	if got := strings.Join(host.methods(), " "); got != "grant bind unbind" {
		t.Errorf("the calls are %s", got)
	}
}

func TestABindingWhoseProvideChangedIsUnboundBeforeRealize(t *testing.T) {
	host := newHost()
	host.record(t, map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "OLD"}}})
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(host.methods(), " ")
	if got != "grant bind admit unbind realize activate" {
		t.Errorf("the calls are %s, want the unbind after admit and before realize", got)
	}
	unbind, ok := host.calls[3].input.(spec.UnbindInput)
	if !ok || unbind.Binding["env"] != "OLD" {
		t.Errorf("unbind got %#v", host.calls[3].input)
	}
	var after map[spec.Name]held
	if err := json.Unmarshal(host.records[bindings], &after); err != nil || after["binding-env-PATH"].Binding["env"] != "A=1" {
		t.Errorf("the recorded bindings are %s (%v)", host.records[bindings], err)
	}
}

func TestAnUnchangedBindingOnSuccessIsNotUnbound(t *testing.T) {
	host := newHost()
	host.record(t, map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "A=1"}}})
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "grant bind admit realize activate" {
		t.Errorf("the calls are %s, want no unbind for a binding the state held as it is", got)
	}
}

func TestARecordedBindingNoLongerMadeIsUnbound(t *testing.T) {
	host := newHost()
	host.record(t, map[spec.Name]held{
		"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "A=1"}},
		"binding-net-web":  {Key: "type:net", Binding: spec.Binding{"net": "OLD"}},
	})
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "grant bind admit unbind realize activate" {
		t.Errorf("the calls are %s, want the gone binding ended after admit", got)
	}
	unbind, ok := host.calls[3].input.(spec.UnbindInput)
	if !ok || host.calls[3].key != "type:net" || unbind.Binding["net"] != "OLD" {
		t.Errorf("unbind got %s %#v", host.calls[3].key, host.calls[3].input)
	}
	var after map[spec.Name]held
	if err := json.Unmarshal(host.records[bindings], &after); err != nil || len(after) != 1 {
		t.Errorf("the recorded bindings are %s (%v), want the one binding made", host.records[bindings], err)
	}
}

// TestABindingThatCannotEndStaysRecorded: a failed unbind loses neither the old binding nor the new one of its name, and
// the next realization ends the old one (D-CAP-11).
func TestABindingThatCannotEndStaysRecorded(t *testing.T) {
	host := newHost()
	host.record(t, map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "OLD"}}})
	refused := errors.New("cannot end")
	host.fail["unbind"] = refused
	cmd := &Command{Host: host, Deployment: deployment()}
	recorded := func(want string) {
		t.Helper()
		var after map[spec.Name]held
		if err := json.Unmarshal(host.records[bindings], &after); err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, name := range slices.Sorted(maps.Keys(after)) {
			got += fmt.Sprintf("%s=%v ", name, after[name].Binding["env"])
		}
		if got != want {
			t.Errorf("the recorded bindings are %s, want %s", got, want)
		}
	}
	for range 2 {
		if _, _, err := cmd.Realize(context.Background(), nil); !errors.Is(err, refused) {
			t.Fatalf("the error is %v", err)
		}
		if got := strings.Join(host.methods(), " "); strings.Contains(got, "realize") {
			t.Errorf("the calls are %s, want no realize", got)
		}
	}
	recorded("binding-env-PATH=A=1 binding-env-PATH-was=OLD ")
	delete(host.fail, "unbind")
	if _, _, err := cmd.Realize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	recorded("binding-env-PATH=A=1 ")
}

func TestABindingUnservedByItsTypeIsNotUnbound(t *testing.T) {
	host := newHost()
	host.served["type:env"] = map[string]bool{"bind": true} // unbind not served
	host.record(t, map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "OLD"}}})
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "grant bind admit realize activate" {
		t.Errorf("the calls are %s, want no unbind from a type that does not serve it", got)
	}
}

func TestAFailureOfBindUnbindsWhatItMadeAndRecordsNothing(t *testing.T) {
	host := newHost()
	host.failKey["type:net"] = errors.New("the type refused")
	d := deployment()
	d.Bind = []Bind{
		{Key: "type:env", Input: spec.BindInput{Need: spec.BindNeed{Type: "env", Name: "PATH"}, Deployment: "web"}},
		{Key: "type:net", Input: spec.BindInput{Need: spec.BindNeed{Type: "net", Name: "web"}, Deployment: "web"}},
	}
	cmd := &Command{Host: host, Deployment: d}
	if _, _, err := cmd.Realize(context.Background(), nil); err == nil {
		t.Fatal("the realization passed")
	}
	if got := strings.Join(host.methods(), " "); got != "grant bind bind unbind" {
		t.Errorf("the calls are %s, want grant, two binds, then the first ended", got)
	}
	unbind, ok := host.calls[3].input.(spec.UnbindInput)
	if !ok || host.calls[3].key != "type:env" || unbind.Binding["env"] != "A=1" {
		t.Errorf("unbind got %s %#v", host.calls[3].key, host.calls[3].input)
	}
	if _, ok := host.records[bindings]; ok {
		t.Errorf("the bindings were recorded")
	}
}

func TestAnUnbindFailureInUndoIsReturned(t *testing.T) {
	host := newHost()
	refused := errors.New("the type refused")
	unbindErr := errors.New("cannot end")
	host.failKey["type:net"] = refused
	host.fail["unbind"] = unbindErr
	d := deployment()
	d.Bind = []Bind{
		{Key: "type:env", Input: spec.BindInput{Need: spec.BindNeed{Type: "env", Name: "PATH"}, Deployment: "web"}},
		{Key: "type:net", Input: spec.BindInput{Need: spec.BindNeed{Type: "net", Name: "web"}, Deployment: "web"}},
	}
	cmd := &Command{Host: host, Deployment: d}
	_, _, err := cmd.Realize(context.Background(), nil)
	if !errors.Is(err, refused) || !errors.Is(err, unbindErr) {
		t.Fatalf("the error is %v, want both the refused bind and the unbind error", err)
	}
	if got := strings.Join(host.methods(), " "); got != "grant bind bind unbind" {
		t.Errorf("the calls are %s", got)
	}
}

func TestAChangedBindingMadeBeforeAFailureIsEnded(t *testing.T) {
	host := newHost()
	host.record(t, map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "OLD"}}})
	host.outputs["admit"] = json.RawMessage(`{"diagnostic":[{"severity":"error","message":"bad"}]}`)
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err == nil {
		t.Fatal("the realization passed")
	}
	if got := strings.Join(host.methods(), " "); got != "grant bind admit unbind" {
		t.Errorf("the calls are %s, want the changed binding ended by its new value", got)
	}
	unbind, ok := host.calls[3].input.(spec.UnbindInput)
	if !ok || unbind.Binding["env"] != "A=1" {
		t.Errorf("unbind got %#v, want the new binding", host.calls[3].input)
	}
	var after map[spec.Name]held
	if err := json.Unmarshal(host.records[bindings], &after); err != nil || after["binding-env-PATH"].Binding["env"] != "OLD" {
		t.Errorf("the recorded bindings are %s (%v), want the state kept as it was", host.records[bindings], err)
	}
}

func TestAnUnchangedBindingIsNotEndedOnFailure(t *testing.T) {
	host := newHost()
	host.record(t, map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "A=1"}}})
	host.outputs["admit"] = json.RawMessage(`{"diagnostic":[{"severity":"error","message":"bad"}]}`)
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err == nil {
		t.Fatal("the realization passed")
	}
	if got := strings.Join(host.methods(), " "); got != "grant bind admit" {
		t.Errorf("the calls are %s, want no unbind for a binding the state held as it is", got)
	}
}

func TestAnAdmitWithoutRevisionUsesTheDigest(t *testing.T) {
	host := newHost()
	host.outputs["admit"] = json.RawMessage(`{"diagnostic":[]}`)
	cmd := &Command{Host: host, Deployment: Deployment{Key: "kind:pod", Identity: "web"}}
	_, rev, err := cmd.Realize(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(spec.RealizeInput{Identity: "web", Binding: []spec.Binding{}})
	if rev != digest(encoded) {
		t.Errorf("the revision is %q, want the digest of the input %q", rev, digest(encoded))
	}
	activate, ok := host.calls[len(host.calls)-1].input.(spec.ActivateInput)
	if !ok || activate.Revision != rev || activate.Identity != "web" {
		t.Errorf("activate got %#v", host.calls[len(host.calls)-1].input)
	}
}

func TestAnErrorEndsTheRealizationAtItsStage(t *testing.T) {
	boom := errors.New("boom")
	old := map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "OLD"}}}
	for name, tc := range map[string]struct {
		set   func(*fakeHost)
		calls string // the calls made until the error
	}{
		"lock":                               {func(h *fakeHost) { h.failLock = boom }, ""},
		"grant":                              {func(h *fakeHost) { h.fail["grant"] = boom }, "grant"},
		"recorded":                           {func(h *fakeHost) { h.failRecorded = boom }, "grant"},
		"bind":                               {func(h *fakeHost) { h.fail["bind"] = boom }, "grant bind"},
		"admit":                              {func(h *fakeHost) { h.fail["admit"] = boom }, "grant bind admit unbind"},
		"record":                             {func(h *fakeHost) { h.failRecord = boom }, "grant bind admit"},
		"record of the uses that go without": {func(h *fakeHost) { h.failRecord, h.failOnly = boom, without }, "grant bind admit"},
		"realize":                            {func(h *fakeHost) { h.fail["realize"] = boom }, "grant bind admit realize"},
		"ready":                              {func(h *fakeHost) { h.failReady = boom }, "grant bind admit realize"},
		"activate":                           {func(h *fakeHost) { h.fail["activate"] = boom }, "grant bind admit realize activate"},
		"no start for grant":                 {func(h *fakeHost) { h.failServes = map[string]error{"grant": boom} }, ""},
		"no start for bind":                  {func(h *fakeHost) { h.failServes = map[string]error{"bind": boom} }, "grant"},
		"no start for admit":                 {func(h *fakeHost) { h.failServes = map[string]error{"admit": boom} }, "grant bind unbind"},
		"no start for realize":               {func(h *fakeHost) { h.failServes = map[string]error{"realize": boom} }, "grant bind admit"},
		"no start for activate":              {func(h *fakeHost) { h.failServes = map[string]error{"activate": boom} }, "grant bind admit realize"},
		"no start for unbind": {func(h *fakeHost) {
			h.record(t, old)
			h.failServes = map[string]error{"unbind": boom}
		}, "grant bind admit"},
		"changed binding": {func(h *fakeHost) {
			h.record(t, old)
			h.fail["unbind"] = boom
		}, "grant bind admit unbind"},
		"release of the lock": {func(h *fakeHost) { h.releaseErr = boom }, "grant bind admit realize activate"},
	} {
		t.Run(name, func(t *testing.T) {
			host := newHost()
			tc.set(host)
			cmd := &Command{Host: host, Deployment: deployment()}
			if _, _, err := cmd.Realize(context.Background(), nil); !errors.Is(err, boom) {
				t.Fatalf("the error is %v, want boom", err)
			}
			if got := strings.Join(host.methods(), " "); got != tc.calls {
				t.Errorf("the calls are %q, want %q", got, tc.calls)
			}
			if host.locked != host.unlocked {
				t.Errorf("the lock was taken %d times and released %d times", host.locked, host.unlocked)
			}
		})
	}
}

func TestTransitionToAbsentEndsTheBindingsFirst(t *testing.T) {
	host := newHost()
	host.record(t, map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "A=1"}}})
	cmd := &Command{Host: host, Deployment: deployment()}
	if err := cmd.Transition(context.Background(), "absent"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "unbind transition end" {
		t.Errorf("the calls are %s, want unbind before the transition and the leases ended after it", got)
	}
	var after map[spec.Name]held
	if err := json.Unmarshal(host.records[bindings], &after); err != nil || len(after) != 0 {
		t.Errorf("the recorded bindings are %s (%v), want none", host.records[bindings], err)
	}
	if len(host.ends) != 1 || host.ends[0] != "success" {
		t.Errorf("the ends are %v, want one success", host.ends)
	}
}

func TestTransitionToAbsentWithoutRecordedBindings(t *testing.T) {
	host := newHost()
	cmd := &Command{Host: host, Deployment: deployment()}
	if err := cmd.Transition(context.Background(), "absent"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "transition end" {
		t.Errorf("the calls are %s, want transition and the leases ended", got)
	}
}

func TestTransitionToStoppedKeepsTheBindingsAndEndsTheLeases(t *testing.T) {
	host := newHost()
	host.record(t, map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "A=1"}}})
	cmd := &Command{Host: host, Deployment: deployment()}
	if err := cmd.Transition(context.Background(), "stopped"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "transition end" {
		t.Errorf("the calls are %s, want transition and the leases ended", got)
	}
	if len(host.ends) != 1 || host.ends[0] != "success" {
		t.Errorf("the ends are %v, want one success", host.ends)
	}
}

func TestATransitionToRunningKeepsTheLeases(t *testing.T) {
	host := newHost()
	cmd := &Command{Host: host, Deployment: deployment()}
	if err := cmd.Transition(context.Background(), "running"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "transition" {
		t.Errorf("the calls are %s, want transition alone", got)
	}
	if len(host.ends) != 0 {
		t.Errorf("the leases ended on a transition to running: %v", host.ends)
	}
}

func TestATransitionWithoutTheMethodIsRefused(t *testing.T) {
	host := newHost()
	host.served["kind:pod"] = map[string]bool{}
	recorded := map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "A=1"}}}
	host.record(t, recorded)
	cmd := &Command{Host: host, Deployment: deployment()}
	for _, to := range []string{"running", "absent"} {
		if err := cmd.Transition(context.Background(), to); err == nil || !strings.Contains(err.Error(), "no such method") {
			t.Fatalf("to %s: the error is %v, want unmet", to, err)
		}
		if len(host.calls) != 0 {
			t.Errorf("to %s: the calls are %v, want none — the bindings are ended only for a move to absent", to, host.methods())
		}
		var still map[spec.Name]held
		if err := json.Unmarshal(host.records[bindings], &still); err != nil || len(still) != 1 {
			t.Errorf("to %s: the recorded bindings are %s, want them kept", to, host.records[bindings])
		}
	}
}

func TestARealizationWithNothingGrantedClearsTheGrantedRecord(t *testing.T) {
	host := newHost()
	old, _ := json.Marshal(grantedItems{Item: []spec.GrantItem{{Need: "old", Grant: spec.Opaque{"x": 1}}}})
	host.records[grants] = old
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := string(host.records[grants]); got != `{"item":[]}` {
		t.Errorf("the granted record is %s, want the empty object", got)
	}
}

// TestABindingBelongsToTheNodeThatWritesItsNeed (D-CAP-4, D-CAP-11, D-REF-6): `bind` and `unbind` go to the plugin of its project.
func TestABindingBelongsToTheNodeThatWritesItsNeed(t *testing.T) {
	host := newHost()
	d := deployment()
	d.Bind[0].By = "lib.tool"
	if _, _, err := (&Command{Host: host, Deployment: d}).Realize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if err := (&Command{Host: host, Deployment: d}).Transition(context.Background(), "absent"); err != nil {
		t.Fatal(err)
	}
	for i, c := range slices.DeleteFunc(slices.Clone(host.calls), func(c call) bool { return c.key == "lease" }) {
		if want := map[bool]spec.Ref{true: "lib.tool", false: "web"}[c.key == "type:env"]; host.by[i] != want {
			t.Errorf("%s of %s is by %q, want %q", c.method, c.key, host.by[i], want)
		}
	}
	slices.Sort(host.asked)
	if got := slices.Compact(host.asked); !slices.Equal(got, []string{"kind:pod web", "type:env lib.tool"}) {
		t.Errorf("who serves was asked of %q", got)
	}
}

// TestARealizationRecordsTheUsesThatGoWithout (D-CAP-3): each with its node, and none once each is set.
func TestARealizationRecordsTheUsesThatGoWithout(t *testing.T) {
	host := newHost()
	d := deployment()
	host.outputs["grant"] = json.RawMessage(`{"item":[{"need":"gpu","grant":{}}]}`)
	for _, c := range []struct {
		without, granted []Without
		want             string
	}{
		{[]Without{{Type: "env", Name: "TOKEN", Node: "lib.tool"}}, nil, `{"use":[{"type":"env","name":"TOKEN","node":"lib.tool"}]}`},
		{nil, []Without{{Type: "gpu", Node: "web"}, {Type: "device", Name: "kvm", Node: "lib.tool"}}, `{"use":[{"type":"device","name":"kvm","node":"lib.tool"}]}`},
		{nil, nil, `{"use":[]}`},
	} {
		d.Without, d.Granted = c.without, c.granted
		if _, _, err := (&Command{Host: host, Deployment: d}).Realize(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		if got := string(host.records[without]); got != c.want {
			t.Errorf("the record is %s, want %s", got, c.want)
		}
	}
}

func TestATransitionStopsAtItsError(t *testing.T) {
	boom := errors.New("boom")
	recorded := map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "A=1"}}}
	for name, tc := range map[string]struct {
		set   func(*fakeHost)
		to    string
		calls string
	}{
		"lock":     {func(h *fakeHost) { h.failLock = boom }, "absent", ""},
		"recorded": {func(h *fakeHost) { h.record(t, recorded); h.failRecorded = boom }, "absent", ""},
		"unbind":   {func(h *fakeHost) { h.record(t, recorded); h.fail["unbind"] = boom }, "absent", "unbind"},
		"no start": {func(h *fakeHost) { h.failServes = map[string]error{"transition": boom} }, "absent", ""},
		"no start of the type": {func(h *fakeHost) {
			h.record(t, recorded)
			h.failServes = map[string]error{"unbind": boom}
		}, "absent", ""},
		"record":     {func(h *fakeHost) { h.record(t, recorded); h.failRecord = boom }, "absent", "unbind"},
		"transition": {func(h *fakeHost) { h.fail["transition"] = boom }, "absent", "transition"},
		"end":        {func(h *fakeHost) { h.failEnd = boom }, "stopped", "transition end"},
		"release":    {func(h *fakeHost) { h.releaseErr = boom }, "stopped", "transition end"},
	} {
		t.Run(name, func(t *testing.T) {
			host := newHost()
			tc.set(host)
			cmd := &Command{Host: host, Deployment: deployment()}
			if err := cmd.Transition(context.Background(), tc.to); !errors.Is(err, boom) {
				t.Fatalf("the error is %v, want boom", err)
			}
			if got := strings.Join(host.methods(), " "); got != tc.calls {
				t.Errorf("the calls are %q, want %q", got, tc.calls)
			}
			if host.locked != host.unlocked {
				t.Errorf("the lock was taken %d times and released %d times", host.locked, host.unlocked)
			}
		})
	}
}

func TestRealizeAnswersItsPlaceAndHandsOnTheArms(t *testing.T) {
	host := newHost()
	host.arms = map[string][][]byte{"realize": {[]byte(`{"chunk":{"stream":"stdout"}}`)}}
	var got []string
	cmd := &Command{Host: host, Deployment: deployment()}
	out, _, err := cmd.Realize(context.Background(), func(arm []byte) error { got = append(got, string(arm)); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if out.Venue["address"] != "10.0.0.2" {
		t.Errorf("the answer is %#v, want the venue", out)
	}
	if len(got) != 1 || got[0] != `{"chunk":{"stream":"stdout"}}` {
		t.Errorf("the arms are %v", got)
	}
}

func TestAnArmThatCannotBeSentEndsTheRealization(t *testing.T) {
	host := newHost()
	host.arms = map[string][][]byte{"realize": {[]byte(`{"chunk":1}`)}}
	boom := errors.New("boom")
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), func([]byte) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("the error is %v", err)
	}
	if got := strings.Join(host.methods(), " "); got != "grant bind admit realize" {
		t.Errorf("the calls are %s, want nothing after the failed arm", got)
	}
}

func TestAnUnreadableAnswerOfGrantOrCaptureIsAnError(t *testing.T) {
	host := newHost()
	host.outputs["grant"] = json.RawMessage(`not json`)
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "grant of web") {
		t.Errorf("grant: the error is %v", err)
	}
	host = newHost()
	host.served["kind:pod"]["capture"] = true
	host.outputs["capture"] = json.RawMessage(`not json`)
	cmd = &Command{Host: host, Deployment: deployment()}
	if _, err := cmd.Capture(context.Background(), "filesystem", nil); err == nil || !strings.Contains(err.Error(), "capture of web") {
		t.Errorf("capture: the error is %v", err)
	}
}

func TestCaptureTakesACaptureAndAnswersItsArtifact(t *testing.T) {
	host := newHost()
	host.served["kind:pod"]["capture"] = true
	host.outputs["capture"] = json.RawMessage(`{"process":"sha256:p"}`)
	host.arms = map[string][][]byte{"capture": {[]byte(`{"chunk":1}`)}}
	var got []string
	cmd := &Command{Host: host, Deployment: deployment()}
	out, err := cmd.Capture(context.Background(), "process", func(arm []byte) error { got = append(got, string(arm)); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if out.Process != "sha256:p" {
		t.Errorf("the capture answers %#v", out)
	}
	want := spec.CaptureInput{Identity: "web", Body: spec.Opaque{"description": "The web."}, Reference: map[string]spec.Resolved{"box": {Kind: "candy", Digest: "sha256:box"}}, Capture: "process"}
	if in, ok := host.calls[0].input.(spec.CaptureInput); !ok || !reflect.DeepEqual(in, want) || host.calls[0].key != "kind:pod" || len(got) != 1 {
		t.Errorf("capture got %s %#v, arms %v", host.calls[0].key, host.calls[0].input, got)
	}
	if host.locked != 1 || host.unlocked != 1 {
		t.Errorf("the lock was taken %d times and released %d times", host.locked, host.unlocked)
	}
}

func TestRestoreReturnsToACaptureUnderTheLock(t *testing.T) {
	host := newHost()
	host.served["kind:pod"]["restore"] = true
	cmd := &Command{Host: host, Deployment: deployment()}
	artifact := spec.WireArtifactRef{Form: "image", Digest: "sha256:cap"}
	if err := cmd.Restore(context.Background(), artifact, "sha256:p", nil); err != nil {
		t.Fatal(err)
	}
	want := spec.RestoreInput{Identity: "web", Body: spec.Opaque{"description": "The web."}, Reference: map[string]spec.Resolved{"box": {Kind: "candy", Digest: "sha256:box"}}, Artifact: artifact, Process: "sha256:p"}
	if in, ok := host.calls[0].input.(spec.RestoreInput); !ok || !reflect.DeepEqual(in, want) || host.calls[0].method != "restore" {
		t.Errorf("restore got %s %#v", host.calls[0].method, host.calls[0].input)
	}
	if host.locked != 1 || host.unlocked != 1 {
		t.Errorf("the lock was taken %d times and released %d times", host.locked, host.unlocked)
	}
}

func TestCaptureAndRestoreAreRefusedWhereTheDriverHasNoSuchMethod(t *testing.T) {
	host := newHost()
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, err := cmd.Capture(context.Background(), "filesystem", nil); err == nil || !strings.Contains(err.Error(), "no such method") {
		t.Errorf("capture: the error is %v", err)
	}
	if err := cmd.Restore(context.Background(), spec.WireArtifactRef{}, "", nil); err == nil || !strings.Contains(err.Error(), "no such method") {
		t.Errorf("restore: the error is %v", err)
	}
	if len(host.calls) != 0 {
		t.Errorf("the calls are %v, want none", host.methods())
	}
}

func TestCaptureAndRestoreStopAtTheirError(t *testing.T) {
	boom := errors.New("boom")
	for name, tc := range map[string]struct {
		set func(*fakeHost)
		run func(*Command) error
	}{
		"capture lock":         {func(h *fakeHost) { h.served["kind:pod"]["capture"] = true; h.failLock = boom }, func(c *Command) error { _, err := c.Capture(context.Background(), "filesystem", nil); return err }},
		"no start for capture": {func(h *fakeHost) { h.failServes = map[string]error{"capture": boom} }, func(c *Command) error { _, err := c.Capture(context.Background(), "filesystem", nil); return err }},
		"no start for restore": {func(h *fakeHost) { h.failServes = map[string]error{"restore": boom} }, func(c *Command) error { return c.Restore(context.Background(), spec.WireArtifactRef{}, "", nil) }},
		"capture call":         {func(h *fakeHost) { h.served["kind:pod"]["capture"] = true; h.fail["capture"] = boom }, func(c *Command) error { _, err := c.Capture(context.Background(), "filesystem", nil); return err }},
		"capture release": {func(h *fakeHost) {
			h.served["kind:pod"]["capture"] = true
			h.releaseErr = boom
			h.outputs["capture"] = json.RawMessage(`{}`)
		}, func(c *Command) error { _, err := c.Capture(context.Background(), "filesystem", nil); return err }},
		"restore lock":    {func(h *fakeHost) { h.served["kind:pod"]["restore"] = true; h.failLock = boom }, func(c *Command) error { return c.Restore(context.Background(), spec.WireArtifactRef{}, "", nil) }},
		"restore call":    {func(h *fakeHost) { h.served["kind:pod"]["restore"] = true; h.fail["restore"] = boom }, func(c *Command) error { return c.Restore(context.Background(), spec.WireArtifactRef{}, "", nil) }},
		"restore release": {func(h *fakeHost) { h.served["kind:pod"]["restore"] = true; h.releaseErr = boom }, func(c *Command) error { return c.Restore(context.Background(), spec.WireArtifactRef{}, "", nil) }},
	} {
		t.Run(name, func(t *testing.T) {
			host := newHost()
			tc.set(host)
			if err := tc.run(&Command{Host: host, Deployment: deployment()}); !errors.Is(err, boom) {
				t.Fatalf("the error is %v, want boom", err)
			}
			if host.locked != host.unlocked {
				t.Errorf("the lock was taken %d times and released %d times", host.locked, host.unlocked)
			}
		})
	}
}

// lockedHost takes a real file lock for the deployment, as core's lockDeployment does (D-DEP-4), and on every call
// and ready check tries a second lock of the same deployment as another command would.
type lockedHost struct {
	*fakeHost
	path    string
	probed  []string
	refused map[string]bool
}

func newLockedHost(t *testing.T) *lockedHost {
	host := &lockedHost{fakeHost: newHost(), path: filepath.Join(t.TempDir(), "deployment.lock"), refused: map[string]bool{}}
	host.served["kind:pod"]["capture"] = true
	host.outputs["capture"] = json.RawMessage(`{}`)
	host.outputs["restore"] = json.RawMessage(`{}`)
	host.served["kind:pod"]["restore"] = true
	return host
}

func (l *lockedHost) Lock(spec.Ref) (func() error, error) {
	return lock.AcquireFileLock(l.path, false)
}

// probe records whether a second holder of the deployment's lock is refused now.
func (l *lockedHost) probe(where string) {
	l.probed = append(l.probed, where)
	if release, err := lock.AcquireFileLock(l.path, false); err != nil {
		l.refused[where] = true
	} else {
		_ = release()
	}
}

func (l *lockedHost) Call(ctx context.Context, key spec.Key, by spec.Ref, method string, identity spec.Ref, input any) (json.RawMessage, error) {
	l.probe(method)
	return l.fakeHost.Call(ctx, key, by, method, identity, input)
}

func (l *lockedHost) Arms(ctx context.Context, key spec.Key, method string, identity spec.Ref, input any, send func(arm []byte) error) (json.RawMessage, error) {
	l.probe(method)
	return l.fakeHost.Arms(ctx, key, method, identity, input, send)
}

func (l *lockedHost) Ready(ctx context.Context, identity spec.Ref, venue spec.VenueOutput) error {
	l.probe("ready")
	return l.fakeHost.Ready(ctx, identity, venue)
}

func TestTheDeploymentLockIsHeldForTheWholeCommand(t *testing.T) {
	host := newLockedHost(t)
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Transition(context.Background(), "stopped"); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.Capture(context.Background(), "filesystem", nil); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Restore(context.Background(), spec.WireArtifactRef{}, "", nil); err != nil {
		t.Fatal(err)
	}
	for _, where := range []string{"grant", "bind", "admit", "realize", "activate", "ready", "transition", "capture", "restore"} {
		if !host.refused[where] {
			t.Errorf("the lock was not held during %s: %v", where, host.probed)
		}
	}
	release, err := lock.AcquireFileLock(host.path, false)
	if err != nil {
		t.Fatalf("the lock is still held after the commands: %v", err)
	}
	if err := release(); err != nil {
		t.Errorf("the lock is not released: %v", err)
	}
}
