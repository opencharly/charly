package main

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestBeds_DerivesFromDisposableDeploys asserts the set of check beds is derived
// from the `disposable: true` deploys in the Deploy map — a bed IS a disposable
// deploy; a non-disposable deploy is NOT a bed.
func TestBeds_DerivesFromDisposableDeploys(t *testing.T) {
	uf := &spec.UnifiedFile{
		Deploy: map[string]spec.DeployNode{
			"sample-pod-bed":   {Target: "pod", Image: "sample-image", Disposable: new(true)},
			"sample-vm-bed":    {Target: "vm", From: "sample-vm", Disposable: new(true)},
			"sample-local-bed": {Target: "local", From: "sample-local", Disposable: new(true)},
			"plain-deploy":     {Target: "pod", Image: "prod"}, // not disposable → not a bed
		},
	}
	beds := uf.Beds()
	if got := len(beds); got != 3 {
		t.Errorf("Beds() = %d entries, want 3 (only disposable deploys)", got)
	}
	if _, ok := beds["plain-deploy"]; ok {
		t.Error("a non-disposable deploy must NOT be enumerated as a bed")
	}
}
