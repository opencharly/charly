package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// ownStateStore gives the test a state root of its own, which the store of core is opened on.
func ownStateStore(t *testing.T) {
	t.Helper()
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	before := hostStateStore
	t.Cleanup(func() { hostStateStore = before })
	hostStateStore = statestore.OpenDefault
}

// A lease counts while a command holds the deployment, and after that until the driver's status says stopped or
// absent; without an answer it counts (D-HW-12).
func TestALeaseCountsByTheStatusOfItsDriver(t *testing.T) {
	for name, c := range map[string]struct {
		answer string
		held   bool
		node   spec.Ref
		counts bool
	}{
		"running":         {`{"state":"running"}`, false, "web", true},
		"paused":          {`{"state":"paused"}`, false, "web", true},
		"stopped":         {`{"state":"stopped"}`, false, "web", false},
		"absent":          {`{"state":"absent"}`, false, "web", false},
		"no answer":       {`not json`, false, "web", true},
		"held by another": {`{"state":"stopped"}`, true, "web", true},
		"no deployment":   {`{"state":"stopped"}`, false, "gone", true},
		"a candy":         {`{"state":"stopped"}`, false, "base", true},
	} {
		t.Run(name, func(t *testing.T) {
			ownStateStore(t)
			drivers := aHostWithDrivers(t, "", "podman")
			drivers["podman"].answer = c.answer
			_, header := aProjectToRead(t)
			var named struct {
				CallID string `json:"call_id"`
			}
			if err := json.Unmarshal(header, &named); err != nil {
				t.Fatal(err)
			}
			call, known := hostCoreCallByID(named.CallID)
			if !known {
				t.Fatalf("no call %s", named.CallID)
			}
			ctx := call.Context
			if c.held {
				release, err := lockDeployment(c.node)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := release(); err != nil {
						t.Error(err)
					}
				}()
			}
			s := &stageHost{ctx: ctx, call: call}
			if got := s.leaseCounts(ctx, c.node); got != c.counts {
				t.Errorf("the lease counts: %v, want %v", got, c.counts)
			}
		})
	}
}

// The stage's host records on the real state store what a realization is granted beside what the deployment held
// (D-HW-12), and refuses a resource the local document's resource: does not list (D-HW-4).
func TestARealizationExtendsTheLeasesWithListedResources(t *testing.T) {
	ownStateStore(t)
	aHostWithDrivers(t, "resource: {gpu0: {}, gpu1: {}}\n", "podman")
	s := &stageHost{ctx: t.Context()}
	lease := func(resource spec.Name) []spec.GrantItem {
		return []spec.GrantItem{{Need: "gpu", Lease: &spec.Lease{Resource: resource, Mode: "exclusive"}}}
	}
	if err := s.Claim(t.Context(), "web", lease("gpu0")); err != nil {
		t.Fatal(err)
	}
	if holds, err := s.Extend(t.Context(), "web", lease("gpu1")); err != nil || !holds {
		t.Fatalf("extend: %v, %v", holds, err)
	}
	for _, resource := range []spec.Name{"gpu0", "gpu1"} {
		release, err := lockDeployment("web") // a command holds web, so its leases count
		if err != nil {
			t.Fatal(err)
		}
		err = s.Claim(t.Context(), "db", lease(resource))
		if ended := release(); ended != nil {
			t.Fatal(ended)
		}
		if err == nil || !strings.Contains(err.Error(), "web holds") {
			t.Errorf("a claim of %s beside web: %v, want a conflict", resource, err)
		}
	}
	if _, err := s.Extend(t.Context(), "web", lease("gpu2")); err == nil || !strings.Contains(err.Error(), "lists no gpu2 (D-HW-4)") {
		t.Errorf("a resource the local document does not list: %v", err)
	}
}

// Without a resource: the local document lists none, so every lease is refused (D-HW-4).
func TestWithoutAResourceListNoLeaseIsTaken(t *testing.T) {
	ownStateStore(t)
	aHostWithDrivers(t, "", "podman")
	s := &stageHost{}
	items := []spec.GrantItem{{Need: "gpu", Lease: &spec.Lease{Resource: "gpu0", Mode: "exclusive"}}}
	if err := s.Claim(t.Context(), "db", items); err == nil || !strings.Contains(err.Error(), "lists no gpu0 (D-HW-4)") {
		t.Errorf("a claim on a host that lists nothing: %v", err)
	}
}

