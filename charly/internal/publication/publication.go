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
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// The names under which the deployment's state keeps a Set.
const (
	Record spec.Name = "publication"        // where the driver last realized it
	Chosen spec.Name = "publication-chosen" // what is held for it: a driver has it to bind, or may have bound it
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

// Held is what is held for a deployment, each under a name of its own, and where it is: the deployment that it runs
// inside, or the deployment itself on this host. An attempt that failed may have been at another place than the next one.
type Held struct {
	Ports Set
	Place map[string]spec.GrantKey
}

// Inside is the deployment around that a place of a deployment names, "" for this host.
func Inside(identity spec.Ref, place spec.GrantKey) spec.Ref {
	if place.Identity == identity {
		return ""
	}
	return place.Identity
}

// And is what is held, with the ports of one more set, for the deployment which runs inside around, "" for none.
func (h Held) And(identity, around spec.Ref, ports Set) Held {
	out := Held{Set{}, map[string]spec.GrantKey{}}
	for name, r := range h.Ports {
		out.Ports[name], out.Place[name] = r, h.Place[name]
	}
	place := spec.GrantKey{Identity: cmp.Or(around, identity)}
	for _, r := range ports {
		name := string(place.Identity) + " " + at(r.Address, r.Port)
		out.Ports[name], out.Place[name] = r, place
	}
	return out
}

// Choice is what a realization or a start holds for its deployment. The zero Choice has nothing to hold.
type Choice struct {
	Ports, Before Set // its ports, and what was held before
	Write         func(name spec.Name, set Set) error
}

// GiveUp ends the hold on what nobody was asked to bind. What was held before stays.
func (c Choice) GiveUp() error { return c.write(Chosen, c.Before) }

// Stand says that the deployment stands with the ports. They stay held until Done, because its state may say that it is
// stopped, and others get the ports of such a one.
func (c Choice) Stand() error { return c.write(Record, c.Ports) }

// Done ends the hold: the deployment runs, and has the ports it stands with.
func (c Choice) Done() error { return c.write(Chosen, Set{}) }

func (c Choice) write(name spec.Name, set Set) error {
	if c.Write == nil {
		return nil
	}
	return c.Write(name, set)
}

// Others are the ports of the other deployments, whatever address they are at.
type Others map[int][]Holder

// Holder is a deployment that has a port.
type Holder struct {
	By   spec.Ref
	Here bool        // its addresses are those of the deployment that chooses
	Over func() bool // its lease counts no more (D-HW-12): it wants the port again unless it is an `auto` one
	spec.PublicationRecord
}

// over is Over of a holder in the state. One that only pins a port in a document has none, and is never over.
func (h Holder) over() bool { return h.Over != nil && h.Over() }

// leaves reports whether the port is chosen when no other is free: a stopped deployment gets an `auto` one again when
// it is realized (D-PUB-3).
func (h Holder) leaves() bool { return h.Mode == Auto && h.over() }

// has reports whether the holder has the port at the address now, so that a second one is refused, of tcp or of udp
// (D-PUB-2).
func (h Holder) has(address string) bool { return h.Here && overlap(h.Address, address) && !h.over() }

// overlap reports whether two addresses are one: who binds 0.0.0.0 has each.
func overlap(a, b string) bool {
	const each = "0.0.0.0"
	return a == b || a == each || b == each
}

// at is who has the port at the address, and "" when nobody has it.
func (o Others) at(address string, port int) spec.Ref {
	for _, h := range o[port] {
		if h.has(address) {
			return h.By
		}
	}
	return ""
}

// Of adds the ports of another deployment from its state, which a realization or a start of it may change meanwhile. That
// gives up its hold on them last (Choice), so the hold is read first: where there is none any more, the rest is written.
// It runs inside parent, and the one that chooses inside around, "" for none: their addresses are the same ones when
// that is the same. Only a port that both want makes it ask whether the lease of the other one is over.
func (o Others) Of(other, parent, around spec.Ref, read func(name spec.Name, into any) error, over func() bool) error {
	var held Held
	var stands Set
	if err := errors.Join(read(Chosen, &held.Ports), read(Places, &held.Place), read(Record, &stands)); err != nil {
		return err
	}
	for name, r := range held.Ports {
		place, there := held.Place[name] // a hold without a place has just ended, with a removal
		o.hold(other, there && Inside(other, place) == around, over, r)
	}
	if len(held.Ports) > 0 { // where it stood is among that, unless another one has got it
		return nil
	}
	for _, r := range stands {
		o.hold(other, parent == around, over, r)
	}
	return nil
}

func (o Others) hold(other spec.Ref, here bool, over func() bool, r spec.PublicationRecord) {
	o[r.Port] = append(o[r.Port], Holder{other, here, over, r})
}

// got is who has now what a deployment stood with, and "" when nobody has it: at the same address, where that is here, or
// an `auto` one that core has given it since. Core gives no number twice, whatever the address, and one that another pins
// is none it gave.
func (o Others) got(r spec.PublicationRecord, here bool) spec.Ref {
	for _, h := range o[r.Port] {
		if here && h.has(r.Address) || r.Mode == Auto && h.Mode != Pinned && !h.leaves() {
			return h.By
		}
	}
	return ""
}

// Got says of each port of a stopped deployment that another one has it now.
func (o Others) Got(s Set) (got []string) {
	for _, name := range slices.Sorted(maps.Keys(s)) {
		if by := o.got(s[name], true); by != "" {
			got = append(got, fmt.Sprintf("%s has got the port %d of the endpoint %s", by, s[name].Port, name))
		}
	}
	return got
}

// Left is what is held for the deployment identity without what another one has got since. The one that chooses is
// identity, and it runs inside around.
func (o Others) Left(identity, around spec.Ref, held Held) Held {
	left := Held{maps.Clone(held.Ports), held.Place}
	maps.DeleteFunc(left.Ports, func(name string, r spec.PublicationRecord) bool {
		return o.got(r, Inside(identity, held.Place[name]) == around) != ""
	})
	return left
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

// Assign gives each endpoint of the deployment its host port (D-PUB-3): the pinned one, the derived one that the
// deployment stands with, or the first of the range within, from the place the identity gives, that is free and that
// neither the others nor another endpoint of the deployment have. A pinned one that another has now is a conflict, and
// for a derived one the choice begins again.
func Assign(identity spec.Ref, endpoints []Endpoint, stands Set, within spec.PortRange, others Others, free func(e Endpoint, port int) bool) (Set, error) {
	shared := map[string][]Endpoint{}
	for _, e := range endpoints {
		guest := e.Guest + "/" + e.Transport
		shared[guest] = append(shared[guest], e)
	}
	// The strongest wish of those that share a port counts for all of them: a number, then a port that stays.
	order := []string{Pinned, Derived, Auto}
	stronger := func(a, b Endpoint) int {
		return cmp.Or(slices.Index(order, a.mode())-slices.Index(order, b.mode()), strings.Compare(a.Name, b.Name))
	}
	for _, group := range shared {
		slices.SortFunc(group, stronger)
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
	for i, group := range groups {
		port := stands.settled(group, within)
		switch {
		case group[0].mode() == Pinned:
			for _, e := range group {
				where := at(e.Address, port)
				for _, before := range groups[:i] { // they pin theirs too
					if before[0].Port.Pinned == port && before[0].Transport == e.Transport && slices.ContainsFunc(before, func(b Endpoint) bool { return overlap(b.Address, e.Address) }) {
						return nil, callerror.Errorf("invalid", "%s: the endpoints %s and %s both pin %s, and have two ports of the guest (D-PUB-2)", identity, before[0].Name, group[0].Name, where)
					}
				}
				if by := others.at(e.Address, port); by != "" {
					return nil, callerror.Errorf("conflict", "%s: the endpoint %s pins %s, which %s has (D-PUB-2)", identity, e.Name, where, by)
				}
			}
			give(group, port)
		case port != 0 && !given[port] && !slices.ContainsFunc(group, func(e Endpoint) bool { return others.at(e.Address, port) != "" }):
			give(group, port)
		default:
			choose = append(choose, group)
		}
	}
	for _, group := range choose {
		choice := func(last bool) (int, bool) {
			return first(identity, within, func(port int) bool {
				taken := slices.ContainsFunc(others[port], func(h Holder) bool { return !last || !h.leaves() })
				return !given[port] && !taken && !slices.ContainsFunc(group, func(e Endpoint) bool { return !free(e, port) })
			})
		}
		port, found := choice(false)
		if !found {
			port, found = choice(true)
		}
		if !found {
			return nil, callerror.Errorf("unavailable", "%s: no port from %d to %d is free for the endpoint %s (D-PUB-3)", identity, within.From, within.To, group[0].Name)
		}
		give(group, port)
	}
	return out, nil
}

// settled is the port that endpoints which share one have without a choice: the pinned one, or the derived one they
// stand with. It is 0 where one is to be chosen.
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
