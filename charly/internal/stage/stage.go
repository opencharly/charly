// Package stage is core's stage sequencer: it runs a deployment's realization in the order DESIGN §14.3 gives,
// under the deployment lock (D-DEP-4), over the Host a host row hands it. It knows no driver, no kind and no
// capability type (D-CORE-2): a driver is reached only through Host.Call, on the key the load gives the node.
package stage

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/opencharly/charly/charly/internal/publication"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// Host is the receipt of a caller's request for a deployment: it holds every call to the method table, selects the
// driver of the deployment (D-DRV-1) and takes the lock (D-DEP-4).
type Host interface {
	// Serves reports whether the owner of key serves method (D-ROLE-1): a method it does not serve is never called.
	Serves(key spec.Key, method string) bool
	// Call calls method on the owner of key about the node identity. input is a Go value of the method's input
	// definition; core marshals it, holds the input and the answer to the definitions (D-PROTO-6) and answers the
	// output as JSON.
	Call(ctx context.Context, key spec.Key, method string, identity spec.Ref, input any) (json.RawMessage, error)
	// Arms calls method like Call and hands each arm of the method's stream to send as its #Stream JSON, in order
	// (D-PROTO-10); send may be nil when the caller has no stream. It answers the output.
	Arms(ctx context.Context, key spec.Key, method string, identity spec.Ref, input any, send func(arm []byte) error) (json.RawMessage, error)
	// Lock takes the deployment's lock (D-DEP-4) and answers the function that ends it.
	Lock(identity spec.Ref) (release func() error, err error)
	// Await takes the lock of a volume and waits for whoever holds it (D-VOL-4, D-LAW-5).
	Await(identity spec.Ref) (release func() error, err error)
	// Extend adds the leases of the items to those the deployment holds, all of them or none, and reports whether it
	// holds one (D-HW-12).
	Extend(ctx context.Context, identity spec.Ref, items []spec.GrantItem) (bool, error)
	// Driver is the driver of the realization of identity, asked under its lock: the recorded one while the
	// deployment is not absent, and else the one the host selects (D-DRV-1).
	Driver(ctx context.Context, identity spec.Ref) (spec.SelectedDriver, error)
	// Claim records the leases of the items as those of the deployment, all of them or none (D-HW-12).
	Claim(ctx context.Context, identity spec.Ref, items []spec.GrantItem) error
	// End drops the leases of the deployment (D-HW-12).
	End(ctx context.Context, identity spec.Ref) error
	// Place says where the deployment is realized: in which venue, nil for the host, and with which volumes. Once
	// something was realized there, it stays there until that is absent (Stays).
	Place(ctx context.Context, d Deployment) (parent spec.VenueOutput, mounted []Mounted, err error)
	// Publish gives each endpoint the deployment publishes its host port, holds the ports in its state, and answers
	// the body with every port as a number (D-PUB-3). The realization takes the steps of the choice.
	Publish(ctx context.Context, identity spec.Ref, body spec.Opaque) (published spec.Opaque, ports publication.Choice, err error)
	// Take holds the ports that a start of the deployment takes: those of its last realization, and of each that failed
	// since. It refuses one that another deployment has got (D-HW-12).
	Take(ctx context.Context, identity spec.Ref) (ports publication.Choice, err error)
	// Ready runs the node's ready checks in its venue (§16.5).
	Ready(ctx context.Context, identity spec.Ref, venue spec.VenueOutput) error
	// Record keeps a record of the deployment's state, and Recorded reads one; false when the state has none
	// (D-DEP-5).
	Record(identity spec.Ref, name spec.Name, value any) error
	Recorded(identity spec.Ref, name spec.Name, into any) (bool, error)
}

// Bind is one binding a deployment's need or use makes: the registry key of the capability type's owner, and the
// input of its bind (D-CAP-4).
type Bind struct {
	Key   spec.Key
	Input spec.BindInput
}

