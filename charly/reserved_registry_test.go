package main

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestReservedWordRegistry_DeploySubstrates proves the deployment kind words are DESIGN's
// #ResourceKind vocabulary (kind role words), not a separate provider class.
func TestReservedWordRegistry_DeploySubstrates(t *testing.T) {
	for _, w := range spec.ResourceKinds {
		if !externalizedDeploySubstrates[w] {
			t.Fatalf("%s must be in externalizedDeploySubstrates", w)
		}
	}
	if !spec.ResourceKindSet()["kubevirt"] {
		t.Fatal("kubevirt must remain a CUE resource kind")
	}
}
