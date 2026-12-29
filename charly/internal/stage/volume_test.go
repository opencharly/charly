package stage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// volumeHost answers the volume driver's methods and keeps the state, and fails where a test says so.
type volumeHost struct {
	Host
	place  string // the #RealizeOutput of a volume
	fail   string // the call that fails: "realize", "transition", "record", "recorded" or "driver"
	state  map[spec.Name]json.RawMessage
	called []string
}

var errVolume = errors.New("the driver failed")

func (h *volumeHost) Driver(context.Context, spec.Ref) (spec.SelectedDriver, error) {
	if h.fail == "driver" {
		return nil, errVolume
	}
	return spec.SelectedDriver{"volume": "volume"}, nil
}

// Await records the lock of a volume beside the calls made under it.
func (h *volumeHost) Await(id spec.Ref) (func() error, error) {
	if h.fail == "lock" {
		return nil, errVolume
	}
	h.called = append(h.called, "lock "+string(id))
	return func() error { h.called = append(h.called, "unlock "+string(id)); return nil }, nil
}

func (h *volumeHost) Arms(_ context.Context, _ spec.Key, method string, id spec.Ref, _ any, _ func([]byte) error) (json.RawMessage, error) {
	h.called = append(h.called, method+" "+string(id))
	if h.fail == method {
		return nil, errVolume
	}
	return json.RawMessage(h.place), nil
}

func (h *volumeHost) Call(_ context.Context, key spec.Key, by spec.Ref, method string, id spec.Ref, input any) (json.RawMessage, error) {
	if by != id {
		return nil, fmt.Errorf("%s of %s is asked for %s", method, id, by)
	}
	to := ""
	if in, ok := input.(spec.TransitionInput); ok {
		to = " " + in.To
	}
	h.called = append(h.called, method+" "+string(id)+to)
	if h.fail == method || h.fail == "volume "+method && key == VolumeKey {
		return nil, errVolume
	}
	return json.RawMessage(`{}`), nil
}

func (h *volumeHost) Record(_ spec.Ref, name spec.Name, value any) error {
	if h.fail == "record" {
		return errVolume
	}
	raw, err := json.Marshal(value)
	if h.state == nil {
		h.state = map[spec.Name]json.RawMessage{}
	}
	h.state[name] = raw
	return err
}

func (h *volumeHost) Recorded(_ spec.Ref, name spec.Name, into any) (bool, error) {
	if h.fail == "recorded" {
		return false, errVolume
	}
	raw, ok := h.state[name]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, into)
}

func TestTheVolumesOfADeploymentFailWhereTheDriverOrTheStateDoes(t *testing.T) {
	mounted := []Mounted{{Mount: "data", Identity: "web.data", Inner: true}}
	for _, c := range []struct{ fail, place, want string }{
		{"record", `{"volume":{"directory":"/v"}}`, "the driver failed"},
		{"lock", `{"volume":{"directory":"/v"}}`, "volume web.data: the driver failed"},
		{"realize", ``, "volume web.data: the driver failed"},
		{"", `not json`, "volume web.data: invalid character"},
		{"", `{}`, "the driver answered no place"},
		{"transition", `{"volume":{"directory":"/v"}}`, "volume web.data: the driver failed"},
	} {
		h := &volumeHost{fail: c.fail, place: c.place}
		cmd := &Command{Host: h, Deployment: Deployment{Identity: "web", Mounted: mounted}}
		if _, err := cmd.realizeVolumes(t.Context()); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %q: %v, want %q", c.fail, c.place, err, c.want)
		}
	}
	h := &volumeHost{}
	cmd := &Command{Host: h, Deployment: Deployment{Identity: "web"}}
	if places, err := cmd.realizeVolumes(t.Context()); err != nil || places != nil || h.state != nil || h.called != nil {
		t.Errorf("no mount: %v, %v, %q", places, err, h.called)
	}
}

func TestATransitionFailsWhereAVolumeOrTheStateDoes(t *testing.T) {
	recorded := map[spec.Name]json.RawMessage{volumes: json.RawMessage(`{"item":[{"mount":"data","identity":"web.data","inner":true}]}`)}
	for _, c := range []struct{ fail, to, want string }{
		{"recorded", "running", "the driver failed"},
		{"transition", "running", "volume web.data: the driver failed"},
		{"transition", "absent", "the driver failed"},
	} {
		h := &volumeHost{fail: c.fail, state: recorded}
		h.Host = servingHost{}
		cmd := &Command{Host: h, Deployment: Deployment{Key: "kind:pod", Identity: "web"}}
		if err := cmd.Transition(t.Context(), c.to); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s to %s: %v, want %q", c.fail, c.to, err, c.want)
		}
		if c.to == "running" && c.fail == "transition" && slices.Contains(h.called, "transition web running") {
			t.Error("the deployment was started although its volume was not")
		}
	}
}

// servingHost answers the parts of the Host a transition asks before it reaches the volumes.
type servingHost struct{ Host }

func (servingHost) Serves(spec.Key, spec.Ref, string) (bool, error) { return true, nil }
func (servingHost) Lock(spec.Ref) (func() error, error)             { return func() error { return nil }, nil }
func (servingHost) Await(spec.Ref) (func() error, error)            { return func() error { return nil }, nil }
func (servingHost) End(context.Context, spec.Ref) error             { return nil }