// Deployment is what core derived from the load for one deployment. No plugin's request reaches the sequencer.
type Deployment struct {
	Key       spec.Key             // the registry key of the node's kind
	Identity  spec.Ref             // the deployment
	Body      spec.Opaque          // the node as the load holds it
	Artifact  spec.WireArtifactRef // the artifact it runs, or
	Ir        []spec.Action        // the IR it applies
	Parent    spec.VenueOutput     // the parent's venue, for a nested deployment
	Reference map[string]spec.Resolved
	Mounted   []Mounted // the volume behind each mount (D-VOL-2)
	Bind      []Bind    // the bindings its needs and uses make (D-CAP-4)
	Need      spec.Need // its needs and uses, for grant
	Use       spec.Use
}

// Command runs the realization of one deployment under its lock.
type Command struct {
	Host       Host
	Deployment Deployment
}

// bindings is the name under which the deployment's state keeps its bindings, grants the name under which it keeps
// the items its driver granted, and claims the name under which it keeps those whose leases a start takes (D-DEP-5).
const (
	bindings spec.Name = "bindings"
	grants   spec.Name = "grants"
	claims   spec.Name = "claims"
)

// Moved is the name under which the deployment's state keeps the state a command last moved it to, as a
// #StatusOutput (D-DEP-11). Without that record the deployment was never realized.
const Moved spec.Name = "moved"

// Placed is the name under which the state of a deployment or of a volume keeps the deployment that it is realized inside,
// or its own identity when that is none. It is a map of one #GrantKey, empty while it has no place.
// A driver keeps records under the same identities, and that of the volumes has one named place.
const Placed spec.Name = "inside"

// DriverRecord is the name under which the state keeps the driver that realized a deployment, its subsystem and
// word as #SelectedDriver writes them. Every later method of the deployment goes to it until it is absent (D-DRV-1).
const DriverRecord spec.Name = "driver"

// held is one recorded binding: the type that made it, and the binding itself.
type held struct {
	Key     spec.Key     `json:"key"`
	Binding spec.Binding `json:"binding"`
}

// grantedItems is what the state records of the items the driver granted: an object, because a state record is
// #Opaque (D-DEP-5).
type grantedItems struct {
	Item []spec.GrantItem `json:"item"`
}

// made is one binding made by this realization, under the name the state records it.
type made struct {
	name spec.Name
	held held
}

