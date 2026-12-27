package lease

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// A `planned` record is dropped only when every holder it lists is still running, so none was
// stopped (D-HW-13).
func TestRecoveryDropsAPlannedRecordWhoseHoldersAllRun(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("vm1", Running, Node{Preemptible: true, Resume: ResumeAlways})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Planned, Holder: []spec.Ref{"vm1"}})
	out, err := s.Recover(ctx, w)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	wantNoRecord(t, s, "web", "gpu-0")
	if len(out.Lease) != 0 || len(out.Resumed) != 0 || len(out.Left) != 0 {
		t.Fatalf("Recover = %+v; want nothing left, resumed or reported", out)
	}
}

// A `planned` record that lists a holder not running is kept and that holder is reported, never
// resumed and never read as success (D-HW-13).
func TestRecoveryKeepsAPlannedRecordWithAHolderNotRunning(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeAlways})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Planned, Holder: []spec.Ref{"vm1"}})
	out, err := s.Recover(ctx, w)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(w.transitions()) != 0 || len(out.Resumed) != 0 {
		t.Fatalf("transitions %v, Resumed %v; want vm1 never resumed", w.transitions(), out.Resumed)
	}
	if len(out.Left) != 1 || out.Left[0].Holder != "vm1" || !strings.Contains(string(out.Left[0].Reason), "planned") {
		t.Fatalf("Left = %+v; want vm1 reported for a planned record", out.Left)
	}
	if len(out.Lease) != 1 || out.Lease[0].State.Progress != Planned || !strings.Contains(string(out.Lease[0].Stranded), "planned") || !strings.Contains(string(out.Lease[0].Stranded), "vm1") {
		t.Fatalf("Lease = %+v; want the planned record kept stranded naming vm1", out.Lease)
	}
	if mustRead(t, s, "web", "gpu-0").Progress != Planned {
		t.Fatal("a planned record was advanced")
	}
}

// Recovery ends a `cleared` record: writes `ending`, resumes a stopped holder whose resume is
// always, and drops the record (D-HW-13).
func TestRecoveryEndsAClearedRecordAndResumesAlways(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeAlways})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Cleared, Holder: []spec.Ref{"vm1"}})
	out, err := s.Recover(ctx, w)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if got := w.transitions(); len(got) != 1 || got[0] != "vm1 -> running" {
		t.Fatalf("transitions = %v, want [vm1 -> running]", got)
	}
	if len(out.Resumed) != 1 || out.Resumed[0] != "vm1" {
		t.Fatalf("Resumed = %v, want vm1", out.Resumed)
	}
	wantNoRecord(t, s, "web", "gpu-0")
	if len(out.Lease) != 0 {
		t.Fatalf("Lease = %+v, want none", out.Lease)
	}
}

// A crash or an uncertain outcome is not a success: a record with no outcome of success leaves a
// holder whose resume is on_success stopped and reported (D-HW-13); with outcome success it resumes
// (D-HW-14).
func TestRecoveryOnSuccessNeedsASuccessOutcome(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		outcome string
		resume  bool
	}{
		{"", false},
		{Failure, false},
		{Success, true},
	} {
		t.Run("outcome="+tc.outcome, func(t *testing.T) {
			s := newStore(t)
			w := newFakeWorld()
			w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeOnSuccess})
			put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Ending, Outcome: tc.outcome, Holder: []spec.Ref{"vm1"}})
			out, err := s.Recover(ctx, w)
			if err != nil {
				t.Fatalf("Recover: %v", err)
			}
			if tc.resume {
				if len(out.Resumed) != 1 || out.Resumed[0] != "vm1" {
					t.Fatalf("Resumed = %v, want vm1", out.Resumed)
				}
			} else {
				if len(out.Resumed) != 0 || len(out.Left) != 1 || out.Left[0].Holder != "vm1" || !strings.Contains(string(out.Left[0].Reason), "on_success") {
					t.Fatalf("Resumed %v Left %+v; want vm1 left on_success", out.Resumed, out.Left)
				}
			}
			wantNoRecord(t, s, "web", "gpu-0")
		})
	}
}

