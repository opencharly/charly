package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"cuelang.org/go/cue"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/charly/charly/internal/publication"
	"github.com/opencharly/charly/charly/internal/stage"
	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

const publishedBox = "web: {description: d, from: lib.base, provide: {endpoint: {page: {port: 8080}, admin: {port: 9090}, api: {port: 7070}, voice: {port: 8080, transport: udp}}}}\n"

// aroundDriver is a changeDriver whose deployments others can run in.
type aroundDriver struct{ *changeDriver }

func (aroundDriver) Venue(context.Context, *pb.VenueInput, ...grpc.CallOption) (*pb.VenueOutput, error) {
	return &pb.VenueOutput{Venue: []byte(aVenue(opExec))}, nil
}

// Grant gives every need: a pod with a pod inside it needs devices of its machine (D-NEST-7).
func (aroundDriver) Grant(_ context.Context, in *pb.GrantInput, _ ...grpc.CallOption) (*pb.GrantOutput, error) {
	var got spec.GrantInput
	if err := json.Unmarshal(in.GetGrant(), &got); err != nil {
		return nil, err
	}
	items := []spec.GrantItem{}
	for word, of := range got.Need {
		names, _ := of.(map[string]any)
		for name := range names {
			items = append(items, spec.GrantItem{Type: spec.Word(word), Name: spec.Text(name), Grant: spec.Opaque{}})
		}
	}
	grant, err := json.Marshal(map[string]any{"item": items})
	return &pb.GrantOutput{Grant: grant}, err
}

