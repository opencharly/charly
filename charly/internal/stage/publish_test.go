package stage

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/opencharly/charly/charly/internal/publication"
	"github.com/opencharly/spec/spec"
)

// The steps of a choice: only a deployment that is said to run gives up its hold on what it had before.
const (
	givenUp = `publication-chosen has [old] after ""`
	claimed = `publication-claims has [both] after ""`
	sure    = `publication has [sure] after ""`
	last    = `publication-last has [new] after ""`
	stands  = `publication has [new] after ""`
	takes   = `publication-claims has [new] after ""`
	done    = `publication-chosen has [new] after "{\"state\":\"running\"}"`
)

var errSettle = errors.New("the state is full")

// TestThePortsComeBeforeWhatReadsTheBody (D-PUB-3): grant, admit and realize all get the body Publish answered.
func TestThePortsComeBeforeWhatReadsTheBody(t *testing.T) {
	host := newHost()
	host.ports = spec.Opaque{"publish": "with ports"}
	cmd := &Command{Host: host, Deployment: deployment()}
	if _, _, err := cmd.Realize(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	got := map[string]spec.Opaque{}
	for _, c := range host.calls {
		switch in := c.input.(type) {
		case spec.GrantInput:
			got["grant"] = in.Body
		case spec.AdmitInput:
			got["admit"] = in.Body
		case spec.RealizeInput:
			got["realize"] = in.Body
		}
	}
	for _, method := range []string{"grant", "admit", "realize"} {
		if got[method]["publish"] != "with ports" {
			t.Errorf("%s got %v", method, got[method])
		}
	}
	if !reflect.DeepEqual(host.settled, []string{claimed, sure, last, stands, takes, done}) {
		t.Errorf("a deployment that stands: %v", host.settled)
	}
}

// TestPortsNobodyUsesAreGivenUp: until the driver is asked to realize them, a failure leaves the deployment with what
// it had. When the driver fails it may have bound them, and once it has succeeded the deployment has them.
func TestPortsNobodyUsesAreGivenUp(t *testing.T) {
	broken := errors.New("broken")
	for _, c := range []struct {
		name string
		fail func(*fakeHost)
		want []string
	}{
		{"grant", func(h *fakeHost) { h.fail["grant"] = broken }, []string{givenUp}},
		{"claim", func(h *fakeHost) { h.failClaim = broken }, []string{givenUp}},
		{"bind", func(h *fakeHost) { h.fail["bind"] = broken }, []string{givenUp}},
		{"admit", func(h *fakeHost) { h.fail["admit"] = broken }, []string{givenUp}},
		{"settling the bindings", func(h *fakeHost) { h.failRecord = broken }, []string{givenUp}},
		{"what a start takes", func(h *fakeHost) { h.failSettle = publication.Claims }, []string{claimed, givenUp}},
		{"where it is reached", func(h *fakeHost) { h.failSettle = publication.Record }, []string{claimed, sure, givenUp}},
		{"realize", func(h *fakeHost) { h.fail["realize"] = broken }, []string{claimed, sure}},
		{"settling", func(h *fakeHost) { h.failStands, h.fail["activate"] = true, errors.New("too late") }, []string{claimed, sure, last, stands}},
		{"ready", func(h *fakeHost) { h.failReady = broken }, []string{claimed, sure, last, stands, takes}},
		{"activate", func(h *fakeHost) { h.fail["activate"] = broken }, []string{claimed, sure, last, stands, takes}},
		{"recording that it runs", func(h *fakeHost) { h.failRecord, h.failName = broken, Moved }, []string{claimed, sure, last, stands, takes}},
	} {
		host := newHost()
		grantWithLease(host)
		c.fail(host)
		_, _, err := (&Command{Host: host, Deployment: deployment()}).Realize(t.Context(), nil)
		if !errors.Is(err, broken) && !errors.Is(err, errSettle) || !reflect.DeepEqual(host.settled, c.want) {
			t.Errorf("%s: %v, settled with %v, want %v", c.name, err, host.settled, c.want)
		}
		if _, moved := host.records[Moved]; moved {
			t.Errorf("%s: a realization that failed is recorded as running", c.name)
		}
	}
	host := newHost()
	grantWithLease(host)
	host.failSettle = publication.Chosen
	if _, _, err := (&Command{Host: host, Deployment: deployment()}).Realize(t.Context(), nil); !errors.Is(err, errSettle) {
		t.Errorf("one that runs, and its hold stays: %v", err)
	}
	host = newHost()
	host.failPlace = broken
	if _, _, err := (&Command{Host: host, Deployment: deployment()}).Realize(t.Context(), nil); !errors.Is(err, broken) || len(host.calls)+len(host.settled) != 0 || host.unlocked != 1 {
		t.Errorf("no place: %v after %v, settled with %v", err, host.methods(), host.settled)
	}
	host = newHost()
	host.failPublish = broken
	if _, _, err := (&Command{Host: host, Deployment: deployment()}).Realize(t.Context(), nil); !errors.Is(err, broken) || len(host.calls) != 0 || host.unlocked != 1 || !reflect.DeepEqual(host.settled, []string{givenUp}) {
		t.Errorf("no port: %v after %v, settled with %v", err, host.methods(), host.settled)
	}
	host = newHost()
	host.fail["grant"], host.failSettle = broken, publication.Chosen
	if _, _, err := (&Command{Host: host, Deployment: deployment()}).Realize(t.Context(), nil); !errors.Is(err, broken) || !errors.Is(err, errSettle) {
		t.Errorf("a hold that cannot be given up is not said: %v", err)
	}
}

// TestTheStateItWasMovedToIsRecorded (D-DEP-11), and no port outlives the deployment.
func TestTheStateItWasMovedToIsRecorded(t *testing.T) {
	host := newHost()
	cmd := &Command{Host: host, Deployment: deployment()}
	says := func(after, state, ports string) {
		t.Helper()
		if got := string(host.records[Moved]); got != `{"state":"`+state+`"}` {
			t.Errorf("after %s: %s", after, got)
		}
		if got := string(host.records[publication.Record]); got != ports {
			t.Errorf("the ports after %s: %s, want %s", after, got, ports)
		}
	}
	const kept = `{"page":{"address":"127.0.0.1","port":40000,"mode":"auto"}}`
	host.records[publication.Record] = []byte(kept)
	if _, _, err := cmd.Realize(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	says("realize", "running", kept)
	for _, to := range []string{"stopped", "running", "absent"} {
		if err := cmd.Transition(t.Context(), to); err != nil {
			t.Fatal(err)
		}
		says(to, to, map[bool]string{true: `{}`, false: kept}[to == "absent"])
	}
	host.records[publication.Chosen] = []byte(kept) // a realization or a start that failed
	host.fail["transition"] = errors.New("broken")
	if err := cmd.Transition(t.Context(), "running"); err == nil || !strings.Contains(string(host.records[Moved]), "absent") {
		t.Errorf("a transition that failed: %v, recorded %s", err, host.records[Moved])
	}
	if got := string(host.records[publication.Chosen]); got != kept {
		t.Errorf("a driver that failed may have bound what is held: %s", got)
	}
	delete(host.fail, "transition")
	for to, settled := range map[string][]string{"running": {done}, "stopped": nil, "absent": nil} { // as its leases (D-HW-12)
		host.settled, host.records[publication.Chosen], host.records[publication.Places] = nil, []byte(kept), []byte(kept)
		err := cmd.Transition(t.Context(), to)
		ended := string(host.records[publication.Chosen])+string(host.records[publication.Places]) == `{}{}`
		if err != nil || ended != (to != "running") || !reflect.DeepEqual(host.settled, settled) {
			t.Errorf("%s: %v, its hold has ended: %t, settled with %v", to, err, ended, host.settled)
		}
	}
}

// TestAStartThatDoesNotReachItsDriverHoldsNothing: a volume does not start, so the driver has bound no port.
func TestAStartThatDoesNotReachItsDriverHoldsNothing(t *testing.T) {
	host, broken := newHost(), errors.New("broken")
	if err := host.Record("web", volumes, mountedVolumes{Item: []Mounted{{Mount: "data", Identity: "web.data"}}}); err != nil {
		t.Fatal(err)
	}
	host.failKey = map[spec.Key]error{VolumeKey: broken}
	err := (&Command{Host: host, Deployment: deployment()}).Transition(t.Context(), "running")
	if !errors.Is(err, broken) || !reflect.DeepEqual(host.settled, []string{givenUp}) {
		t.Errorf("%v, settled with %v", err, host.settled)
	}
	host.failSettle = publication.Chosen
	if err := (&Command{Host: host, Deployment: deployment()}).Transition(t.Context(), "running"); !errors.Is(err, broken) || !errors.Is(err, errSettle) {
		t.Errorf("a hold that cannot be given up is not said: %v", err)
	}
	host.settled, host.failSettle, host.failTake = nil, "", errors.New("the lock is lost")
	if err := (&Command{Host: host, Deployment: deployment()}).Transition(t.Context(), "running"); !errors.Is(err, host.failTake) || !reflect.DeepEqual(host.settled, []string{givenUp}) {
		t.Errorf("a start that got no port: %v, settled with %v", err, host.settled)
	}
}

// TestAStartHoldsAllOrNothing (D-HW-12): its ports come first, and are given up when a lease is refused.
func TestAStartHoldsAllOrNothing(t *testing.T) {
	host := newHost()
	if err := host.Record("web", claims, grantedItems{Item: []spec.GrantItem{{}}}); err != nil {
		t.Fatal(err)
	}
	host.failClaim = errors.New("another one has it")
	start := func() error {
		return (&Command{Host: host, Deployment: deployment()}).Transition(t.Context(), "running")
	}
	if err := start(); !errors.Is(err, host.failClaim) || strings.Join(host.methods(), " ") != "take claim" || !reflect.DeepEqual(host.settled, []string{givenUp}) {
		t.Errorf("a lease is refused: %v after %v, settled with %v", err, host.methods(), host.settled)
	}
	host.failTake, host.failClaim = errors.New("another one has got it"), nil
	if err := start(); !errors.Is(err, host.failTake) || len(host.claims) != 0 {
		t.Errorf("a port is refused: %v, and the leases are %v", err, host.claims)
	}
}

// TestARestoreTakesItsPorts (D-HW-12) before the driver is asked, and holds them when that fails.
func TestARestoreTakesItsPorts(t *testing.T) {
	const ended = `publication-chosen has [new] after ""`
	broken := errors.New("broken")
	for name, c := range map[string]struct {
		fails   func(*fakeHost)
		calls   string
		settled []string
	}{
		"it is restored":             {func(*fakeHost) {}, "take restore", []string{ended}},
		"another one has got a port": {func(h *fakeHost) { h.failTake = broken }, "take", []string{givenUp}},
		"the driver fails":           {func(h *fakeHost) { h.fail["restore"] = broken }, "take restore", nil},
		"the hold cannot be ended":   {func(h *fakeHost) { h.failSettle = publication.Chosen }, "take restore", []string{ended}},
	} {
		host := newHost()
		host.served["kind:pod"]["restore"], host.outputs["restore"] = true, json.RawMessage(`{}`)
		c.fails(host)
		err := (&Command{Host: host, Deployment: deployment()}).Restore(t.Context(), spec.WireArtifactRef{}, "", nil)
		if (err == nil) != (name == "it is restored") || strings.Join(host.methods(), " ") != c.calls || !reflect.DeepEqual(host.settled, c.settled) {
			t.Errorf("%s: %v after %v, settled with %q", name, err, host.methods(), host.settled)
		}
	}
}

// TestARemovedDeploymentHasNoPort, also when a volume that was made for it stays, and nothing is said that could not be
// recorded.
func TestARemovedDeploymentHasNoPort(t *testing.T) {
	broken := errors.New("broken")
	for name, c := range map[string]struct {
		fails func(*fakeHost)
		gone  bool
	}{
		"the state":           {func(h *fakeHost) { h.failRecord, h.failName = broken, Moved }, false},
		"what they were last": {func(h *fakeHost) { h.failRecord, h.failName = broken, publication.Last }, false},
		"the ports":           {func(h *fakeHost) { h.failRecord, h.failName = broken, publication.Record }, false},
		"what a start takes":  {func(h *fakeHost) { h.failRecord, h.failName = broken, publication.Claims }, false},
		"the held ports":      {func(h *fakeHost) { h.failRecord, h.failName = broken, publication.Chosen }, false},
		"their places":        {func(h *fakeHost) { h.failRecord, h.failName = broken, publication.Places }, false},
		"a volume":            {func(h *fakeHost) { h.failKey = map[spec.Key]error{VolumeKey: broken} }, true},
	} {
		host := newHost()
		if err := host.Record("web", volumes, mountedVolumes{Item: []Mounted{{Mount: "data", Identity: "web.data", Inner: true}}}); err != nil {
			t.Fatal(err)
		}
		const ports = `{"page":{"address":"127.0.0.1","port":40000,"mode":"auto"}}`
		host.records[publication.Record], host.records[publication.Last], host.records[publication.Claims], host.records[publication.Chosen] = []byte(ports), []byte(ports), []byte(ports), []byte(ports)
		c.fails(host)
		err := (&Command{Host: host, Deployment: deployment()}).Transition(t.Context(), "absent")
		if gone := string(host.records[publication.Record])+string(host.records[publication.Last])+string(host.records[publication.Claims]) == `{}{}{}` && string(host.records[publication.Chosen]) == `{}`; !errors.Is(err, broken) || gone != c.gone {
			t.Errorf("%s: %v, the ports are given back: %t", name, err, gone)
		}
	}
}

// TestADriverIsAlwaysGivenThePortsItHas (D-DEF-3): a transition, a capture and a restore get the ports that the last
// realization gave the deployment, whatever its document says now.
func TestADriverIsAlwaysGivenThePortsItHas(t *testing.T) {
	host := newHost()
	host.served["kind:pod"]["capture"], host.served["kind:pod"]["restore"] = true, true
	host.outputs["capture"], host.outputs["restore"] = json.RawMessage(`{}`), json.RawMessage(`{}`)
	host.records[publication.Record] = []byte(`{"page":{"address":"127.0.0.1","port":40000,"mode":"auto"}}`)
	host.records[publication.Chosen] = []byte(`{"page":{"address":"127.0.0.1","port":40001,"mode":"auto"}}`)
	d := deployment()
	d.Body = spec.Opaque{"publish": map[string]any{"page": map[string]any{"address": "127.0.0.1", "port": "auto"}}, "other": "stays"}
	cmd := &Command{Host: host, Deployment: d}
	if err := cmd.Transition(t.Context(), "stopped"); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.Capture(t.Context(), "filesystem", nil); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Restore(t.Context(), spec.WireArtifactRef{}, "", nil); err != nil {
		t.Fatal(err)
	}
	want := `{"other":"stays","publish":{"page":{"address":"127.0.0.1","port":40000}}}`
	seen := map[string]string{}
	for _, c := range host.calls {
		var in struct{ Body json.RawMessage }
		raw, _ := json.Marshal(c.input)
		if err := json.Unmarshal(raw, &in); err != nil {
			t.Fatal(err)
		}
		seen[c.method] = string(in.Body)
	}
	for _, method := range []string{"transition", "capture", "restore"} {
		if seen[method] != want {
			t.Errorf("%s got %s, want %s", method, seen[method], want)
		}
	}
	host.failRecorded = errors.New("broken")
	if _, err := cmd.Capture(t.Context(), "filesystem", nil); !errors.Is(err, host.failRecorded) {
		t.Errorf("a capture without the state: %v", err)
	}
	if err := cmd.Restore(t.Context(), spec.WireArtifactRef{}, "", nil); !errors.Is(err, host.failRecorded) {
		t.Errorf("a restore without the state: %v", err)
	}
	asked := len(host.calls)
	host.failName = publication.Record
	if err := cmd.Transition(t.Context(), "running"); !errors.Is(err, host.failRecorded) || len(host.calls) != asked {
		t.Errorf("a start without its ports: %v", err)
	}
}
