package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"

	"github.com/opencharly/charly/charly/internal/lease"
	"github.com/opencharly/charly/charly/internal/publication"
	"github.com/opencharly/charly/charly/internal/stage"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// portFree is how core learns whether a program of this host has a port. It is a variable for the tests, which write
// fixed ports and must pass whatever else runs on the host.
var portFree = publication.Free

// hostPublicationRow answers `get publication`: the address of each endpoint a deployment of the call publishes, from
// its state (D-PUB-4). A deployment that is not realized has none.
func hostPublicationRow(ctx context.Context, identity spec.Ref, headerJSON []byte) (spec.PublicationSet, error) {
	const store = "publication"
	call, err := servedCall(ctx, "get "+store, headerJSON)
	if err != nil {
		return nil, err
	}
	n, err := call.askedNode("get "+store, identity)
	if err != nil {
		return nil, err
	}
	if err := n.isDeployment("get "+store, identity); err != nil {
		return nil, err
	}
	var moved spec.StatusOutput
	if _, err := recorded(identity, stage.Moved, &moved); err != nil {
		return nil, err
	}
	var stands publication.Set
	if _, err := recorded(identity, publication.Record, &stands); err != nil {
		return nil, err
	}
	if moved.State != "running" && moved.State != "stopped" {
		return spec.PublicationSet{}, nil
	}
	return stands.Reached(moved.State == "running"), nil
}

// Publish chooses the host ports of the published endpoints of the deployment (D-PUB-3) and holds them beside those it
// holds, because a realization that fails late leaves its former revision running there. One command chooses at a time.
func (s *stageHost) Publish(ctx context.Context, identity spec.Ref, body spec.Opaque) (out spec.Opaque, choice publication.Choice, err error) {
	none := publication.Choice{}
	endpoints, err := s.publishes(body)
	if err != nil {
		return nil, none, fmt.Errorf("%s: publish: %w", identity, err)
	}
	stands, last, claims, had, err := portsOf(identity)
	if err != nil {
		return nil, none, err
	}
	if len(endpoints) == 0 && len(claims) == 0 && len(had.Ports) == 0 {
		return body, none, nil
	}
	within, err := portRange(ctx)
	if err != nil {
		return nil, none, err
	}
	outer, err := s.load.runsIn(s.n)
	if err != nil {
		return nil, none, err
	}
	free, around := func(publication.Endpoint, int) bool { return true }, s.load.refs[outer]
	address := func(e *publication.Endpoint) error { return e.Inside(around) }
	if around == "" { // inside another deployment the names, addresses and programs are not those of this host
		free, address = portFree, func(e *publication.Endpoint) error { return e.Resolve(ctx, net.DefaultResolver) }
	}
	for i := range endpoints {
		if err := address(&endpoints[i]); err != nil {
			return nil, none, fmt.Errorf("%s: publish: %w", identity, err)
		}
	}
	others := publication.NewOthers()
	loads, err := loadsOf(ctx, string(identity)+": publish")
	if err != nil {
		return nil, none, err
	}
	pinned(loads, others)
	release, err := lockHost(ctx, "ports")
	if err != nil {
		return nil, none, fmt.Errorf("%s: publish: %w", identity, err)
	}
	defer func() { err = errors.Join(err, release()) }()
	if err := s.held(ctx, others); err != nil {
		return nil, none, err
	}
	ports, err := publication.Assign(identity, around, endpoints, last, within, others, free)
	if err != nil {
		return nil, none, err
	}
	choice, err = s.hold(identity, around, others.Left(identity, had), ports)
	choice.Sure, choice.Claims = stands.Same(ports), publication.Held{Ports: claims.There(identity, around)}.And(identity, around, ports).Ports
	return ports.In(body), choice, err
}

// Take holds the ports that a start or a restore of a deployment takes: those of its last realization, and of each that
// failed since, because nobody knows which of them its driver starts (D-HW-12). That is refused when another deployment
// has got one.
func (s *stageHost) Take(ctx context.Context, identity spec.Ref) (choice publication.Choice, err error) {
	_, _, claims, had, err := portsOf(identity)
	if err != nil || len(claims) == 0 && len(had.Ports) == 0 {
		return choice, err
	}
	release, err := lockHost(ctx, "ports")
	if err != nil {
		return choice, fmt.Errorf("%s: start: %w", identity, err)
	}
	defer func() { err = errors.Join(err, release()) }()
	outer, err := s.load.runsIn(s.n)
	if err != nil {
		return choice, err
	}
	around := s.load.refs[outer]
	others := publication.NewOthers()
	if err := s.held(ctx, others); err != nil {
		return choice, err
	}
	if got := others.Got(around, claims); len(got) > 0 {
		return choice, callerror.Errorf("conflict", "%s: start: %s, which this one takes: stop that one, or realize this one again with another port", identity, strings.Join(got, ", "))
	}
	return s.hold(identity, around, others.Left(identity, had), claims)
}