// Realize gives the published endpoints their ports, then runs grant, bind, admit, realize, the ready checks and
// activate, in that order, for a deployment's first realization and every later one alike (§14.3), and answers the
// row's answer (#RealizeOutput: the venue, or a volume's place) and its revision. send receives each arm of the
// driver's realize stream as JSON (D-PROTO-10) and may be nil. A method its owner does not serve is not called
// (D-ROLE-1); a failure ends the realization at that stage (D-HW-3).
func (c *Command) Realize(ctx context.Context, send func(arm []byte) error) (out spec.RealizeOutput, revision spec.Digest, err error) {
	d := c.Deployment
	end, err := c.Host.Lock(d.Identity)
	if err != nil {
		return out, "", err
	}
	defer func() { err = errors.Join(err, end()) }()
	driver, err := c.Host.Driver(ctx, d.Identity)
	if err != nil {
		return out, "", err
	}

	// place and publish: whatever reads the body reads its ports (D-PUB-3). The ports are given up when the driver has not
	// been asked to realize them, and held when that fails, because the driver may have used them.
	parent, mounted, err := c.Host.Place(ctx, d)
	if err != nil {
		return out, "", err
	}
	c.Deployment.Parent, c.Deployment.Mounted, d.Parent, d.Mounted = parent, mounted, parent, mounted
	body, ports, err := c.Host.Publish(ctx, d.Identity, d.Body)
	asked := false
	defer func() {
		if !asked {
			err = errors.Join(err, ports.GiveUp())
		}
	}()
	if err != nil {
		return out, "", err
	}
	c.Deployment.Body, d.Body = body, body

	// grant: an ungrantable need stops the realization before any effect (D-HW-3).
	items, err := c.grant(ctx)
	if err != nil {
		return out, "", err
	}
	leased := leasedItems(items)

	// claim: right after grant and before admit, the leases of the granted items are added to those the deployment
	// holds (D-HW-12). What it held stays until the realization has succeeded, because what it replaces may still run;
	// after a failure both stay, and each counts as long as the driver's status says it does.
	holds, err := c.Host.Extend(ctx, d.Identity, leased)
	if err != nil {
		return out, "", err
	}
	// bind, admit, and the bindings settled after admit and before realize (§8.3, D-CAP-4).
	before := map[spec.Name]held{}
	if _, err := c.Host.Recorded(d.Identity, bindings, &before); err != nil {
		return out, "", err
	}
	now, err := c.bind(ctx, before)
	if err != nil {
		return out, "", err
	}
	// The volumes are realized after bind and before admit, and admit gets their places (D-VOL-8).
	places, err := c.realizeVolumes(ctx)
	if err != nil {
		return out, "", errors.Join(err, c.undo(ctx, now, before))
	}
	r := spec.RealizeInput{
		Artifact: d.Artifact, Identity: d.Identity, Body: d.Body, Ir: d.Ir, Parent: d.Parent, Driver: driver,
		Binding: bindingsOf(now), Reference: d.Reference, Volume: places,
	}
	if revision, err = c.admit(ctx, r); err != nil {
		return out, "", errors.Join(err, c.undo(ctx, now, before))
	}
	if err := c.settle(ctx, before, now, items); err != nil {
		return out, "", err
	}

	// realize, then the ready checks in its venue, then activate.
	if !c.Host.Serves(d.Key, "realize") {
		return out, "", callerror.Errorf("unmet", "realize of %s: the driver has no such method", d.Identity)
	}
	// A driver that fails, or a command that dies, may have replaced part of what ran: until realize has succeeded, a
	// start takes what the last realization recorded and what this one was granted (D-HW-12).
	was, err := c.claimed()
	if err != nil {
		return out, "", err
	}
	if err := c.Host.Record(d.Identity, claims, grantedItems{Item: union(leased, was)}); err != nil {
		return out, "", err
	}
	if err := ports.Ask(); err != nil {
		return out, "", err
	}
	asked = true
	raw, err := c.Host.Arms(ctx, d.Key, "realize", d.Identity, r, send)
	if err != nil {
		return out, "", err
	}
	if err := c.realized(driver, leased, ports); err != nil {
		return out, "", err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, "", fmt.Errorf("realize of %s: %w", d.Identity, err)
	}
	if out.Venue != nil {
		if out.Venue["via"] == nil && d.Parent != nil {
			out.Venue["via"] = map[string]any(d.Parent) // the venue is reached through the parent's (D-NEST-5)
		}
		if err := c.Host.Ready(ctx, d.Identity, out.Venue); err != nil {
			return out, "", err
		}
	}
	if c.Host.Serves(d.Key, "activate") {
		in := spec.ActivateInput{Identity: d.Identity, Revision: revision}
		if _, err := c.Host.Call(ctx, d.Key, "activate", d.Identity, in); err != nil {
			return out, "", err
		}
	}
	if holds {
		if err := c.Host.Claim(ctx, d.Identity, leased); err != nil { // only what was granted now is left
			return out, "", err
		}
	}
	if err := c.Host.Record(d.Identity, Moved, spec.StatusOutput{State: "running"}); err != nil {
		return out, "", err
	}
	return out, revision, ports.Done() // it runs, whatever becomes of this
}

// realized records what the driver has realized: who it is (D-DRV-1), and the leases, the volumes and the ports that a
// start takes (D-HW-12, D-VOL-8).
func (c *Command) realized(driver spec.SelectedDriver, leased []spec.GrantItem, ports publication.Choice) error {
	if err := c.Host.Record(c.Deployment.Identity, DriverRecord, driver); err != nil {
		return err
	}
	if err := c.Host.Record(c.Deployment.Identity, claims, grantedItems{Item: leased}); err != nil {
		return err
	}
	if err := c.unmountVolumes(); err != nil {
		return err
	}
	return ports.Stand()
}

