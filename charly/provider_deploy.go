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