// A holder in any other state, a running holder included, may have been changed by its operator,
// so it is left as it is and reported; the record still drops (D-HW-14).
func TestRecoveryLeavesAHolderInAnUnexpectedState(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("vm1", "paused", Node{Preemptible: true, Resume: ResumeAlways})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Cleared, Holder: []spec.Ref{"vm1"}})
	out, err := s.Recover(ctx, w)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(w.transitions()) != 0 || len(out.Resumed) != 0 {
		t.Fatalf("transitions %v, Resumed %v; want vm1 untouched", w.transitions(), out.Resumed)
	}
	if len(out.Left) != 1 || out.Left[0].Holder != "vm1" || !strings.Contains(string(out.Left[0].Reason), "paused") {
		t.Fatalf("Left = %+v; want vm1 left with its state", out.Left)
	}
	wantNoRecord(t, s, "web", "gpu-0")
}

// Recovery leaves a record whose process is alive, and one whose progress is `held` while its
// claimant runs, as they are and does not call either stranded (D-HW-13).
func TestRecoveryLeavesALiveProcessAndARunningHeldClaimant(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Running, Node{})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: alive(t), Progress: Cleared})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "ssd-0", Mode: Exclusive, Process: deadOf(t), Progress: Held, Holder: []spec.Ref{"vm9"}})
	w.add("vm9", Stopped, Node{Preemptible: true, Resume: ResumeAlways})
	out, err := s.Recover(ctx, w)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if mustRead(t, s, "web", "gpu-0").Progress != Cleared || mustRead(t, s, "web", "ssd-0").Progress != Held {
		t.Fatal("a record that recovery leaves was changed")
	}
	if len(w.transitions()) != 0 || len(out.Left) != 0 || len(out.Resumed) != 0 {
		t.Fatalf("Recover = %+v; want nothing resumed or left", out)
	}
	if len(out.Lease) != 2 {
		t.Fatalf("Lease = %+v, want both records", out.Lease)
	}
	for _, r := range out.Lease {
		if r.Stranded != "" {
			t.Fatalf("record %s reported stranded %q; want not stranded", r.State.Resource, r.Stranded)
		}
	}
}

// Recovery ends a `held` record whose claimant is not running, and drops it when it lists no
// holders (D-HW-12, D-HW-13).
func TestRecoveryEndsAHeldRecordWhoseClaimantStopped(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Held})
	if _, err := s.Recover(ctx, w); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	wantNoRecord(t, s, "web", "gpu-0")
}

// Doubt about a record's process, including an unreadable process table, is neither dead nor alive
// and keeps the record stranded (D-HW-14).
func TestRecoveryKeepsARecordInDoubtStranded(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Progress: Held})
	out, err := s.Recover(ctx, w)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if mustRead(t, s, "web", "gpu-0").Progress != Held {
		t.Fatal("a record in doubt was changed")
	}
	if len(out.Lease) != 1 || !strings.Contains(string(out.Lease[0].Stranded), "cannot be told dead or alive") {
		t.Fatalf("Lease = %+v; want the record stranded for doubt", out.Lease)
	}
}

// A record whose lease lock a live process holds is left as it is, and not called stranded; once
// the lock is free, recovery ends it (D-HW-13).
func TestRecoveryLeavesARecordWhoseLeaseLockIsHeld(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeAlways})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Cleared, Holder: []spec.Ref{"vm1"}})
	rel, err := s.hold("gpu-0")
	if err != nil {
		t.Fatalf("hold: %v", err)
	}
	out, err := s.Recover(ctx, w)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if mustRead(t, s, "web", "gpu-0").Progress != Cleared || len(w.transitions()) != 0 {
		t.Fatalf("record changed (%+v) while its lease lock was held", mustRead(t, s, "web", "gpu-0"))
	}
	if len(out.Lease) != 1 || out.Lease[0].Stranded != "" {
		t.Fatalf("Lease = %+v; want the record left, not stranded", out.Lease)
	}
	if err := rel(); err != nil {
		t.Fatalf("release: %v", err)
	}
	out, err = s.Recover(ctx, w)
	if err != nil {
		t.Fatalf("Recover after release: %v", err)
	}
	wantNoRecord(t, s, "web", "gpu-0")
	if len(out.Resumed) != 1 || out.Resumed[0] != "vm1" {
		t.Fatalf("Resumed = %v, want vm1", out.Resumed)
	}
}

