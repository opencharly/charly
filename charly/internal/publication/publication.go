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
)

// The words of a record's mode.
const (
	Pinned  = "pinned"
	Derived = "derived"
	Auto    = "auto"
)

// Place is what an endpoint has a port of. Two endpoints that share a port have a place each.
type Place struct {
	Endpoint, Transport, Address string
	Port                         int
	Around                       spec.Ref // the deployment whose address it is (D-NEST-5), none for this host
}

// MarshalText is the place as the state has it: `page tcp 127.0.0.1:41000`, with the deployment around it at the end.
func (p Place) MarshalText() ([]byte, error) {
	return []byte(strings.TrimSpace(p.Endpoint + " " + p.Transport + " " + at(p.Address, p.Port) + " " + string(p.Around))), nil
}

// UnmarshalText reads what MarshalText wrote.
func (p *Place) UnmarshalText(text []byte) error {
	var where string
	if n, _ := fmt.Sscan(string(text), &p.Endpoint, &p.Transport, &where, &p.Around); n >= 3 {
		if address, port, err := net.SplitHostPort(where); err == nil {
			p.Address = address
			if p.Port, err = strconv.Atoi(port); err == nil {
				return nil
			}
		}
	}
	return fmt.Errorf("%q is no place of a published port", text)
}

// Set is the ports of a deployment, each by its place. No document says later what a port was a port of when it was
// bound, so the state does.
type Set map[Place]spec.PublicationRecord

// And is the set with the places of one more choice.
func (s Set) And(chosen Set) Set {
	out := Set{}
	maps.Copy(out, s)
	maps.Copy(out, chosen)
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

// Holder is a deployment that has a port, and where.
type Holder struct {
	By      spec.Ref
	Stopped bool // it has the port no more, and wants it again unless it is an `auto` one
	Mode    string
	Place
}

// leaves reports whether the port is chosen when no other is free: a stopped deployment gets an `auto` one again when
// it is realized (D-PUB-3).
func (h Holder) leaves() bool { return h.Stopped && h.Mode == Auto }

// has reports whether the holder has the port now at the place, so that a second one is refused (D-PUB-2). A port of tcp
// is none of udp, and an address inside one deployment none of this host (D-NEST-5). Who binds everyAddress has each.
func (h Holder) has(p Place) bool {
	return !h.Stopped && h.Around == p.Around && h.Transport == p.Transport &&
		(h.Address == p.Address || h.Address == everyAddress || p.Address == everyAddress)
}

const everyAddress = "0.0.0.0"

// at is who has the port of the place, and "" when nobody has it.
func (o Others) at(p Place) spec.Ref {
	for _, h := range o[p.Port] {
		if h.has(p) {
			return h.By
		}
	}
	return ""
}

// Of adds the ports of another deployment from its state, which a realization or a start of it may change meanwhile. That
// gives up its hold on them last (Choice), so the hold is read first: where there is none any more, the rest is written.
func (o Others) Of(other spec.Ref, ports func(spec.Name) (Set, error), stopped func() (bool, error)) error {
	chosen, err := ports(Chosen)
	if err != nil {
		return err
	}
	stands, err := ports(Record)
	if err != nil {
		return err
	}
	rests, err := stopped()
	if err != nil {
		return err
	}
	o.Hold(other, chosen, false)
	o.Hold(other, stands, rests)
	return nil
}

// Hold adds the ports of a set that another deployment has, or had until it was stopped.
func (o Others) Hold(other spec.Ref, s Set, stopped bool) {
	for p, r := range s {
		o[p.Port] = append(o[p.Port], Holder{other, stopped, r.Mode, p})
	}
}

// Got says of each port of a stopped deployment that another one has it now: at the same place, or an `auto` one that
// core has given it since. Core gives no number twice, whatever the place, and one that another pins is none it gave.
func (o Others) Got(s Set) (got []string) {
	for p, r := range s {
		by := slices.IndexFunc(o[p.Port], func(h Holder) bool {
			return h.has(p) || r.Mode == Auto && !h.leaves() && h.Mode != Pinned
		})
		if by >= 0 {
			got = append(got, fmt.Sprintf("%s has got the port %d of the endpoint %s", o[p.Port][by].By, p.Port, p.Endpoint))
		}
	}
	slices.Sort(got)
	return got
}

func at(address string, port int) string { return net.JoinHostPort(address, strconv.Itoa(port)) }

// Endpoint is one endpoint that a deployment publishes, as its `publish:` writes it. Endpoints with one port of the
// guest and one transport share one host port (D-VAL-13).
type Endpoint struct {
	Name      string
	Guest     string // its port of the guest
	Transport string // tcp or udp
	Around    spec.Ref
	spec.Publication
}

// on is the endpoint at the port.
func (e Endpoint) on(port int) Place {
	return Place{Endpoint: e.Name, Transport: e.Transport, Address: e.Address, Port: port, Around: e.Around}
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

	out, given, own := Set{}, map[int]bool{}, Others{} // own has the pins, each by the first endpoint of its group
	give := func(group []Endpoint, port int) {
		given[port] = true
		for _, e := range group {
			out[e.on(port)] = spec.PublicationRecord{Address: e.Address, Port: port, Mode: group[0].mode()}
		}
	}
	// What stays as it is comes before what is chosen, and a number before a port from before.
	var choose [][]Endpoint
	for _, group := range groups {
		port := stands.settled(group, within)
		switch {
		case group[0].mode() == Pinned:
			for _, e := range group {
				where, place, name := at(e.Address, port), e.on(port), spec.Ref(group[0].Name)
				if other := own.at(place); other != "" && other != name {
					return nil, callerror.Errorf("invalid", "%s: the endpoints %s and %s both pin %s, and have two ports of the guest (D-PUB-2)", identity, other, name, where)
				}
				own.Hold(name, Set{place: {}}, false)
				if by := others.at(place); by != "" {
					return nil, callerror.Errorf("conflict", "%s: the endpoint %s pins %s, which %s has (D-PUB-2)", identity, e.Name, where, by)
				}
			}
			give(group, port)
		case port != 0 && !given[port] && !slices.ContainsFunc(group, func(e Endpoint) bool { return others.at(e.on(port)) != "" }):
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
			for p, was := range s {
				if p.Endpoint == e.Name && was.Mode == Derived && within.From <= p.Port && p.Port <= within.To {
					return p.Port
				}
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
	for p := range s {
		publish[p.Endpoint] = map[string]any{"address": p.Address, "port": p.Port}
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
	for p, r := range s {
		if running || r.Mode != Auto {
			out[p.Endpoint] = spec.Address(p.Address + ":" + strconv.Itoa(p.Port))
		}
	}
	return out
}
