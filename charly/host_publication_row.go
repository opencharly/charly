package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/opencharly/charly/charly/internal/publication"
	"github.com/opencharly/charly/charly/internal/stage"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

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
// has, so that no other deployment is given one of either. One command chooses at a time.
func (s *stageHost) Publish(ctx context.Context, identity spec.Ref, body spec.Opaque) (out spec.Opaque, choice publication.Choice, err error) {
	none := publication.Choice{}
	endpoints, err := s.publishes(body)
	if err != nil {
		return nil, none, fmt.Errorf("%s: publish: %w", identity, err)
	}
	stands, chosen, err := portsOf(identity)
	if err != nil {
		return nil, none, err
	}
	if len(endpoints) == 0 && len(stands) == 0 && len(chosen) == 0 {
		return body, none, nil
	}
	within, err := portRange(ctx)
	if err != nil {
		return nil, none, err
	}
	// It stays where it was realized until it is absent, wherever the document has it now (D-DRV-1).
	free, around := func(publication.Endpoint, int) bool { return true }, s.load.refs[s.n.around()]
	if len(stands)+len(chosen) > 0 {
		if around, err = parentOf(identity); err != nil {
			return nil, none, err
		}
	}
	if around == "" { // inside another deployment the names, addresses and programs are not those of this host
		free = publication.Free
		for i := range endpoints {
			if err := endpoints[i].Resolve(ctx, net.DefaultResolver); err != nil {
				return nil, none, fmt.Errorf("%s: publish: %w", identity, err)
			}
		}
	}
	others := publication.Others{}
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
	if err := s.held(around, others); err != nil {
		return nil, none, err
	}
	ports, err := publication.Assign(identity, endpoints, stands, within, others, free)
	if err != nil {
		return nil, none, err
	}
	// Where one that runs stands is held too: a realization that fails late leaves its former revision running there.
	beside := chosen
	stopped, err := isStopped(identity)
	if err != nil {
		return nil, none, err
	}
	if !stopped {
		beside = beside.And(stands)
	}
	choice, err = s.hold(identity, around, beside, chosen, ports)
	return ports.In(body), choice, err
}

// Take holds the ports that a deployment stands with, for its start (D-HW-12). The start is refused when another
// deployment has got one since this one was stopped.
func (s *stageHost) Take(ctx context.Context, identity spec.Ref) (choice publication.Choice, err error) {
	stands, chosen, err := portsOf(identity)
	if err != nil || len(stands) == 0 {
		return choice, err
	}
	release, err := lockHost(ctx, "ports")
	if err != nil {
		return choice, fmt.Errorf("%s: start: %w", identity, err)
	}
	defer func() { err = errors.Join(err, release()) }()
	around, err := parentOf(identity)
	if err != nil {
		return choice, err
	}
	others := publication.Others{}
	if err := s.held(around, others); err != nil {
		return choice, err
	}
	if got := others.Got(stands); len(got) > 0 {
		return choice, callerror.Errorf("conflict", "%s: start: %s since this one was stopped: stop that one, or realize this one again with another port", identity, strings.Join(got, ", "))
	}
	return s.hold(identity, around, chosen, chosen, stands)
}

// hold keeps the ports for the deployment, which is inside around, beside those of a set. Given up, before is held.
func (s *stageHost) hold(identity, around spec.Ref, beside, before, ports publication.Set) (publication.Choice, error) {
	if err := errors.Join(s.Record(identity, publication.Parent, parentRecord(around)), s.Record(identity, publication.Chosen, beside.And(ports))); err != nil {
		return publication.Choice{}, err
	}
	return publication.Choice{Ports: ports, Before: before, Write: func(name spec.Name, set publication.Set) error {
		return s.Record(identity, name, set)
	}}, nil
}

// portsOf are the ports a deployment has: those it stands with, and those that are held for it beside them.
func portsOf(identity spec.Ref) (stands, chosen publication.Set, err error) {
	if _, err := recorded(identity, publication.Record, &stands); err != nil {
		return nil, nil, err
	}
	_, err = recorded(identity, publication.Chosen, &chosen)
	return stands, chosen, err
}

// inside is the word of the one entry that publication.Parent has for a deployment inside another one.
const inside = "inside"

// parentRecord is the record of the deployment whose addresses the published ports of another one are at.
func parentRecord(around spec.Ref) map[string]spec.GrantKey {
	record := map[string]spec.GrantKey{}
	if around != "" {
		record[inside] = spec.GrantKey{Identity: around}
	}
	return record
}

// parentOf is the deployment that this one has its ports inside of, and "" for none.
func parentOf(identity spec.Ref) (spec.Ref, error) {
	var record map[string]spec.GrantKey
	_, err := recorded(identity, publication.Parent, &record)
	return record[inside].Identity, err
}

func isStopped(identity spec.Ref) (bool, error) {
	var moved spec.StatusOutput
	_, err := recorded(identity, stage.Moved, &moved)
	return moved.State == "stopped", err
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

// held adds what each other deployment has in its state, a stopped one too (D-PUB-3). The addresses of one that is
// inside around are those of the deployment that chooses.
func (s *stageHost) held(around spec.Ref, others publication.Others) error {
	state, err := hostStateStore()
	if err != nil {
		return err
	}
	known, err := deploymentsIn(state.Dir())
	if err != nil {
		return err
	}
	for _, other := range known {
		if other == s.load.refs[s.n] {
			continue
		}
		parent, err := parentOf(other)
		if err != nil {
			return err
		}
		if err := others.Of(other, parent == around, func(name spec.Name) (ports publication.Set, err error) {
			_, err = recorded(other, name, &ports)
			return ports, err
		}, func() (bool, error) { return isStopped(other) }); err != nil {
			return err
		}
	}
	return nil
}

// deploymentsIn are the deployments that the directory of the state store knows, by the lock it keeps for each. The
// records of one are gone for a moment while the store replaces them, and its lock stays.
func deploymentsIn(dir string) ([]spec.Ref, error) {
	kept, err := os.ReadDir(dir)
	if err != nil {
		return nil, callerror.Errorf("unavailable", "the state of the deployments: %s", err)
	}
	var out []spec.Ref
	for _, e := range kept {
		if name, ok := strings.CutSuffix(e.Name(), ".lock"); ok && strings.HasPrefix(name, ".") {
			out = append(out, spec.Ref(name[1:]))
		}
	}
	return out, nil
}

// pinned adds every port that a deployment of the loads pins (D-PUB-3).
func pinned(loads []*loadedProject, others publication.Others) {
	for _, load := range loads {
		for name, n := range load.named {
			publish := field(n.Resolved, "publish")
			if publish == nil {
				continue
			}
			for _, body := range entries(publish) {
				var port int
				if written := field(body, "port"); written != nil && written.Decode(&port) == nil {
					others[port] = append(others[port], publication.Holder{By: name})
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
	var stands publication.Set
	if _, err := recorded(in.Identity, publication.Record, &stands); err != nil {
		return spec.NodeInput{}, err
	}
	in.Body = stands.In(in.Body)
	return in, nil
}