// Recovery holds a stopped holder back while another claim's lease holds a conflicting resource it
// needs, keeps the record `ending` and stranded, and a later recovery resumes it once the other
// lease is gone (D-HW-14).
func TestRecoveryHoldsBackThenResumesLater(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{})
	w.add("other", Running, Node{})
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeAlways}, Need{Resource: "ssd-0", Mode: Exclusive})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Cleared, Holder: []spec.Ref{"vm1"}})
	put(t, s, spec.LeaseState{Claimant: "other", Resource: "ssd-0", Mode: Exclusive, Process: alive(t), Progress: Held})
	out, err := s.Recover(ctx, w)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(w.transitions()) != 0 || len(out.Resumed) != 0 {
		t.Fatalf("transitions %v, Resumed %v; want vm1 held back", w.transitions(), out.Resumed)
	}
	if len(out.Left) != 1 || !strings.Contains(string(out.Left[0].Reason), "held back") {
		t.Fatalf("Left = %+v; want vm1 held back", out.Left)
	}
	kept := mustRead(t, s, "web", "gpu-0")
	if kept.Progress != Ending || kept.Outcome != "" {
		t.Fatalf("kept record = %+v; want ending with no outcome", kept)
	}
	var report spec.LeaseReport
	for _, r := range out.Lease {
		if r.State.Resource == "gpu-0" {
			report = r
		}
	}
	if !strings.Contains(string(report.Stranded), "held back") || !strings.Contains(string(report.Stranded), "other") {
		t.Fatalf("kept report = %+v; want the held-back reason naming other", report)
	}
	// The other lease ends; the record's process (the recovery that kept it) is gone in a later run.
	if err := s.drop("other", "ssd-0"); err != nil {
		t.Fatalf("drop: %v", err)
	}
	kept.Process = deadOf(t)
	put(t, s, kept)
	out, err = s.Recover(ctx, w)
	if err != nil {
		t.Fatalf("Recover again: %v", err)
	}
	if got := w.transitions(); len(got) != 1 || got[0] != "vm1 -> running" {
		t.Fatalf("transitions = %v, want [vm1 -> running]", got)
	}
	if len(out.Resumed) != 1 || out.Resumed[0] != "vm1" {
		t.Fatalf("Resumed = %v, want vm1", out.Resumed)
	}
	wantNoRecord(t, s, "web", "gpu-0")
}

// The records of the claim being ended never hold a holder back: a claim's own other record on a
// resource its stopped holder needs does not stop the resume (D-HW-14).
func TestTheRecordsOfTheClaimBeingEndedNeverHoldAHolderBack(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{})
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeAlways}, Need{Resource: "gpu-0", Mode: Exclusive})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Held})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "ssd-0", Mode: Exclusive, Process: deadOf(t), Progress: Held, Holder: []spec.Ref{"vm1"}})
	out, err := s.Recover(ctx, w)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(out.Resumed) != 1 || out.Resumed[0] != "vm1" {
		t.Fatalf("Resumed = %v; want vm1 resumed", out.Resumed)
	}
	wantNoRecord(t, s, "web", "gpu-0")
	wantNoRecord(t, s, "web", "ssd-0")
}

// A record whose process is alive is left to that process: neither recovery nor a named end ends it
// (D-HW-14).
func TestANamedEndLeavesARecordWhoseProcessIsAlive(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeAlways})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: alive(t), Progress: Cleared, Holder: []spec.Ref{"vm1"}})
	out, err := s.Resume(ctx, w, "web")
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if len(w.transitions()) != 0 || len(out.Resumed) != 0 || len(out.Left) != 0 {
		t.Fatalf("Resume = %+v, transitions %v; want the record left to its live process", out, w.transitions())
	}
	if mustRead(t, s, "web", "gpu-0").Progress != Cleared {
		t.Fatal("a record of a live process was ended by name")
	}
}

