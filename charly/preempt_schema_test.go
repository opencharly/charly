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

// TestValidatePreemptibleOnNode relocated to candy/plugin-loader (#55 decoupling; Batch A
// executed this move on Batch C's behalf per the cross-batch file-ownership matrix) — it
// asserted loaderkit.ValidatePreemptibleOnNode directly, zero charly dep. NOTE: in THIS
// worktree, preemptDiagHasErr/preemptDiagText (used above by TestPreemptibleConfig_
// UnmarshalYAML's siblings — actually defined in/used by validate_preempt_test.go, Batch C's
// file, NOT this one) remain defined there and are STILL used by validate_preempt_test.go's
// own tests even after this move — so there is nothing dead to clean up on this batch's side;
// Batch C's own worktree may have already extracted them into a separate
// preempt_diag_helpers_test.go, which doesn't exist here (separate worktrees) — flagging this
// for the merge/orchestrator rather than guessing at post-merge dead code.