// grant calls the driver's grant and answers the items it granted (D-HW-3, D-HW-8). A deployment with a need must
// be served grant, and a need the answer holds no item for, by its type and its name, is unmet before any effect
// (D-HW-3, D-VAL-31); a use that nothing grants goes without (D-CAP-1).
func (c *Command) grant(ctx context.Context) ([]spec.GrantItem, error) {
	d := c.Deployment
	if !c.Host.Serves(d.Key, "grant") {
		if len(d.Need) > 0 {
			return nil, callerror.Errorf("unmet", "grant of %s: the driver has no such method, and the deployment has needs", d.Identity)
		}
		return nil, nil // a use that nothing grants goes without (D-CAP-1)
	}
	in := spec.GrantInput{Identity: d.Identity, Body: d.Body, Reference: d.Reference, Need: d.Need, Use: d.Use}
	raw, err := c.Host.Call(ctx, d.Key, "grant", d.Identity, in)
	if err != nil {
		return nil, err
	}
	var granted spec.GrantOutput
	if err := json.Unmarshal(raw, &granted); err != nil {
		return nil, fmt.Errorf("grant of %s: %w", d.Identity, err)
	}
	var unmet []string
	for _, need := range entries(d.Need) {
		if !slices.ContainsFunc(granted.Item, need.has) {
			unmet = append(unmet, need.String())
		}
	}
	if len(unmet) > 0 {
		slices.Sort(unmet)
		return nil, callerror.Errorf("unmet", "grant of %s: no granted item for %s", d.Identity, strings.Join(unmet, ", "))
	}
	return stricter(granted.Item, d.Need, d.Use), nil
}

// entry is one need or use: its type, its name, empty for a type that is written without one, and what is written for it.
type entry struct {
	word, name string
	fields     any
}

// entries are the needs or the uses of a deployment, each by its type and its name.
func entries(written map[string]any) []entry {
	var all []entry
	for word, of := range written {
		names, _ := of.(map[string]any)
		if len(names) == 0 {
			all = append(all, entry{word: word})
		}
		for name, fields := range names {
			all = append(all, entry{word, name, fields})
		}
	}
	return all
}

// has says whether item is one for the entry: any of its type when it has no name (D-HW-9).
func (e entry) has(item spec.GrantItem) bool {
	return e.word == string(item.Type) && (e.name == "" || e.name == string(item.Name))
}

func (e entry) String() string {
	if e.name == "" {
		return e.word
	}
	return e.word + ": " + e.name
}

// stricter gives each lease the stricter of the mode its mechanism imposes and the entry's: the item of a need or of a
// use that says `exclusive: true` is leased exclusively (D-HW-8).
func stricter(items []spec.GrantItem, need spec.Need, use spec.Use) []spec.GrantItem {
	asked := slices.DeleteFunc(slices.Concat(entries(need), entries(use)), func(e entry) bool {
		fields, _ := e.fields.(map[string]any)
		return fields["exclusive"] != true
	})
	for i, item := range items {
		if item.Lease != nil && slices.ContainsFunc(asked, func(e entry) bool { return e.has(item) }) {
			lease := *item.Lease
			lease.Mode = "exclusive"
			items[i].Lease = &lease
		}
	}
	return items
}

// bind makes each binding in memory; nothing is recorded until admit has passed (D-CAP-4). A failure ends the
// bindings made that the state did not hold as they are.
func (c *Command) bind(ctx context.Context, before map[spec.Name]held) ([]made, error) {
	d := c.Deployment
	now := make([]made, 0, len(d.Bind))
	for _, b := range d.Bind {
		if !c.Host.Serves(b.Key, "bind") {
			continue // a use that goes without has no binding (D-CAP-4)
		}
		raw, err := c.Host.Call(ctx, b.Key, "bind", d.Identity, b.Input)
		if err != nil {
			return nil, errors.Join(err, c.undo(ctx, now, before))
		}
		var bound spec.BindOutput
		if err := json.Unmarshal(raw, &bound); err != nil {
			return nil, errors.Join(fmt.Errorf("bind of %s: %w", d.Identity, err), c.undo(ctx, now, before))
		}
		now = append(now, made{name: recordName(b), held: held{Key: b.Key, Binding: bound.Binding}})
	}
	return now, nil
}

