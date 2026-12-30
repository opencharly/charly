package stage

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/charly/charly/internal/publication"
	"github.com/opencharly/spec/spec"
)

// volumeHost answers the volume driver's methods and keeps the state, and fails where a test says so.
type volumeHost struct {
	Host
	place  string // the #RealizeOutput of a volume
	fail   string // the call that fails: "realize", "transition", "record", also of one name, "recorded" or "driver"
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

func (h *volumeHost) Call(_ context.Context, key spec.Key, method string, id spec.Ref, input any) (json.RawMessage, error) {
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
	if h.fail == "record" || h.fail == "record "+string(name) {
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
		{"record inside", `{"volume":{"directory":"/v"}}`, "the driver failed"},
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

// TestADeploymentStaysWhereItOrItsVolumeIs (D-DRV-1, D-VOL-8): once a driver has realized one of them there, until it is
// absent. A volume that is a node of its own is none of its own.
func TestADeploymentStaysWhereItOrItsVolumeIs(t *testing.T) {
	const own, shared = `{"item":[{"identity":"shared"},{"identity":"web.data","inner":true}]}`, `{"item":[{"identity":"shared"}]}`
	const driver, gone = `{"pod":"podman"}`, `{}`
	for name, c := range map[string]struct {
		state map[string]string
		stays bool
	}{
		"nothing was realized":  {nil, false},
		"it was":                {map[string]string{"web driver": driver}, true},
		"it is gone":            {map[string]string{"web driver": gone, "web volumes": `{"item":[]}`}, false},
		"its volume was":        {map[string]string{"web volumes": own, "web.data driver": driver}, true},
		"its volume is gone":    {map[string]string{"web volumes": own, "web.data driver": gone}, false},
		"its volume failed":     {map[string]string{"web volumes": own}, false},
		"the volume of another": {map[string]string{"web volumes": shared, "shared driver": driver}, false},
	} {
		read := func(identity spec.Ref, name spec.Name, into any) (bool, error) {
			raw, there := c.state[string(identity)+" "+string(name)]
			if !there {
				return false, nil
			}
			return true, json.Unmarshal([]byte(raw), into)
		}
		if stays, err := Stays("web", read); err != nil || stays != c.stays {
			t.Errorf("%s: %t, %v", name, stays, err)
		}
	}
	for _, broken := range []spec.Name{volumes, DriverRecord} {
		stays, err := Stays("web", func(_ spec.Ref, name spec.Name, _ any) (bool, error) {
			if name == broken {
				return false, errVolume
			}
			return false, nil
		})
		if stays || !errors.Is(err, errVolume) {
			t.Errorf("the record %s cannot be read: %t, %v", broken, stays, err)
		}
	}
}

// TestTheDriverIsRecordedWithWhatItRealized (D-DRV-1), whatever it answered: the deployment, or its volume, is there, at
// the place where it was realized.
func TestTheDriverIsRecordedWithWhatItRealized(t *testing.T) {
	h := &volumeHost{place: "not json"}
	cmd := &Command{Host: h, Deployment: Deployment{Identity: "web", Mounted: []Mounted{{Mount: "data", Identity: "web.data", Inner: true, At: spec.GrantKey{Identity: "a"}}}}}
	if _, err := cmd.realizeVolumes(t.Context()); err == nil || string(h.state[DriverRecord]) != `{"volume":"volume"}` || string(h.state[Placed]) != `{"at":{"identity":"a"}}` {
		t.Errorf("a volume: %v, recorded %s at %s", err, h.state[DriverRecord], h.state[Placed])
	}
	host := newHost()
	host.outputs["realize"] = json.RawMessage("not json")
	if _, _, err := (&Command{Host: host, Deployment: deployment()}).Realize(t.Context(), nil); err == nil || string(host.records[DriverRecord]) != `{"pod":"podman"}` {
		t.Errorf("a deployment: %v, recorded %s", err, host.records[DriverRecord])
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

func (servingHost) Serves(spec.Key, string) bool         { return true }
func (servingHost) Lock(spec.Ref) (func() error, error)  { return func() error { return nil }, nil }
func (servingHost) Await(spec.Ref) (func() error, error) { return func() error { return nil }, nil }
func (servingHost) End(context.Context, spec.Ref) error  { return nil }
func (servingHost) Take(context.Context, spec.Ref) (publication.Choice, error) {
	return publication.Choice{}, nil
}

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

func (h *inputHost) Recorded(spec.Ref, spec.Name, any) (bool, error) { return false, nil }

func (h *inputHost) Arms(_ context.Context, _ spec.Key, _ string, _ spec.Ref, input any, _ func([]byte) error) (json.RawMessage, error) {
	h.realized = input
	return json.RawMessage(`{"volume":{"directory":"/v"}}`), nil
}

func (h *inputHost) Call(_ context.Context, _ spec.Key, _ string, _ spec.Ref, input any) (json.RawMessage, error) {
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
		{"record " + string(publication.Places), "the driver failed"},
		{"", ""},
	} {
		h := &volumeHost{fail: c.fail, state: recorded(), Host: servingHost{}}
		h.state[publication.Places] = json.RawMessage(`{"127.0.0.1:41000":{"identity":"a"}}`)
		err := (&Command{Host: h, Deployment: Deployment{Key: "kind:pod", Identity: "web"}}).Transition(t.Context(), "absent")
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.fail, err, c.want)
		}
		if held := string(h.state[publication.Places]) != "{}"; held != (c.fail == "record" || c.fail == "record "+string(publication.Places)) {
			t.Errorf("%q: the places of its holds are %s", c.fail, h.state[publication.Places])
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

// A start runs the volumes the last realization mounted and no other (D-VOL-8), and the removal of the deployment takes
// every inner volume that a realization of it mounted (D-VOL-5), whatever is mounted by then.
func TestAStartRunsOnlyWhatIsMountedAndTheRemovalTakesEveryInnerVolume(t *testing.T) {
	host := newHost()
	host.served[VolumeKey] = map[string]bool{"realize": true, "transition": true}
	host.volume = `{"volume":{"directory":"/v"}}`
	cmd := &Command{Host: host, Deployment: deployment()}
	orders := Mounted{Mount: "orders", Identity: "web.orders", Inner: true}
	data := Mounted{Mount: "data", Identity: "web.data", Inner: true}
	logs := Mounted{Mount: "logs", Identity: "shared-logs"}
	realize := func(mounted ...Mounted) {
		t.Helper()
		cmd.Deployment.Mounted = mounted
		if _, _, err := cmd.Realize(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
	}
	moved := func(to, want string) {
		t.Helper()
		host.calls = nil
		if err := cmd.Transition(t.Context(), to); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range host.calls {
			if c.key == VolumeKey && c.method == "transition" {
				got = append(got, string(c.input.(spec.TransitionInput).Identity))
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s moves the volumes %q, want %q", to, got, want)
		}
	}
	realize(orders, logs)
	realize(data)
	moved("running", "web.data")
	// a realization that fails leaves the record: what ran before may still run
	host.fail["realize"] = errors.New("boom")
	cmd.Deployment.Mounted = nil
	if _, _, err := cmd.Realize(t.Context(), nil); err == nil {
		t.Fatal("the realization did not fail")
	}
	delete(host.fail, "realize")
	moved("running", "web.data")
	realize()
	moved("running", "")
	realize(orders)
	realize()
	moved("absent", "web.orders web.data")
	moved("absent", "")
}

// A realization without a mount writes a record only over one that runs volumes, and says when it cannot.
func TestARealizationWithoutMountsRecordsOverVolumesOnly(t *testing.T) {
	host := newHost()
	cmd := &Command{Host: host, Deployment: deployment()}
	if err := cmd.unmountVolumes(); err != nil {
		t.Fatal(err)
	}
	if raw, ok := host.records[volumes]; ok {
		t.Errorf("a deployment that never had a volume records %s", raw)
	}
	if err := host.Record("web", volumes, mountedVolumes{Item: []Mounted{{Mount: "data", Identity: "web.data"}}}); err != nil {
		t.Fatal(err)
	}
	host.failRecord, host.failName = errVolume, volumes
	if _, _, err := cmd.Realize(t.Context(), nil); !errors.Is(err, errVolume) {
		t.Errorf("the record cannot be written: %v", err)
	}
	host.failRecord, host.failRecorded = nil, errVolume
	if err := cmd.unmountVolumes(); !errors.Is(err, errVolume) {
		t.Errorf("the record cannot be read: %v", err)
	}
	cmd.Deployment.Mounted = []Mounted{{Mount: "data", Identity: "shared"}}
	if _, err := cmd.realizeVolumes(t.Context()); !errors.Is(err, errVolume) {
		t.Errorf("before the volumes are made: %v", err)
	}
}

// A deployment stays where it is while an inner volume it no longer mounts is still there (D-DRV-1, D-VOL-5).
func TestAFormerVolumeKeepsItsDeploymentWhereItIs(t *testing.T) {
	former := mountedVolumes{Former: []Mounted{{Mount: "data", Identity: "web.data", Inner: true}}}
	got, err := Stays("web", func(id spec.Ref, name spec.Name, into any) (bool, error) {
		switch {
		case name == DriverRecord && id == "web.data":
			return true, json.Unmarshal([]byte(`{"volume":"volume"}`), into)
		case name == volumes:
			*into.(*mountedVolumes) = former
			return true, nil
		}
		return false, nil
	})
	if err != nil || !got {
		t.Errorf("the deployment does not stay where its former volume is: %t, %v", got, err)
	}
}
