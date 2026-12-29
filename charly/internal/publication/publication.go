// Package publication gives each endpoint a deployment publishes its host port (D-PUB-3), and says at which addresses
// a deployment is reached (D-PUB-4). It keeps nothing itself: a Set is a record of the deployment's state (D-DEP-5).
package publication

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// The names under which the deployment's state keeps a Set.
const (
	Record spec.Name = "publication"        // where it is reached: what its last realization and each that failed since agree on
	Last   spec.Name = "publication-last"   // what its last realization that succeeded gave it: a derived port stays by it (D-PUB-3)
	Claims spec.Name = "publication-claims" // what a start takes (D-HW-12): the ports of all of these, by their names in Chosen
	Chosen spec.Name = "publication-chosen" // what it holds: a driver has it to bind, or may have bound it
	Places spec.Name = "publication-place"  // where each that is held is: a #GrantKey under the name it is held by
)

// The words of a record's mode.
const (
	Pinned  = "pinned"
	Derived = "derived"
	Auto    = "auto"
)

// Set is where endpoints are published: by their names, or what is held (Held).
type Set map[string]spec.PublicationRecord

// Held is what a deployment holds, as it holds a lease (D-HW-12): each port under a name of its own, and where it is: the
// deployment that it runs inside, or the deployment itself on this host. An attempt that failed may have been at another
// place than the next one. A port without a place is one that has just been given back.
type Held struct {
	Ports Set
	Place map[string]spec.GrantKey
}

// Where is the place of a deployment which runs inside around, "" for this host.
func Where(identity, around spec.Ref) spec.GrantKey {
	return spec.GrantKey{Identity: cmp.Or(around, identity)}
}

// Inside is the deployment around that a place of a deployment names, "" for this host.
func Inside(identity spec.Ref, place spec.GrantKey) spec.Ref {
	if place.Identity == identity {
		return ""
	}
	return place.Identity
}

// And is what is held, with the ports of one more set, for the deployment which runs inside around, "" for none. A port
// that both have is wanted as the stronger of the two wants it: a deployment may still need it for the other one.
func (h Held) And(identity, around spec.Ref, ports Set) Held {
	out := Held{Set{}, map[string]spec.GrantKey{}}
	for name, r := range h.Ports {
		out.Ports[name], out.Place[name] = r, h.Place[name]
	}
	place := Where(identity, around)
	for _, r := range ports {
		name := heldName(place, r)
		if was, there := out.Ports[name]; there && strength(was.Mode) < strength(r.Mode) {
			r.Mode = was.Mode
		}
		out.Ports[name], out.Place[name] = r, place
	}
	return out
}

// There are the claims at one place. What a start took at a former one went with the deployment that was there.
func (s Set) There(identity, around spec.Ref) Set {
	place := Where(identity, around)
	there := maps.Clone(s)
	maps.DeleteFunc(there, func(name string, r spec.PublicationRecord) bool { return name != heldName(place, r) })
	return there
}

// heldName is the #Name by which a deployment holds a port at a place: one for each place, address and port.
func heldName(place spec.GrantKey, r spec.PublicationRecord) string {
	return fmt.Sprintf("held-%x", sha256.Sum256([]byte(string(place.Identity)+" "+at(r.Address, r.Port))))
}

// Choice is what a realization, a start or a restore holds for its deployment. The zero Choice has nothing to hold.
type Choice struct {
	Ports        Set // its ports
	Before, Then Set // what it holds when they are given up, and when it stands with them (Held)
	Sure, Claims Set // while nobody knows whether it has got them: where it is reached all the same, and what a start takes
	Write        func(name spec.Name, set Set) error
}

// GiveUp ends the hold on what nobody was asked to bind.
func (c Choice) GiveUp() error { return c.write(Chosen, c.Before) }

// Ask comes before a driver is asked to realize the ports. One that fails may have replaced the deployment, or not.
func (c Choice) Ask() error {
	if err := c.write(Claims, c.Claims); err != nil {
		return err
	}
	return c.write(Record, c.Sure)
}

// Stand says that the deployment stands with the ports. What it held before stays held until Done, because it may still
// run there.
func (c Choice) Stand() error {
	for _, set := range []struct {
		name  spec.Name
		ports Set
	}{{Last, c.Ports}, {Record, c.Ports}, {Claims, c.Then}} {
		if err := c.write(set.name, set.ports); err != nil {
			return err
		}
	}
	return nil
}