// The operator's naming replaces the test that the record's process is dead: a record kept stranded
// for doubt about its process is ended by name (D-HW-14).
func TestANamedEndEndsARecordStrandedForDoubt(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeAlways})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Progress: Cleared, Holder: []spec.Ref{"vm1"}})
	out, err := s.Recover(ctx, w)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(out.Lease) != 1 || out.Lease[0].Stranded == "" {
		t.Fatalf("Recover = %+v; want the record stranded for doubt", out)
	}
	out, err = s.Resume(ctx, w, "web")
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := w.transitions(); len(got) != 1 || got[0] != "vm1 -> running" {
		t.Fatalf("transitions = %v, want [vm1 -> running]", got)
	}
	if len(out.Resumed) != 1 || out.Resumed[0] != "vm1" {
		t.Fatalf("Resumed = %v, want vm1", out.Resumed)
	}
	wantNoRecord(t, s, "web", "gpu-0")
}

// Of a `planned` record a named end resumes nothing, reports each listed holder that is not running
// and drops the record (D-HW-14).
func TestANamedEndOfAPlannedRecordReportsAndDropsIt(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeAlways})
	w.add("vm2", Running, Node{Preemptible: true, Resume: ResumeAlways})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Planned, Holder: []spec.Ref{"vm1", "vm2"}})
	out, err := s.Resume(ctx, w, "web")
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if len(w.transitions()) != 0 || len(out.Resumed) != 0 {
		t.Fatalf("transitions %v, Resumed %v; want nothing resumed", w.transitions(), out.Resumed)
	}
	if len(out.Left) != 1 || out.Left[0].Holder != "vm1" {
		t.Fatalf("Left = %+v; want only vm1, the holder not running, reported", out.Left)
	}
	wantNoRecord(t, s, "web", "gpu-0")
}

// A `held` record whose claimant is running is not stranded and a named end leaves it as it is; a
// claimant with no record is answered with the records as they are and nothing resumed or left
// (D-HW-14).
func TestANamedEndLeavesAHeldRecordOfARunningClaimant(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Running, Node{})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Held, Holder: []spec.Ref{"vm1"}})
	out, err := s.Resume(ctx, w, "web")
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if mustRead(t, s, "web", "gpu-0").Progress != Held {
		t.Fatal("a held record of a running claimant was ended by name")
	}
	if len(out.Resumed) != 0 || len(out.Left) != 0 || len(out.Lease) != 1 || out.Lease[0].Stranded != "" {
		t.Fatalf("Resume = %+v; want the record as it is", out)
	}
	out, err = s.Resume(ctx, w, "nobody")
	if err != nil {
		t.Fatalf("Resume of a claimant with no record: %v", err)
	}
	if len(out.Resumed) != 0 || len(out.Left) != 0 || len(out.Lease) != 1 {
		t.Fatalf("Resume of nobody = %+v; want the records as they are", out)
	}
}

// A named end holds a stopped holder back while another claim's lease conflicts, and keeps the
// record stranded (D-HW-14).
func TestANamedEndKeepsAHeldBackHolderStranded(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{})
	w.add("other", Running, Node{})
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeAlways}, Need{Resource: "ssd-0", Mode: Exclusive})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Ending, Holder: []spec.Ref{"vm1"}})
	put(t, s, spec.LeaseState{Claimant: "other", Resource: "ssd-0", Mode: Exclusive, Process: alive(t), Progress: Held})
	out, err := s.Resume(ctx, w, "web")
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if len(w.transitions()) != 0 || len(out.Resumed) != 0 || len(out.Left) != 1 || !strings.Contains(string(out.Left[0].Reason), "held back") {
		t.Fatalf("Resume = %+v, transitions %v; want vm1 held back", out, w.transitions())
	}
	if mustRead(t, s, "web", "gpu-0").Progress != Ending {
		t.Fatal("the held-back record was dropped")
	}
}

// A named end of a `held` record whose claimant is stopped ends it: it writes `ending` keeping the
// record's outcome and resumes a stopped holder whose resume says so (D-HW-14).
func TestANamedEndEndsAHeldRecordWhoseClaimantStopped(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{})
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeOnSuccess})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Held, Outcome: Success, Holder: []spec.Ref{"vm1"}})
	out, err := s.Resume(ctx, w, "web")
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if len(out.Resumed) != 1 || out.Resumed[0] != "vm1" {
		t.Fatalf("Resumed = %v; want vm1 resumed on the kept success outcome", out.Resumed)
	}
	wantNoRecord(t, s, "web", "gpu-0")
}

