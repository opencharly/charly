package main

import (
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestReservedWordRegistry_KindsDispatchable proves every registered ClassKind provider is
// ACTUALLY handled by the loader's materializeNodeInto dispatch — so the registry can never
// claim a handler that the kind-blind dispatch lacks (the anti-drift link between the registry
// and the real code path). spec.KindWords is EMPTY and every kind resolves through its
// ClassKind provider.
func TestReservedWordRegistry_KindsDispatchable(t *testing.T) {
	words := make([]string, 0, 8)
	for _, p := range providerRegistry.allProviders() {
		if p.Class() == ClassKind {
			words = append(words, p.Reserved())
		}
	}
	for _, disc := range words {
		pn := spec.ParsedNode{Name: "probe-" + disc, Disc: disc}
		uf := &spec.UnifiedFile{}
		err := materializeNodeInto(pn, uf)
		// A real handler arm may return a decode error on the empty probe node,
		// but it must NEVER return the "unsupported discriminator" sentinel — that
		// is the no-handler signal.
		if err != nil && strings.Contains(err.Error(), "unsupported discriminator") {
			t.Errorf("kind %q is registered but materializeNodeInto has no handler: %v", disc, err)
		}
	}
}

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
