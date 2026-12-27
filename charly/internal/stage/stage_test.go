package stage

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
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
	failLock     error
	failRecorded error
	failRecord   error
	failReady    error
	releaseErr   error
	arms         map[string][][]byte // the arms a streaming method sends, as #Stream JSON
	calls        []call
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

func (f *fakeHost) Serves(key spec.Key, method string) bool { return f.served[key][method] }

func (f *fakeHost) Call(_ context.Context, key spec.Key, method string, _ spec.Ref, input any) (json.RawMessage, error) {
	f.calls = append(f.calls, call{key, method, input})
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
	raw, err := f.Call(ctx, key, method, identity, input)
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

func (f *fakeHost) Lock(spec.Ref) (func() error, error) {
	if f.failLock != nil {
		return nil, f.failLock
	}
	f.locked++
	return func() error { f.unlocked++; return f.releaseErr }, nil
}

func (f *fakeHost) Ready(_ context.Context, _ spec.Ref, _ spec.VenueOutput) error {
	f.ready++
	return f.failReady
}

func (f *fakeHost) Record(_ spec.Ref, name spec.Name, value any) error {
	if f.failRecord != nil {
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

func deployment() Deployment {
	return Deployment{
		Key:      "kind:pod",
		Identity: "web",
		Body:     spec.Opaque{"description": "The web."},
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
	_, rev, err := cmd.Realize(context.Background(), nil)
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
		"lock":     {func(h *fakeHost) { h.failLock = boom }, ""},
		"grant":    {func(h *fakeHost) { h.fail["grant"] = boom }, "grant"},
		"recorded": {func(h *fakeHost) { h.failRecorded = boom }, "grant"},
		"bind":     {func(h *fakeHost) { h.fail["bind"] = boom }, "grant bind"},
		"admit":    {func(h *fakeHost) { h.fail["admit"] = boom }, "grant bind admit unbind"},
		"record":   {func(h *fakeHost) { h.failRecord = boom }, "grant bind admit"},
		"realize":  {func(h *fakeHost) { h.fail["realize"] = boom }, "grant bind admit realize"},
		"ready":    {func(h *fakeHost) { h.failReady = boom }, "grant bind admit realize"},
		"activate": {func(h *fakeHost) { h.fail["activate"] = boom }, "grant bind admit realize activate"},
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
	if got := strings.Join(host.methods(), " "); got != "unbind transition" {
		t.Errorf("the calls are %s, want unbind before the transition", got)
	}
	var after map[spec.Name]held
	if err := json.Unmarshal(host.records[bindings], &after); err != nil || len(after) != 0 {
		t.Errorf("the recorded bindings are %s (%v), want none", host.records[bindings], err)
	}
}

func TestTransitionToAbsentWithoutRecordedBindings(t *testing.T) {
	host := newHost()
	cmd := &Command{Host: host, Deployment: deployment()}
	if err := cmd.Transition(context.Background(), "absent"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "transition" {
		t.Errorf("the calls are %s, want transition alone", got)
	}
}

func TestTransitionToStoppedKeepsTheBindings(t *testing.T) {
	host := newHost()
	host.record(t, map[spec.Name]held{"binding-env-PATH": {Key: "type:env", Binding: spec.Binding{"env": "A=1"}}})
	cmd := &Command{Host: host, Deployment: deployment()}
	if err := cmd.Transition(context.Background(), "stopped"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(host.methods(), " "); got != "transition" {
		t.Errorf("the calls are %s, want transition alone", got)
	}
}

func TestTransitionWithoutAServedTransition(t *testing.T) {
	host := newHost()
	host.served["kind:pod"] = map[string]bool{}
	cmd := &Command{Host: host, Deployment: deployment()}
	if err := cmd.Transition(context.Background(), "running"); err != nil {
		t.Fatal(err)
	}
	if len(host.calls) != 0 {
		t.Errorf("the calls are %v, want none", host.methods())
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
		"lock":       {func(h *fakeHost) { h.failLock = boom }, "absent", ""},
		"recorded":   {func(h *fakeHost) { h.record(t, recorded); h.failRecorded = boom }, "absent", ""},
		"unbind":     {func(h *fakeHost) { h.record(t, recorded); h.fail["unbind"] = boom }, "absent", "unbind"},
		"record":     {func(h *fakeHost) { h.record(t, recorded); h.failRecord = boom }, "absent", "unbind"},
		"transition": {func(h *fakeHost) { h.fail["transition"] = boom }, "absent", "transition"},
		"release":    {func(h *fakeHost) { h.releaseErr = boom }, "stopped", "transition"},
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

// lockedHost takes a real file lock for the deployment, as core's lockDeployment does (D-DEP-4), and on the first
// change tries a second lock of the same deployment as another command would.
type lockedHost struct {
	*fakeHost
	path    string
	probed  bool
	refused bool
}

func (l *lockedHost) Lock(spec.Ref) (func() error, error) {
	return lock.AcquireFileLock(l.path, false)
}

func (l *lockedHost) Call(ctx context.Context, key spec.Key, method string, identity spec.Ref, input any) (json.RawMessage, error) {
	if method == "grant" && !l.probed {
		l.probed = true
		if release, err := lock.AcquireFileLock(l.path, false); err != nil {
			l.refused = true
		} else {
			_ = release()
		}
	}
	return l.fakeHost.Call(ctx, key, method, identity, input)
}

func TestTheDeploymentLockIsHeldForTheWholeCommand(t *testing.T) {
	host := &lockedHost{fakeHost: newHost(), path: filepath.Join(t.TempDir(), "deployment.lock")}
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if !host.probed || !host.refused {
		t.Errorf("a second lock was not refused while the command held it (probed=%v refused=%v)", host.probed, host.refused)
	}
	release, err := lock.AcquireFileLock(host.path, false)
	if err != nil {
		t.Fatalf("the lock is still held after the command: %v", err)
	}
	if err := release(); err != nil {
		t.Errorf("the lock is not released: %v", err)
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
	in, ok := host.calls[0].input.(spec.CaptureInput)
	if !ok || in.Capture != "process" || in.Identity != "web" || host.calls[0].key != "kind:pod" || len(got) != 1 {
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
	if err := cmd.Restore(context.Background(), spec.ArtifactRef{}, "sha256:p", nil); err != nil {
		t.Fatal(err)
	}
	in, ok := host.calls[0].input.(spec.RestoreInput)
	if !ok || in.Process != "sha256:p" || in.Identity != "web" || host.calls[0].method != "restore" {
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
	if err := cmd.Restore(context.Background(), spec.ArtifactRef{}, "", nil); err == nil || !strings.Contains(err.Error(), "no such method") {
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
		"capture lock": {func(h *fakeHost) { h.served["kind:pod"]["capture"] = true; h.failLock = boom }, func(c *Command) error { _, err := c.Capture(context.Background(), "filesystem", nil); return err }},
		"capture call": {func(h *fakeHost) { h.served["kind:pod"]["capture"] = true; h.fail["capture"] = boom }, func(c *Command) error { _, err := c.Capture(context.Background(), "filesystem", nil); return err }},
		"capture release": {func(h *fakeHost) {
			h.served["kind:pod"]["capture"] = true
			h.releaseErr = boom
			h.outputs["capture"] = json.RawMessage(`{}`)
		}, func(c *Command) error { _, err := c.Capture(context.Background(), "filesystem", nil); return err }},
		"restore lock":    {func(h *fakeHost) { h.served["kind:pod"]["restore"] = true; h.failLock = boom }, func(c *Command) error { return c.Restore(context.Background(), spec.ArtifactRef{}, "", nil) }},
		"restore call":    {func(h *fakeHost) { h.served["kind:pod"]["restore"] = true; h.fail["restore"] = boom }, func(c *Command) error { return c.Restore(context.Background(), spec.ArtifactRef{}, "", nil) }},
		"restore release": {func(h *fakeHost) { h.served["kind:pod"]["restore"] = true; h.releaseErr = boom }, func(c *Command) error { return c.Restore(context.Background(), spec.ArtifactRef{}, "", nil) }},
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