// Done ends the hold on all but the ports it stands with.
func (c Choice) Done() error { return c.write(Chosen, c.Then) }

func (c Choice) write(name spec.Name, set Set) error {
	if c.Write == nil {
		return nil
	}
	return c.Write(name, set)
}

// Others are the ports of the other deployments.
type Others struct {
	held map[int][]holder
	kept map[int]bool // by a document that pins it, or a deployment whose start takes it and that did not leave it to auto (D-PUB-3)
}

// holder is a deployment that holds a port.
type holder struct {
	by, inside spec.Ref    // inside is the deployment around it, whose addresses it has, "" for this host
	counts     func() bool // whether what it holds counts (D-HW-12)
	spec.PublicationRecord
}

// overlap reports whether two addresses are one: who binds 0.0.0.0 has each.
func overlap(a, b string) bool {
	const each = "0.0.0.0"
	return a == b || a == each || b == each
}

// NewOthers is without a port.
func NewOthers() Others { return Others{map[int][]holder{}, map[int]bool{}} }

// Keep keeps a port that a document pins from every choice.
func (o Others) Keep(port int) { o.kept[port] = true }

// Of adds the ports of another deployment from its state, which a command may change meanwhile: what it stops to hold a
// start of it takes by then, so the hold is read first. Only a port that both want makes it ask whether the hold counts.
func (o Others) Of(other spec.Ref, read func(name spec.Name, into any) error, counts func() bool) error {
	var held Held
	var claims Set
	if err := errors.Join(read(Chosen, &held.Ports), read(Places, &held.Place), read(Claims, &claims)); err != nil {
		return err
	}
	for name, r := range held.Ports {
		if place, there := held.Place[name]; there {
			o.held[r.Port] = append(o.held[r.Port], holder{other, Inside(other, place), counts, r})
		}
	}
	for _, r := range claims {
		if r.Mode != Auto {
			o.kept[r.Port] = true
		}
	}
	return nil
}

// at is who holds the port at the address, of tcp or of udp, for a deployment that runs inside around (D-PUB-2).
func (o Others) at(around spec.Ref, address string, port int) (by []spec.Ref) {
	for _, h := range o.held[port] {
		if h.inside == around && overlap(h.Address, address) && !slices.Contains(by, h.by) && h.counts() {
			by = append(by, h.by)
		}
	}
	slices.Sort(by)
	return by
}

// taken reports whether the port is none to choose, whatever the address: it is the pinned or the derived one of another
// deployment, or one holds it (D-PUB-3).
func (o Others) taken(port int) bool {
	return o.kept[port] || slices.ContainsFunc(o.held[port], func(h holder) bool { return h.counts() })
}

// Got says of each port that a start inside around takes that others hold it.
func (o Others) Got(around spec.Ref, claims Set) (got []string) {
	for _, r := range claims {
		if by := o.at(around, r.Address, r.Port); len(by) > 0 {
			got = append(got, have(by)+" "+at(r.Address, r.Port))
		}
	}
	slices.Sort(got)
	return got
}

// Left is what the deployment identity holds without what another one has got since, which it can only when this one had
// ended.
func (o Others) Left(identity spec.Ref, held Held) Held {
	left := Held{maps.Clone(held.Ports), held.Place}
	maps.DeleteFunc(left.Ports, func(name string, r spec.PublicationRecord) bool {
		place, there := held.Place[name]
		return !there || len(o.at(Inside(identity, place), r.Address, r.Port)) > 0
	})
	return left
}

// have says who they are, with the verb.
func have(by []spec.Ref) string {
	if len(by) == 1 {
		return string(by[0]) + " has"
	}
	out := make([]string, len(by))
	for i, b := range by {
		out[i] = string(b)
	}
	return strings.Join(out, " and ") + " have"
}

func at(address string, port int) string { return net.JoinHostPort(address, strconv.Itoa(port)) }

// Endpoint is one endpoint that a deployment publishes, as its `publish:` writes it. Endpoints with one port of the
// guest and one transport share one host port (D-VAL-13).
type Endpoint struct {
	Name      string
	Guest     string // its port of the guest
	Transport string // tcp or udp
	spec.Publication
}

