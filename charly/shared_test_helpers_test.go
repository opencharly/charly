package main

import (
	"encoding/json"
	"io"
	"testing"

	"github.com/opencharly/spec/spec"
)

// registeredCloserCount samples how many plugin connections are live, so a test can close exactly
// the connections IT adds without disturbing one that belonged to an earlier test in the process.
func registeredCloserCount() int {
	providerRegistry.mu.RLock()
	defer providerRegistry.mu.RUnlock()
	return len(providerRegistry.closers)
}

// closeClosersFrom closes only the plugin connections registered AFTER `before` was sampled (the
// delta), so a test can reap the plugin process it started without disturbing a closer that
// belonged to an earlier test in the same process. It deliberately leaves the closed entries in
// the registry slice: snapshotProviderState's LIFO restore replaces that slice, so removing them
// here would only duplicate the restore's work. Cleanups are LIFO, so the caller registers it
// AFTER snapshotProviderState for this to run FIRST.
func closeClosersFrom(before int) error {
	providerRegistry.mu.Lock()
	if before > len(providerRegistry.closers) {
		before = len(providerRegistry.closers)
	}
	extra := append([]io.Closer(nil), providerRegistry.closers[before:]...)
	providerRegistry.mu.Unlock()
	var firstErr error
	for _, c := range extra {
		if err := c.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func pluginKindKeys(uf *spec.UnifiedFile) []string {
	out := make([]string, 0, len(uf.PluginKinds))
	for k := range uf.PluginKinds {
		out = append(out, k)
	}
	return out
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
