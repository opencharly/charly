package main

import (
	"io"
	"maps"

	"cuelang.org/go/cue"
)

// snapshotProviderState copies the provider registry and the plugin schemas, and returns the function that puts
// them back. A test that registers providers defers it, so the next test starts clean.
func snapshotProviderState() func() {
	providerRegistry.mu.Lock()
	byKey := maps.Clone(providerRegistry.byKey)
	origins := maps.Clone(providerRegistry.origins)
	closers := append([]io.Closer(nil), providerRegistry.closers...)
	providerRegistry.mu.Unlock()

	pluginSchemas.mu.Lock()
	schemaUnits := append([]cue.Value(nil), pluginSchemas.units...)
	schemaDefs := maps.Clone(pluginSchemas.inputDefs)
	schemaDefOwners := maps.Clone(pluginSchemas.defOwners)
	schemaSrcSeen := maps.Clone(pluginSchemas.srcSeen)
	schemaUnified := pluginSchemas.unified
	pluginSchemas.mu.Unlock()

	return func() {
		providerRegistry.mu.Lock()
		providerRegistry.byKey = byKey
		providerRegistry.origins = origins
		providerRegistry.closers = closers
		providerRegistry.mu.Unlock()

		pluginSchemas.mu.Lock()
		pluginSchemas.units = schemaUnits
		pluginSchemas.inputDefs = schemaDefs
		pluginSchemas.defOwners = schemaDefOwners
		pluginSchemas.srcSeen = schemaSrcSeen
		pluginSchemas.unified = schemaUnified
		pluginSchemas.mu.Unlock()
	}
}
