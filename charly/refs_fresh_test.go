package main

import (
	"testing"
)

// refs_fresh_test.go — the refs-backend guards this repo keeps.
//
// The refs fetch tests live in candy/plugin-loader/refs_fetch_test.go, where the
// cache-hit-vs-delegate decision they guard lives and can be driven with a stub Downloader. They
// cannot stay here: charly has no package-level downloader variable to swap, because it is not a
// party to the fetch.

// TestRefsProviderRegisteredAtInit pins the wiring that exists: a compiled-in candy/plugin-refs
// registers the typed handle at init(), before any @github resolution can run.
//
// There is no downloader variable and no kit.DefaultDownloader{} bootstrap default:
// charly reaches the backend as a peer via InvokeProvider(class:"refs", word:"refs"), with
// candy/plugin-loader owning the fetch orchestration.
//
// The invariant this test pins: the refs backend must be resolvable before the first fetch, so no
// @github resolution can observe a missing one. The provider is REGISTERED at init — which is
// exactly what the loader plugin's InvokeProvider looks up. This FAILS if plugin-refs stops
// registering or is dropped from compiled_plugins:.
func TestRefsProviderRegisteredAtInit(t *testing.T) {
	if _, ok := providerRegistry.resolve(ClassRefs, "refs"); !ok {
		t.Fatal("candy/plugin-refs must register refs:refs at init (before any resolution) — absent means the bootstrap fetch backend is unreachable")
	}
}
