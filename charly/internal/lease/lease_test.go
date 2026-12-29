package lease

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/opencharly/spec/lock"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

func store(t *testing.T) *statestore.Store {
	t.Helper()
	s, err := statestore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func always(context.Context, spec.Ref) bool { return true }
func never(context.Context, spec.Ref) bool  { return false }

func asks(mode string, resources ...string) []spec.GrantItem {
	out := make([]spec.GrantItem, 0, len(resources))
	for _, r := range resources {
		out = append(out, spec.GrantItem{Type: "gpu", Lease: &spec.Lease{Resource: spec.Name(r), Mode: mode}})
	}
	return out
}

// An exclusive lease coexists with none, and the conflict names every holder (D-HW-8).
func TestAClaimOfAHeldResourceIsAConflictThatNamesEveryHolder(t *testing.T) {
	s := store(t)
	for _, who := range []spec.Ref{"a", "b"} {
		if err := Claim(t.Context(), s, who, asks("shared", "gpu0"), always); err != nil {
			t.Fatalf("shared claim of %s: %v", who, err)
		}
	}
	err := Claim(t.Context(), s, "c", asks(exclusive, "gpu0"), always)
	if err == nil || !strings.Contains(err.Error(), "a holds gpu0 (gpu)") || !strings.Contains(err.Error(), "b holds gpu0 (gpu)") {
		t.Errorf("an exclusive claim beside two shared leases: %v", err)
	}
}

// All of them or none: a claim that conflicts on one resource records none (D-HW-12).
func TestAClaimThatConflictsOnOneResourceRecordsNone(t *testing.T) {
	s := store(t)
	if err := Claim(t.Context(), s, "a", asks(exclusive, "gpu1"), always); err != nil {
		t.Fatal(err)
	}
	if err := Claim(t.Context(), s, "b", asks(exclusive, "gpu0", "gpu1"), always); err == nil {
		t.Fatal("a claim of a held resource passed")
	}
	if err := Claim(t.Context(), s, "c", asks(exclusive, "gpu0"), always); err != nil {
		t.Errorf("the free resource is held: %v", err)
	}
}

// A lease that does not count holds nothing, and a deployment's own lease never conflicts with it (D-HW-12).
func TestOnlyALeaseThatCountsIsAConflict(t *testing.T) {
	s := store(t)
	if err := Claim(t.Context(), s, "a", asks(exclusive, "gpu0"), always); err != nil {
		t.Fatal(err)
	}
	if err := Claim(t.Context(), s, "a", asks(exclusive, "gpu0"), always); err != nil {
		t.Errorf("a deployment's own lease: %v", err)
	}
	if err := Claim(t.Context(), s, "b", asks(exclusive, "gpu0"), never); err != nil {
		t.Errorf("a lease that does not count: %v", err)
	}
}

// Drop frees the leases, and dropping none is no error.
func TestDropFreesTheLeases(t *testing.T) {
	s := store(t)
	if err := Drop(s, "a"); err != nil {
		t.Errorf("a deployment with none: %v", err)
	}
	if err := Claim(t.Context(), s, "a", asks(exclusive, "gpu0"), always); err != nil {
		t.Fatal(err)
	}
	if err := Drop(s, "a"); err != nil {
		t.Fatal(err)
	}
	if err := Claim(t.Context(), s, "b", asks(exclusive, "gpu0"), always); err != nil {
		t.Errorf("after the drop: %v", err)
	}
}

// Under one lock of two claims at the same moment one gets the conflict (D-HW-12).
func TestOfTwoClaimsAtTheSameMomentOneGetsTheConflict(t *testing.T) {
	for range 20 {
		s := store(t)
		path := t.TempDir() + "/lease.lock"
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for n, who := range []spec.Ref{"a", "b"} {
			wg.Go(func() {
				release, err := lock.AcquireFileLock(path, true)
				if err != nil {
					errs[n] = err
					return
				}
				defer func() { _ = release() }()
				errs[n] = Claim(context.Background(), s, who, asks(exclusive, "gpu0"), always)
			})
		}
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("results: %v / %v", errs[0], errs[1])
		}
	}
}

// The conflict names a resource by what asked for it, so the address of a published port is told (D-PUB-2).
func TestTheConflictNamesTheNeedOfAResource(t *testing.T) {
	s := store(t)
	port := []spec.GrantItem{{Type: "port", Name: "127.0.0.1:41235", Lease: &spec.Lease{Resource: "port-127-0-0-1-41235", Mode: exclusive}}}
	if err := Claim(t.Context(), s, "a", port, always); err != nil {
		t.Fatal(err)
	}
	err := Claim(t.Context(), s, "b", port, always)
	if err == nil || !strings.Contains(err.Error(), "port-127-0-0-1-41235 (port: 127.0.0.1:41235)") || !strings.Contains(err.Error(), "a holds") {
		t.Errorf("the conflict: %v", err)
	}
}

