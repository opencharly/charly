package main

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestExternalizedBuilders_NoInProcProvider proves the four detection-builders (cargo/npm/pixi/aur)
// are EXTERNAL out-of-process plugin candies with NO compiled-in BuilderProvider — the builder
// analogue of TestReservedWordRegistry_DeployBijection. At process start (before any plugin
// connects at load time) the registry resolves NONE of them, and each is recorded in the
// spec.ExternalizedBuilders set with a serving plugin candy ref (spec.ExternalBuilderPluginRef —
// what feeds ops.InvokeProviderOpts.ExtraRef for the on-demand connect). A regression that
// re-introduced an in-proc builtin builder would resolve here and fail.
func TestExternalizedBuilders_NoInProcProvider(t *testing.T) {
	t.Cleanup(snapshotProviderState())
	byKey := builtinInstanceMap()
	manifest := parseEmbeddedProviderManifest()
	for _, word := range []string{"cargo", "npm", "pixi", "aur"} {
		if !spec.ExternalizedBuilders[word] {
			t.Fatalf("builder %q must be in externalizedBuilders (single source of truth)", word)
		}
		if _, ok := providerRegistry.resolve(ClassBuilder, word); ok {
			t.Fatalf("builder %q resolves to an in-proc provider at process start — it must be external (connected only at plugin-load time)", word)
		}
		if _, in := byKey[provKey(ClassBuilder, word)]; in {
			t.Fatalf("builder %q is in builtinProviderInstances — an externalized builder has no compiled-in provider", word)
		}
		for _, w := range manifest[string(ClassBuilder)] {
			if w == word {
				t.Fatalf("builder %q is in the providers: manifest — an externalized builder has no compiled-in provider", word)
			}
		}
		if ref, ok := spec.ExternalBuilderPluginRef(word); !ok || ref == "" {
			t.Fatalf("builder %q must produce a canonical plugin ref for the on-demand ExtraRef connect", word)
		}
	}
}