// admit asks the driver to admit the one input of admit and realize (D-ROLE-1), and answers the revision: the
// driver's when it serves admit, else the digest of the input. An error diagnostic of admit stops the realization
// before realize; what was bound is ended again.
func (c *Command) admit(ctx context.Context, r spec.RealizeInput) (spec.Digest, error) {
	d := c.Deployment
	encoded, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	revision := digest(encoded)
	if !c.Host.Serves(d.Key, "admit") {
		return revision, nil
	}
	raw, err := c.Host.Call(ctx, d.Key, "admit", d.Identity, spec.AdmitInput(r))
	if err != nil {
		return "", err
	}
	var admitted spec.AdmitOutput
	if err := json.Unmarshal(raw, &admitted); err != nil {
		return "", fmt.Errorf("admit of %s: %w", d.Identity, err)
	}
	for _, diag := range admitted.Diagnostic {
		if diag.Severity == "error" {
			return "", callerror.Errorf("invalid", "admit of %s: %s", d.Identity, diag.Message)
		}
	}
	if admitted.Revision != "" {
		revision = admitted.Revision
	}
	return revision, nil
}

// settle records the bindings made and the items granted (D-DEP-5) — the granted record always, so that a
// realization that granted nothing leaves none recorded — and ends the recorded bindings whose binding changed or
// that are gone, after admit and before realize (§8.3, D-CAP-4).
func (c *Command) settle(ctx context.Context, before map[spec.Name]held, now []made, granted []spec.GrantItem) error {
	after := make(map[spec.Name]held, len(now))
	for _, m := range now {
		after[m.name] = m.held
	}
	for name, was := range before {
		if same, ok := after[name]; ok && reflect.DeepEqual(same.Binding, was.Binding) {
			continue
		}
		if err := c.unbind(ctx, c.Deployment.Identity, was); err != nil {
			return err
		}
	}
	if err := c.Host.Record(c.Deployment.Identity, bindings, after); err != nil {
		return err
	}
	items := granted
	if items == nil {
		items = []spec.GrantItem{}
	}
	return c.Host.Record(c.Deployment.Identity, grants, grantedItems{Item: items})
}

// Transition moves a realized deployment to the state asked for. Before the transition to absent it ends every
// binding the state records (§8.3, D-CAP-4).
func (c *Command) Transition(ctx context.Context, to string) (err error) {
	d := c.Deployment
	end, err := c.Host.Lock(d.Identity)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, end()) }()

	if !c.Host.Serves(d.Key, "transition") {
		return callerror.Errorf("unmet", "transition of %s: the driver has no such method", d.Identity)
	}
	if to == "absent" {
		recorded := map[spec.Name]held{}
		if had, err := c.Host.Recorded(d.Identity, bindings, &recorded); err != nil {
			return err
		} else if had {
			for _, was := range recorded {
				if err := c.unbind(ctx, d.Identity, was); err != nil {
					return err
				}
			}
			if err := c.Host.Record(d.Identity, bindings, map[spec.Name]held{}); err != nil {
				return err
			}
		}
	}
	mounted, err := c.recordedVolumes()
	if err != nil {
		return err
	}
	body, err := publication.Deployed(d.Identity, d.Body, c.Host.Recorded)
	if err != nil {
		return err
	}
	var ports publication.Choice
	if to == "running" {
		if ports, err = c.take(ctx); err != nil {
			return err
		}
		for _, m := range mounted.Item { // before every start (D-VOL-8)
			if err := c.move(ctx, m, to); err != nil {
				return errors.Join(err, ports.GiveUp())
			}
		}
	}
	in := spec.TransitionInput{Identity: d.Identity, Body: body, Reference: d.Reference, To: to}
	if _, err = c.Host.Call(ctx, d.Key, "transition", d.Identity, in); err != nil {
		return err
	}
	if err := c.Host.Record(d.Identity, Moved, spec.StatusOutput{State: to}); err != nil {
		return err
	}
	switch to {
	case "running": // what it held at another place has ended
		return ports.Done()
	case "stopped", "absent":
		if err := c.giveBack(ctx); err != nil || to == "stopped" {
			return err
		}
		return c.leave(ctx, mounted)
	}
	return nil
}

