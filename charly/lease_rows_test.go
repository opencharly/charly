package main

import (
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
)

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
			t.Setenv("CHARLY_STATE_HOME", t.TempDir())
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
