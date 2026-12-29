// Package lease is core's record of the host resources deployments hold (D-HW-12, D-HW-8). A deployment's leases are
// one state record of it (D-DEP-5). A claim takes all of them or none; the caller holds core's one lease lock over
// every call, so of two claims at the same moment one gets the conflict.
package lease

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// recordName is the name of the state record that holds a deployment's leases.
const recordName spec.Name = "leases"

// exclusive is the lease mode that coexists with none (D-HW-8).
const exclusive = "exclusive"

// record is what the state keeps of a deployment's leases: an object, because a state record is #Opaque (D-DEP-5).
type record struct {
	Item []spec.Lease `json:"item"`
}

// Counts reports whether the leases of a deployment count: a command holds its lock, or its driver's status does not
// say that it is stopped or absent. Without an answer they count (D-HW-12).
type Counts func(ctx context.Context, identity spec.Ref) bool

// Claim records the leases the items carry as the leases of claimant, or nothing: a lease of another deployment that
// counts and conflicts with one of them is a `conflict` that names every holder, and each resource by the item's need,
// so a resource whose name no person knows is told by what asked for it (D-HW-8). Core stops no holder for another
// deployment. An item without a lease asks for nothing, and items with none at all leave the claimant no lease.
func Claim(ctx context.Context, store *statestore.Store, claimant spec.Ref, items []spec.GrantItem, counts Counts) error {
	asks, need := asked(items)
	if len(asks) == 0 {
		return Drop(store, claimant)
	}
	if err := refuse(ctx, store, claimant, asks, need, counts); err != nil {
		return err
	}
	return write(store, claimant, asks)
}

// Extend adds the leases the items carry to those of claimant, or nothing, refused as Claim refuses, and reports
// whether claimant holds a lease after it. A realization holds what it held and what it is granted together until it
// has succeeded, because what it replaces may still run (D-HW-12). A lease of before that another deployment has taken
// meanwhile is not taken again.
func Extend(ctx context.Context, store *statestore.Store, claimant spec.Ref, items []spec.GrantItem, counts Counts) (bool, error) {
	before, err := read(store, claimant)
	if err != nil {
		return false, err
	}
	asks, need := asked(items)
	if len(asks) == 0 {
		return len(before) > 0, nil
	}
	if err := refuse(ctx, store, claimant, asks, need, counts); err != nil {
		return false, err
	}
	out := asks
	for _, h := range before {
		taken, err := holders(ctx, store, claimant, []spec.Lease{h}, nil, counts)
		if err != nil {
			return false, err
		}
		if len(taken) > 0 {
			continue
		}
		if i := slices.IndexFunc(asks, func(a spec.Lease) bool { return a.Resource == h.Resource }); i < 0 {
			out = append(out, h)
		} else if h.Mode == exclusive {
			out[i].Mode = exclusive
		}
	}
	return true, write(store, claimant, out)
}

// asked are the leases the items carry, and by resource the need that asked for it.
func asked(items []spec.GrantItem) ([]spec.Lease, map[spec.Name]string) {
	asks := make([]spec.Lease, 0, len(items))
	need := map[spec.Name]string{}
	for _, item := range items {
		if item.Lease != nil {
			asks = append(asks, *item.Lease)
			// A need that is named as its resource says nothing more than the resource does.
			by := string(item.Name)
			if by != string(item.Lease.Resource) {
				by = strings.TrimSpace(string(item.Type) + " " + by)
			}
			need[item.Lease.Resource] = by
		}
	}
	return asks, need
}

// refuse answers the `conflict` of asks with the leases of other deployments that count.
func refuse(ctx context.Context, store *statestore.Store, claimant spec.Ref, asks []spec.Lease, need map[spec.Name]string, counts Counts) error {
	held, err := holders(ctx, store, claimant, asks, need, counts)
	if err != nil || len(held) == 0 {
		return err
	}
	return callerror.Errorf("conflict", "lease of %s: %s (D-HW-8)", claimant, strings.Join(held, "; "))
}