// The store's own directories, such as that of a commit under way, are no deployment.
func TestADirectoryOfTheStoreIsNoDeployment(t *testing.T) {
	s := store(t)
	if err := Claim(t.Context(), s, "old", asks(exclusive, "gpu0"), always); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(s.Dir(), "old"), filepath.Join(s.Dir(), ".commit-1.old")); err != nil {
		t.Fatal(err)
	}
	if err := Claim(t.Context(), s, "a", asks(exclusive, "gpu0"), always); err != nil {
		t.Errorf("a claim beside a directory of the store: %v", err)
	}
}

// Items without a lease leave the claimant none.
func TestItemsWithoutALeaseLeaveNone(t *testing.T) {
	s := store(t)
	if err := Claim(t.Context(), s, "a", asks(exclusive, "gpu0"), always); err != nil {
		t.Fatal(err)
	}
	if err := Claim(t.Context(), s, "a", nil, always); err != nil {
		t.Fatal(err)
	}
	if err := Claim(t.Context(), s, "b", asks(exclusive, "gpu0"), always); err != nil {
		t.Errorf("the resource a gave up: %v", err)
	}
}

// While a realization runs, what the deployment held stays held beside what it is granted.
func TestExtendKeepsWhatWasHeld(t *testing.T) {
	s := store(t)
	if err := Claim(t.Context(), s, "a", asks(exclusive, "gpu0"), always); err != nil {
		t.Fatal(err)
	}
	for _, items := range [][]spec.GrantItem{asks(exclusive, "gpu1"), nil} {
		if holds, err := Extend(t.Context(), s, "a", items, always); err != nil || !holds {
			t.Fatalf("extend: %v, %v", holds, err)
		}
	}
	for _, resource := range []string{"gpu0", "gpu1"} {
		if err := Claim(t.Context(), s, "b", asks(exclusive, resource), always); err == nil {
			t.Errorf("%s was free for another", resource)
		}
	}
}

// A refused extension records nothing, and what another deployment took meanwhile is not taken again.
func TestExtendTakesNothingBack(t *testing.T) {
	s := store(t)
	if err := Claim(t.Context(), s, "a", asks(exclusive, "gpu0"), always); err != nil {
		t.Fatal(err)
	}
	if err := Claim(t.Context(), s, "b", asks(exclusive, "gpu0", "gpu2"), never); err != nil {
		t.Fatal(err)
	}
	if _, err := Extend(t.Context(), s, "a", asks(exclusive, "gpu2"), always); err == nil {
		t.Fatal("gpu2 was granted twice")
	}
	if holds, err := Extend(t.Context(), s, "a", asks(exclusive, "gpu1"), always); err != nil || !holds {
		t.Fatalf("extend: %v, %v", holds, err)
	}
	have, err := read(s, "a")
	if err != nil || len(have) != 1 || have[0].Resource != "gpu1" {
		t.Errorf("a holds %v (%v), want gpu1 alone", have, err)
	}
}

// A resource held before and granted again is held at the stricter of the two modes (D-HW-8).
func TestExtendKeepsTheStricterModeOfAResource(t *testing.T) {
	for name, modes := range map[string]struct{ held, granted string }{
		"held exclusively":    {exclusive, "shared"},
		"granted exclusively": {"shared", exclusive},
	} {
		t.Run(name, func(t *testing.T) {
			s := store(t)
			if err := Claim(t.Context(), s, "a", asks(modes.held, "gpu0"), always); err != nil {
				t.Fatal(err)
			}
			if _, err := Extend(t.Context(), s, "a", asks(modes.granted, "gpu0"), always); err != nil {
				t.Fatal(err)
			}
			have, err := read(s, "a")
			if err != nil || len(have) != 1 || have[0].Mode != exclusive {
				t.Errorf("a holds %v (%v), want one exclusive lease", have, err)
			}
		})
	}
}

// An exclusive lease coexists with none: a shared request against it is refused, on a claim and on an extension
// (D-HW-8).
func TestASharedRequestIsRefusedByAnExclusiveHolder(t *testing.T) {
	s := store(t)
	if err := Claim(t.Context(), s, "a", asks(exclusive, "gpu0"), always); err != nil {
		t.Fatal(err)
	}
	err := Claim(t.Context(), s, "b", asks("shared", "gpu0"), always)
	if err == nil || !strings.Contains(err.Error(), "a holds gpu0") {
		t.Errorf("a shared claim: %v, want a conflict naming a", err)
	}
	if _, err := Extend(t.Context(), s, "b", asks("shared", "gpu0"), always); err == nil {
		t.Error("a shared extension was granted beside an exclusive holder")
	}
}