// Core compares and records in one step (D-HW-12): of claims of one resource at the same moment, one is taken.
func TestOfClaimsAtOneMomentOneIsTaken(t *testing.T) {
	ownStateStore(t)
	aHostWithDrivers(t, "resource: {gpu0: {}}\n", "podman")
	s := &stageHost{ctx: t.Context()}
	items := []spec.GrantItem{{Need: "gpu", Lease: &spec.Lease{Resource: "gpu0", Mode: "exclusive"}}}
	claims := map[string]func(spec.Ref) error{
		"claim": func(id spec.Ref) error { return s.Claim(t.Context(), id, items) },
		"extend": func(id spec.Ref) error {
			_, err := s.Extend(t.Context(), id, items)
			return err
		},
	}
	for name, claim := range claims {
		t.Run(name, func(t *testing.T) {
			for round := range 20 {
				var taken atomic.Int32
				var racing sync.WaitGroup
				ids := []spec.Ref{"a", "b", "c", "d", "e", "f"}
				start := make(chan struct{})
				releases := make([]func() error, 0, len(ids))
				for _, id := range ids {
					release, err := lockDeployment(id) // each claimant is held by its command, so its leases count
					if err != nil {
						t.Fatal(err)
					}
					racing.Go(func() {
						<-start
						if claim(id) == nil {
							taken.Add(1)
						}
					})
					releases = append(releases, release)
				}
				close(start)
				racing.Wait()
				for _, release := range releases {
					if err := release(); err != nil {
						t.Fatal(err)
					}
				}
				if taken.Load() != 1 {
					t.Fatalf("round %d: %d claims were taken", round, taken.Load())
				}
				for _, id := range ids {
					if err := s.End(t.Context(), id); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

// A driver that serves no status gives no answer, so the lease counts (D-HW-12).
func TestALeaseCountsWhereTheDriverServesNoStatus(t *testing.T) {
	ownStateStore(t)
	aHostWithDrivers(t, "", "podman")
	for _, p := range builtinPlugins {
		if p.Repo == "github.com/opencharly/plugin-podman" {
			running(t, pluginKey(p.Repo, string(p.Rev)), &readDriver{answer: `{"state":"stopped"}`}, "driver:podman", opVenue)
		}
	}
	_, header := aProjectToRead(t)
	var named struct {
		CallID string `json:"call_id"`
	}
	if err := json.Unmarshal(header, &named); err != nil {
		t.Fatal(err)
	}
	call, known := hostCoreCallByID(named.CallID)
	if !known {
		t.Fatalf("no call %s", named.CallID)
	}
	s := &stageHost{ctx: call.Context, call: call}
	if !s.leaseCounts(call.Context, "web") {
		t.Error("the lease of a deployment whose driver serves no status does not count")
	}
}

// A holder is seen while its plugin commits its state, which swaps the directory of its records (D-HW-12).
func TestAHolderIsSeenWhileItsStateIsCommitted(t *testing.T) {
	ownStateStore(t)
	aHostWithDrivers(t, "resource: {gpu0: {}}\n", "podman")
	s := &stageHost{ctx: t.Context()}
	items := []spec.GrantItem{{Need: "gpu", Lease: &spec.Lease{Resource: "gpu0", Mode: "exclusive"}}}
	release, err := lockDeployment("web") // its command holds web, so its lease counts
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := release(); err != nil {
			t.Error(err)
		}
	}()
	if err := s.Claim(t.Context(), "web", items); err != nil {
		t.Fatal(err)
	}
	store, err := hostStateStore()
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Get(spec.StateKey{Identity: "web", Name: "leases"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var commits sync.WaitGroup
	commits.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			revision, err := store.Revision("web")
			if err == nil {
				err = store.Commit(spec.CommitInput{Identity: "web", Revision: revision, Record: []spec.StateRecord{{Name: "leases", Value: record}}})
			}
			if err != nil {
				t.Error(err)
				return
			}
		}
	})
	defer commits.Wait()
	defer close(done)
	for i := range 2000 {
		if err := s.Claim(t.Context(), "db", items); err == nil {
			t.Fatalf("claim %d took what web holds", i)
		}
	}
}

// A claim and an extension take the one lock of core over leases, so neither gets past it while it is held
// (D-HW-12).
func TestAClaimAndAnExtensionWaitForTheLeaseLock(t *testing.T) {
	ownStateStore(t)
	aHostWithDrivers(t, "resource: {gpu0: {}}\n", "podman")
	s := &stageHost{ctx: t.Context()}
	items := []spec.GrantItem{{Need: "gpu", Lease: &spec.Lease{Resource: "gpu0", Mode: "exclusive"}}}
	release, err := lockHost(t.Context(), leaseLockName)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := release(); err != nil {
			t.Error(err)
		}
	}()
	for name, claim := range map[string]func(context.Context) error{
		"claim": func(ctx context.Context) error { return s.Claim(ctx, "a", items) },
		"extend": func(ctx context.Context) error {
			_, err := s.Extend(ctx, "a", items)
			return err
		},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		if err := claim(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s past a held lock: %v", name, err)
		}
		cancel()
	}
}
