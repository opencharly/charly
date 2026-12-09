package main

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestUpdateCmdFromPayload_DevLocalPkgRidesThrough holds the contract of the mapping: every field
// plugin-pod sends on `charly update` reaches the host's update command, and the check bed's
// `--dev-local-pkg` reaches the rebuild that installs the build under test (D-CHK-4).
func TestUpdateCmdFromPayload_DevLocalPkgRidesThrough(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   bool
	}{{"a check bed's update", true}, {"an operator's update", false}} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := updateCmdFromPayload("app", "inst", spec.PodUpdatePayload{
				Tag: "v2026.342.0000", Build: true, Seed: true, ForceSeed: true,
				DataFrom: "data", DevLocalPkg: tc.in,
			}, &spec.Deploy{})
			if cmd.DevLocalPkg != tc.in {
				t.Fatalf("DevLocalPkg = %v, want %v (the payload's flag must reach the rebuild)", cmd.DevLocalPkg, tc.in)
			}
			if cmd.Box != "app" || cmd.Instance != "inst" || cmd.Tag != "v2026.342.0000" ||
				!cmd.Build || !cmd.Seed || !cmd.ForceSeed || cmd.DataFrom != "data" {
				t.Errorf("a payload field did not ride through: %+v", cmd)
			}
			if cmd.Node == nil {
				t.Error("the node must ride through, absent only when the envelope carried none")
			}
		})
	}
}
