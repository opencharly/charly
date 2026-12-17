package main

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestBedGPUPrereqMissing_NoTokensSkipsTheResolve asserts the ordering: a node claiming
// nothing returns before gatherResources runs, so a bed with no resource claim never pays a
// project resolve to be told it needs nothing. The resolve-backed GPU prereq cases live with
// the build:project port in opencharly/plugin-build.
func TestBedGPUPrereqMissing_NoTokensSkipsTheResolve(t *testing.T) {
	token, vendor, missing := bedGPUPrereqMissing(spec.DeployNode{})
	if missing || token != "" || vendor != "" {
		t.Fatalf("bedGPUPrereqMissing(empty node) = (%q, %q, %v), want a clean no-op", token, vendor, missing)
	}
}
