package main

import "github.com/opencharly/spec/spec"

// externalizedDeploySubstrates is DESIGN's deployment kind vocabulary (§17.1): the node kind
// words a deployment can be realized on. They are kind role words (D-ROLE-6).
var externalizedDeploySubstrates = deploySubstrateWords()

// deploySubstrateWords returns DESIGN's deployment kind words (§17.1) — the node kinds a
// deployment can be realized on. They are kind role words (D-ROLE-6), not a separate provider class.
func deploySubstrateWords() map[string]bool {
	out := map[string]bool{}
	for word := range spec.ResourceKindSet() {
		out[word] = true
	}
	return out
}

// pluginProviderRef returns the canonical candy ref for a capability identity
// "<class>:<word>[:<parent>]", read from the GENERATED provider-ref index. THE one place a
// word resolves to a plugin ref (boundary-law clause D: kind-recognition Data consulted by
// word, never a compiled-in per-kind Go map). Shared by every class — a substrate
// (deploy:vm) and a verb (verb:libvirt) resolve through the same table, no special-casing.
func pluginProviderRef(key string) (string, bool) {
	ref, ok := pluginProviderRefs[key]
	if !ok || ref == "" {
		return "", false
	}
	return ref, true
}
