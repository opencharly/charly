package lease

import (
	"context"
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
		out = append(out, spec.GrantItem{Need: "gpu", Lease: &spec.Lease{Resource: spec.Name(r), Mode: mode}})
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
	port := []spec.GrantItem{{Need: "port 127.0.0.1:41235", Lease: &spec.Lease{Resource: "port-127-0-0-1-41235", Mode: exclusive}}}
	if err := Claim(t.Context(), s, "a", port, always); err != nil {
		t.Fatal(err)
	}
	err := Claim(t.Context(), s, "b", port, always)
	if err == nil || !strings.Contains(err.Error(), "port 127.0.0.1:41235") || !strings.Contains(err.Error(), "a holds") {
		t.Errorf("the conflict: %v", err)
	}
}

// The store's own directories, such as that of a commit under way, are no deployment.
func TestADirectoryOfTheStoreIsNoDeployment(t *testing.T) {
	s := store(t)
	if err := os.MkdirAll(filepath.Join(s.Dir(), ".commit-1.old"), 0o700); err != nil {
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
