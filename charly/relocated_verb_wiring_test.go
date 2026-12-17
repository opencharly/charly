package main

import "testing"

// TestEmbeddedVerbWiring proves each verb compiled into charly resolves through
// providerRegistry to its in-proc plugin provider, carrying the verb class and word. The
// unported verb plugins' wiring cases live in each verb plugin's own port pull request
// (opencharly/charly#1682's wave).
func TestEmbeddedVerbWiring(t *testing.T) {
	for _, verb := range []string{"exampleprobe", "externalprobe", "process"} {
		t.Run(verb, func(t *testing.T) {
			prov, ok := providerRegistry.ResolveVerb(verb)
			if !ok {
				t.Fatalf("%s verb not registered — compiled-in candy failed", verb)
			}
			if prov.Class() != ClassVerb || prov.Reserved() != verb {
				t.Fatalf("%s provider identity = %s:%s, want verb:%s", verb, prov.Class(), prov.Reserved(), verb)
			}
			if _, ok := prov.(*inprocProvider); !ok {
				t.Fatalf("%s provider is %T, want *inprocProvider", verb, prov)
			}
		})
	}
}