// A conflict names a resource once, however often it was asked for, and without a second name where the need is the
// resource's own.
func TestAConflictNamesAResourceOnce(t *testing.T) {
	s := store(t)
	if err := Claim(t.Context(), s, "a", asks(exclusive, "gpu0"), always); err != nil {
		t.Fatal(err)
	}
	// a is known by its records and by its lock file, and is one holder.
	if err := os.WriteFile(filepath.Join(s.Dir(), "a.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	item := spec.GrantItem{Type: "gpu0", Lease: &spec.Lease{Resource: "gpu0", Mode: exclusive}}
	err := Claim(t.Context(), s, "b", []spec.GrantItem{item, item}, always)
	if err == nil || !strings.HasSuffix(err.Error(), "a holds gpu0 (D-HW-8)") || strings.Count(err.Error(), "a holds") != 1 {
		t.Errorf("the conflict is %v, want it to name gpu0 once", err)
	}
}

// Whether a deployment's leases count is asked only of one that holds a conflicting lease, and a deployment that only
// has other records, or a plain file beside them, is no holder.
func TestOnlyAConflictingHolderIsAskedAbout(t *testing.T) {
	s := store(t)
	if err := Claim(t.Context(), s, "a", asks(exclusive, "gpu0"), always); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir(), "note"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var asked []spec.Ref
	counts := func(_ context.Context, identity spec.Ref) bool {
		asked = append(asked, identity)
		return true
	}
	if err := Claim(t.Context(), s, "b", asks(exclusive, "gpu1"), counts); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 0 {
		t.Errorf("asked about %v for a free resource", asked)
	}
}

// Ending the leases of a deployment that has none writes nothing, and ending them leaves an empty list.
func TestDropWritesOnlyWhereALeaseWas(t *testing.T) {
	s := store(t)
	if err := Drop(s, "none"); err != nil {
		t.Fatal(err)
	}
	if err := Claim(t.Context(), s, "none", nil, always); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(spec.StateKey{Identity: "none", Name: recordName}); !errors.Is(err, statestore.ErrNotFound) {
		t.Errorf("a record of a deployment that held none: %v", err)
	}
	if err := Claim(t.Context(), s, "a", asks(exclusive, "gpu0"), always); err != nil {
		t.Fatal(err)
	}
	if err := Drop(s, "a"); err != nil {
		t.Fatal(err)
	}
	opaque, err := s.Get(spec.StateKey{Identity: "a", Name: recordName})
	if err != nil {
		t.Fatal(err)
	}
	if list, ok := opaque["item"].([]any); !ok || len(list) != 0 {
		t.Errorf("the record after the end: %v", opaque)
	}
}

// An extension that asks for nothing holds a lease only where one was held.
func TestExtendOfNothingReportsWhatIsHeld(t *testing.T) {
	s := store(t)
	if holds, err := Extend(t.Context(), s, "a", nil, always); err != nil || holds {
		t.Errorf("nothing held, nothing asked: %v, %v", holds, err)
	}
}

// A resource nobody's need is recorded for is named by itself.
func TestAResourceWithoutANeedIsNamedByItself(t *testing.T) {
	if got := named([]string{"gpu0"}, nil); len(got) != 1 || got[0] != "gpu0" {
		t.Errorf("named %v", got)
	}
}

// What was held exclusively stays exclusive only while nobody else took the resource: a realization that now asks for
// it shared does not raise it beside another holder (D-HW-8).
func TestExtendRaisesNothingBesideAnotherHolder(t *testing.T) {
	s := store(t)
	if err := Claim(t.Context(), s, "a", asks(exclusive, "gpu0"), always); err != nil {
		t.Fatal(err)
	}
	gone := func(_ context.Context, identity spec.Ref) bool { return identity != "a" }
	if err := Claim(t.Context(), s, "b", asks("shared", "gpu0"), gone); err != nil {
		t.Fatal(err)
	}
	if _, err := Extend(t.Context(), s, "a", asks("shared", "gpu0"), always); err != nil {
		t.Fatal(err)
	}
	held, err := read(s, "a")
	if err != nil || len(held) != 1 || held[0].Mode != "shared" {
		t.Errorf("a holds %v, %v", held, err)
	}
}

// Each lease held before stays where nobody took it: one that another holder took meanwhile drops out alone, and
// those after it stay (D-HW-8).
func TestExtendKeepsWhatFollowsATakenLease(t *testing.T) {
	s := store(t)
	if err := Claim(t.Context(), s, "a", asks(exclusive, "gpu0", "gpu1"), always); err != nil {
		t.Fatal(err)
	}
	gone := func(_ context.Context, identity spec.Ref) bool { return identity != "a" }
	if err := Claim(t.Context(), s, "b", asks(exclusive, "gpu0"), gone); err != nil {
		t.Fatal(err)
	}
	if _, err := Extend(t.Context(), s, "a", asks("shared", "gpu2"), always); err != nil {
		t.Fatal(err)
	}
	held, err := read(s, "a")
	if err != nil || len(held) != 2 || held[0].Resource != "gpu2" || held[1].Resource != "gpu1" {
		t.Errorf("a holds %v, %v", held, err)
	}
}
