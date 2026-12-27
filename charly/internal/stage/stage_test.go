package stage

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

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
	served   map[spec.Key]map[string]bool
	outputs  map[string]json.RawMessage
	fail     map[string]error
	calls    []call
	records  map[spec.Name]json.RawMessage
	locked   int
	unlocked int
	ready    int
}

func newHost() *fakeHost {
	return &fakeHost{
		served: map[spec.Key]map[string]bool{
			"kind:pod": {"grant": true, "admit": true, "realize": true, "activate": true, "transition": true},
			"type:env": {"bind": true, "unbind": true},
		},
		outputs: map[string]json.RawMessage{
			"bind":    json.RawMessage(`{"binding":{"env":"A=1"}}`),
			"admit":   json.RawMessage(`{"revision":"sha256:abcd","diagnostic":[]}`),
			"realize": json.RawMessage(`{"venue":{"address":"10.0.0.2"}}`),
		},
		fail:    map[string]error{},
		records: map[spec.Name]json.RawMessage{},
	}
}

func (f *fakeHost) Serves(key spec.Key, method string) bool { return f.served[key][method] }

func (f *fakeHost) Call(_ context.Context, key spec.Key, method string, _ spec.Ref, input any) (json.RawMessage, error) {
	f.calls = append(f.calls, call{key, method, input})
	if err := f.fail[method]; err != nil {
		return nil, err
	}
	if out, ok := f.outputs[method]; ok {
		return out, nil
	}
	return json.RawMessage(`{}`), nil
}

func (f *fakeHost) Lock(spec.Ref) (func() error, error) {
	f.locked++
	return func() error { f.unlocked++; return nil }, nil
}

func (f *fakeHost) Ready(_ context.Context, _ spec.Ref, _ spec.VenueOutput) error {
	f.ready++
	return nil
}

func (f *fakeHost) Record(_ spec.Ref, name spec.Name, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f.records[name] = raw
	return nil
}

func (f *fakeHost) Recorded(_ spec.Ref, name spec.Name, into any) (bool, error) {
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

func deployment() Deployment {
	return Deployment{
		Key:      "kind:pod",
		Identity: "web",
		Body:     spec.Opaque{"description": "The web."},
		Artifact: spec.ArtifactRef{},
		Volume:   map[string]spec.VolumePlace{"data": {Directory: "/srv/data"}},
		Reference: map[string]spec.Resolved{
			"box": {Kind: "candy", Digest: "sha256:box"},
		},
		Bind: []Bind{{
			Key:   "type:env",
			Input: spec.BindInput{Need: spec.BindNeed{Type: "env", Name: "PATH"}, Deployment: "web"},
		}},
	}
}

func TestARealizationRunsTheStagesInTheirOrder(t *testing.T) {
	host := newHost()
	cmd := &Command{Host: host, Deployment: deployment()}
	rev, err := cmd.Realize(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rev != "sha256:abcd" {
		t.Errorf("the revision is %q", rev)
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
	admit, _ := json.Marshal(host.calls[2].input)
	realize, _ := json.Marshal(host.calls[3].input)
	if string(admit) != string(realize) {
		t.Errorf("admit and realize got different inputs:\n%s\n%s", admit, realize)
	}
	if _, ok := host.records[bindings]; !ok {
		t.Errorf("the bindings were not recorded: %v", host.records)
	}
}

func TestAnErrorDiagnosticOfAdmitStopsItBeforeAnyEffect(t *testing.T) {
	host := newHost()
	host.outputs["admit"] = json.RawMessage(`{"revision":"sha256:abcd","diagnostic":[{"severity":"error","message":"the port is taken"}]}`)
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, err := cmd.Realize(context.Background()); err == nil || !strings.Contains(err.Error(), "the port is taken") {
		t.Fatalf("the error is %v", err)
	}
	for _, m := range host.methods() {
		if m == "realize" || m == "activate" {
			t.Errorf("%s ran after admit refused: %v", m, host.methods())
		}
	}
	if _, ok := host.records[bindings]; ok {
		t.Errorf("the bindings were recorded although admit refused")
	}
	if got := host.methods(); len(got) == 0 || got[len(got)-1] != "unbind" {
		t.Errorf("the binding made was not ended: %v", got)
	}
}

func TestAMethodNotServedIsNeverCalled(t *testing.T) {
	host := newHost()
	host.served["kind:pod"] = map[string]bool{"realize": true}
	host.outputs["realize"] = json.RawMessage(`{"volume":{"directory":"/srv/box"}}`)
	cmd := &Command{Host: host, Deployment: Deployment{Key: "kind:pod", Identity: "web", Artifact: spec.ArtifactRef{}}}
	rev, err := cmd.Realize(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "realize" {
		t.Errorf("the calls are %v, want realize alone", host.methods())
	}
	encoded, _ := json.Marshal(spec.RealizeInput{Identity: "web", Artifact: spec.ArtifactRef{}, Binding: []spec.Binding{}})
	if rev != digest(encoded) {
		t.Errorf("without admit the revision is %q, want the digest of the input %q", rev, digest(encoded))
	}
	if host.ready != 0 {
		t.Errorf("the ready checks ran for an answer that is no venue")
	}
}

func TestABindingWhoseProvideChangedIsUnboundBeforeRealize(t *testing.T) {
	host := newHost()
	old, _ := json.Marshal(map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "OLD"}}})
	host.records[bindings] = old
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, err := cmd.Realize(context.Background()); err != nil {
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

func TestAFailureOfBindUnbindsWhatItMadeAndRecordsNothing(t *testing.T) {
	host := newHost()
	host.fail["bind"] = errors.New("the type refused")
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, err := cmd.Realize(context.Background()); err == nil {
		t.Fatal("the realization passed")
	}
	if got := strings.Join(host.methods(), " "); got != "grant bind" {
		t.Errorf("the calls are %s, want grant then bind alone", got)
	}
	if _, ok := host.records[bindings]; ok {
		t.Errorf("the bindings were recorded")
	}
}

func TestTransitionToAbsentEndsTheBindingsFirst(t *testing.T) {
	host := newHost()
	recorded, _ := json.Marshal(map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "A=1"}}})
	host.records[bindings] = recorded
	cmd := &Command{Host: host, Deployment: deployment()}
	if err := cmd.Transition(context.Background(), "absent"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "unbind transition" {
		t.Errorf("the calls are %s, want unbind before the transition", got)
	}
	var after map[spec.Name]held
	if err := json.Unmarshal(host.records[bindings], &after); err != nil || len(after) != 0 {
		t.Errorf("the recorded bindings are %s (%v), want none", host.records[bindings], err)
	}
}

func TestTransitionToStoppedKeepsTheBindings(t *testing.T) {
	host := newHost()
	recorded, _ := json.Marshal(map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "A=1"}}})
	host.records[bindings] = recorded
	cmd := &Command{Host: host, Deployment: deployment()}
	if err := cmd.Transition(context.Background(), "stopped"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "transition" {
		t.Errorf("the calls are %s, want transition alone", got)
	}
}