// TestAVolumeIsGivenItsReferencesAndDriver (D-DEF-3, D-DRV-1): the input of a volume's realize and transition
// carries what the volume references and the driver selected for it, and realize the venue the deployment runs in (D-VOL-8).
func TestAVolumeIsGivenItsReferencesAndDriver(t *testing.T) {
	m := Mounted{Mount: "data", Identity: "seed", Reference: map[string]spec.Resolved{"base": {Kind: "source"}}}
	h := &inputHost{}
	cmd := &Command{Host: h, Deployment: Deployment{Identity: "web", Mounted: []Mounted{m}, Parent: spec.VenueOutput{"shell": map[string]any{}}}}
	if _, err := cmd.realizeVolumes(t.Context()); err != nil {
		t.Fatal(err)
	}
	realize, ok := h.realized.(spec.RealizeInput)
	if !ok || !reflect.DeepEqual(realize.Reference, m.Reference) || realize.Driver["volume"] != "volume" || realize.Parent["shell"] == nil {
		t.Errorf("realize got %#v", h.realized)
	}
	if move, ok := h.moved.(spec.TransitionInput); !ok || !reflect.DeepEqual(move.Reference, m.Reference) {
		t.Errorf("transition got %#v", h.moved)
	}
}

type inputHost struct {
	Host
	realized, moved any
}

func (h *inputHost) Arms(_ context.Context, _ spec.Key, _ string, _ spec.Ref, input any, _ func([]byte) error) (json.RawMessage, error) {
	h.realized = input
	return json.RawMessage(`{"volume":{"directory":"/v"}}`), nil
}

func (h *inputHost) Call(_ context.Context, _ spec.Key, _ spec.Ref, _ string, _ spec.Ref, input any) (json.RawMessage, error) {
	h.moved = input
	return json.RawMessage(`{}`), nil
}

func (h *inputHost) Record(spec.Ref, spec.Name, any) error { return nil }
func (h *inputHost) Driver(context.Context, spec.Ref) (spec.SelectedDriver, error) {
	return spec.SelectedDriver{"volume": "volume"}, nil
}
func (h *inputHost) Await(spec.Ref) (func() error, error) { return func() error { return nil }, nil }

// TestAVolumeIsRealizedUnderItsOwnLock (D-VOL-4): the lock of the volume, not only of the deployment, is held
// while its driver makes it and starts it.
func TestAVolumeIsRealizedUnderItsOwnLock(t *testing.T) {
	h := &volumeHost{place: `{"volume":{"directory":"/v"}}`}
	cmd := &Command{Host: h, Deployment: Deployment{Identity: "web", Mounted: []Mounted{{Mount: "data", Identity: "shared"}}}}
	if _, err := cmd.realizeVolumes(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []string{"lock shared", "realize shared", "transition shared running", "unlock shared"}
	if !slices.Equal(h.called, want) {
		t.Errorf("asked %q, want %q", h.called, want)
	}
}

// TestAVolumeTheParentMountsIsNotRealized (D-VOL-8): its place is given, and core realizes, starts, records and
// removes nothing of it.
func TestAVolumeTheParentMountsIsNotRealized(t *testing.T) {
	m := Mounted{Mount: "data", Identity: "shared", Place: &spec.VolumePlace{Directory: "/srv"}}
	h := &volumeHost{}
	cmd := &Command{Host: h, Deployment: Deployment{Identity: "web.inner", Mounted: []Mounted{m}}}
	places, err := cmd.realizeVolumes(t.Context())
	if err != nil || places["data"].Directory != "/srv" || h.called != nil || string(h.state[volumes]) != `{"item":[]}` {
		t.Errorf("places %v, %v, asked %q, recorded %s", places, err, h.called, h.state[volumes])
	}
}

// TestAbsentClearsTheRecordAndSaysWhatFailed (D-VOL-5): a volume that cannot be removed, and a record that cannot
// be cleared, are errors, and a removal that succeeds leaves no volume recorded.
func TestAbsentClearsTheRecordAndSaysWhatFailed(t *testing.T) {
	recorded := func() map[spec.Name]json.RawMessage {
		return map[spec.Name]json.RawMessage{volumes: json.RawMessage(`{"item":[{"mount":"data","identity":"web.data","inner":true}]}`)}
	}
	for _, c := range []struct{ fail, want string }{
		{"volume transition", "volume web.data: the driver failed"},
		{"record", "the driver failed"},
		{"", ""},
	} {
		h := &volumeHost{fail: c.fail, state: recorded(), Host: servingHost{}}
		err := (&Command{Host: h, Deployment: Deployment{Key: "kind:pod", Identity: "web"}}).Transition(t.Context(), "absent")
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.fail, err, c.want)
		}
		if c.fail == "" && string(h.state[volumes]) != `{"item":[]}` {
			t.Errorf("the record after absent is %s", h.state[volumes])
		}
	}
}

// A volume that is gone and whose driver cannot be forgotten is an error: its next realization would go to the
// driver that no longer has it (D-DRV-1).
func TestAVolumeWhoseDriverCannotBeForgottenIsAnError(t *testing.T) {
	cmd := &Command{Host: &volumeHost{fail: "record"}, Deployment: Deployment{Identity: "web"}}
	if err := cmd.move(t.Context(), Mounted{Mount: "data", Identity: "web.data", Inner: true}, "absent"); !errors.Is(err, errVolume) {
		t.Errorf("the move is %v", err)
	}
}
