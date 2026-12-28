// Package publication gives each endpoint a deployment publishes its host port (D-PUB-3), and says at which addresses
// a deployment is reached (D-PUB-4). It keeps nothing itself: Held is one record of the deployment's state (D-DEP-5).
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

// Record is the name under which the deployment's state keeps what it Held.
const Record spec.Name = "publication"

// The words of a record's mode.
const (
	Pinned  = "pinned"
	Derived = "derived"
	Auto    = "auto"
)

// Set is what a deployment is published at, by the name of the endpoint.
type Set map[string]spec.PublicationRecord

// Held are the ports that a deployment holds, so that no other one gets them.
type Held struct {
	In   spec.Ref `json:"in,omitempty"`   // the deployment it runs in, whose addresses these are; none for this host
	At   Set      `json:"at"`             // where its last realization that succeeded published it
	Next []Set    `json:"next,omitempty"` // what each realization since then has chosen, and may have bound
}

// Beside is what the deployment holds with one more choice.
func (h Held) Beside(chosen Set) Held {
	if !slices.ContainsFunc(h.Next, func(s Set) bool { return maps.Equal(s, chosen) }) {
		h.Next = append(slices.Clone(h.Next), chosen)
	}
	return h
}

// Others is what a deployment must leave to the others.
type Others struct {
	in     spec.Ref // the deployment around the one that asks
	holder map[string]spec.Ref
	port   map[int]bool
}

// Beside are the others of a deployment that runs in the deployment in, or on this host.
func Beside(in spec.Ref) Others {
	return Others{in: in, holder: map[string]spec.Ref{}, port: map[int]bool{}}
}

// Hold adds what the deployment by holds. Two that run in different places never bind one address.
func (o Others) Hold(by spec.Ref, h Held) {
	for _, set := range append([]Set{h.At}, h.Next...) {
		for _, r := range set {
			o.port[r.Port] = true
			if h.In == o.in {
				o.holder[at(r.Address, r.Port)] = by
			}
		}
	}
}

// Pin adds a port that a document writes for another deployment, which need not be realized.
func (o Others) Pin(port int) { o.port[port] = true }

func at(address string, port int) string { return net.JoinHostPort(address, strconv.Itoa(port)) }

// Endpoint is one endpoint that a deployment publishes, as its `publish:` writes it. Endpoints with one port of the
// guest and one transport share one host port (D-VAL-13).
type Endpoint struct {
	Name      string
	Guest     string // its port of the guest
	Transport string // tcp or udp
	spec.Publication
}

// Resolve gives the endpoint the one address that it binds, where the document has a name (D-PUB-2, D-PUB-4). It is the
// first of IPv4: a published address has no form for another (#Address).
func (e *Endpoint) Resolve(ctx context.Context) error {
	found, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", e.Address)
	if err == nil {
		e.Address = found[0].Unmap().String()
		return nil
	}
	if ctx.Err() != nil { // the lookup ended with the call (D-PROTO-8)
		return fmt.Errorf("the address of the endpoint %s: %w", e.Name, context.Cause(ctx))
	}
	code := "invalid"
	var failed *net.DNSError
	if errors.As(err, &failed) && (failed.IsTimeout || failed.IsTemporary) {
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
// neither the others nor another endpoint of the deployment have. A pinned one that another deployment holds at the
// same address is refused (D-PUB-2).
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

	out, given, pins := Set{}, map[int]bool{}, map[string]string{}
	give := func(group []Endpoint, port int) {
		given[port] = true
		for _, e := range group {
			out[e.Name] = spec.PublicationRecord{Address: e.Address, Port: port, Mode: group[0].mode()}
		}
	}
	// What stays as it is comes before what is chosen, and a number before a port from before.
	var choose [][]Endpoint
	for _, group := range groups {
		port := stands.settled(group, within)
		held := slices.IndexFunc(group, func(e Endpoint) bool { return others.holder[at(e.Address, port)] != "" })
		switch {
		case group[0].mode() == Pinned && held >= 0:
			where := at(group[held].Address, port)
			return nil, callerror.Errorf("conflict", "%s: %s holds %s, which the endpoint %s pins (D-PUB-2)", identity, others.holder[where], where, group[0].Name)
		case group[0].mode() == Pinned:
			for _, e := range group {
				where := at(e.Address, port)
				if other := pins[where+"/"+e.Transport]; other != "" && other != group[0].Name {
					return nil, callerror.Errorf("invalid", "%s: the endpoints %s and %s both pin %s, and have two ports of the guest (D-VAL-13)", identity, other, group[0].Name, where)
				}
				pins[where+"/"+e.Transport] = group[0].Name
			}
			give(group, port)
		case port != 0 && !given[port] && held < 0:
			give(group, port)
		default:
			choose = append(choose, group)
		}
	}
	for _, group := range choose {
		port, found := first(identity, within, func(port int) bool {
			return !given[port] && !others.port[port] && !slices.ContainsFunc(group, func(e Endpoint) bool { return !free(e, port) })
		})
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
	if err != nil {
		return !errors.Is(err, syscall.EADDRINUSE)
	}
	return bound.Close() == nil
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
