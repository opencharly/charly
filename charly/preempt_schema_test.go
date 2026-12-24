package main

import (
	"testing"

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