// A named end that finds a lease lock held by a live process leaves the records as they are.
func TestANamedEndLeavesRecordsWhoseLeaseLockIsHeld(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeAlways})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Cleared, Holder: []spec.Ref{"vm1"}})
	rel, err := s.hold("gpu-0")
	if err != nil {
		t.Fatalf("hold: %v", err)
	}
	defer func() { _ = rel() }()
	out, err := s.Resume(ctx, w, "web")
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if len(w.transitions()) != 0 || len(out.Resumed) != 0 || len(out.Left) != 0 {
		t.Fatalf("Resume = %+v, transitions %v; want the record left as it is", out, w.transitions())
	}
	if mustRead(t, s, "web", "gpu-0").Progress != Cleared {
		t.Fatal("a record whose lease lock was held was changed by name")
	}
}

// A `planned` record that ends without recovery — the claimant stops, or the claim is refused —
// resumes no holder: it is dropped when every holder it lists still runs, and kept with the holder
// that is not running reported otherwise (D-HW-13, D-HW-14).
func TestEndingAPlannedRecordNeverResumesAHolder(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		state    State
		dropped  bool
		reported bool
	}{
		{"holders run", Running, true, false},
		{"holder stopped", Stopped, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			w := newFakeWorld()
			w.add("web", Stopped, Node{})
			w.add("vm1", tc.state, Node{Preemptible: true, Resume: ResumeAlways})
			put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Planned, Holder: []spec.Ref{"vm1"}})
			out, err := s.End(ctx, w, "web", Failure)
			if err != nil {
				t.Fatalf("End: %v", err)
			}
			if len(w.transitions()) != 0 || len(out.Resumed) != 0 {
				t.Fatalf("transitions %v, Resumed %v; want nothing resumed from a planned record", w.transitions(), out.Resumed)
			}
			if tc.dropped {
				wantNoRecord(t, s, "web", "gpu-0")
				if len(out.Left) != 0 || len(out.Lease) != 0 {
					t.Fatalf("End = %+v; want nothing reported or left", out)
				}
				return
			}
			if len(out.Left) != 1 || out.Left[0].Holder != "vm1" || !strings.Contains(string(out.Left[0].Reason), "planned") {
				t.Fatalf("Left = %+v; want vm1 reported for the planned record", out.Left)
			}
			rec := mustRead(t, s, "web", "gpu-0")
			if rec.Progress != Planned {
				t.Fatalf("record = %+v; want it kept at planned", rec)
			}
			if len(out.Lease) != 1 || !strings.Contains(string(out.Lease[0].Stranded), "vm1") {
				t.Fatalf("Lease = %+v; want the record stranded naming vm1", out.Lease)
			}
		})
	}
}

// A held lease whose claimant is running is left as it is even when its process cannot be told
// dead or alive: the running claimant is the leave condition, and the record is not stranded
// (D-HW-13, D-HW-14).
func TestRecoveryLeavesAHeldRecordOfARunningClaimantEvenInDoubt(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Running, Node{})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Progress: Held})
	out, err := s.Recover(ctx, w)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if mustRead(t, s, "web", "gpu-0").Progress != Held {
		t.Fatal("a held record of a running claimant was changed")
	}
	if len(out.Lease) != 1 || out.Lease[0].Stranded != "" {
		t.Fatalf("Lease = %+v; want the record left and not stranded", out.Lease)
	}
}

// Doubt about a held record's claimant stays stranded under a named end: the naming replaces only
// the test of the process (D-HW-14).
func TestANamedEndLeavesAClaimantInDoubtStranded(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{})
	w.get("web").stateErr = fmt.Errorf("the driver is unreachable")
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeAlways})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Held, Holder: []spec.Ref{"vm1"}})
	out, err := s.Resume(ctx, w, "web")
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if len(w.transitions()) != 0 || len(out.Resumed) != 0 || len(out.Left) != 0 {
		t.Fatalf("Resume = %+v, transitions %v; want the record left stranded", out, w.transitions())
	}
	if mustRead(t, s, "web", "gpu-0").Progress != Held {
		t.Fatal("a record in claimant doubt was ended by name")
	}
	if len(out.Lease) != 1 || !strings.Contains(string(out.Lease[0].Stranded), "claimant's state cannot be read") {
		t.Fatalf("Lease = %+v; want the record stranded for claimant doubt", out.Lease)
	}
}
