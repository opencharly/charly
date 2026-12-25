package main

import (
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/spec/spec"
)

// IsPreemptible is independent of disposable/ephemeral: a node may be both, and
// neither derives from the other.
func TestDeployNode_PreemptibleOrthogonal(t *testing.T) {
	tru := true
	both := spec.DeployNode{
		Disposable:  &tru,
		Preemptible: &spec.PreemptibleConfig{Holds: []string{"gpu"}},
	}
	if !both.IsDisposable() {
		t.Error("explicit disposable: true should be disposable")
	}
	if !both.IsPreemptible() {
		t.Error("preemptible with holds should be preemptible")
	}

	// Preemptible does NOT make a node disposable.
	holderOnly := spec.DeployNode{Preemptible: &spec.PreemptibleConfig{Holds: []string{"gpu"}}}
	if holderOnly.IsDisposable() {
		t.Error("preemptible must not imply disposable")
	}

	// Disposable does NOT make a node preemptible.
	dispOnly := spec.DeployNode{Disposable: &tru}
	if dispOnly.IsPreemptible() {
		t.Error("disposable must not imply preemptible")
	}

	// Empty holds → not preemptible.
	empty := spec.DeployNode{Preemptible: &spec.PreemptibleConfig{}}
	if empty.IsPreemptible() {
		t.Error("preemptible with no holds must not count as preemptible")
	}

	// nil → not preemptible.
	if (spec.DeployNode{}).IsPreemptible() {
		t.Error("absent preemptible must not be preemptible")
	}
}

// TestPreemptibleConfig_UnmarshalYAML: the block form keeps what is written, and a scalar is refused, because
// a holder must name what it holds.
func TestPreemptibleConfig_UnmarshalYAML(t *testing.T) {
	var blockForm spec.DeployNode
	blockYAML := "preemptible:\n  holds: [gpu, tpu]\n  stop: shutdown\n  restore: on-success\n"
	if err := yaml.Unmarshal([]byte(blockYAML), &blockForm); err != nil {
		t.Fatalf("block unmarshal: %v", err)
	}
	if got := blockForm.PreemptionHolds(); len(got) != 2 || got[0] != "gpu" || got[1] != "tpu" {
		t.Fatalf("holds = %v, want [gpu tpu]", got)
	}
	if blockForm.Preemptible.Restore != "on-success" {
		t.Errorf("block decode restore = %q, want on-success", blockForm.Preemptible.Restore)
	}

	var scalarForm spec.DeployNode
	if err := yaml.Unmarshal([]byte("preemptible: true\n"), &scalarForm); err == nil {
		t.Fatal("scalar preemptible should be rejected")
	}
}