// Resolve gives the endpoint the one address that it binds, where the document has a name (D-PUB-2). It is the
// first of IPv4 that names finds: a published address has no form for another (#Address).
func (e *Endpoint) Resolve(ctx context.Context, names *net.Resolver) error {
	found, err := names.LookupNetIP(ctx, "ip4", e.Address)
	if err == nil {
		e.Address = found[0].Unmap().String()
		return nil
	}
	if ctx.Err() != nil { // the lookup ended with the call (D-PROTO-8)
		return fmt.Errorf("the address of the endpoint %s: %w", e.Name, context.Cause(ctx))
	}
	code := "invalid"
	var failed *net.DNSError
	if errors.As(err, &failed) && failed.Temporary() {
		code = "unavailable"
	}
	return callerror.Errorf(code, "the endpoint %s is published at %s, and this host finds no IPv4 address for it: %s", e.Name, e.Address, err)
}

// Inside checks the address of an endpoint of a deployment which runs inside around. Only that one could say which
// address a name has there, and it may have no program that does, so an address is written there (D-PUB-2).
func (e Endpoint) Inside(around spec.Ref) error {
	if address, _ := netip.ParseAddr(e.Address); !address.Is4() { // of a name it is none, and no IPv4 one either
		return callerror.Errorf("invalid", "the endpoint %s is published at %s inside %s, where charly looks up no name: write its IPv4 address", e.Name, e.Address, around)
	}
	return nil
}

// mode is how the endpoint wants its port.
func (e Endpoint) mode() string {
	switch {
	case e.Port.IsDerived():
		return Derived
	case e.Port.Auto:
		return Auto
	}
	return Pinned
}

// strength orders the modes, the strongest first: a number, then a port that stays.
func strength(mode string) int { return slices.Index([]string{Pinned, Derived, Auto}, mode) }

// Assign gives each endpoint of the deployment its host port (D-PUB-3): the pinned one, the derived one that its last
// realization gave it, or the first of the range within, from the place the identity gives, that is free and that
// neither the others nor another endpoint of the deployment have. A pinned one that others hold is a conflict, and for a
// derived one the choice begins again. The deployment runs inside around, "" for this host.
func Assign(identity, around spec.Ref, endpoints []Endpoint, last Set, within spec.PortRange, others Others, free func(e Endpoint, port int) bool) (Set, error) {
	shared := map[string][]Endpoint{}
	for _, e := range endpoints {
		guest := e.Guest + "/" + e.Transport
		shared[guest] = append(shared[guest], e)
	}
	// The strongest wish of those that share a port counts for all of them.
	stronger := func(a, b Endpoint) int {
		return cmp.Or(strength(a.mode())-strength(b.mode()), strings.Compare(a.Name, b.Name))
	}
	for _, group := range shared {
		slices.SortFunc(group, stronger)
	}
	for _, group := range shared {
		for i, e := range group {
			if other := slices.IndexFunc(group[:i], func(b Endpoint) bool { return b.Address != e.Address && overlap(b.Address, e.Address) }); other >= 0 {
				return nil, callerror.Errorf("invalid", "%s: the endpoints %s and %s share one port of the guest, and nobody can bind their one port at %s and at %s (D-VAL-13)", identity, group[other].Name, e.Name, group[other].Address, e.Address)
			}
		}
	}
	groups := slices.SortedFunc(maps.Values(shared), func(a, b []Endpoint) int { return stronger(a[0], b[0]) })

	out, given := Set{}, map[int]bool{}
	give := func(group []Endpoint, port int) {
		given[port] = true
		for _, e := range group {
			out[e.Name] = spec.PublicationRecord{Address: e.Address, Port: port, Mode: group[0].mode()}
		}
	}
	// What stays as it is comes before what is chosen, and a number before a port from before.
	var choose [][]Endpoint
	var had []string // the pinned ones that others hold
	for i, group := range groups {
		port := last.settled(group, within)
		switch {
		case group[0].mode() == Pinned:
			for _, e := range group {
				where := at(e.Address, port)
				for _, before := range groups[:i] { // they pin theirs too
					if before[0].Port.Pinned == port && before[0].Transport == e.Transport && slices.ContainsFunc(before, func(b Endpoint) bool { return overlap(b.Address, e.Address) }) {
						return nil, callerror.Errorf("invalid", "%s: the endpoints %s and %s both pin %s, and have two ports of the guest (D-PUB-2)", identity, before[0].Name, group[0].Name, where)
					}
				}
				if by := others.at(around, e.Address, port); len(by) > 0 {
					had = append(had, fmt.Sprintf("the endpoint %s pins %s, which %s", e.Name, where, have(by)))
				}
			}
			give(group, port)
		case port != 0 && !given[port] && !slices.ContainsFunc(group, func(e Endpoint) bool { return len(others.at(around, e.Address, port)) > 0 }):
			give(group, port)
		default:
			choose = append(choose, group)
		}
	}
	if len(had) > 0 {
		return nil, callerror.Errorf("conflict", "%s: %s (D-PUB-2)", identity, strings.Join(had, ", and "))
	}
	for _, group := range choose {
		port, found := first(identity, within, func(port int) bool {
			return !given[port] && !others.taken(port) && !slices.ContainsFunc(group, func(e Endpoint) bool { return !free(e, port) })
		})
		if !found {
			return nil, callerror.Errorf("unavailable", "%s: no port from %d to %d is free for the endpoint %s (D-PUB-3)", identity, within.From, within.To, group[0].Name)
		}
		give(group, port)
	}
	return out, nil
}

