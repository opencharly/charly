package main

// plugin_build_testhelper_test.go — the ONE host-build entry point the out-of-process plugin e2e
// suites use; the loader owns no build-cache cluster.
//
// The suites build through the ONE implementation, sdk/buildcache.Build, and this helper — used by
// every suite instead of naming buildcache in each one — keeps the store isolation in one place: the
// build cache root is $XDG_CACHE_HOME/charly, overridden by $CHARLY_CACHE_HOME or
// $CHARLY_CACHE_DIR (storekit.CacheDir) — and a test that built into the user's real cache would
// be a write outside the temp dir (D-STORE-8).
//
// The returned path is the store's hardlink VIEW — the same thing the loader hands to
// LocalTransport — so a suite asserting "the host-built binary connects" still exercises exactly the
// production artifact.

import (
	"context"
	"testing"

	"github.com/opencharly/sdk/buildcache"
)

// hostBuildPluginForTest host-builds an out-of-process plugin module through the production build
// cache (buildcache.Build) with a test-local cache root, and returns the served binary's view path.
func hostBuildPluginForTest(t *testing.T, ctx context.Context, srcDir, name string) string {
	t.Helper()
	if srcDir == "" {
		t.Fatal("hostBuildPluginForTest: empty source dir")
	}
	isolatePluginSearch(t, "")
	res, err := buildcache.Build(ctx, buildcache.Request{SrcDir: srcDir, Name: name})
	if err != nil {
		t.Fatalf("buildcache.Build(%s): %v", name, err)
	}
	if res.ViewPath == "" {
		t.Fatalf("buildcache.Build(%s) returned an empty view path", name)
	}
	return res.ViewPath
}