// giveBack ends the leases of a deployment that its driver has stopped or removed, and its hold on its ports (D-HW-12).
func (c *Command) giveBack(ctx context.Context) error {
	if err := c.Host.Record(c.Deployment.Identity, publication.Chosen, publication.Set{}); err != nil {
		return err
	}
	if err := c.Host.Record(c.Deployment.Identity, publication.Places, map[string]spec.GrantKey{}); err != nil {
		return err
	}
	return c.Host.End(ctx, c.Deployment.Identity)
}

// leave removes the volumes made for a deployment that is absent, and what the state records of its ports, its driver and
// the leases it was granted.
func (c *Command) leave(ctx context.Context, mounted mountedVolumes) error {
	identity := c.Deployment.Identity
	for _, name := range []spec.Name{publication.Record, publication.Last, publication.Claims} {
		if err := c.Host.Record(identity, name, publication.Set{}); err != nil {
			return err
		}
	}
	for _, m := range mounted.held() {
		if m.Inner { // a node of its own stays (D-VOL-5)
			if err := c.move(ctx, m, "absent"); err != nil {
				return err
			}
		}
	}
	if err := c.Host.Record(identity, volumes, mountedVolumes{Item: []Mounted{}}); err != nil {
		return err
	}
	if err := c.forgetDriver(identity); err != nil {
		return err
	}
	return c.Host.Record(identity, claims, grantedItems{Item: []spec.GrantItem{}})
}

// forgetDriver gives the next realization of an absent deployment the selection again (D-DRV-1).
func (c *Command) forgetDriver(identity spec.Ref) error {
	return c.Host.Record(identity, DriverRecord, spec.SelectedDriver{})
}

// take takes the resources that the realization recorded, for a start or a restore: the leases and the ports (D-HW-12).
func (c *Command) take(ctx context.Context) (publication.Choice, error) {
	ports, err := c.Host.Take(ctx, c.Deployment.Identity)
	if err == nil {
		err = c.claimRecorded(ctx)
	}
	if err != nil {
		err = errors.Join(err, ports.GiveUp())
	}
	return ports, err
}

// claimRecorded claims the leases the realization recorded, when it recorded any (D-HW-12).
func (c *Command) claimRecorded(ctx context.Context) error {
	items, err := c.claimed()
	if err != nil || len(items) == 0 {
		return err
	}
	return c.Host.Claim(ctx, c.Deployment.Identity, items)
}

// claimed is the leased items the state records for a start.
func (c *Command) claimed() ([]spec.GrantItem, error) {
	var recorded grantedItems
	_, err := c.Host.Recorded(c.Deployment.Identity, claims, &recorded)
	return recorded.Item, err
}

// union is the leased items of both, one for each resource and at the stricter mode (D-HW-8).
func union(now, was []spec.GrantItem) []spec.GrantItem {
	out := slices.Clone(now)
	for _, item := range was {
		i := slices.IndexFunc(out, func(o spec.GrantItem) bool { return o.Lease.Resource == item.Lease.Resource })
		if i < 0 {
			out = append(out, item)
		} else if item.Lease.Mode == "exclusive" {
			out[i] = item
		}
	}
	return out
}

// leasedItems are the items that carry a lease.
func leasedItems(items []spec.GrantItem) []spec.GrantItem {
	leased := make([]spec.GrantItem, 0, len(items))
	for _, item := range items {
		if item.Lease != nil {
			leased = append(leased, item)
		}
	}
	return leased
}

