package main

import (
	"context"
	"slices"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestValidateWordSets_DeclaredExternalRecognition gates the HOST half of the external-word
// recognition that lets a build-context plugin verb served by an out-of-tree (incl.
// @github-composed) candy validate while its provider is NOT connected. The recognition
// arrives as DATA on the "validate-word-sets" seam: candy/plugin-box reads IsPlugin / PluginSource /
// PluginProviders off its OWN envelope and sends the capability strings; the host registers them by
// class and answers act-capability. The CANDY-FILTERING half (a `source: builtin` candy's providers
// are never sent, because a builtin registers at init and resolves through the registry) is gated
// plugin-side by TestFetchValidateWordSets_ExternalProvidersOnly in candy/plugin-box.
func TestValidateWordSets_DeclaredExternalRecognition(t *testing.T) {
	reply, err := hostBuildValidateWordSets(context.Background(), spec.ValidateWordSetsRequest{
		ExternalProviders: []string{"verb:extverbfromcandy", "verb:extstepfromcandy", "malformed-no-colon"},
		PluginWords:       []string{"extverbfromcandy", "extstepfromcandy", "totally-unknown-verb-xyz", ""},
	}, buildEngineContext{})
	if err != nil {
		t.Fatalf("validate-word-sets seam failed: %v", err)
	}
	if !isDeclaredExternalVerb("extverbfromcandy") {
		t.Fatalf("an out-of-tree plugin candy's declared verb must be registered for build-context validation")
	}
	if !isDeclaredExternalVerb("extstepfromcandy") {
		t.Fatalf("an out-of-tree plugin candy's declared verb must be registered too")
	}
	if !slices.Contains(reply.ActCapableVerbs, "extverbfromcandy") {
		t.Fatalf("a declared external verb must come back act-capable; got %v", reply.ActCapableVerbs)
	}
	if !slices.Contains(reply.ActCapableVerbs, "extstepfromcandy") {
		t.Fatalf("a declared external step must come back act-capable; got %v", reply.ActCapableVerbs)
	}
	if slices.Contains(reply.ActCapableVerbs, "totally-unknown-verb-xyz") {
		t.Fatalf("an unknown, undeclared word must NOT come back act-capable; got %v", reply.ActCapableVerbs)
	}
	if slices.Contains(reply.ActCapableVerbs, "") {
		t.Fatalf("the empty word must never enter the reply; got %v", reply.ActCapableVerbs)
	}
	if len(reply.ProviderCapabilities) == 0 {
		t.Fatalf("ProviderCapabilities must enumerate the compiled-in providers (the validatePluginCandy target set)")
	}
}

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
