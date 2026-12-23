package main

import (
	"strings"

	"github.com/opencharly/spec/spec"
)

// uniform_api_gate_test.go — the F11 uniform-API gate over the released contract: the one
// plugin↔kernel surface is the Charly method table (D-PROTO-1, D-ROLE-1/2), whose rows are
// class-generic methods; no provider word may appear as a service method name, a
// ProvidedCapability field name or a host-builder kind. A provider word is data (the call
// header key), never API shape.

// genericConceptCollisions are class-generic names that legitimately coincide with a provider word.
var genericConceptCollisions = map[string]bool{
	"venue":    true,
	"validate": true,
	"resolve":  true,
	"migrate":  true,
	"check":    true,
	"build":    true,
	"status":   true,
	"log":      true,
	"capture":  true,
	"restore":  true,
	"grant":    true,
	"admit":    true,
	"activate": true,
	"bind":     true,
	"unbind":   true,
	"call":     true,
	"project":  true,
	"commit":   true,
	"audit":    true,
	"report":   true,
	"exec":     true,
	"get":      true,
	"put":      true,
	"run":      true,
	"steps":    true,
}

// buildProviderWordUniverse is the set of words that must NOT appear in the plugin↔kernel API
// surface: the registered providers' Reserved() words (non-subcommand) plus the contract's
// protocol verb words (spec.ProtocolVerbs), minus genericConceptCollisions.
func buildProviderWordUniverse() map[string]bool {
	u := map[string]bool{}
	add := func(w string) {
		if lw := strings.ToLower(w); lw != "" && !genericConceptCollisions[lw] {
			u[lw] = true
		}
	}
	for _, w := range spec.ProtocolVerbs {
		add(w)
	}
	for _, p := range providerRegistry.allProviders() {
		if p.Class() == ClassCommand {
			continue
		}
		add(p.Reserved())
	}
	return u
}
