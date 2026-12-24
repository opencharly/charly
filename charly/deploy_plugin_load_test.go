package main

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestExternalDeployRecordVenueLedger_* retired here (S3b): recordVenueLedger moved to
// candy/plugin-fleet/deploy_target.go alongside the deploy-dispatch logic it belonged to — see
// candy/plugin-fleet/deploy_target_test.go for the ported
// tests (same behavior, same assertions).

// TestResolveDeployNodeByPath: a dotted name finds a member of a deployment, with and without a leading `vm:`.
func TestResolveDeployNodeByPath(t *testing.T) {
	tree := map[string]spec.DeployNode{
		"check-arch-vm": {
			Target: "vm",
			Member: []spec.Member{
				{Name: "arch-host", Position: spec.PositionInSubstrate, Node: &spec.DeployNode{Target: "local"}},
				{Name: "web", Position: spec.PositionInSubstrate, Node: &spec.DeployNode{Target: "pod", Member: []spec.Member{
					{Name: "db", Position: spec.PositionInSubstrate, Node: &spec.DeployNode{Target: "pod"}},
				}}},
			},
		},
		"pod-bed": {Target: "pod"},
		// The dots of this key separate namespaces, not members.
		"charly.check-dsh-pod": {Target: "pod"},
	}
	cases := []struct {
		name       string
		wantOK     bool
		wantTarget string
	}{
		{"pod-bed", true, "pod"},                      // bare top-level
		{"check-arch-vm", true, "vm"},                 // bare root with children
		{"check-arch-vm.arch-host", true, "local"},    // dotted nested child — the failing case
		{"check-arch-vm.web.db", true, "pod"},         // deep dotted path
		{"nope", false, ""},                           // missing root
		{"check-arch-vm.nope", false, ""},             // missing child
		{"pod-bed.nope", false, ""},                   // child of a childless node
		{"vm:check-arch-vm", true, "vm"},              // RCA #8: "vm:"-prefixed top-level
		{"vm:check-arch-vm.arch-host", true, "local"}, // RCA #8: "vm:"-prefixed dotted nested child
		{"vm:check-arch-vm.web.db", true, "pod"},      // RCA #8: "vm:"-prefixed deep dotted path
		{"vm:does-not-exist", false, ""},              // RCA #8: prefix stays honest on a real miss
		{"vm:check-arch-vm.nope", false, ""},          // RCA #8: prefix stays honest on a missing child
		// Namespace-qualified top-level key (dots are namespace separators): the exact-key
		// match must win over the member-path split. FAILS pre-fix (returns false).
		{"charly.check-dsh-pod", true, "pod"},
		{"vm:charly.check-dsh-pod", true, "pod"}, // same key, "vm:"-prefixed address
	}
	for _, tc := range cases {
		n, ok := resolveDeployNodeByPath(tree, tc.name)
		if ok != tc.wantOK {
			t.Errorf("resolveDeployNodeByPath(%q) ok=%v, want %v", tc.name, ok, tc.wantOK)
			continue
		}
		if ok && n.Target != tc.wantTarget {
			t.Errorf("resolveDeployNodeByPath(%q).Target = %q, want %q", tc.name, n.Target, tc.wantTarget)
		}
	}
}