// hold has the deployment, which runs inside around, hold the ports beside what it holds. What says where each is comes
// first, and is not written when fewer are held: it says the same of those.
func (s *stageHost) hold(identity, around spec.Ref, before publication.Held, ports publication.Set) (publication.Choice, error) {
	both := before.And(identity, around, ports)
	if err := s.Record(identity, publication.Places, both.Place); err != nil {
		return publication.Choice{}, err
	}
	if err := s.Record(identity, publication.Chosen, both.Ports); err != nil {
		return publication.Choice{}, err
	}
	return publication.Choice{
		Ports: ports, Before: before.Ports, Then: publication.Held{}.And(identity, around, ports).Ports,
		Write: func(name spec.Name, set publication.Set) error { return s.Record(identity, name, set) },
	}, nil
}

// portsOf are the ports of a deployment: those at which it is reached, those that its last realization gave it, those
// that a start of it takes, and those that it holds.
func portsOf(identity spec.Ref) (stands, last, claims publication.Set, held publication.Held, err error) {
	for name, into := range map[spec.Name]any{publication.Record: &stands, publication.Last: &last, publication.Claims: &claims, publication.Chosen: &held.Ports, publication.Places: &held.Place} {
		if _, err := recorded(identity, name, into); err != nil {
			return nil, nil, nil, held, err
		}
	}
	return stands, last, claims, held, nil
}

// publishes are the endpoints the body of the deployment publishes, each with its port of the guest (D-VAL-13).
func (s *stageHost) publishes(body spec.Opaque) ([]publication.Endpoint, error) {
	raw, err := json.Marshal(body["publish"])
	if err != nil {
		return nil, err
	}
	var written map[string]spec.Publication
	if err := json.Unmarshal(raw, &written); err != nil {
		return nil, err
	}
	provided := s.load.providedBy(s.n)
	out := make([]publication.Endpoint, 0, len(written))
	for name, p := range written {
		e, ok := provided[name]
		if !ok {
			return nil, callerror.Errorf("invalid", "the stack provides no endpoint %q (D-VAL-13)", name)
		}
		guest := strings.Fields(e.address("port", "transport"))
		out = append(out, publication.Endpoint{Name: name, Guest: guest[0], Transport: guest[1], Publication: p})
	}
	return out, nil
}

// held adds what each other deployment has in its state, a stopped one too (D-PUB-3).
func (s *stageHost) held(ctx context.Context, others publication.Others) error {
	state, err := hostStateStore()
	if err != nil {
		return err
	}
	known, err := lease.Deployments(state, s.load.refs[s.n])
	if err != nil {
		return err
	}
	for _, other := range known {
		if err := others.Of(other, func(name spec.Name, into any) error {
			_, err := recorded(other, name, into)
			return err
		}, sync.OnceValue(func() bool { return s.leaseCounts(ctx, other) })); err != nil {
			return err
		}
	}
	return nil
}

// pinned adds every port that a deployment of the loads pins (D-PUB-3).
func pinned(loads []*loadedProject, others publication.Others) {
	for _, load := range loads {
		for _, n := range load.named {
			publish := field(n.Resolved, "publish")
			if publish == nil {
				continue
			}
			for _, body := range entries(publish) {
				var port int
				if written := field(body, "port"); written != nil && written.Decode(&port) == nil {
					others.Keep(port)
				}
			}
		}
	}
}

// portRange is where a port is chosen from: the local document's `port_range`, or the schema's (D-DEF-3).
func portRange(ctx context.Context) (spec.PortRange, error) {
	host, err := hostProject(ctx)
	if err != nil {
		return spec.PortRange{}, err
	}
	written, err := host.hostField("port_range")
	if err != nil {
		return spec.PortRange{}, err
	}
	if written == nil {
		return spec.DefaultPortRange, nil
	}
	var within spec.PortRange
	return within, written.Decode(&within)
}

// deployedInput is nodeInput for a method of a deployment's driver: the ports are those the deployment has, whatever its
// document says now (D-DEF-3).
func (c hostCoreCall) deployedInput(ctx context.Context, load *loadedProject, n *linkedNode) (spec.NodeInput, error) {
	in, err := c.nodeInput(ctx, load, n)
	if err != nil {
		return spec.NodeInput{}, err
	}
	in.Body, err = publication.Deployed(in.Identity, in.Body, recorded)
	return in, err
}
