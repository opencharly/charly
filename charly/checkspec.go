package main

import (
	"github.com/opencharly/spec/spec"
)

// opActsInBuildDeploy reports whether the plugin op c's act form has a real build/deploy install
// path — the act-capability question validate_project_host.go's word-sets leg answers for the
// validate plugin's envelope-derived word inventory. `plugin: command` acts via the emitCmd
// install path; every other plugin verb acts when its registered provider is a ProvisionActor or
// TypedStepProvider, or (standalone) when the parse-time prescan declared it.
func opActsInBuildDeploy(c *spec.Step) bool {
	word := c.Verb
	if word == "command" {
		return true
	}
	// A declared external step word is act-capable until the build connects its verb provider
	// and proves the build-emit capability.
	prov, ok := providerRegistry.ResolveVerb(word)
	if !ok {
		// Not connected — the standalone `charly box validate` path. Trust a verb the parse-time
		// prescan declared (registerDeclaredExternalVerb). A BUILTIN verb always resolves above, so
		// this branch is reached only for a genuinely external verb.
		return isDeclaredExternalVerb(word)
	}
	// A ProvisionActor renders an install shell; a TypedStepProvider (service) lowers into a typed
	// install step. A connected external (out-of-process) verb is act-capable; the host cannot
	// type-assert capability across the process boundary.
	if _, isActor := prov.(ProvisionActor); isActor {
		return true
	}
	if _, isTyped := prov.(TypedStepProvider); isTyped {
		return true
	}
	_, isExternal := prov.(*grpcProvider)
	return isExternal
}