// holders names each other deployment whose counting leases conflict with asks, and on which resources.
func holders(ctx context.Context, store *statestore.Store, claimant spec.Ref, asks []spec.Lease, need map[spec.Name]string, counts Counts) ([]string, error) {
	others, err := deployments(store, claimant)
	if err != nil {
		return nil, err
	}
	var held []string
	for _, other := range others {
		have, err := read(store, other)
		if err != nil {
			return nil, err
		}
		conflicting := conflicts(asks, have)
		if len(conflicting) == 0 || !counts(ctx, other) {
			continue
		}
		held = append(held, fmt.Sprintf("%s holds %s", other, strings.Join(named(conflicting, need), ", ")))
	}
	return held, nil
}

// Drop ends the leases of identity.
func Drop(store *statestore.Store, identity spec.Ref) error {
	have, err := read(store, identity)
	if err != nil || len(have) == 0 {
		return err
	}
	return write(store, identity, nil)
}

// named answers each resource as the item that asked for it names it.
func named(resources []string, need map[spec.Name]string) []string {
	out := make([]string, len(resources))
	for i, r := range resources {
		out[i] = r
		if n := need[spec.Name(r)]; n != "" && n != r {
			out[i] = fmt.Sprintf("%s (%s)", r, n)
		}
	}
	return out
}

// conflicts answers the resources on which a lease of have conflicts with one of asks: shared leases coexist, and an
// exclusive lease coexists with none (D-HW-8).
func conflicts(asks, have []spec.Lease) []string {
	var out []string
	for _, a := range asks {
		for _, h := range have {
			if a.Resource == h.Resource && (a.Mode == exclusive || h.Mode == exclusive) && !slices.Contains(out, string(a.Resource)) {
				out = append(out, string(a.Resource))
			}
		}
	}
	return out
}

// deployments lists the deployments the state knows, without claimant: those with a directory of records, and those
// with a lock file of core. A commit of a deployment's state swaps its directory, so for a moment only the lock file
// names it; reading its leases then waits for the commit (D-HW-12).
func deployments(store *statestore.Store, claimant spec.Ref) ([]spec.Ref, error) {
	entries, err := os.ReadDir(store.Dir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []spec.Ref
	for _, e := range entries {
		name, locked := e.Name(), false
		if !e.IsDir() {
			name, locked = strings.CutSuffix(name, ".lock")
		}
		// A name with a leading dot is the store's own, such as the directory of a commit under way.
		identity := spec.Ref(name)
		if (e.IsDir() || locked) && !strings.HasPrefix(name, ".") && identity != claimant && !slices.Contains(out, identity) {
			out = append(out, identity)
		}
	}
	return out, nil
}

func read(store *statestore.Store, identity spec.Ref) ([]spec.Lease, error) {
	opaque, err := store.Get(spec.StateKey{Identity: identity, Name: recordName})
	if errors.Is(err, statestore.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lease record of %s: %w", identity, err)
	}
	raw, err := json.Marshal(opaque)
	if err != nil {
		return nil, fmt.Errorf("lease record of %s: %w", identity, err)
	}
	var rec record
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("lease record of %s: %w", identity, err)
	}
	return rec.Item, nil
}

func write(store *statestore.Store, identity spec.Ref, items []spec.Lease) error {
	if items == nil {
		items = []spec.Lease{}
	}
	raw, err := json.Marshal(record{Item: items})
	if err != nil {
		return fmt.Errorf("lease record of %s: %w", identity, err)
	}
	var opaque spec.Opaque
	if err := json.Unmarshal(raw, &opaque); err != nil {
		return fmt.Errorf("lease record of %s: %w", identity, err)
	}
	if _, err := store.Put(spec.StateKey{Identity: identity, Name: recordName}, opaque); err != nil {
		return fmt.Errorf("lease record of %s: %w", identity, err)
	}
	return nil
}
