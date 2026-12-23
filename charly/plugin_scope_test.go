package main

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestCollectReferencedPluginWords_ClassAgnostic proves the selection matches on the
// WORD alone, independent of class: a word collected from one site selects a plugin
// providing that word in ANY class. This is the over-load-safe property — a class
// mismatch can never UNDER-load (drop a referenced plugin), the HARD CONSTRAINT.
func TestCollectReferencedPluginWords_ClassAgnostic(t *testing.T) {
	// `shared` is referenced as a verb in a candy plan; a plugin provides it as a STEP.
	candies := map[string]spec.CandyReader{
		"consumer": testCandy("consumer", spec.CandyModel{Step: []spec.Step{{Check: "use shared", Verb: "shared"}}}),
	}
	refs := collectReferencedPluginWords(candies, nil, nil)
	stepProvider := []string{"verb:shared"}
	if !pluginProvidesReferencedWord(stepProvider, refs) {
		t.Fatalf("a word referenced in one class must select a plugin providing it in another (class-agnostic, no under-load)")
	}
	// A malformed capability is skipped, not a match.
	malformed := []string{"shared", "noclass:"}
	if pluginProvidesReferencedWord(malformed, refs) {
		t.Fatalf("a malformed capability string must not match")
	}
}
