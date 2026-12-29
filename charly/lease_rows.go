package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/opencharly/charly/charly/internal/lease"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// leaseLockName is the one lock of core under which every lease is compared and recorded (D-HW-12).
const leaseLockName = "lease"

// listedResources refuses a lease of a resource that the local document's `resource:` does not list (D-HW-4).
func listedResources(ctx context.Context, identity spec.Ref, items []spec.GrantItem) error {
	var listed map[string]yaml.Node
	for _, item := range items {
		if item.Lease == nil {
			continue
		}
		if listed == nil {
			host, err := hostProject(ctx)
			if err != nil {
				return err
			}
			node, err := host.hostField("resource")
			if err != nil {
				return err
			}
			listed = map[string]yaml.Node{}
			if node != nil {
				if err := node.Decode(&listed); err != nil {
					return fmt.Errorf("%s: resource: %w", host.Scopes[0].Project.Key, err)
				}
			}
		}
		if _, ok := listed[string(item.Lease.Resource)]; !ok {
			return callerror.Errorf("unmet", "lease of %s: the local document's resource: lists no %s (D-HW-4)", identity, item.Lease.Resource)
		}
	}
	return nil
}

// claimLeases records the leases the granted items carry as those of identity, all of them or none (D-HW-12). Items
// without a lease leave it none.
func (s *stageHost) claimLeases(ctx context.Context, identity spec.Ref, items []spec.GrantItem) (err error) {
	if err := listedResources(ctx, identity, items); err != nil {
		return err
	}
	release, err := lockHost(ctx, leaseLockName)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()
	store, err := hostStateStore()
	if err != nil {
		return err
	}
	return lease.Claim(ctx, store, identity, items, s.leaseCounts)
}

// extendLeases adds the leases the granted items carry to those of identity, all of them or none, and reports whether
// identity holds one (D-HW-12).
func (s *stageHost) extendLeases(ctx context.Context, identity spec.Ref, items []spec.GrantItem) (held bool, err error) {
	if err := listedResources(ctx, identity, items); err != nil {
		return false, err
	}
	release, err := lockHost(ctx, leaseLockName)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, release()) }()
	store, err := hostStateStore()
	if err != nil {
		return false, err
	}
	return lease.Extend(ctx, store, identity, items, s.leaseCounts)
}

// endLeases drops the leases of identity. It compares nothing, so it takes no lock of its own: the deployment's lock
// keeps its end and its claims apart (D-DEP-4), and another's claim reads either record.
func (s *stageHost) endLeases(identity spec.Ref) error {
	store, err := hostStateStore()
	if err != nil {
		return err
	}
	return lease.Drop(store, identity)
}

// leaseCounts reports whether identity's leases count: a command holds its deployment lock, or its driver does not
// answer that it is stopped or absent (D-HW-12).
func (s *stageHost) leaseCounts(ctx context.Context, identity spec.Ref) bool {
	if held, err := deploymentHeld(identity); err != nil || held {
		return true
	}
	load, n, err := s.call.node("lease", identity)
	if err != nil || n == nil {
		return true
	}
	driver, err := driverOf(ctx, n.subsystem())
	if err != nil { // a driver that serves no status gives no answer, below
		return true
	}
	in, err := s.call.nodeInput(ctx, load, n)
	if err != nil {
		return true
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return true
	}
	out, err := callProvider(ctx, driver, opStatus, identity, raw)
	if err != nil {
		return true
	}
	var status spec.StatusOutput
	if err := json.Unmarshal(out, &status); err != nil {
		return true
	}
	return status.State != "stopped" && status.State != "absent"
}
