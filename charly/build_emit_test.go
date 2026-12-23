package main

import (
	"context"

	"testing"
)

type stubIdemVerb struct{}

func (stubIdemVerb) Reserved() string     { return "idemverb" }
func (stubIdemVerb) Class() ProviderClass { return ClassVerb }
func (stubIdemVerb) Invoke(context.Context, *Operation) (*Result, error) {
	return &Result{JSON: []byte(`{}`)}, nil
}

// TestPluginAlreadyConnected_Idempotent gates the loader idempotency that makes
// loadProjectPlugins safe to call on every connect path (build + deploy + check) in one
// process without the duplicate-registration warning: a same-source re-load is a no-op
// (skip), while a different-source collision on the same word still errors (the bijection
// backstop). Without the guard, a single process reaching multiple connect paths in one run
// (e.g. `charly deploy add`'s loadDeployPlugins, then a pod-overlay build reaching
// candy/plugin-build's resolveBuildEngine's own hostBuildConnectPlugins) warns on the second load.
func TestPluginAlreadyConnected_Idempotent(t *testing.T) {
	t.Cleanup(snapshotProviderState())
	const src = "github.com/test/idem-plugin"
	if err := providerRegistry.register(stubIdemVerb{}, src); err != nil {
		t.Fatalf("register stub: %v", err)
	}
	// 1. Same source → already connected (the second load is skipped, no duplicate).
	connected, err := pluginAlreadyConnected("idem-plugin", src, []string{"verb:idemverb"})
	if err != nil || !connected {
		t.Fatalf("a same-source re-load must be idempotent: connected=%v err=%v", connected, err)
	}
	// 2. Different source, same word → genuine bijection collision (errors, not skipped).
	if _, err := pluginAlreadyConnected("other-plugin", "github.com/other/repo", []string{"verb:idemverb"}); err == nil {
		t.Fatalf("a different-source collision on the same word must error, not skip")
	}
	// 3. Unregistered word → not connected (proceeds to a real load).
	if connected, err := pluginAlreadyConnected("fresh-plugin", src, []string{"verb:neverregistered-idem"}); err != nil || connected {
		t.Fatalf("an unregistered plugin must not be reported connected: connected=%v err=%v", connected, err)
	}
}
