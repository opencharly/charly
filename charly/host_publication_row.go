package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	_, n, err := call.node(store, identity)
	if err != nil {
		return nil, err
	}
	if n == nil {
		return nil, callerror.Errorf("not_found", "%s: %q is no node of the call (D-ROLE-7)", store, identity)
	}
	if !n.deployment() {
		return nil, callerror.Errorf("invalid", "%s: %q is no deployment", store, identity)
	}
	var moved stage.MovedTo
	if _, err := recorded(identity, stage.Moved, &moved); err != nil {
		return nil, err
	}
	var held publication.Held
	if _, err := recorded(identity, publication.Record, &held); err != nil {
		return nil, err
	}
	if moved.State != "running" && moved.State != "stopped" {
		return spec.PublicationSet{}, nil
	}
	return held.At.Reached(moved.State == "running"), nil
}

// Publish chooses the host ports of the published endpoints of the deployment (D-PUB-3) and holds them beside those it
// has, so that no other deployment is given one of either. One command chooses at a time. settle ends that: the
// deployment stands with the new ports, or it keeps what it had. Without it both stay held.
func (s *stageHost) Publish(ctx context.Context, identity spec.Ref, body spec.Opaque) (out spec.Opaque, settle func(stands bool) error, err error) {
	endpoints, err := s.publishes(body)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: publish: %w", identity, err)
	}
	var held publication.Held
	if _, err := recorded(identity, publication.Record, &held); err != nil {
		return nil, nil, err
	}
	if len(endpoints) == 0 && len(held.At) == 0 && len(held.Next) == 0 {
		return body, func(bool) error { return nil }, nil
	}
	within, err := portRange(ctx)
	if err != nil {
		return nil, nil, err
	}
	around := s.load.refs[s.n.around()] // none for a deployment of this host
	free := publication.Free
	if around != "" { // the names, addresses and programs there are not those of this host
		free = func(publication.Endpoint, int) bool { return true }
	}
	for i := range endpoints {
		if around == "" {
			if err := endpoints[i].Resolve(ctx); err != nil {
				return nil, nil, fmt.Errorf("%s: publish: %w", identity, err)
			}
		}
	}
	others := publication.Beside(around)
	loads, err := loadsOf(ctx, string(identity)+": publish")
	if err != nil {
		return nil, nil, err
	}
	pinned(loads, others)
	release, err := lockHost(ctx, "ports")
	if err != nil {
		return nil, nil, fmt.Errorf("%s: publish: %w", identity, err)
	}
	defer func() { err = errors.Join(err, release()) }()
	if err := s.held(others); err != nil {
		return nil, nil, err
	}
	ports, err := publication.Assign(identity, endpoints, held.At, within, others, free)
	if err != nil {
		return nil, nil, err
	}
	keep := func(held publication.Held) error { return s.Record(identity, publication.Record, held) }
	next := held.Beside(ports)
	next.In = around
	if err := keep(next); err != nil {
		return nil, nil, err
	}
	return ports.In(body), func(stands bool) error {
		if stands {
			return keep(publication.Held{In: around, At: ports})
		}
		return keep(held)
	}, nil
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

// held adds what each other deployment holds in its state, a stopped one too (D-PUB-2, D-PUB-3).
func (s *stageHost) held(others publication.Others) error {
	state, err := hostStateStore()
	if err != nil {
		return err
	}
	known, err := os.ReadDir(state.Dir())
	if err != nil {
		return callerror.Errorf("unavailable", "the state of the deployments: %s", err)
	}
	for _, e := range known {
		// What starts with a dot is no deployment: a lock of the store, or a commit that it has not finished.
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == string(s.load.refs[s.n]) {
			continue
		}
		var held publication.Held
		if _, err := recorded(spec.Ref(e.Name()), publication.Record, &held); err != nil {
			return err
		}
		others.Hold(spec.Ref(e.Name()), held)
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
					others.Pin(port)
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
	if err != nil || written == nil {
		return spec.DefaultPortRange, err
	}
	var within spec.PortRange
	if err := written.Decode(&within); err != nil {
		return spec.PortRange{}, callerror.Errorf("invalid", "%s: port_range: %s", host.Scopes[0].Project.Key, err)
	}
	return within, nil
}

// deployedInput is nodeInput for a method of a deployment's driver: the ports are those the deployment has, whatever its
// document says now (D-DEF-3).
func (p *loadedProject) deployedInput(ctx context.Context, n *linkedNode) (spec.NodeInput, error) {
	in, err := p.nodeInput(ctx, n)
	if err != nil {
		return spec.NodeInput{}, err
	}
	var held publication.Held
	if _, err := recorded(in.Identity, publication.Record, &held); err != nil {
		return spec.NodeInput{}, err
	}
	in.Body = held.At.In(in.Body)
	return in, nil
}