// publishing is changeProject with a load of its own: root holds the deployments of the box `web`, and local is the
// local document.
func publishing(t *testing.T, root, local string) (driver *changeDriver, change func(method, identity, to string) error, published func(identity string) (spec.PublicationSet, error)) {
	t.Helper()
	driver = &changeDriver{}
	endpoint := slices.IndexFunc(builtinPlugins, func(p builtinPlugin) bool { return p.Repo == "github.com/opencharly/plugin-endpoint" })
	own := builtinPlugins[endpoint]
	_, ctx, header := changeProjectOf(t, "app: {pod: {description: d, from: web}}\nweb: {description: d, from: lib.base}\n", aroundDriver{driver}, opRealize, opTransition, opStatus, opVenue, "grant")
	builtinPlugins = append(builtinPlugins, own)
	if err := os.WriteFile(filepath.Join(os.Getenv("CHARLY_CONFIG_HOME"), spec.UnifiedFileName), []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	p := loadedOf(t, root+publishedBox)
	theProject.outcome.Store(&loadOutcome{project: p})
	change = func(method, identity, to string) error {
		request := fmt.Sprintf(`{"identity":%q}`, identity)
		if to != "" {
			request = fmt.Sprintf(`{"identity":%q,"to":%q}`, identity, to)
		}
		_, err := hostChangeRow(ctx, method, "kind:pod", []byte(request), header, nil)
		return err
	}
	published = func(identity string) (spec.PublicationSet, error) {
		return hostPublicationRow(ctx, spec.Ref(identity), header)
	}
	return driver, change, published
}

// loadedOf is the load of root, beside a library whose `base` is a source that core builds a box from.
func loadedOf(t *testing.T, root string) *loadedProject {
	t.Helper()
	p, _, err := withTheVolumePlugin(t, root)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// ports are what the driver was last asked to publish, by the name of the endpoint.
func ports(t *testing.T, driver *changeDriver) map[string]spec.Publication {
	t.Helper()
	return portsIn(t, driver.realized[len(driver.realized)-1].Body)
}

func portsIn(t *testing.T, body spec.Opaque) map[string]spec.Publication {
	t.Helper()
	raw, err := json.Marshal(body["publish"])
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]spec.Publication
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func addresses(published map[string]spec.Publication) string {
	out := map[string]string{}
	for name, p := range published {
		out[name] = "derived"
		if !p.Port.IsDerived() {
			out[name] = fmt.Sprintf("%s:%d", p.Address, p.Port.Pinned)
		}
	}
	raw, _ := json.Marshal(out)
	return string(raw)
}

func said(set spec.PublicationSet) string {
	raw, _ := json.Marshal(set)
	return string(raw)
}

// TestADriverGetsEveryPortAndTheStoreSaysThem (D-PUB-3, D-PUB-4): a number for each endpoint, the same one at the next
// realization where none is `auto`, and none once the deployment is gone.
func TestADriverGetsEveryPortAndTheStoreSaysThem(t *testing.T) {
	driver, change, published := publishing(t, "app: {pod: {description: d, from: web, publish: {page: {}, admin: {port: auto, address: 0.0.0.0}, api: {port: 41235}}}}\n", "")
	is := func(when, want string) {
		t.Helper()
		if got, err := published("app"); err != nil || said(got) != want {
			t.Errorf("%s: %s, %v; want %s", when, said(got), err, want)
		}
	}
	do := func(method, to string) {
		t.Helper()
		if err := change(method, "app", to); err != nil {
			t.Fatal(err)
		}
	}
	is("never realized", "{}")
	do(opRealize, "")
	first := ports(t, driver)
	if first["api"].Port.Pinned != 41235 || first["page"].Port.IsDerived() || first["admin"].Port.Auto || first["admin"].Address != "0.0.0.0" || len(first) != 3 {
		t.Fatalf("the driver got %s", addresses(first))
	}
	is("running", addresses(first))
	do(opTransition, "stopped")
	stays := map[string]spec.Publication{"api": first["api"], "page": first["page"]}
	is("stopped", addresses(stays))
	if got := addresses(portsIn(t, driver.moved[len(driver.moved)-1].Body)); got != addresses(first) {
		t.Errorf("a driver that stops it got %s", got)
	}
	do(opTransition, "running")
	is("running again", addresses(first))
	do(opRealize, "")
	if again := ports(t, driver); addresses(map[string]spec.Publication{"api": again["api"], "page": again["page"]}) != addresses(stays) {
		t.Errorf("%s, then %s", addresses(first), addresses(again))
	}
	do(opTransition, "absent")
	is("absent", "{}")
}

// TestAnEntryDefaultPublishesTheEndpointsOfTheStack (D-DEF-6, D-CHK-2): the load has made an entry of each endpoint that
// the document does not name, so the driver gets a port for every one and none for `default`.
func TestAnEntryDefaultPublishesTheEndpointsOfTheStack(t *testing.T) {
	driver, change, published := publishing(t, "app: {pod: {description: d, from: web, publish: {default: {port: auto, address: 0.0.0.0}, page: {port: 41233}}}}\n", "")
	if err := change(opRealize, "app", ""); err != nil {
		t.Fatal(err)
	}
	got := ports(t, driver)
	if names := slices.Sorted(maps.Keys(got)); !slices.Equal(names, []string{"admin", "api", "page", "voice"}) || got["page"].Port.Pinned != 41233 {
		t.Errorf("the driver got %s", addresses(got))
	}
	for name, p := range got {
		if p.Port.IsDerived() || p.Port.Auto || p.Address != "0.0.0.0" {
			t.Errorf("%s: %+v, want a number at 0.0.0.0", name, p)
		}
	}
	if set, err := published("app"); err != nil || said(set) != addresses(got) {
		t.Errorf("the store says %s, %v; the driver got %s", said(set), err, addresses(got))
	}
}

// TestNoTwoDeploymentsGetOnePort: not when they are realized at one time, and not the one another pins in its document
// or has in its state while it is stopped.
func TestNoTwoDeploymentsGetOnePort(t *testing.T) {
	// Inside another deployment, so that no program of the host has one of the ports.
	var root strings.Builder
	const deployments = 6
	root.WriteString("on: {pod: {description: d, from: web,\n")
	for i := range deployments {
		fmt.Fprintf(&root, " app%d: {pod: {description: d, from: web, publish: {page: {}, admin: {port: auto}}}},\n", i)
	}
	root.WriteString(" late: {pod: {description: d, from: web, publish: {page: {}, admin: {port: auto}}}}}}\n")
	root.WriteString("pinning: {pod: {description: d, from: web, publish: {api: {port: 40000}}}}\n")
	// Room for exactly one port each.
	_, change, published := publishing(t, root.String(), fmt.Sprintf("port_range: {from: 40000, to: %d}\n", 40000+2*deployments))
	var all sync.WaitGroup
	for i := range deployments {
		all.Go(func() {
			if err := change(opRealize, fmt.Sprintf("on.app%d", i), ""); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	has := map[spec.Address]string{"127.0.0.1:40000": "pinning"}
	for i := range deployments {
		name := fmt.Sprintf("on.app%d", i)
		set, err := published(name)
		if err != nil || len(set) != 2 {
			t.Fatalf("%s: %v, %v", name, set, err)
		}
		for _, address := range set {
			if other := has[address]; other != "" {
				t.Errorf("%s and %s are both at %s", other, name, address)
			}
			has[address] = name
		}
	}
	// A stopped one leaves its `auto` port and keeps the other, and one that is gone has none.
	if err := change(opTransition, "on.app0", "stopped"); err != nil {
		t.Fatal(err)
	}
	if err := change(opRealize, "on.late", ""); err == nil || !strings.Contains(err.Error(), "on.late: no port from 40000 to 40012 is free for the endpoint admin") {
		t.Errorf("no port is left: %v", err)
	}
	if set, err := published("on.late"); err != nil || len(set) != 0 {
		t.Errorf("after the refusal: %v, %v", set, err)
	}
	if err := change(opTransition, "on.app0", "absent"); err != nil {
		t.Fatal(err)
	}
	if err := change(opRealize, "on.late", ""); err != nil {
		t.Error(err)
	}
}

// TestAPortIsKeptBeforeTheNextIsChosen: commands that choose at one time, round after round.
func TestAPortIsKeptBeforeTheNextIsChosen(t *testing.T) {
	const deployments = 12
	var root strings.Builder
	root.WriteString("on: {pod: {description: d, from: web")
	for i := range deployments {
		fmt.Fprintf(&root, ", app%d: {pod: {description: d, from: web, publish: {page: {port: auto}}}}", i)
	}
	root.WriteString("}}\n")
	driver, _, _ := publishing(t, root.String(), fmt.Sprintf("port_range: {from: 40000, to: %d}\n", 40000+deployments-1))
	driver.status = func(spec.Ref) (string, error) { return "running", nil }
	body := spec.Opaque{"publish": map[string]any{"page": map[string]any{"address": "127.0.0.1", "port": "auto"}}}
	for range 2 {
		var chosen [deployments]any
		var all sync.WaitGroup
		for i := range deployments {
			host, name := receiptOf(t, fmt.Sprintf("on.app%d", i)), spec.Ref(fmt.Sprintf("on.app%d", i))
			all.Go(func() {
				got, _, err := host.Publish(host.ctx, name, body)
				if err != nil {
					t.Error(err)
					return
				}
				chosen[i] = got["publish"].(map[string]any)["page"].(map[string]any)["port"]
			})
		}
		all.Wait()
		has := map[any]int{}
		for i, port := range chosen {
			if other, taken := has[port]; taken {
				t.Fatalf("app%d and app%d both have the port %v", other, i, port)
			}
			has[port] = i
			if err := receiptOf(t, fmt.Sprintf("on.app%d", i)).Record(spec.Ref(fmt.Sprintf("on.app%d", i)), publication.Chosen, publication.Set{}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// TestADeploymentKeepsOrGivesBackItsPorts, as its documents and its realizations go.
func TestADeploymentKeepsOrGivesBackItsPorts(t *testing.T) {
	driver, change, published := publishing(t, "on: {pod: {description: d, from: web, app: {pod: {description: d, from: web, publish: {page: {}, admin: {port: auto}}}}, other: {pod: {description: d, from: web, publish: {page: {}}}}}}\n", "port_range: {from: 40000, to: 40001}\n")
	driver.err = errors.New("the engine is broken")
	if err := change(opRealize, "on.app", ""); err == nil {
		t.Fatal("a driver that fails realizes it")
	}
	if set, err := published("on.app"); err != nil || len(set) != 0 {
		t.Errorf("one that was never realized is reached at %v, %v", set, err)
	}
	driver.err = nil
	for range 2 { // the two ports of the range are its own
		if err := change(opRealize, "on.app", ""); err != nil {
			t.Fatal(err)
		}
	}
	first := addresses(ports(t, driver))
	// The checks of a first realization fail: its driver has made it, and it is not realized.
	unready := receiptOf(t, "on.other")
	if err := unready.Record("on.other", publication.Record, onPort(41235, publication.Pinned)); err != nil {
		t.Fatal(err)
	}
	if set, err := published("on.other"); err != nil || len(set) != 0 {
		t.Errorf("one that was never ready is reached at %v, %v", set, err)
	}
	is := func(when, want string) {
		t.Helper()
		if set, err := published("on.app"); err != nil || said(set) != want {
			t.Errorf("%s: %s, %v; want %s", when, said(set), err, want)
		}
	}
	// It is realized again and publishes nothing more. Until that has succeeded it is reached where it was.
	host := receiptOf(t, "on.app")
	_, choice, err := host.Publish(host.ctx, "on.app", spec.Opaque{})
	if err != nil {
		t.Fatal(err)
	}
	is("while it is realized", first)
	if err := change(opRealize, "on.other", ""); err == nil || !strings.Contains(err.Error(), "no port from 40000 to 40001 is free") {
		t.Errorf("another gets a port it may still need: %v", err)
	}
	if err := choice.GiveUp(); err != nil {
		t.Fatal(err)
	}
	is("nothing changed", first)
	if _, choice, err = host.Publish(host.ctx, "on.app", spec.Opaque{}); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(choice.Stand(), choice.Done()); err != nil {
		t.Fatal(err)
	}
	is("it stands without a port", "{}")
	if err := change(opRealize, "on.other", ""); err != nil {
		t.Errorf("a port that is given back: %v", err)
	}
}

// TestADriverThatFailsMayHaveTheNewPort (D-PUB-4): nobody knows where the deployment is reached, so the store does not say
// it, and no other one gets the port that the driver may have bound.
func TestADriverThatFailsMayHaveTheNewPort(t *testing.T) {
	driver, change, published := publishing(t, "on: {pod: {description: d, from: web, app: {pod: {description: d, from: web, publish: {page: {port: 40000}}}}, other: {pod: {description: d, from: web, publish: {page: {port: auto}}}}}}\n", "port_range: {from: 40001, to: 40001}\n")
	if err := change(opRealize, "on.app", ""); err != nil {
		t.Fatal(err)
	}
	// The one port of the range is chosen for another deployment, which is then not realized.
	other := receiptOf(t, "on.other")
	_, choice, err := other.Publish(other.ctx, "on.other", spec.Opaque{"publish": map[string]any{"page": map[string]any{"address": "127.0.0.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := choice.GiveUp(); err != nil {
		t.Fatal(err)
	}
	load := theProject.outcome.Load().project
	field(field(load.named["on.app"].Resolved, "publish"), "page").Content = nil // its document pins no port any more
	driver.err = errors.New("the image is gone")
	if err := change(opRealize, "on.app", ""); err == nil || addresses(ports(t, driver)) != `{"page":"127.0.0.1:40001"}` {
		t.Fatalf("%v, with %s", err, addresses(ports(t, driver)))
	}
	driver.err = nil
	if set, err := published("on.app"); err != nil || said(set) != `{}` {
		t.Errorf("it is reached at %s, %v", said(set), err)
	}
	if err := change(opRealize, "on.other", ""); err == nil || !strings.Contains(err.Error(), "no port from 40001 to 40001 is free") {
		t.Errorf("another gets the port the driver may have bound: %v", err)
	}
}

// TestAStartAfterAFailedRealizationTakesBothPorts (D-HW-12), as it takes the leases of both: the driver may have replaced
// the deployment before it failed, or not, so nobody else gets either port, also when it was stopped in between. The store
// says none of the two (D-PUB-4). Once a realization has succeeded, only its port is left.
func TestAStartAfterAFailedRealizationTakesBothPorts(t *testing.T) {
	const at = "{pod: {description: d, from: web, publish: {page: {port: %d}}}}"
	box := func(app int) string {
		return fmt.Sprintf("app: "+at+"\nfirst: "+at+"\nsecond: "+at+"\n", app, 41000, 42000)
	}
	for name, c := range map[string]struct {
		updates, stops bool
		refused        []string
	}{
		"never realized":              {false, false, []string{"second"}},
		"never realized, and stopped": {false, true, []string{"second"}},
		"an update":                   {true, false, []string{"first", "second"}},
		"an update, and stopped":      {true, true, []string{"first", "second"}},
	} {
		driver, change, published := publishing(t, box(41000), "")
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if c.updates {
			must(change(opRealize, "app", ""))
		}
		documentIs(t, box(42000))
		driver.err = errors.New("the container does not start")
		if change(opRealize, "app", "") == nil {
			t.Fatal("a driver that fails realizes it")
		}
		driver.err = nil
		if c.stops {
			must(change(opTransition, "app", "stopped"))
		}
		must(change(opTransition, "app", "running"))
		if set, err := published("app"); err != nil || len(set) != 0 {
			t.Errorf("%s: it is reached at %v, %v", name, set, err)
		}
		for _, other := range []string{"first", "second"} {
			err := change(opRealize, other, "")
			if refused := slices.Contains(c.refused, other); refused != (err != nil) || refused && !strings.Contains(err.Error(), "which app has (D-PUB-2)") {
				t.Errorf("%s: %s: %v", name, other, err)
			}
		}
		must(change(opTransition, "first", "absent"))
		must(change(opRealize, "app", ""))
		must(change(opRealize, "first", ""))
		if set, err := published("app"); err != nil || said(set) != `{"page":"127.0.0.1:42000"}` {
			t.Errorf("%s, realized: it is reached at %v, %v", name, set, err)
		}
	}
}

// documentIs gives the project another document, with the box of publishing.
func documentIs(t *testing.T, root string) {
	t.Helper()
	p := loadedOf(t, root+publishedBox)
	theProject.outcome.Store(&loadOutcome{project: p})
}

// TestADerivedPortStaysOverAFailedRealization (D-PUB-3), whatever that one wanted in its place, and whether its document
// is put back or tried again.
func TestADerivedPortStaysOverAFailedRealization(t *testing.T) {
	const app = "app: {pod: {description: d, from: web, publish: {page: {%s}}}}\n"
	was, elsewhere := fmt.Sprintf(app, ""), fmt.Sprintf(app, "address: 0.0.0.0")
	for name, c := range map[string]struct{ fails, then string }{
		"another address, tried again":   {elsewhere, elsewhere},
		"another address, put back":      {elsewhere, was},
		"a pinned port, put back":        {fmt.Sprintf(app, "port: 38080"), was},
		"a port that is auto, put back":  {fmt.Sprintf(app, "port: auto"), was},
		"no published port and put back": {"app: {pod: {description: d, from: web}}\n", was},
	} {
		// The document pins the port that app would get first, so it gets the other one, and would not choose that again.
		driver, change, published := publishing(t, was+"other: {pod: {description: d, from: web, publish: {page: {port: 41000}}}}\n", "port_range: {from: 41000, to: 41001}\n")
		if err := change(opRealize, "app", ""); err != nil {
			t.Fatal(err)
		}
		documentIs(t, c.fails)
		driver.err = errors.New("the image is gone")
		if change(opRealize, "app", "") == nil {
			t.Fatal("a driver that fails realizes it")
		}
		driver.err = nil
		documentIs(t, c.then)
		if err := change(opRealize, "app", ""); err != nil {
			t.Fatal(err)
		}
		if set, err := published("app"); err != nil || !strings.HasSuffix(string(set["page"]), ":41001") {
			t.Errorf("%s: %v, %v", name, set, err)
		}
	}
}

// TestAFailedRealizationKeepsTheDerivedPort of a stopped deployment from the others, although it wanted the same one as
// auto (D-PUB-3): a start may take it as the derived one.
func TestAFailedRealizationKeepsTheDerivedPort(t *testing.T) {
	const app, other = "app: {pod: {description: d, from: web, publish: {page: {%s}}}}\n", "other: {pod: {description: d, from: web, publish: {page: {port: auto}}}}\n"
	driver, change, published := publishing(t, fmt.Sprintf(app, "")+other, "port_range: {from: 41000, to: 41000}\n")
	if err := errors.Join(change(opRealize, "app", ""), change(opTransition, "app", "stopped")); err != nil {
		t.Fatal(err)
	}
	documentIs(t, fmt.Sprintf(app, "port: auto")+other)
	driver.err = errors.New("the image is gone")
	if change(opRealize, "app", "") == nil {
		t.Fatal("a driver that fails realizes it")
	}
	driver.err = nil
	driver.is("app", "stopped")
	if err := change(opRealize, "other", ""); err == nil || !strings.Contains(err.Error(), "no port from 41000 to 41000 is free") {
		t.Errorf("another one gets it: %v", err)
	}
	if err := change(opTransition, "app", "running"); err != nil {
		t.Errorf("a start: %v", err)
	}
	if set, err := published("app"); err != nil || !strings.HasSuffix(string(set["page"]), ":41000") {
		t.Errorf("%v, %v", set, err)
	}
}

// TestAStartTakesNoPortOfAFormerPlace: the deployment was absent when it was realized at another one.
func TestAStartTakesNoPortOfAFormerPlace(t *testing.T) {
	pod := func(port int) string {
		return fmt.Sprintf("{pod: {description: d, from: web, publish: {page: {port: %d}}}}", port)
	}
	const on = "on: {pod: {description: d, from: web"
	driver, change, _ := publishing(t, on+", app: "+pod(41000)+"}}\nweb1: "+pod(41000)+"\n", "")
	if err := errors.Join(change(opRealize, "web1", ""), change(opRealize, "on.app", "")); err != nil {
		t.Fatal(err)
	}
	driver.is("on.app", "absent")
	documentIs(t, on+"}, app: "+pod(42000)+"}\nweb1: "+pod(41000)+"\n") // beside on, so on this host
	driver.err = errors.New("the image is gone")
	if change(opRealize, "on.app", "") == nil {
		t.Fatal("a driver that fails realizes it")
	}
	driver.err = nil
	if err := change(opTransition, "on.app", "running"); err != nil {
		t.Error(err)
	}
}

// TestAnEndpointThatStaysIsReached (D-PUB-4), although the realization that moves another one has failed.
func TestAnEndpointThatStaysIsReached(t *testing.T) {
	driver, change, published := publishing(t, "app: {pod: {description: d, from: web, publish: {page: {}, api: {port: 41235}, admin: {port: auto}}}}\n", "")
	if err := change(opRealize, "app", ""); err != nil {
		t.Fatal(err)
	}
	page := ports(t, driver)["page"].Port.Pinned
	driver.err = errors.New("the image is gone")
	if change(opRealize, "app", "") == nil {
		t.Fatal("a driver that fails realizes it")
	}
	if admin := ports(t, driver)["admin"].Port.Pinned; admin == page {
		t.Fatalf("both have the port %d", admin)
	}
	set, err := published("app")
	if delete(set, "admin"); err != nil || said(set) != fmt.Sprintf(`{"api":"127.0.0.1:41235","page":"127.0.0.1:%d"}`, page) {
		t.Errorf("%s, %v", said(set), err)
	}
}

// TestAFailedChoiceIsHeldAndNeverPreferred: a port that a driver may have bound stays held over later realizations that
// fail earlier, and is no reason to be given it again.
func TestAFailedChoiceIsHeldAndNeverPreferred(t *testing.T) {
	program, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := program.Addr().(*net.TCPAddr).Port
	if err := program.Close(); err != nil {
		t.Fatal(err)
	}
	driver, _, _ := publishing(t, "app: {pod: {description: d, from: web, publish: {page: {}}}}\non: {pod: {description: d, from: web, other: {pod: {description: d, from: web, publish: {page: {}}}}}}\n", fmt.Sprintf("port_range: {from: %d, to: %d}\n", port, port))
	driver.is("app", "running")
	body := spec.Opaque{"publish": map[string]any{"page": map[string]any{"address": "127.0.0.1"}}}
	app, other := receiptOf(t, "app"), receiptOf(t, "on.other")
	if _, _, err := app.Publish(app.ctx, "app", body); err != nil { // its driver fails: nothing is settled
		t.Fatal(err)
	}
	_, choice, err := app.Publish(app.ctx, "app", body)
	if err != nil {
		t.Fatal(err)
	}
	if err := choice.GiveUp(); err != nil { // it fails before the driver
		t.Fatal(err)
	}
	if _, _, err := other.Publish(other.ctx, "on.other", body); err == nil || !strings.Contains(err.Error(), "is free for the endpoint page") {
		t.Errorf("another gets the port the first driver may have bound: %v", err)
	}
	if program, err = net.Listen("tcp", program.Addr().String()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = program.Close() }()
	if _, _, err := app.Publish(app.ctx, "app", body); err == nil || !strings.Contains(err.Error(), "is free for the endpoint page") {
		t.Errorf("it is given the port of a program again: %v", err)
	}
	if _, choice, err = app.Publish(app.ctx, "app", spec.Opaque{}); err != nil { // it publishes nothing any more
		t.Fatal(err)
	}
	if err := errors.Join(choice.Stand(), choice.Done()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := other.Publish(other.ctx, "on.other", body); err != nil {
		t.Errorf("nothing holds the port: %v", err)
	}
}

// TestAnEarlierChoiceIsHeldWhileTheNextIsMade: a driver that failed may have bound any port it was given.
func TestAnEarlierChoiceIsHeldWhileTheNextIsMade(t *testing.T) {
	driver, _, _ := publishing(t, "on: {pod: {description: d, from: web, app: {pod: {description: d, from: web, publish: {page: {}}}}, other: {pod: {description: d, from: web, publish: {page: {}}}}}}\n", "port_range: {from: 41000, to: 41000}\n")
	at := func(port map[string]any) spec.Opaque {
		port["address"] = "127.0.0.1"
		return spec.Opaque{"publish": map[string]any{"page": port}}
	}
	app, other := receiptOf(t, "on.app"), receiptOf(t, "on.other")
	driver.is("on.app", "running")
	if _, _, err := app.Publish(app.ctx, "on.app", at(map[string]any{"port": "auto"})); err != nil { // its driver fails
		t.Fatal(err)
	}
	_, choice, err := app.Publish(app.ctx, "on.app", at(map[string]any{"port": 45000}))
	if err != nil {
		t.Fatal(err)
	}
	refused := func(when string) {
		if _, _, err := other.Publish(other.ctx, "on.other", at(map[string]any{})); err == nil || !strings.Contains(err.Error(), "no port from 41000 to 41000 is free") {
			t.Errorf("%s, another gets the port the first driver may have bound: %v", when, err)
		}
	}
	refused("while the next choice is realized")
	if err := choice.GiveUp(); err != nil {
		t.Fatal(err)
	}
	refused("when the next choice is given up")
}

// TestARealizationHoldsWhereItsDeploymentRuns beside its choice, and only until that is given up. What another one has got
// since is held no more.
func TestARealizationHoldsWhereItsDeploymentRuns(t *testing.T) {
	set := func(port int, mode string) publication.Set {
		return publication.Set{"page": {Address: "127.0.0.1", Port: port, Mode: mode}}
	}
	bound := publication.Held{}.And("on.app", "on", set(41001, publication.Auto))
	for name, c := range map[string]struct {
		other      string // the state of the one that holds the same port
		had, keeps publication.Held
	}{
		"nobody has got its port": {"stopped", bound, bound},
		"another one has got it":  {"running", bound, publication.Held{}},
		"it had ended":            {"stopped", publication.Held{}, publication.Held{}},
	} {
		driver, _, _ := publishing(t, "on: {pod: {description: d, from: web, app: {pod: {description: d, from: web, publish: {page: {}}}}, other: {pod: {description: d, from: web}}}}\n", "")
		app := receiptOf(t, "on.app")
		driver.is("on.other", c.other)
		holding(t, "on.other", publication.Held{}.And("on.other", "on", set(41001, publication.Auto)))
		holding(t, "on.app", c.had)
		_, choice, err := app.Publish(app.ctx, "on.app", spec.Opaque{"publish": map[string]any{"page": map[string]any{"address": "127.0.0.1", "port": 45000}}})
		if err != nil {
			t.Fatal(err)
		}
		want := c.keeps.And("on.app", "on", set(45000, publication.Pinned))
		if _, _, _, held, err := portsOf("on.app"); err != nil || !reflect.DeepEqual(held.Ports, want.Ports) || !holdsAt(held, want) {
			t.Errorf("%s: %v, %v, want %v", name, held, err, want)
		}
		if err := choice.GiveUp(); err != nil {
			t.Fatal(err)
		}
		if _, _, _, held, err := portsOf("on.app"); err != nil || len(held.Ports) != len(c.keeps.Ports) || !holdsAt(held, c.keeps) {
			t.Errorf("%s, given up: %v, %v", name, held, err)
		}
	}
}

// holdsAt reports whether each port is held where it is in want.
func holdsAt(held, want publication.Held) bool {
	for name := range want.Ports {
		if held.Place[name] != want.Place[name] {
			return false
		}
	}
	return true
}

// TestAStartHasItsPortsBeforeTheDriver (D-CONC-1, D-HW-12): no other deployment gets the `auto` port of one that is being
// started, or whose start failed. A start is refused when another one has got it while this one was stopped.
func TestAStartHasItsPortsBeforeTheDriver(t *testing.T) {
	driver, change, published := publishing(t, "on: {pod: {description: d, from: web, app: {pod: {description: d, from: web, publish: {page: {port: auto}}}}, other: {pod: {description: d, from: web, publish: {page: {}}}}}}\n", "port_range: {from: 41000, to: 41000}\n")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	refused := func(when string) {
		t.Helper()
		if err := change(opRealize, "on.other", ""); err == nil || !strings.Contains(err.Error(), "no port from 41000 to 41000 is free") {
			t.Errorf("%s, another gets its port: %v", when, err)
		}
	}
	must(change(opRealize, "on.app", ""))
	must(change(opTransition, "on.app", "stopped"))
	driver.moving = func() { refused("while it is started") }
	must(change(opTransition, "on.app", "running"))
	if driver.moving != nil {
		t.Fatal("the driver was not asked")
	}
	refused("while it runs")
	must(change(opTransition, "on.app", "stopped"))
	driver.err = errors.New("the engine is broken")
	if err := change(opTransition, "on.app", "running"); err == nil {
		t.Fatal("a driver that fails starts it")
	}
	driver.err = nil
	refused("after a start that failed")
	must(change(opTransition, "on.app", "stopped"))
	must(change(opRealize, "on.other", ""))
	asked := len(driver.moved)
	err := change(opTransition, "on.app", "running")
	if status.Code(callerror.Answer(err)) != codes.Aborted || !strings.Contains(err.Error(), "on.app: start: on.other has 127.0.0.1:41000, which this one takes") || len(driver.moved) != asked {
		t.Errorf("a start with the port of another: %v, the driver was asked %d times", err, len(driver.moved)-asked)
	}
	if set, err := published("on.app"); err != nil || len(set) != 0 {
		t.Errorf("one that did not start is reached at %v, %v", set, err)
	}
	release, err := lockHost(t.Context(), "ports") // another command chooses its ports
	must(err)
	defer func() { must(release()) }()
	app := receiptOf(t, "on.app")
	over, stop := context.WithCancel(app.ctx)
	stop()
	if _, err := app.Take(over, "on.app"); !errors.Is(err, context.Canceled) {
		t.Errorf("a start whose call has ended, while another command chooses: %v", err)
	}
}

// TestOneAddressAndPortHasOneHolder (D-PUB-2): a second deployment is refused before its driver is asked, and named with
// the first, at its realization and at its start. Inside another deployment the address is another one.
func TestOneAddressAndPortHasOneHolder(t *testing.T) {
	const pins = "pod: {description: d, from: web, publish: {page: {port: 41000}}}"
	driver, change, _ := publishing(t, "a: {"+pins+"}\nb: {"+pins+"}\non: {pod: {description: d, from: web, c: {"+pins+"}, d: {"+pins+"}}}\n", "")
	for _, step := range []struct{ method, identity, to, refused string }{
		{opRealize, "a", "", ""},
		{opRealize, "b", "", "b: the endpoint page pins 127.0.0.1:41000, which a has"},
		{opRealize, "a", "", ""}, // again
		{opRealize, "on.c", "", ""},
		{opRealize, "on.d", "", "on.d: the endpoint page pins 127.0.0.1:41000, which on.c has"},
		{opTransition, "a", "stopped", ""},
		{opRealize, "b", "", ""},
		{opTransition, "a", "running", "a: start: b has 127.0.0.1:41000, which this one takes"},
		{opTransition, "b", "stopped", ""},
		{opTransition, "a", "running", ""},
		{opTransition, "b", "running", "b: start: a has 127.0.0.1:41000, "},
	} {
		asked := len(driver.realized) + len(driver.moved)
		err := change(step.method, step.identity, step.to)
		if step.refused == "" {
			if err != nil {
				t.Fatalf("%v: %v", step, err)
			}
			continue
		}
		if status.Code(callerror.Answer(err)) != codes.Aborted || !strings.Contains(err.Error(), step.refused) || len(driver.realized)+len(driver.moved) != asked {
			t.Errorf("%v: %v", step, err)
		}
	}
}

// TestWhatRunsInsideAHolderHasItsOwnAddresses (D-PUB-2, D-NEST-5): the outer deployment may have bound its port on this
// host, and the inner one is realized and started with the same one inside it.
func TestWhatRunsInsideAHolderHasItsOwnAddresses(t *testing.T) {
	const pins = "description: d, from: web, publish: {page: {port: 41000}}"
	driver, change, _ := publishing(t, "a: {pod: {"+pins+", y: {pod: {"+pins+"}}}}\nb: {pod: {"+pins+"}}\n", "")
	fails := func() {
		t.Helper()
		driver.err = errors.New("the engine is broken")
		defer func() { driver.err = nil }()
		if change(opRealize, "a", "") == nil {
			t.Fatal("a driver that fails realizes it")
		}
	}
	for _, history := range []string{"it was never realized", "it runs"} {
		if history == "it runs" {
			if err := change(opRealize, "a", ""); err != nil {
				t.Fatal(err)
			}
		}
		fails()
		if err := errors.Join(change(opRealize, "a.y", ""), change(opTransition, "a.y", "stopped"), change(opTransition, "a.y", "running")); err != nil {
			t.Errorf("%s: %v", history, err)
		}
		if err := change(opRealize, "b", ""); err == nil || !strings.Contains(err.Error(), "which a has (D-PUB-2)") {
			t.Errorf("%s, and one on this host gets the port: %v", history, err)
		}
	}
}

// TestAPlaceIsThatOfTheRealization (D-PUB-2): what a document says of the endpoint now, whether it has it at all, and
// whether the project of a call has the deployment, change nothing at the place where the other one runs: on this host, or
// inside another deployment.
func TestAPlaceIsThatOfTheRealization(t *testing.T) {
	const pins = "pod: {description: d, from: web, publish: {page: {port: 41000}}}"
	driver, change, _ := publishing(t, "a: {pod: {description: d, from: web, in: {"+pins+"}}, by: {"+pins+"}}\nb: {"+pins+"}\n", "")
	refused := func(err error, want string) {
		t.Helper()
		if status.Code(callerror.Answer(err)) != codes.Aborted || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %s", err, want)
		}
	}
	must := func(errs ...error) {
		t.Helper()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
	}
	project := func(root string) {
		p := loadedOf(t, root)
		theProject.outcome.Store(&loadOutcome{project: p})
	}
	must(change(opRealize, "a.in", ""))
	driver.err = errors.New("the image is gone")
	if err := change(opRealize, "a.by", ""); err == nil {
		t.Fatal("a driver that fails realizes it")
	}
	driver.err = nil
	refused(change(opRealize, "b", ""), "b: the endpoint page pins 127.0.0.1:41000, which a.by has")
	must(change(opRealize, "a.by", ""))                                                  // a.in has the port inside a
	project("a: {pod: {description: d, from: web}}\nb: {" + pins + "}\n" + publishedBox) // the others are in another project
	refused(change(opRealize, "b", ""), "b: the endpoint page pins 127.0.0.1:41000, which a.by has")
	project("a: {pod: {description: d, from: web}, by: {" + pins + "}}\nb: {" + pins + "}\n" + publishedBox)
	must(change(opTransition, "a.by", "stopped"), change(opRealize, "b", ""))
	project("a: {pod: {description: d, from: web, in: {" + pins + "}}, by: {pod: {description: d, from: web}}}\nb: {pod: {description: d, from: web, publish: {voice: {port: 41000}}}}\n" + publishedBox)
	refused(change(opTransition, "a.by", "running"), "a.by: start: b has 127.0.0.1:41000, ")
	must(change(opTransition, "a.in", "stopped"), change(opTransition, "a.in", "running"))
	for name, want := range map[spec.Ref]spec.Opaque{"a.in": {"at": map[string]any{"identity": "a"}}, "a.by": {"at": map[string]any{"identity": "a.by"}}, "b": {"at": map[string]any{"identity": "b"}}} {
		var parent spec.Opaque
		if _, err := recorded(name, stage.Placed, &parent); err != nil || !reflect.DeepEqual(parent, want) {
			t.Errorf("%s is recorded inside %v, %v, want %v", name, parent, err, want)
		}
	}
}

// TestAnotherKeepsThePortItWasGiven: a stopped deployment whose `auto` port has gone to another one is realized, and its
// driver fails. It holds what the driver may have bound, and not the port of the other one, which runs or is stopped too.
func TestAnotherKeepsThePortItWasGiven(t *testing.T) {
	const pod = "pod: {description: d, from: web, publish: {page: {port: auto}}}"
	driver, change, _ := publishing(t, "on: {pod: {description: d, from: web, app: {"+pod+"}, third: {"+pod+"}, other: {"+pod+"}}}\n", "port_range: {from: 41000, to: 41001}\n")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(change(opRealize, "on.app", ""))
	must(change(opTransition, "on.app", "stopped"))
	must(change(opRealize, "on.third", ""))
	must(change(opRealize, "on.other", ""))
	must(change(opTransition, "on.third", "absent"))
	for _, state := range []string{"running", "stopped"} {
		must(change(opTransition, "on.other", state))
		driver.err = errors.New("the engine is broken")
		if err := change(opRealize, "on.app", ""); err == nil {
			t.Fatal("a driver that fails realizes it")
		}
		driver.err = nil
		must(change(opTransition, "on.other", "stopped"))
		must(change(opTransition, "on.other", "running"))
		must(change(opRealize, "on.other", ""))
	}
}

// TestAStartHoldsWhatAnEarlierFailureMayHaveBound, while the driver starts it, and when the start does not reach the
// driver. While it starts, that is without what another deployment has got since.
func TestAStartHoldsWhatAnEarlierFailureMayHaveBound(t *testing.T) {
	driver, _, _ := publishing(t, "on: {pod: {description: d, from: web, app: {pod: {description: d, from: web, publish: {page: {}}}}, other: {pod: {description: d, from: web}}}}\n", "")
	app := receiptOf(t, "on.app")
	stands, bound := onPort(41000, publication.Auto), publication.Held{}.And("on.app", "on", onPort(41001, publication.Auto))
	realizedAt(t, "on.app", map[string]spec.GrantKey{"at": {Identity: "on"}})
	holding(t, "on.app", bound)
	if err := app.Record("on.app", publication.Claims, stands); err != nil {
		t.Fatal(err)
	}
	ports, err := app.Take(app.ctx, "on.app")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, held, err := portsOf("on.app"); err != nil || !reflect.DeepEqual(held, bound.And("on.app", "on", stands)) {
		t.Errorf("while it starts: %v, %v", held, err)
	}
	if err := ports.GiveUp(); err != nil {
		t.Fatal(err)
	}
	if _, _, _, held, err := portsOf("on.app"); err != nil || !reflect.DeepEqual(held.Ports, bound.Ports) {
		t.Errorf("when the driver was not asked: %v, %v", held, err)
	}
	driver.is("on.other", "running")
	holding(t, "on.other", publication.Held{}.And("on.other", "on", onPort(41001, publication.Auto)))
	if _, err := app.Take(app.ctx, "on.app"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, held, err := portsOf("on.app"); err != nil || !reflect.DeepEqual(held.Ports, publication.Held{}.And("on.app", "on", stands).Ports) {
		t.Errorf("another one has got what was bound: %v, %v", held, err)
	}
}

// TestAPinMeanwhile of the number that a stopped deployment has refuses its start at the same address, of tcp or of udp
// (D-PUB-2), and at another address it does not.
func TestAPinMeanwhile(t *testing.T) {
	for pin, says := range map[string]string{
		"page: {port: 41000, address: 127.0.0.2}": "",
		"voice: {port: 41000}":                    "on.app: start: on.other has 127.0.0.1:41000, ",
	} {
		const app = "on: {pod: {description: d, from: web, app: {pod: {description: d, from: web, publish: {page: {port: auto}}}}"
		_, change, _ := publishing(t, app+"}}\n", "port_range: {from: 41000, to: 41000}\n")
		if err := errors.Join(change(opRealize, "on.app", ""), change(opTransition, "on.app", "stopped")); err != nil {
			t.Fatal(err)
		}
		documentIs(t, app+", other: {pod: {description: d, from: web, publish: {"+pin+"}}}}}\n")
		if err := change(opRealize, "on.other", ""); err != nil {
			t.Fatal(err)
		}
		if err := change(opTransition, "on.app", "running"); (err != nil) != (says != "") || err != nil && !strings.Contains(err.Error(), says) {
			t.Errorf("beside %s: %v, want %q", pin, err, says)
		}
	}
}

// TestADeploymentThatMovesInTheTree stays where a driver realized it, until it is absent (D-DRV-1), whatever its later
// realizations end with. One that no driver has realized goes where the document has it. Its driver, its ports and the
// ones they are kept from have that one place.
func TestADeploymentThatMovesInTheTree(t *testing.T) {
	const pins, box = "pod: {description: d, from: web, publish: {page: {port: 41000}}}", "pod: {description: d, from: web"
	beside, within := "a: {"+box+"}, x: {"+pins+"}}\n", "a: {"+box+", x: {"+pins+"}}}\n"
	type step func(driver *changeDriver, change func(method, identity, to string) error) error
	var realized step = func(_ *changeDriver, change func(method, identity, to string) error) error {
		return change(opRealize, "a.x", "")
	}
	var failed step = func(driver *changeDriver, change func(method, identity, to string) error) error {
		driver.err = errors.New("the image is gone")
		defer func() { driver.err = nil }()
		if change(opRealize, "a.x", "") == nil {
			return errors.New("a driver that fails realizes it")
		}
		return nil
	}
	var givenUp step = func(*changeDriver, func(method, identity, to string) error) error {
		x := receiptOf(t, "a.x")
		body := spec.Opaque{"publish": map[string]any{"page": map[string]any{"address": "127.0.0.1", "port": 41000}}}
		_, _, err := x.Place(x.ctx, stage.Deployment{Identity: "a.x", Body: body})
		_, choice, failed := x.Publish(x.ctx, "a.x", body)
		return errors.Join(err, failed, choice.GiveUp())
	}
	var startedAgain step = func(_ *changeDriver, change func(method, identity, to string) error) error {
		return errors.Join(change(opTransition, "a.x", "stopped"), change(opTransition, "a.x", "running"))
	}
	for from, c := range map[string]struct{ was, is, there, elsewhere string }{
		"from this host": {beside, within, "b", "a.y"},
		"to this host":   {within, beside, "a.y", "b"},
	} {
		var moved *loadedProject // the same for each
		for how, does := range map[string]struct {
			first, next step
			portless    bool // it publishes nothing at first
			moves       bool // nothing was realized, so it has no place yet
			both        bool // a driver was asked at both places, and neither has realized it
		}{
			"realized twice":                   {first: realized, next: realized},
			"realized, then failed":            {first: realized, next: failed},
			"realized, then given up":          {first: realized, next: givenUp},
			"realized, then started again":     {first: realized, next: startedAgain},
			"failed, then realized":            {first: failed, next: realized, moves: true},
			"failed, then failed again":        {first: failed, next: failed, moves: true, both: true},
			"without a port, then realized":    {first: realized, next: realized, portless: true},
			"given up, then realized":          {first: givenUp, next: realized, moves: true},
			"failed without a port, then with": {first: failed, next: realized, portless: true, moves: true},
		} {
			tree := func(of string) string { // a.y is always inside a
				return strings.Replace(of, "from: web", "from: web, y: {"+pins+"}", 1) + "b: {" + pins + "}\n"
			}
			was := c.was
			if does.portless {
				was = strings.Replace(was, ", publish: {page: {port: 41000}}", "", 1)
			}
			driver, change, _ := publishing(t, tree(was), "")
			if err := does.first(driver, change); err != nil {
				t.Fatalf("%s, %s: %v", from, how, err)
			}
			if moved == nil {
				moved = loadedOf(t, tree(c.is)+publishedBox)
			}
			theProject.outcome.Store(&loadOutcome{project: moved})
			if err := does.next(driver, change); err != nil {
				t.Errorf("%s, %s: %v", from, how, err)
			}
			there, elsewhere := c.there, c.elsewhere
			if does.moves {
				there, elsewhere = elsewhere, there
			}
			if inside := driver.realized[len(driver.realized)-1].Parent != nil; inside != (there == "a.y") {
				t.Errorf("%s, %s: its driver realizes it inside another one: %v", from, how, inside)
			}
			if err := change(opRealize, there, ""); err == nil || !strings.Contains(err.Error(), "which a.x has (D-PUB-2)") {
				t.Errorf("%s, %s: %s gets the port of a.x: %v", from, how, there, err)
			}
			if err := change(opRealize, elsewhere, ""); does.both != (err != nil) || does.both && !strings.Contains(err.Error(), "which a.x has (D-PUB-2)") {
				t.Errorf("%s, %s: %s at the other place: %v", from, how, elsewhere, err)
			}
			if how != "realized twice" {
				continue
			}
			if err := change(opTransition, elsewhere, "absent"); err != nil {
				t.Errorf("%s, %s: %v", from, how, err)
			}
			if err := errors.Join(change(opTransition, "a.x", "absent"), change(opRealize, c.there, ""), change(opRealize, "a.x", "")); err != nil {
				t.Errorf("%s, %s, then absent and realized: %v", from, how, err)
			}
		}
	}
}

// TestAPlaceThatCannotBeRead is said by everything that has to know it, and is not taken for this host.
func TestAPlaceThatCannotBeRead(t *testing.T) {
	for _, record := range []spec.Name{"volumes", stage.Placed} { // whether it stays, and where
		driver, change, _ := publishing(t, "a: {pod: {description: d, from: web, x: {pod: {description: d, from: web, publish: {page: {}}}}}}\n", "")
		driver.is("a.x", "running")
		x := receiptOf(t, "a.x")
		brokenRecord(t, "a.x", record)
		_, _, published := x.Publish(x.ctx, "a.x", spec.Opaque{"publish": map[string]any{"page": map[string]any{}}})
		_, around := x.call.venueAt(x.ctx, x.load, x.n, opExec)
		for what, err := range map[string]error{"publish": published, "venue": around, "realize": change(opRealize, "a.x", "")} {
			if err == nil || !strings.Contains(err.Error(), "a.x: record "+string(record)+": ") {
				t.Errorf("%s: %v", what, err)
			}
		}
	}
}

// TestARevisionThatStaysKeepsItsPort: a realization can fail when the driver has made the new revision and the former one
// still runs, so both have their ports.
func TestARevisionThatStaysKeepsItsPort(t *testing.T) {
	driver, _, _ := publishing(t, "on: {pod: {description: d, from: web, app: {pod: {description: d, from: web, publish: {page: {}}}}, other: {pod: {description: d, from: web, publish: {page: {}}}}}}\n", "port_range: {from: 41000, to: 41000}\n")
	at := func(port map[string]any) spec.Opaque {
		port["address"] = "127.0.0.1"
		return spec.Opaque{"publish": map[string]any{"page": port}}
	}
	app, other := receiptOf(t, "on.app"), receiptOf(t, "on.other")
	driver.is("on.app", "running")
	_, first, err := app.Publish(app.ctx, "on.app", at(map[string]any{"port": "auto"}))
	if err := errors.Join(err, first.Stand(), first.Done()); err != nil {
		t.Fatal(err)
	}
	_, next, err := app.Publish(app.ctx, "on.app", at(map[string]any{"port": 45000}))
	if err := errors.Join(err, next.Stand()); err != nil { // its checks fail
		t.Fatal(err)
	}
	if _, _, err := other.Publish(other.ctx, "on.other", at(map[string]any{})); err == nil || !strings.Contains(err.Error(), "no port from 41000 to 41000 is free") {
		t.Errorf("another gets the port of the former revision: %v", err)
	}
}

// TestAStoppedDeploymentLeavesItsAutoPort (D-PUB-3), when no other port is free, and keeps a derived one.
func TestAStoppedDeploymentLeavesItsAutoPort(t *testing.T) {
	driver, change, published := publishing(t, "on: {pod: {description: d, from: web, app: {pod: {description: d, from: web, publish: {page: {port: auto}}}}, other: {pod: {description: d, from: web, publish: {page: {}}}}}}\n", "port_range: {from: 41000, to: 41000}\n")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(change(opRealize, "on.app", ""))
	if err := change(opRealize, "on.other", ""); err == nil || !strings.Contains(err.Error(), "no port from 41000 to 41000 is free") {
		t.Errorf("the port of one that runs is given to another: %v", err)
	}
	driver.is("on.app", "absent") // somebody removed it without charly
	must(change(opRealize, "on.other", ""))
	if set, err := published("on.other"); err != nil || set["page"] != "127.0.0.1:41000" {
		t.Errorf("the port of a stopped one: %v, %v", set, err)
	}
	must(change(opTransition, "on.other", "stopped"))
	if err := change(opRealize, "on.app", ""); err == nil || !strings.Contains(err.Error(), "no port from 41000 to 41000 is free") {
		t.Errorf("a derived port is given to another while its deployment is stopped: %v", err)
	}
}

// TestAPortIsHeldAsALeaseIs (D-HW-12): while its deployment runs, whatever a document pins and however its next
// realization ends, until charly stops it, from whatever project, or its driver says that it is stopped or absent.
func TestAPortIsHeldAsALeaseIs(t *testing.T) {
	const app, other = "app: {pod: {description: d, from: web, publish: {page: {port: auto}}}}", "other: {pod: {description: d, from: web, publish: {page: {port: 41000}}}}"
	driver, change, _ := publishing(t, "on: {pod: {description: d, from: web, "+app+"}}\n", "port_range: {from: 41000, to: 41001}\n")
	must := func(errs ...error) {
		t.Helper()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
	}
	project := func(root string) {
		p := loadedOf(t, root+publishedBox)
		theProject.outcome.Store(&loadOutcome{project: p})
	}
	must(change(opRealize, "on.app", ""))
	has := ports(t, driver)["page"].Port.Pinned
	pins := strings.Replace(other, "41000", fmt.Sprint(has), 1)
	project("on: {pod: {description: d, from: web, " + app + ", " + pins + "}}\n") // which on.app runs with
	refused := func(when string) {
		t.Helper()
		if err := change(opRealize, "on.other", ""); status.Code(callerror.Answer(err)) != codes.Aborted || !strings.Contains(err.Error(), "which on.app has") {
			t.Errorf("%s: %v", when, err)
		}
	}
	refused("it runs")
	driver.err = errors.New("the image is gone")
	if change(opRealize, "on.app", "") == nil || ports(t, driver)["page"].Port.Pinned == has {
		t.Fatalf("a driver that fails realizes it, at %s", addresses(ports(t, driver)))
	}
	driver.err = nil
	refused("its next realization failed") // the former revision still runs
	must(change(opTransition, "on.app", "stopped"))
	project("on: {pod: {description: d, from: web, " + pins + "}}\n") // which has no on.app
	must(change(opRealize, "on.other", ""))
}

// TestADeploymentThatNeverRanIsNoHolder: its driver failed and says that it is absent, so another one starts with the port
// that it was to have (D-HW-12).
func TestADeploymentThatNeverRanIsNoHolder(t *testing.T) {
	const pins = "pod: {description: d, from: web, publish: {page: {port: 41000}}}"
	driver, change, _ := publishing(t, "on: {pod: {description: d, from: web, app: {"+pins+"}, other: {"+pins+"}}}\n", "")
	if err := errors.Join(change(opRealize, "on.app", ""), change(opTransition, "on.app", "stopped")); err != nil {
		t.Fatal(err)
	}
	driver.err = errors.New("the image is gone")
	if change(opRealize, "on.other", "") == nil {
		t.Fatal("a driver that fails realizes it")
	}
	driver.err = nil
	driver.is("on.other", "absent")
	if err := change(opTransition, "on.app", "running"); err != nil {
		t.Error(err)
	}
}

// TestAStartHoldsItsPortsWhereItsDriverStartsIt: the state forgot the driver, because the deployment was absent, and the
// next realization failed. It is started inside the deployment around it, and holds its port there, not on this host.
func TestAStartHoldsItsPortsWhereItsDriverStartsIt(t *testing.T) {
	const pins = "pod: {description: d, from: web, publish: {page: {port: 41000}}}"
	driver, change, _ := publishing(t, "on: {pod: {description: d, from: web, app: {"+pins+"}, other: {"+pins+"}}}\nhost: {"+pins+"}\n", "")
	if err := change(opRealize, "on.app", ""); err != nil {
		t.Fatal(err)
	}
	driver.is("on.app", "absent") // somebody removed it without charly
	driver.err = errors.New("the image is gone")
	if change(opRealize, "on.app", "") == nil {
		t.Fatal("a driver that fails realizes it")
	}
	driver.err = nil
	if err := errors.Join(change(opTransition, "on.app", "running"), change(opRealize, "host", "")); err != nil {
		t.Error(err)
	}
	if err := change(opRealize, "on.other", ""); err == nil || !strings.Contains(err.Error(), "which on.app has") {
		t.Errorf("another gets its port inside the same deployment: %v", err)
	}
}

// TestAPlaceThatTheStateDoesNotKnow is that of the document: a charly before this record has realized it.
func TestAPlaceThatTheStateDoesNotKnow(t *testing.T) {
	publishing(t, "a: {pod: {description: d, from: web, x: {pod: {description: d, from: web}}}}\n", "")
	realizedAt(t, "a.x", map[string]spec.GrantKey{})
	x := receiptOf(t, "a.x")
	if around, err := x.load.runsIn(x.n); err != nil || x.load.refs[around] != "a" {
		t.Errorf("a.x runs inside %q, %v", x.load.refs[around], err)
	}
}

// TestOneThatWasRemovedElsewhereMoves: its driver says that it is absent, so its next realization is where the document
// has it by now, as it takes the selected driver (D-DRV-1).
func TestOneThatWasRemovedElsewhereMoves(t *testing.T) {
	const x, around = "x: {pod: {description: d, from: web}}", "a: {pod: {description: d, from: web"
	driver, change, _ := publishing(t, around+"}, "+x+"}\n", "")
	if err := change(opRealize, "a.x", ""); err != nil {
		t.Fatal(err)
	}
	p := loadedOf(t, around+", "+x+"}}\n"+publishedBox)
	theProject.outcome.Store(&loadOutcome{project: p})
	for _, c := range []struct {
		state  string
		inside bool
	}{{"stopped", false}, {"absent", true}} {
		driver.is("a.x", c.state)
		if err := change(opRealize, "a.x", ""); err != nil || (driver.realized[len(driver.realized)-1].Parent != nil) != c.inside {
			t.Errorf("%s: %v, inside a: %t", c.state, err, !c.inside)
		}
	}
}

// TestNoNameOfADeploymentIsInTheWay: the ports are chosen under a lock that is no file of a deployment, and what the
// state store has not finished is no deployment.
func TestNoNameOfADeploymentIsInTheWay(t *testing.T) {
	_, change, published := publishing(t, "ports: {pod: {description: d, from: web, publish: {page: {port: 41235}}}}\napp: {pod: {description: d, from: web, publish: {page: {}}}}\n", "")
	state, err := hostStateStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state.Dir(), ".commit-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ports", "app"} {
		if err := change(opRealize, name, ""); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if set, err := published(name); err != nil || len(set) != 1 {
			t.Errorf("%s: %v, %v", name, set, err)
		}
	}
	release, err := lockHost(t.Context(), "ports")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = release() }()
	app := receiptOf(t, "app")
	over, stop := context.WithCancel(app.ctx)
	stop()
	if _, _, err := app.Publish(over, "app", spec.Opaque{}); !errors.Is(err, context.Canceled) {
		t.Errorf("a call that has ended waits for another charly: %v", err)
	}
}

// pickyBaker is the pickyKind that also builds.
type pickyBaker struct {
	pickyKind
	baker *baker
}

func (p pickyBaker) Build(ctx context.Context, in *pb.BuildInput, _ ...grpc.CallOption) (*pb.BuildOutput, error) {
	return p.baker.Build(ctx, in)
}

// TestAPortIsNeverOneThatADocumentPins (D-PUB-3), in the project or in the local document, also through an alias, and
// before the deployment that pins it is realized.
func TestAPortIsNeverOneThatADocumentPins(t *testing.T) {
	const box = "base: {source: {description: d, oci: 'docker.io/library/debian:slim', os: deb}}\n" + systems + "web: {description: d, from: base, provide: {endpoint: {page: {port: 8080}, admin: {port: 9090}}}}\n"
	driver, change, _ := publishing(t, "on: {pod: {description: d, from: web, app: {pod: {description: d, from: web, publish: {page: {port: auto}}}}}}\nfront: {pod: {description: d, from: web, publish: {admin: &pin {port: 40000}}}}\nback: {pod: {description: d, from: web, publish: {admin: *pin}}}\n",
		"port_range: {from: 40000, to: 40002}\n"+box+"mine: {pod: {description: d, from: web, publish: {page: {port: 40001}}}}\non: {pod: {description: d, from: web, own: {pod: {description: d, from: web, publish: {page: {port: auto}}}}}}\n")
	for _, key := range []spec.Key{"kind:candy", "kind:source", "kind:pod"} {
		running(t, hostPlugin(t, key).Key, pickyKind{}, key, opValidate, opResolve)
	}
	candy := hostPlugin(t, "kind:candy") // it also builds the box that the local document declares
	running(t, candy.Key, pickyBaker{baker: &baker{t: t, key: candy.Key}}, "kind:candy", opValidate, opResolve, opBuild)
	if err := change(opRealize, "on.app", ""); err != nil {
		t.Fatal(err)
	} else if ports(t, driver)["page"].Port.Pinned != 40002 {
		t.Errorf("%v, at %s", err, addresses(ports(t, driver)))
	}
	if err := change(opTransition, "on.app", "absent"); err != nil {
		t.Fatal(err)
	}
	if err := change(opRealize, "on.own", ""); err != nil {
		t.Fatal(err)
	} else if ports(t, driver)["page"].Port.Pinned != 40002 {
		t.Errorf("one of the local document: %v, at %s", err, addresses(ports(t, driver)))
	}
}

// TestAnAddressWrittenAsANameIsTheOneItBinds (D-PUB-4): for the driver, for the store, for another endpoint,
// and for the programs of this host.
func TestAnAddressWrittenAsANameIsTheOneItBinds(t *testing.T) {
	program, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = program.Close() }()
	taken := program.Addr().(*net.TCPAddr).Port
	driver, change, published := publishing(t, "other: {pod: {description: d, from: web, publish: {admin: {port: 41235, address: localhost}}}}\nboth: {pod: {description: d, from: web, publish: {page: {port: 41236}, admin: {port: 41236, address: localhost}}}}\nauto: {pod: {description: d, from: web, publish: {page: {port: auto, address: localhost}}}}\n",
		fmt.Sprintf("port_range: {from: %d, to: %d}\n", taken, taken))
	if err := change(opRealize, "other", ""); err != nil {
		t.Fatal(err)
	}
	if got := ports(t, driver)["admin"].Address; got != "127.0.0.1" {
		t.Errorf("the driver got the address %s", got)
	}
	if set, err := published("other"); err != nil || said(set) != `{"admin":"127.0.0.1:41235"}` {
		t.Errorf("the store: %v, %v", set, err)
	}
	for identity, want := range map[string]string{
		"both": "both pin 127.0.0.1:41236",
		"auto": "no port from ",
	} {
		if err := change(opRealize, identity, ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %s", identity, err, want)
		}
	}
}

// TestANameInsideAnotherDeploymentIsRefused, because it could be the address of another one there (D-PUB-2), and holds
// nothing.
func TestANameInsideAnotherDeploymentIsRefused(t *testing.T) {
	const at = "{pod: {description: d, from: web, publish: {page: {port: 41000, address: %s}}}}"
	_, change, _ := publishing(t, fmt.Sprintf("on: {pod: {description: d, from: web, a: "+at+", b: "+at+"}}\n", "localhost", "127.0.0.1"), "")
	err := change(opRealize, "on.a", "")
	if err == nil || !strings.Contains(err.Error(), "on.a: publish: invalid: the endpoint page is published at localhost inside on, ") {
		t.Errorf("a name: %v", err)
	}
	if err := change(opRealize, "on.b", ""); err != nil {
		t.Error(err)
	}
}

// TestTheRecordsOfThePortsFitTheSchema (D-SCH-1): each has its values under names.
func TestTheRecordsOfThePortsFitTheSchema(t *testing.T) {
	const pins = "pod: {description: d, from: web, publish: {page: {}, admin: {port: auto}}}"
	_, change, _ := publishing(t, "on: {pod: {description: d, from: web, app: {"+pins+"}}}\nhost: {"+pins+"}\n", "")
	schema, err := composeDocumentSchema(schemaScope())
	if err != nil {
		t.Fatal(err)
	}
	ctx := schema.Instance.Ctx
	for identity, inside := range map[spec.Ref]string{"on.app": "on", "host": "host"} {
		if err := change(opRealize, string(identity), ""); err != nil {
			t.Fatal(err)
		}
		for name, value := range map[spec.Name]string{
			publication.Record: "#PublicationRecord", publication.Last: "#PublicationRecord", publication.Chosen: "#PublicationRecord", publication.Claims: "#PublicationRecord",
			publication.Places: fmt.Sprintf("{#GrantKey, identity: %q}", inside),
		} {
			var record spec.Opaque
			if _, err := recorded(identity, name, &record); err != nil || len(record) != 2 {
				t.Errorf("%s: %s has %d entries, %v", identity, name, len(record), err)
			}
			shape := ctx.CompileString("close({[#Name]: "+value+"})", cue.Scope(schema.Instance.Value))
			kept, _ := json.Marshal(record)
			if err := shape.Unify(ctx.CompileBytes(kept)).Validate(cue.Concrete(true)); err != nil {
				t.Errorf("%s: %s: %v", identity, name, err)
			}
		}
	}
}

// TestEveryMethodOfADriverGetsThePortsTheDeploymentHas (D-DEF-3), whatever its document says.
func TestEveryMethodOfADriverGetsThePortsTheDeploymentHas(t *testing.T) {
	aStateRoot(t)
	driver := &logDriver{reply: `{}`}
	p, ctx, header := logProject(t, driver, "log", "venue")
	host := newStageHost(ctx, hostCoreCall{}, p, p.named["app"])
	if err := host.Record("app", publication.Record, onPort(41235, publication.Auto)); err != nil {
		t.Fatal(err)
	}
	if _, err := hostLogRow(ctx, "kind:pod", []byte(`{"identity":"app"}`), header, nil); err != nil {
		t.Fatal(err)
	}
	const want = `{"page":{"address":"127.0.0.1","port":41235}}`
	if got, _ := json.Marshal(driver.asked[0].Body["publish"]); string(got) != want {
		t.Errorf("log got %s", got)
	}
	call := hostCoreCall{Context: ctx, found: &foundNode{ref: "app", load: p, n: p.named["app"]}}
	if _, in, err := call.driven(ctx, p, p.named["app"]); err != nil {
		t.Error(err)
	} else if got, _ := json.Marshal(in.Body["publish"]); string(got) != want {
		t.Errorf("copy got %s", got)
	}
	reads := &readDriver{answer: `{"state":"running"}`}
	running(t, "github.com/opencharly/plugin-podman@b0", reads, "driver:podman", opStatus)
	if _, err := askDriver(ctx, call, opStatus); err != nil || !strings.Contains(reads.asked[0], `"publish":`+want) {
		t.Errorf("status: %v, asked %q", err, reads.asked)
	}
	brokenRecord(t, "app", publication.Record)
	if _, err := call.deployedInput(ctx, p, p.named["app"]); err == nil || !strings.Contains(err.Error(), "record publication") {
		t.Errorf("without its state: %v", err)
	}
}

// TestTheLocalDocumentIsLoadedOnce, also where it is the project of the call. Outside a project it is alone. An endpoint
// with the port `auto` pins none.
func TestTheLocalDocumentIsLoadedOnce(t *testing.T) {
	publishing(t, "app: {pod: {description: d, from: web, publish: {page: {port: auto}}}}\n", "")
	ctx := inTheProject(t)
	loads, err := loadsOf(ctx, "x")
	if err != nil || len(loads) != 2 {
		t.Fatalf("%d loads, %v; want the project and the local document", len(loads), err)
	}
	if again, err := withLocal(ctx, loads[1:]); err != nil || len(again) != 1 {
		t.Errorf("%d loads, %v; want the local document alone", len(again), err)
	}
	shared := append(make([]*loadedProject, 0, 2), loads[0]) // of the call, whose rows use it at the same time
	if with, err := withLocal(ctx, shared); err != nil || len(with) != 2 || shared[:2][1] != nil {
		t.Errorf("%d loads, %v; the shared ones have %v", len(with), err, shared[:2][1])
	}
	others := publication.NewOthers()
	if pinned(loads, others); !reflect.DeepEqual(others, publication.NewOthers()) {
		t.Errorf("the documents pin %v", others)
	}
	theProject.outcome.Store(&loadOutcome{err: noProjectError{"/tmp"}})
	if alone, err := loadsOf(ctx, "x"); err != nil || len(alone) != 1 {
		t.Errorf("%d loads outside a project, %v; want the local document alone", len(alone), err)
	}
	faulty := errors.New("charly.yml:3: no such kind")
	theProject.outcome.Store(&loadOutcome{err: faulty})
	if loads, err := loadsOf(ctx, "x"); err == nil || !strings.Contains(err.Error(), faulty.Error()) { // its pins would be missed
		t.Errorf("%d loads of a project that does not load, %v", len(loads), err)
	}
}

// brokenRecord breaks one record of the state of a deployment that a driver has realized.
func brokenRecord(t *testing.T, identity string, name spec.Name) {
	t.Helper()
	realizedAt(t, spec.Ref(identity), map[string]spec.GrantKey{"at": {Identity: spec.Ref(identity)}})
	if err := receiptOf(t, identity).Record(spec.Ref(identity), name, map[string]any{"at": 1, "state": 1, "place": 1, "item": 1}); err != nil {
		t.Fatal(err)
	}
}

// realizedAt records that a driver has realized the deployment, and its place.
func realizedAt(t *testing.T, identity spec.Ref, place any) {
	t.Helper()
	state := &stageHost{}
	if err := errors.Join(state.Record(identity, stage.DriverRecord, spec.SelectedDriver{"pod": "podman"}), state.Record(identity, stage.Placed, place)); err != nil {
		t.Fatal(err)
	}
}

// holding records what the deployment holds.
func holding(t *testing.T, identity spec.Ref, held publication.Held) {
	t.Helper()
	state := &stageHost{}
	if err := errors.Join(state.Record(identity, publication.Chosen, held.Ports), state.Record(identity, publication.Places, held.Place)); err != nil {
		t.Fatal(err)
	}
}

// TestAStartNeedsNoDocument: the ports of the others are in their state. A call that has ended blames no document.
func TestAStartNeedsNoDocument(t *testing.T) {
	publishing(t, "app: {pod: {description: d, from: web}}\n", "mine: [\n")
	app := receiptOf(t, "app")
	if err := app.Record("app", publication.Claims, onPort(41000, publication.Derived)); err != nil {
		t.Fatal(err)
	}
	if choice, err := app.Take(app.ctx, "app"); err != nil || len(choice.Ports) != 1 {
		t.Errorf("a start beside a local document that does not load: %v, %v", choice.Ports, err)
	}
	over, end := context.WithCancel(app.ctx)
	end()
	if err := noLocalDocument(over, "app", "why"); !errors.Is(err, context.Canceled) {
		t.Errorf("a call that is over: %v", err)
	}
}

// TestWhatCannotBeWrittenIsSaid (D-DEP-5): a choice that is not recorded is none, whichever of its records it is.
func TestWhatCannotBeWrittenIsSaid(t *testing.T) {
	publishing(t, "app: {pod: {description: d, from: web, publish: {page: {}}}}\n", "")
	app := receiptOf(t, "app")
	if err := app.Record("app", stage.Moved, spec.StatusOutput{State: "stopped"}); err != nil {
		t.Fatal(err)
	}
	state, err := hostStateStore()
	if err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(state.Dir(), "app")
	if err := os.Chmod(own, 0o500); err != nil {
		t.Fatal(err)
	}
	if _, choice, err := app.Publish(app.ctx, "app", spec.Opaque{"publish": map[string]any{"page": map[string]any{"address": "127.0.0.1"}}}); !errors.Is(err, os.ErrPermission) || choice.Write != nil {
		t.Errorf("a choice that is not recorded: %v", err)
	}
	if err := os.Chmod(own, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []spec.Name{publication.Places, publication.Chosen} {
		inTheWay := filepath.Join(own, string(name)+".json")
		if err := os.MkdirAll(filepath.Join(inTheWay, "x"), 0o700); err != nil {
			t.Fatal(err)
		}
		if choice, err := app.hold("app", "", publication.Held{}, nil); err == nil || !strings.Contains(err.Error(), "record "+string(name)+": ") || choice.Write != nil {
			t.Errorf("a hold whose %s is not recorded: %v", name, err)
		}
		if err := os.RemoveAll(inTheWay); err != nil {
			t.Fatal(err)
		}
	}
}

// TestWhatCannotBeReadIsSaid: the state of this deployment or of another one, the range, a document, and an address.
func TestWhatCannotBeReadIsSaid(t *testing.T) {
	const root = "app: {pod: {description: d, from: web, publish: {page: {port: auto}}}}\nother: {pod: {description: d, from: web}}\n"
	local := func(text string) func(*testing.T) {
		return func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(os.Getenv("CHARLY_CONFIG_HOME"), spec.UnifiedFileName), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for want, c := range map[string]struct {
		breaks  func(*testing.T)
		address string
	}{
		"other: record publication-claims":         {func(t *testing.T) { brokenRecord(t, "other", publication.Claims) }, "127.0.0.1"},
		"app: record publication-chosen":           {func(t *testing.T) { brokenRecord(t, "app", publication.Chosen) }, "127.0.0.1"},
		"app: record publication":                  {func(t *testing.T) { brokenRecord(t, "app", publication.Record) }, "127.0.0.1"},
		"app: record publication-last":             {func(t *testing.T) { brokenRecord(t, "app", publication.Last) }, "127.0.0.1"},
		"other: record publication-place":          {func(t *testing.T) { brokenRecord(t, "other", publication.Places) }, "127.0.0.1"},
		"charly.yml:1: port_range":                 {local("port_range: {from: a}\n"), "127.0.0.1"},
		"charly.yml:2: port_range":                 {local("mine: {}\nport_range: {from: 41001, to: 41000}\n"), "127.0.0.1"},
		"the local document does not load":         {local("mine: {pod: {from: nothing}}\n"), "127.0.0.1"},
		"this host finds no IPv4 address for it: ": {func(*testing.T) {}, "a.name.invalid"},
	} {
		publishing(t, root, "")
		c.breaks(t)
		app := receiptOf(t, "app")
		_, _, err := app.Publish(app.ctx, "app", spec.Opaque{"publish": map[string]any{"page": map[string]any{"address": c.address}}})
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "does not load") != strings.Contains(want, "does not load") {
			t.Errorf("%v, want %q", err, want)
		}
	}
	publishing(t, root, "")
	app := receiptOf(t, "app")
	if _, _, err := app.Publish(app.ctx, "app", spec.Opaque{"publish": map[string]any{"another": map[string]any{}}}); err == nil || !strings.Contains(err.Error(), `the stack provides no endpoint "another"`) {
		t.Errorf("an endpoint that is not there: %v", err)
	}
	for _, written := range []any{make(chan int), "a word"} {
		if _, _, err := app.Publish(app.ctx, "app", spec.Opaque{"publish": written}); err == nil || !strings.Contains(err.Error(), "json: ") {
			t.Errorf("a body that is no JSON, or no map: %v", err)
		}
	}
	state, err := hostStateStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(state.Dir(), 0o300); err != nil { // its files, and no list
		t.Fatal(err)
	}
	if err := app.held(app.ctx, publication.NewOthers()); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("without a list of the others: %v", err)
	}
	if err := os.Chmod(state.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	local("mine: [\n")(t)
	if within, err := portRange(app.ctx); err == nil {
		t.Errorf("the range of a document that is not read: %v", within)
	}
	before, noStore := hostStateStore, errors.New("no state root")
	hostStateStore = func() (*statestore.Store, error) { return nil, noStore }
	err = app.held(app.ctx, publication.NewOthers())
	if hostStateStore = before; !errors.Is(err, noStore) {
		t.Errorf("without the store: %v", err)
	}
	for _, unread := range []struct {
		of     string
		record spec.Name
	}{{"app", publication.Chosen}, {"app", publication.Claims}, {"app", stage.Placed}, {"other", publication.Chosen}} { // a start reads its own ports, and those of the others
		publishing(t, root, "")
		app := receiptOf(t, "app")
		if err := app.Record("app", publication.Claims, onPort(41000, publication.Auto)); err != nil {
			t.Fatal(err)
		}
		brokenRecord(t, unread.of, unread.record)
		if _, err := app.Take(app.ctx, "app"); err == nil || !strings.Contains(err.Error(), unread.of+": record "+string(unread.record)) {
			t.Errorf("a start without the record %s of %s: %v", unread.record, unread.of, err)
		}
	}
	over, end := context.WithCancel(app.ctx)
	end()
	if _, _, err := app.Publish(over, "app", spec.Opaque{"publish": map[string]any{"page": map[string]any{"address": "127.0.0.1"}}}); status.Code(callerror.Answer(err)) != codes.Canceled {
		t.Errorf("a call that is over: %v", err)
	}
	for _, name := range []spec.Name{stage.Moved, publication.Record} {
		_, _, published := publishing(t, root, "")
		brokenRecord(t, "app", name)
		if set, err := published("app"); err == nil || !strings.Contains(err.Error(), "app: record "+string(name)) {
			t.Errorf("%s: %v, %v", name, set, err)
		}
	}
}

// onPort is the endpoint page at the port of this host.
func onPort(port int, mode string) publication.Set {
	return publication.Set{"page": {Address: "127.0.0.1", Port: port, Mode: mode}}
}

// receiptOf is the receipt of the stages of a deployment, in the load the test has.
func receiptOf(t *testing.T, name string) *stageHost {
	t.Helper()
	load := theProject.outcome.Load().project
	ctx := inTheProject(t)
	return newStageHost(ctx, hostCoreCall{Context: ctx}, load, load.named[spec.Ref(name)])
}

// TestOnlyADeploymentOfThisHostAvoidsItsPrograms: the ports of one inside another deployment are not those of this
// host. A port of tcp and the same one of udp are two.
func TestOnlyADeploymentOfThisHostAvoidsItsPrograms(t *testing.T) {
	program, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = program.Close() }()
	port := program.Addr().(*net.TCPAddr).Port
	publishing(t, "app: {pod: {description: d, from: web, publish: {page: {}}}, beside: {pod: {description: d, from: web, publish: {page: {}}}}}\nouter: {pod: {description: d, from: web, inner: {pod: {description: d, from: web, publish: {page: {}}}}}}\n"+
		"two: {pod: {description: d, from: web, publish: {page: {}, voice: {}}}}\n", fmt.Sprintf("port_range: {from: %d, to: %d}\n", port, port))
	body := spec.Opaque{"publish": map[string]any{"page": map[string]any{"address": "127.0.0.1"}}}
	for _, name := range []spec.Ref{"app", "app.beside"} {
		host := receiptOf(t, string(name))
		if _, _, err := host.Publish(host.ctx, name, body); err == nil || !strings.Contains(err.Error(), "is free for the endpoint page") {
			t.Errorf("%s: the port of a program: %v", name, err)
		}
	}
	inner := receiptOf(t, "outer.inner")
	if out, _, err := inner.Publish(inner.ctx, "outer.inner", body); err != nil || !strings.Contains(fmt.Sprint(out), fmt.Sprintf("address:127.0.0.1 port:%d", port)) {
		t.Errorf("inside another deployment: %v, %v", out, err)
	}
	two := receiptOf(t, "two")
	endpoints, err := two.publishes(spec.Opaque{"publish": map[string]any{"page": map[string]any{}, "voice": map[string]any{}}})
	if err != nil || len(endpoints) != 2 || endpoints[0].Guest != "8080" || endpoints[1].Guest != "8080" || endpoints[0].Transport == endpoints[1].Transport {
		t.Errorf("%v, %v", endpoints, err)
	}
	if _, err := two.publishes(spec.Opaque{"publish": map[string]any{"other": map[string]any{}}}); err == nil || !strings.Contains(err.Error(), `provides no endpoint "other"`) {
		t.Errorf("an endpoint nobody provides: %v", err)
	}
}

// TestADeploymentWithoutPortsWaitsForNobody: it is realized while another command chooses ports, and has no record.
func TestADeploymentWithoutPortsWaitsForNobody(t *testing.T) {
	driver, change, _ := publishing(t, "app: {pod: {description: d, from: web}}\n", "")
	release, err := lockHost(t.Context(), "ports")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := release(); err != nil {
			t.Error(err)
		}
	}()
	done := make(chan error, 1)
	go func() {
		done <- errors.Join(change(opRealize, "app", ""), change(opTransition, "app", "stopped"), change(opTransition, "app", "running"))
	}()
	select {
	case err := <-done:
		if err != nil || len(driver.realized) != 1 {
			t.Fatalf("%v, realized %d times", err, len(driver.realized))
		}
	case <-time.After(30 * time.Second):
		t.Fatal("it waits for the ports of another")
	}
	for _, name := range []spec.Name{publication.Record, publication.Last, publication.Claims, publication.Chosen} {
		var ports publication.Set
		if _, err := recorded("app", name, &ports); len(ports) > 0 || err != nil {
			t.Errorf("a record %s of no ports: %v, %v", name, ports, err)
		}
	}
}

// TestADeploymentThatPublishesNoMoreHoldsNothing, once its driver has realized it without ports or has started it: a
// realization that was given up left a hold. When it was stopped, it had a port and held none.
func TestADeploymentThatPublishesNoMoreHoldsNothing(t *testing.T) {
	was := onPort(41000, publication.Auto)
	for name, c := range map[string]struct {
		holds, takes publication.Set
		change, to   string
	}{
		"held, realized":                {was, nil, opRealize, ""},
		"held, started":                 {was, nil, opTransition, "running"},
		"stopped with a port, realized": {nil, was, opRealize, ""},
	} {
		_, change, published := publishing(t, "app: {pod: {description: d, from: web}}\n", "")
		realizedAt(t, "app", map[string]spec.GrantKey{"at": {Identity: "app"}})
		holding(t, "app", publication.Held{}.And("app", "", c.holds))
		app := receiptOf(t, "app")
		if err := errors.Join(app.Record("app", publication.Claims, c.takes), change(c.change, "app", c.to)); err != nil {
			t.Fatal(err)
		}
		if _, _, claims, held, err := portsOf("app"); err != nil || len(held.Ports) != 0 || len(claims) != 0 {
			t.Errorf("%s: held %v, a start takes %v, %v", name, held, claims, err)
		}
		if set, err := published("app"); err != nil || len(set) != 0 {
			t.Errorf("%s: the store says %v, %v", name, set, err)
		}
	}
}

// TestThePortsAreReadOnlyOfADeploymentOfTheCall (D-ROLE-7).
func TestThePortsAreReadOnlyOfADeploymentOfTheCall(t *testing.T) {
	_, _, published := publishing(t, "app: {pod: {description: d, from: web, publish: {page: {}}}}\n", "")
	for name, want := range map[string]codes.Code{"web": codes.InvalidArgument, "elsewhere": codes.NotFound} {
		if set, err := published(name); status.Code(callerror.Answer(err)) != want || !strings.Contains(err.Error(), "get publication") {
			t.Errorf("%s: %v, %v", name, set, err)
		}
	}
	if _, err := hostPublicationRow(t.Context(), "app", nil); err == nil {
		t.Error("a request of no call is answered")
	}
}
