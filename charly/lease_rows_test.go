package main

import (
	"encoding/json"
	"strings"
	"testing"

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
