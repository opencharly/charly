package main

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestDeployNode_LifecycleAloneDoesNotAuthorize verifies the
// long-standing anti-derivation invariant: lifecycle: dev does NOT
// imply disposable: true.
func TestDeployNode_LifecycleAloneDoesNotAuthorize(t *testing.T) {
	for _, tier := range []string{"scratch", "dev", "test", "qa", "staging", "prod"} {
		node := spec.DeployNode{Lifecycle: tier}
		if node.IsDisposable() {
			t.Errorf("lifecycle=%q must NOT make a deploy disposable", tier)
		}
	}
}

// TestRenderNamingPattern / TestNewEphemeralID relocated to
// sdk/deploykit/ephemeral_id_test.go (P13-KERNEL fold-in, alongside the
// RenderNamingPattern/NewEphemeralID move) — see that file for the
// byte-diff-gated 1:1 relocation.

// TestValidateVmNamingGuard (the -eph- infix reservation check) moved to
// sdk/loaderkit/validate_ephemeral_test.go (#55 K3 Cone 4) — ValidateVmNamingGuard
// is a pure loaderkit function needing no charly loader machinery; the test now
// lives in the SAME package as the function under test.
