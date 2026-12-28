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
	free := func(publication.Endpoint, int) bool { return true }
	// Inside another deployment the names, addresses and programs are not those of this host.
	if s.n.around() == nil {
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
	if err := s.held(others); err != nil {
		return nil, none, err
	}
	ports, err := publication.Assign(identity, endpoints, stands, within, others, free)
	if err != nil {
		return nil, none, err
	}
	if err := s.Record(identity, publication.Chosen, chosen.And(ports)); err != nil {
		return nil, none, err
	}
	return ports.In(body), publication.Choice{Ports: ports, Before: chosen, Write: func(name spec.Name, set publication.Set) error {
		return s.Record(identity, name, set)
	}}, nil
}

// portsOf are the ports a deployment has: those it stands with, and those that realizations have chosen since.
func portsOf(identity spec.Ref) (stands, chosen publication.Set, err error) {
	if _, err := recorded(identity, publication.Record, &stands); err != nil {
		return nil, nil, err
	}
	_, err = recorded(identity, publication.Chosen, &chosen)
	return stands, chosen, err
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
		other := spec.Ref(e.Name())
		if err := others.Of(func(name spec.Name) (ports publication.Set, err error) {
			_, err = recorded(other, name, &ports)
			return ports, err
		}, func() (bool, error) {
			var moved spec.StatusOutput
			_, err := recorded(other, stage.Moved, &moved)
			return moved.State == "stopped", err
		}); err != nil {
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
					others[port] = true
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
