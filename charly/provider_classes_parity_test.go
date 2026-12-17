package main

import "testing"

// TestProviderClassesAreDesignRoles pins the closed provider-class set to DESIGN §4.2's six
// role rows (D-ROLE-6): every registry key's role is one of kind, verb, subcommand, type, api
// or host.
func TestProviderClassesAreDesignRoles(t *testing.T) {
	want := []ProviderClass{ClassKind, ClassVerb, ClassCommand, ClassType, ClassAPI, ClassHost}
	if len(providerClasses) != len(want) {
		t.Fatalf("providerClasses has %d entries, DESIGN has %d role rows", len(providerClasses), len(want))
	}
	for _, c := range want {
		if !providerClasses[c] {
			t.Errorf("DESIGN role %q is missing from providerClasses", c)
		}
	}
	for c := range providerClasses {
		found := false
		for _, w := range want {
			if c == w {
				found = true
			}
		}
		if !found {
			t.Errorf("providerClasses carries %q, which is not a DESIGN role", c)
		}
	}
}
