package main

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestUpdateCmdFromPayload_DevLocalPkgRidesThrough locks the field that was dropped: a check bed
// sends `--dev-local-pkg` on `charly update`, plugin-pod carries it in PodUpdatePayload, and the
// host's mapping must hand it to the rebuild — otherwise the bed's rebuild re-deploys as an
// operator deploy and installs the published charly instead of the build under test (D-CHK-4,
// opencharly/sdk#730).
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
