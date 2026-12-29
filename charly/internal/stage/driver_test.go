package stage

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// driverRecords keeps what is recorded of drivers, by deployment, and refuses it for one.
type driverRecords struct {
	Host
	got    []string
	refuse spec.Ref
}

var errRecord = errors.New("no room")

func (h *driverRecords) Record(identity spec.Ref, name spec.Name, value any) error {
	if name != DriverRecord {
		return h.Host.Record(identity, name, value)
	}
	if identity == h.refuse {
		return errRecord
	}
	raw, err := json.Marshal(value)
	h.got = append(h.got, string(identity)+" "+string(raw))
	return err
}

// The driver that realized a deployment is recorded with its state, and one that did not realize it is not (D-DRV-1).
func TestTheDriverThatRealizedADeploymentIsRecorded(t *testing.T) {
	host := &driverRecords{Host: newHost()}
	if _, _, err := (&Command{Host: host, Deployment: deployment()}).Realize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{`web {"pod":"podman"}`}; !slices.Equal(host.got, want) {
		t.Errorf("recorded %q, want %q", host.got, want)
	}
	failing := newHost()
	failing.fail["realize"] = errRecord
	host = &driverRecords{Host: failing}
	if _, _, err := (&Command{Host: host, Deployment: deployment()}).Realize(context.Background(), nil); err == nil || len(host.got) != 0 {
		t.Errorf("a realization that failed: %v, recorded %q", err, host.got)
	}
	host = &driverRecords{Host: newHost(), refuse: "web"}
	if _, _, err := (&Command{Host: host, Deployment: deployment()}).Realize(context.Background(), nil); !errors.Is(err, errRecord) {
		t.Errorf("a record that is refused: %v", err)
	}
}

// Once a deployment is absent its next realization takes the selection again, and not before (D-DRV-1).
func TestOnlyAnAbsentDeploymentForgetsItsDriver(t *testing.T) {
	for to, want := range map[string][]string{"running": nil, "stopped": nil, "absent": {`web {}`}} {
		host := &driverRecords{Host: newHost()}
		if err := (&Command{Host: host, Deployment: deployment()}).Transition(context.Background(), to); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(host.got, want) {
			t.Errorf("to %s: recorded %q, want %q", to, host.got, want)
		}
	}
	failing := newHost()
	failing.fail["transition"] = errRecord
	host := &driverRecords{Host: failing}
	if err := (&Command{Host: host, Deployment: deployment()}).Transition(context.Background(), "absent"); err == nil || len(host.got) != 0 {
		t.Errorf("a removal that failed: %v, recorded %q", err, host.got)
	}
	host = &driverRecords{Host: newHost(), refuse: "web"}
	if err := (&Command{Host: host, Deployment: deployment()}).Transition(context.Background(), "absent"); !errors.Is(err, errRecord) {
		t.Errorf("a record that is refused: %v", err)
	}
}

// A volume is a deployment of its own: its driver is recorded once it is realized, and forgotten once it is absent.
func TestTheDriverOfAVolumeIsRecordedAndForgotten(t *testing.T) {
	m := Mounted{Mount: "data", Identity: "web.data", Inner: true}
	command := func(h Host) *Command {
		return &Command{Host: h, Deployment: Deployment{Identity: "web", Mounted: []Mounted{m}}}
	}
	host := &driverRecords{Host: &volumeHost{place: `{"volume":{"directory":"/v"}}`}}
	if _, err := command(host).realizeVolumes(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := command(host).move(t.Context(), m, "stopped"); err != nil {
		t.Fatal(err)
	}
	if err := command(host).move(t.Context(), m, "absent"); err != nil {
		t.Fatal(err)
	}
	if want := []string{`web.data {"volume":"volume"}`, `web.data {}`}; !slices.Equal(host.got, want) {
		t.Errorf("recorded %q, want %q", host.got, want)
	}
	refusing := &driverRecords{Host: &volumeHost{place: `{"volume":{"directory":"/v"}}`}, refuse: "web.data"}
	if _, err := command(refusing).realizeVolumes(t.Context()); err == nil || !strings.Contains(err.Error(), "no room") {
		t.Errorf("a record that is refused: %v", err)
	}
}

// A volume whose driver cannot be told is realized by none (D-DRV-1).
func TestAVolumeWithoutADriverIsNotRealized(t *testing.T) {
	host := &volumeHost{fail: "driver"}
	cmd := &Command{Host: host, Deployment: Deployment{Identity: "web", Mounted: []Mounted{{Mount: "data", Identity: "shared"}}}}
	if _, err := cmd.realizeVolumes(t.Context()); err == nil || !strings.Contains(err.Error(), "volume shared: the driver failed") || slices.Contains(host.called, "realize shared") {
		t.Errorf("%v, asked %q", err, host.called)
	}
}