// Same are the endpoints of the set that the other one has at the same address and port.
func (s Set) Same(other Set) Set {
	same := Set{}
	for name, r := range s {
		if other[name].Address == r.Address && other[name].Port == r.Port {
			same[name] = r
		}
	}
	return same
}

// settled is the port that endpoints which share one have without a choice: the pinned one, or the derived one that
// the last realization gave them. It is 0 where one is to be chosen.
func (s Set) settled(group []Endpoint, within spec.PortRange) int {
	switch group[0].mode() {
	case Pinned:
		return group[0].Port.Pinned
	case Derived:
		for _, e := range group {
			if was := s[e.Name]; was.Mode == Derived && within.From <= was.Port && was.Port <= within.To {
				return was.Port
			}
		}
	}
	return 0
}

// In is the body of a deployment with the ports of the set in place of what its `publish:` writes (D-DEF-3).
func (s Set) In(body spec.Opaque) spec.Opaque {
	if len(s) == 0 && body["publish"] == nil {
		return body
	}
	publish := map[string]any{}
	for name, r := range s {
		publish[name] = map[string]any{"address": r.Address, "port": r.Port}
	}
	out := maps.Clone(body)
	if out == nil {
		out = spec.Opaque{}
	}
	out["publish"] = publish
	return out
}

// Deployed is the body of a deployment with the ports it stands with, whatever its document says now (D-DEF-3). recorded
// reads one record of a deployment.
func Deployed(identity spec.Ref, body spec.Opaque, recorded func(identity spec.Ref, name spec.Name, into any) (bool, error)) (spec.Opaque, error) {
	var stands Set
	if _, err := recorded(identity, Record, &stands); err != nil {
		return nil, err
	}
	return stands.In(body), nil
}

// first is the first port of the range that is good, from the one the identity's digest names, once around.
func first(identity spec.Ref, within spec.PortRange, good func(port int) bool) (int, bool) {
	sum := sha256.Sum256([]byte(identity))
	size := within.To - within.From + 1
	from := int(binary.BigEndian.Uint32(sum[:4])) % size
	for i := range size {
		if port := within.From + (from+i)%size; good(port) {
			return port, true
		}
	}
	return 0, false
}

// Free reports whether no program of this host has the port at the address of e, which Resolve gave it. What else is
// wrong with the address is said by the program that binds it.
func Free(e Endpoint, port int) bool {
	address := at(e.Address, port)
	var bound interface{ Close() error }
	var err error
	if e.Transport == "udp" {
		bound, err = net.ListenPacket("udp", address)
	} else {
		bound, err = net.Listen("tcp", address)
	}
	if err == nil {
		err = bound.Close()
	}
	return !errors.Is(err, syscall.EADDRINUSE)
}

// Reached are the addresses of the set (D-PUB-4). An `auto` port counts only while the deployment runs.
func (s Set) Reached(running bool) spec.PublicationSet {
	out := spec.PublicationSet{}
	for name, r := range s {
		if running || r.Mode != Auto {
			out[name] = spec.Address(r.Address + ":" + strconv.Itoa(r.Port))
		}
	}
	return out
}
