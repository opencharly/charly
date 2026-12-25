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

// TestDeployNode_EphemeralImpliesDisposable verifies the load-
// bearing exception: ephemeral: ... DOES imply disposable: true.
func TestDeployNode_EphemeralImpliesDisposable(t *testing.T) {
	tests := []struct {
		name string
		node spec.DeployNode
		want bool
	}{
		{
			name: "ephemeral block-form implies disposable",
			node: spec.DeployNode{
				Ephemeral: &spec.Ephemeral{TTL: "30m"},
			},
			want: true,
		},
		{
			name: "ephemeral with all defaults still implies disposable",
			node: spec.DeployNode{
				Ephemeral: &spec.Ephemeral{},
			},
			want: true,
		},
		{
			name: "no ephemeral block, no disposable → not disposable",
			node: spec.DeployNode{},
			want: false,
		},
		{
			name: "explicit disposable + no ephemeral → disposable",
			node: spec.DeployNode{Disposable: new(true)},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.node.IsDisposable(); got != tt.want {
				t.Errorf("IsDisposable() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestDeployNode_IsEphemeral verifies the IsEphemeral check tracks
// Ephemeral presence.
func TestDeployNode_IsEphemeral(t *testing.T) {
	tests := []struct {
		name string
		node spec.DeployNode
		want bool
	}{
		{name: "no block", node: spec.DeployNode{}, want: false},
		{name: "block with ttl", node: spec.DeployNode{Ephemeral: &spec.Ephemeral{TTL: "1h"}}, want: true},
		{name: "block with empty fields", node: spec.DeployNode{Ephemeral: &spec.Ephemeral{}}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.node.IsEphemeral(); got != tt.want {
				t.Errorf("IsEphemeral() = %v, want %v", got, tt.want)
			}
		})
	}
}