// Capture takes a capture of a realized deployment under its lock (D-CAPTURE-4, D-CAPTURE-5). capture is the scope,
// "filesystem" or "process"; send receives each arm of the driver's stream as JSON and may be nil. It answers the
// artifact and the process digest.
func (c *Command) Capture(ctx context.Context, capture string, send func(arm []byte) error) (out spec.CaptureOutput, err error) {
	d := c.Deployment
	end, err := c.Host.Lock(d.Identity)
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, end()) }()
	if !c.Host.Serves(d.Key, "capture") {
		return out, callerror.Errorf("unmet", "capture of %s: the driver has no such method", d.Identity)
	}
	body, err := publication.Deployed(d.Identity, d.Body, c.Host.Recorded)
	if err != nil {
		return out, err
	}
	in := spec.CaptureInput{Identity: d.Identity, Body: body, Reference: d.Reference, Capture: capture}
	raw, err := c.Host.Arms(ctx, d.Key, "capture", d.Identity, in, send)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("capture of %s: %w", d.Identity, err)
	}
	return out, nil
}

// Restore returns a realized deployment to a capture it took, under its lock (D-CAPTURE-5). artifact and process are
// the capture's, derived by the host row from the caller's `from`; send receives each arm of the driver's stream as
// JSON and may be nil.
func (c *Command) Restore(ctx context.Context, artifact spec.WireArtifactRef, process spec.Digest, send func(arm []byte) error) (err error) {
	d := c.Deployment
	end, err := c.Host.Lock(d.Identity)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, end()) }()
	if !c.Host.Serves(d.Key, "restore") {
		return callerror.Errorf("unmet", "restore of %s: the driver has no such method", d.Identity)
	}
	body, err := publication.Deployed(d.Identity, d.Body, c.Host.Recorded)
	if err != nil {
		return err
	}
	ports, err := c.take(ctx)
	if err != nil {
		return err
	}
	in := spec.RestoreInput{Identity: d.Identity, Body: body, Reference: d.Reference, Artifact: artifact, Process: process}
	if _, err = c.Host.Arms(ctx, d.Key, "restore", d.Identity, in, send); err != nil {
		return err // the driver may have bound them
	}
	return ports.Done()
}

// undo ends the bindings this realization made that the state did not hold before it; the state keeps what it had
// (D-CAP-4). A binding the state held before is kept when it is the same binding; a changed one is ended like a
// new one.
func (c *Command) undo(ctx context.Context, made []made, before map[spec.Name]held) error {
	var errs []error
	for _, m := range made {
		if was, existed := before[m.name]; existed && reflect.DeepEqual(was.Binding, m.held.Binding) {
			continue
		}
		if err := c.unbind(ctx, c.Deployment.Identity, m.held); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// unbind ends one binding on the owner of the capability type that made it.
func (c *Command) unbind(ctx context.Context, identity spec.Ref, was held) error {
	if !c.Host.Serves(was.Key, "unbind") {
		return nil
	}
	in := spec.UnbindInput{Binding: was.Binding, Deployment: identity}
	_, err := c.Host.Call(ctx, was.Key, "unbind", identity, in)
	return err
}

// recordName is the name under which the state records the binding of one need or use: its type and its name.
func recordName(b Bind) spec.Name {
	return spec.Name("binding-" + string(b.Input.Need.Type) + "-" + string(b.Input.Need.Name))
}

func bindingsOf(made []made) []spec.Binding {
	out := make([]spec.Binding, 0, len(made))
	for _, m := range made {
		out = append(out, m.held.Binding)
	}
	return out
}

// digest is the revision of an input when the driver admits nothing to change it: the digest of its bytes
// (D-LAW-7).
func digest(encoded []byte) spec.Digest {
	sum := sha256.Sum256(encoded)
	return spec.Digest(fmt.Sprintf("sha256:%x", sum))
}
