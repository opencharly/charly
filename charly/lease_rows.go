package main

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/opencharly/charly/charly/internal/lease"
	"github.com/opencharly/spec/spec"
)

// leaseLockName is the one lock of core under which every lease is compared and recorded (D-HW-12).
const leaseLockName = "lease"

// claimLeases records the leases the granted items carry as those of identity, all of them or none (D-HW-12). Items
// without a lease leave it none.
func (s *stageHost) claimLeases(ctx context.Context, identity spec.Ref, items []spec.GrantItem) (err error) {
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

// endLeases drops the leases of identity.
func (s *stageHost) endLeases(ctx context.Context, identity spec.Ref) (err error) {
	release, err := lockHost(ctx, leaseLockName)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()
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
	if err != nil || n == nil || !n.deployment() {
		return true
	}
	driver, err := driverOf(ctx, n.subsystem())
	if err != nil || !driver.serves(opStatus) {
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
