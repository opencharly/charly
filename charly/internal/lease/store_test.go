package lease

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// One record and one lease lock per resource in the store, written atomically and listed in
// resource-name order (D-HW-12).
func TestTheStoreWritesListsAndDropsRecords(t *testing.T) {
	s := newStore(t)
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "ssd-0", Mode: Exclusive, Progress: Held})
	put(t, s, spec.LeaseState{Claimant: "db", Resource: "gpu-0", Mode: Shared, Progress: Held})
	if err := os.WriteFile(s.recordPath("web", "gpu-1")+".tmp", []byte("{"), 0o644); err != nil {
		t.Fatalf("write a stray temporary file: %v", err)
	}
	recs, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(recs) != 2 || recs[0].Resource != "gpu-0" || recs[1].Resource != "ssd-0" {
		t.Fatalf("List = %+v, want gpu-0 then ssd-0", recs)
	}
	if err := s.drop("db", "gpu-0"); err != nil {
		t.Fatalf("drop: %v", err)
	}
	wantNoRecord(t, s, "db", "gpu-0")
	if err := s.drop("db", "gpu-0"); err != nil {
		t.Fatalf("drop of a missing record: %v", err)
	}
}

// A lease lock already taken fails at once naming the process that holds it (D-HW-12).
func TestATakenLeaseLockFailsNamingTheHolder(t *testing.T) {
	s := newStore(t)
	release, err := s.hold("gpu-0")
	if err != nil {
		t.Fatalf("hold: %v", err)
	}
	_, err = s.hold("gpu-0")
	if err == nil {
		t.Fatal("second hold of gpu-0 = nil, want a conflict")
	}
	for _, want := range []string{"gpu-0", "held", fmt.Sprintf("pid %d", os.Getpid())} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("second hold error = %q; want it to contain %q", err, want)
		}
	}
	if err := release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	again, err := s.hold("gpu-0")
	if err != nil {
		t.Fatalf("hold after release: %v", err)
	}
	_ = again()
}

// tryHold does not wait: it reports a taken lock without an error.
func TestTryHoldReportsATakenLockWithoutWaiting(t *testing.T) {
	s := newStore(t)
	release, err := s.hold("gpu-0")
	if err != nil {
		t.Fatalf("hold: %v", err)
	}
	defer func() { _ = release() }()
	_, got, err := s.tryHold("gpu-0")
	if err != nil || got {
		t.Fatalf("tryHold = got %v, err %v; want false, nil", got, err)
	}
	rel, got, err := s.tryHold("gpu-1")
	if err != nil || !got {
		t.Fatalf("tryHold of a free lock = got %v, err %v; want true, nil", got, err)
	}
	_ = rel()
}

// A claim that stops no holder writes its record at `held` before realization and keeps its lease
// locks until Granted (D-HW-12).
func TestAClaimThatStopsNoHolderWritesHeldAtOnce(t *testing.T) {
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{Preemptible: false, Resume: ResumeAlways})
	l, err := s.Claim(context.Background(), w, Claim{Claimant: "web", Asks: []Ask{{Resource: "gpu-0", Mode: Exclusive}}})
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	rec := mustRead(t, s, "web", "gpu-0")
	if rec.Claimant != "web" || rec.Mode != Exclusive || rec.Progress != Held {
		t.Fatalf("record = %+v, want web exclusive held", rec)
	}
	if rec.Process.Id != int64(os.Getpid()) {
		t.Fatalf("record process = %+v, want this process", rec.Process)
	}
	if rec.Holder == nil || len(rec.Holder) != 0 {
		t.Fatalf("record holder = %#v, want an empty list", rec.Holder)
	}
	if raw, err := os.ReadFile(s.recordPath("web", "gpu-0")); err != nil || !strings.Contains(string(raw), `"holder":[]`) {
		t.Fatalf("record bytes = %s, err %v; want an empty holder array", raw, err)
	}
	if _, got, err := s.tryHold("gpu-0"); err != nil || got {
		t.Fatalf("the claim's lease lock = got %v, err %v; want held until Granted", got, err)
	}
	if err := l.Granted(context.Background()); err != nil {
		t.Fatalf("Granted: %v", err)
	}
	if mustRead(t, s, "web", "gpu-0").Progress != Held {
		t.Fatal("record left held after Granted")
	}
	rel, got, err := s.tryHold("gpu-0")
	if err != nil || !got {
		t.Fatalf("lease lock after Granted = got %v, err %v; want released", got, err)
	}
	_ = rel()
}

// A conflicting request fails before realization naming the holder, unless the holder is
// preemptible and the claim is not (D-HW-8, D-HW-4).
func TestAConflictFailsNamingTheHolder(t *testing.T) {
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{Preemptible: false})
	w.add("db", Running, Node{Preemptible: false})
	put(t, s, spec.LeaseState{Claimant: "db", Resource: "gpu-0", Mode: Exclusive, Process: alive(t), Progress: Held})
	_, err := s.Claim(context.Background(), w, Claim{Claimant: "web", Asks: []Ask{{Resource: "gpu-0", Mode: Exclusive}}})
	if err == nil {
		t.Fatal("Claim = nil, want a conflict")
	}
	for _, want := range []string{"conflict", "gpu-0", "held by db"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("conflict error = %q; want it to contain %q", err, want)
		}
	}
	wantNoRecord(t, s, "web", "gpu-0")
	if rec, ok, _ := s.read("db", "gpu-0"); !ok || rec.Claimant != "db" {
		t.Fatalf("record of gpu-0 = %+v, ok %v; want db's untouched", rec, ok)
	}
	rel, got, err := s.tryHold("gpu-0")
	if err != nil || !got {
		t.Fatalf("lease lock after a refused claim = got %v, err %v; want released", got, err)
	}
	_ = rel()
}

// Shared leases coexist and an exclusive lease coexists with none (D-HW-8).
func TestSharedLeasesCoexistAndExclusiveCoexistsWithNone(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("a", Running, Node{})
	w.add("b", Running, Node{})
	w.add("c", Running, Node{})
	put(t, s, spec.LeaseState{Claimant: "a", Resource: "gpu-0", Mode: Shared, Process: alive(t), Progress: Held})
	lb, err := s.Claim(ctx, w, Claim{Claimant: "b", Asks: []Ask{{Resource: "gpu-0", Mode: Shared}}})
	if err != nil {
		t.Fatalf("shared claim beside a shared lease: %v", err)
	}
	if err := lb.Granted(ctx); err != nil {
		t.Fatalf("Granted: %v", err)
	}
	_, err = s.Claim(ctx, w, Claim{Claimant: "c", Asks: []Ask{{Resource: "gpu-0", Mode: Exclusive}}})
	if err == nil || !strings.Contains(err.Error(), "held by a") {
		t.Fatalf("exclusive claim beside shared leases = %v, want a conflict naming a holder", err)
	}
}

// A preemptible claim does not stop another preemptible holder: only a non-preemptible request
// makes a preemptible holder yield (D-HW-4).
func TestAPreemptibleClaimDoesNotStopAPreemptibleHolder(t *testing.T) {
	s := newStore(t)
	w := newFakeWorld()
	w.add("small", Running, Node{Preemptible: true})
	w.add("vm1", Running, Node{Preemptible: true})
	put(t, s, spec.LeaseState{Claimant: "vm1", Resource: "gpu-0", Mode: Exclusive, Process: alive(t), Progress: Held})
	_, err := s.Claim(context.Background(), w, Claim{Claimant: "small", Asks: []Ask{{Resource: "gpu-0", Mode: Exclusive}}})
	if err == nil || !strings.Contains(err.Error(), "held by vm1") {
		t.Fatalf("Claim of a preemptible claimant = %v, want a conflict naming vm1", err)
	}
	if len(w.transitions()) != 0 {
		t.Fatalf("transitions = %v, want none", w.transitions())
	}
}

// A conflicting preemptible holder that is not running yields to no claim: there is nothing to stop.
func TestAHolderThatIsNotRunningIsAConflict(t *testing.T) {
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{})
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeAlways})
	put(t, s, spec.LeaseState{Claimant: "vm1", Resource: "gpu-0", Mode: Exclusive, Process: alive(t), Progress: Held})
	_, err := s.Claim(context.Background(), w, Claim{Claimant: "web", Asks: []Ask{{Resource: "gpu-0", Mode: Exclusive}}})
	if err == nil || !strings.Contains(err.Error(), "held by vm1") {
		t.Fatalf("Claim = %v, want a conflict naming vm1", err)
	}
	if len(w.transitions()) != 0 {
		t.Fatalf("transitions = %v, want none", w.transitions())
	}
}

// A non-preemptible claim over a resource a preemptible holder holds with its own lease: the claim
// lists the holder at `planned` before it is stopped, stops it through its kind, ends the holder's
// own lease with outcome Failure, advances to `cleared`, and Granted writes `held` (D-HW-4,
// D-HW-12, D-HW-13).
func TestAClaimStopsAPreemptibleHolderAndAdvancesByProgress(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{Preemptible: false})
	vm1 := w.add("vm1", Running, Node{Preemptible: true, Resume: ResumeAlways})
	put(t, s, spec.LeaseState{Claimant: "vm1", Resource: "gpu-0", Mode: Exclusive, Process: alive(t), Progress: Held})
	// Stopping vm1 must find the claim's record listed at `planned`, naming vm1, before the stop.
	var duringStop spec.LeaseState
	vm1.onTrans = func(_ spec.Ref, to State) {
		if to == Stopped {
			duringStop = mustRead(t, s, "web", "gpu-0")
		}
	}
	l, err := s.Claim(ctx, w, Claim{Claimant: "web", Asks: []Ask{{Resource: "gpu-0", Mode: Exclusive}}})
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if duringStop.Claimant != "web" || duringStop.Progress != Planned || len(duringStop.Holder) != 1 || duringStop.Holder[0] != "vm1" {
		t.Fatalf("record while vm1 was stopped = %+v; want web planned listing vm1", duringStop)
	}
	if got := w.transitions(); len(got) != 1 || got[0] != "vm1 -> stopped" {
		t.Fatalf("transitions = %v, want [vm1 -> stopped]", got)
	}
	rec := mustRead(t, s, "web", "gpu-0")
	if rec.Claimant != "web" || rec.Progress != Cleared || len(rec.Holder) != 1 || rec.Holder[0] != "vm1" {
		t.Fatalf("record after Claim = %+v; want web cleared listing vm1", rec)
	}
	if err := l.Granted(ctx); err != nil {
		t.Fatalf("Granted: %v", err)
	}
	if got := mustRead(t, s, "web", "gpu-0"); got.Progress != Held {
		t.Fatalf("record after Granted = %+v; want held", got)
	}
	// The holder's lease ended with outcome Failure and dropped; vm1, stopped and on resume always,
	// was not resumed by the end with outcome Failure... its record had no holders, so nothing was
	// resumed and nothing left.
	if len(l.Resumed) != 0 || len(l.Left) != 0 {
		t.Fatalf("claim Resumed %v Left %v; want none", l.Resumed, l.Left)
	}
}

// Stopping a holder takes the lease locks of its other records, ends them together with outcome
// Failure, and releases those locks with the claim's (D-HW-12).
func TestStoppingAHolderTakesAndReleasesItsOtherLeaseLocks(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{})
	w.add("vm1", Running, Node{Preemptible: true, Resume: ResumeAlways})
	put(t, s, spec.LeaseState{Claimant: "vm1", Resource: "gpu-0", Mode: Exclusive, Process: alive(t), Progress: Held})
	put(t, s, spec.LeaseState{Claimant: "vm1", Resource: "ssd-0", Mode: Exclusive, Process: alive(t), Progress: Held})
	l, err := s.Claim(ctx, w, Claim{Claimant: "web", Asks: []Ask{{Resource: "gpu-0", Mode: Exclusive}}})
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	wantNoRecord(t, s, "vm1", "ssd-0")
	if _, got, err := s.tryHold("ssd-0"); err != nil || got {
		t.Fatalf("ssd-0's lease lock during the claim = got %v, err %v; want held", got, err)
	}
	if err := l.Granted(ctx); err != nil {
		t.Fatalf("Granted: %v", err)
	}
	rel, got, err := s.tryHold("ssd-0")
	if err != nil || !got {
		t.Fatalf("ssd-0's lease lock after Granted = got %v, err %v; want released", got, err)
	}
	_ = rel()
}

// A holder whose stop fails refuses the claim: the claim's record ends with outcome Failure and is
// dropped, the holder's lease stays, and the locks are released (D-HW-12).
func TestAHolderWhoseStopFailsRefusesTheClaim(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{})
	vm1 := w.add("vm1", Running, Node{Preemptible: true, Resume: ResumeAlways})
	vm1.transErr = fmt.Errorf("the domain refuses to stop")
	put(t, s, spec.LeaseState{Claimant: "vm1", Resource: "gpu-0", Mode: Exclusive, Process: alive(t), Progress: Held})
	_, err := s.Claim(ctx, w, Claim{Claimant: "web", Asks: []Ask{{Resource: "gpu-0", Mode: Exclusive}}})
	if err == nil || !strings.Contains(err.Error(), "refuses to stop") {
		t.Fatalf("Claim = %v, want the stop error", err)
	}
	rec := mustRead(t, s, "vm1", "gpu-0")
	if rec.Claimant != "vm1" || rec.Progress != Held {
		t.Fatalf("record of gpu-0 = %+v; want vm1's own lease kept", rec)
	}
	rel, got, err := s.tryHold("gpu-0")
	if err != nil || !got {
		t.Fatalf("lease lock after the refused claim = got %v, err %v; want released", got, err)
	}
	_ = rel()
}

// Refused ends a claim after its record was written: `ending` with outcome Failure, the holder the
// claim stopped is resumed or left as its resume says, the record is dropped, locks are released
// (D-HW-12, D-HW-13).
func TestRefusedEndsTheClaimWithFailure(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		resume Resume
		want   []string // transitions after the stop
	}{
		{"always", ResumeAlways, []string{"vm1 -> stopped", "vm1 -> running"}},
		{"on_success", ResumeOnSuccess, []string{"vm1 -> stopped"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			w := newFakeWorld()
			w.add("web", Stopped, Node{})
			w.add("vm1", Running, Node{Preemptible: true, Resume: tc.resume})
			put(t, s, spec.LeaseState{Claimant: "vm1", Resource: "gpu-0", Mode: Exclusive, Process: alive(t), Progress: Held})
			l, err := s.Claim(ctx, w, Claim{Claimant: "web", Asks: []Ask{{Resource: "gpu-0", Mode: Exclusive}}})
			if err != nil {
				t.Fatalf("Claim: %v", err)
			}
			out, err := l.Refused(ctx)
			if err != nil {
				t.Fatalf("Refused: %v", err)
			}
			if got := w.transitions(); strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("transitions = %v, want %v", got, tc.want)
			}
			wantNoRecord(t, s, "web", "gpu-0")
			if tc.resume == ResumeAlways {
				if len(out.Resumed) != 1 || out.Resumed[0] != "vm1" || len(out.Left) != 0 {
					t.Fatalf("Resumed %v Left %v; want vm1 resumed only", out.Resumed, out.Left)
				}
			} else {
				if len(out.Resumed) != 0 || len(out.Left) != 1 || out.Left[0].Holder != "vm1" || !strings.Contains(string(out.Left[0].Reason), "on_success") {
					t.Fatalf("Resumed %v Left %+v; want vm1 left on_success", out.Resumed, out.Left)
				}
			}
			rel, got, err := s.tryHold("gpu-0")
			if err != nil || !got {
				t.Fatalf("lease lock after Refused = got %v, err %v; want released", got, err)
			}
			_ = rel()
		})
	}
}

// End writes `ending` with the outcome on every record of the claim together, before it resumes
// the first holder, then drops the records whose holders are all resumed or left (D-HW-12, D-HW-13).
func TestEndWritesEndingOnEveryRecordBeforeResuming(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Running, Node{})
	w.add("vm1", Running, Node{Preemptible: true, Resume: ResumeAlways})
	w.add("vm2", Running, Node{Preemptible: true, Resume: ResumeAlways})
	// web holds two resources; its record of ssd-0 lists vm1 and its record of gpu-0 lists vm2.
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Held, Holder: []spec.Ref{"vm2"}})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "ssd-0", Mode: Exclusive, Process: deadOf(t), Progress: Held, Holder: []spec.Ref{"vm1"}})
	w.get("vm1").state = Stopped
	w.get("vm2").state = Stopped
	var seen []string
	// The first holder resumed is vm2 (gpu-0, the first record in name order): both records of
	// the claim must already be `ending` with the outcome.
	w.get("vm2").onTrans = func(_ spec.Ref, to State) {
		if to == Running {
			seen = append(seen, fmt.Sprintf("gpu-0=%s ssd-0=%s outcome=%s", mustRead(t, s, "web", "gpu-0").Progress, mustRead(t, s, "web", "ssd-0").Progress, mustRead(t, s, "web", "gpu-0").Outcome))
		}
	}
	out, err := s.End(ctx, w, "web", Success)
	if err != nil {
		t.Fatalf("End: %v", err)
	}
	if len(seen) != 1 || seen[0] != "gpu-0=ending ssd-0=ending outcome=success" {
		t.Fatalf("records while resuming the first holder = %v; want both ending with outcome success", seen)
	}
	if len(out.Resumed) != 2 {
		t.Fatalf("Resumed = %v, want vm2 and vm1", out.Resumed)
	}
	wantNoRecord(t, s, "web", "gpu-0")
	wantNoRecord(t, s, "web", "ssd-0")
	if len(out.Lease) != 0 {
		t.Fatalf("Lease = %+v, want none left", out.Lease)
	}
}

// Ending on_success with an outcome that is not success leaves the stopped holder stopped and
// reported, and the record still drops (D-HW-13).
func TestEndOnSuccessWithoutSuccessLeavesTheHolder(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{})
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeOnSuccess})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Held, Holder: []spec.Ref{"vm1"}})
	out, err := s.End(ctx, w, "web", Failure)
	if err != nil {
		t.Fatalf("End: %v", err)
	}
	if len(w.transitions()) != 0 {
		t.Fatalf("transitions = %v, want none", w.transitions())
	}
	if len(out.Resumed) != 0 || len(out.Left) != 1 || out.Left[0].Holder != "vm1" || !strings.Contains(string(out.Left[0].Reason), "on_success") {
		t.Fatalf("Resumed %v Left %+v; want vm1 left", out.Resumed, out.Left)
	}
	wantNoRecord(t, s, "web", "gpu-0")
}

// A stopped holder is held back, not left, while a lease of another claim holds a resource its own
// needs name in a conflicting mode: it stays stopped, the record is kept `ending` and stranded, and
// the reason names the lease that holds it back (D-HW-8, D-HW-14).
func TestAStoppedHolderIsHeldBackByAnotherLease(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{})
	w.add("other", Running, Node{})
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeAlways}, Need{Resource: "ssd-0", Mode: Exclusive})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Held, Holder: []spec.Ref{"vm1"}})
	put(t, s, spec.LeaseState{Claimant: "other", Resource: "ssd-0", Mode: Exclusive, Process: alive(t), Progress: Held})
	out, err := s.End(ctx, w, "web", Success)
	if err != nil {
		t.Fatalf("End: %v", err)
	}
	if len(w.transitions()) != 0 || len(out.Resumed) != 0 {
		t.Fatalf("transitions %v, Resumed %v; want vm1 held back", w.transitions(), out.Resumed)
	}
	if len(out.Left) != 1 || out.Left[0].Holder != "vm1" || !strings.Contains(string(out.Left[0].Reason), "held back") || !strings.Contains(string(out.Left[0].Reason), "other") || !strings.Contains(string(out.Left[0].Reason), "ssd-0") {
		t.Fatalf("Left = %+v; want vm1 held back naming other on ssd-0", out.Left)
	}
	rec := mustRead(t, s, "web", "gpu-0")
	if rec.Progress != Ending || rec.Outcome != Success {
		t.Fatalf("record = %+v; want kept ending with outcome success", rec)
	}
	if len(out.Lease) != 2 {
		t.Fatalf("Lease = %+v, want the kept record and other's", out.Lease)
	}
	var kept spec.LeaseReport
	for _, r := range out.Lease {
		if r.State.Resource == "gpu-0" {
			kept = r
		}
	}
	if !strings.Contains(string(kept.Stranded), "held back") || !strings.Contains(string(kept.Stranded), "vm1") {
		t.Fatalf("kept report stranded = %q; want the held-back reason naming vm1", kept.Stranded)
	}
}

// A shared lease of another claim does not hold a stopped holder back when its need is shared.
func TestASharedConflictDoesNotHoldBack(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{})
	w.add("other", Running, Node{})
	w.add("vm1", Stopped, Node{Preemptible: true, Resume: ResumeAlways}, Need{Resource: "ssd-0", Mode: Shared})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Held, Holder: []spec.Ref{"vm1"}})
	put(t, s, spec.LeaseState{Claimant: "other", Resource: "ssd-0", Mode: Shared, Process: alive(t), Progress: Held})
	out, err := s.End(ctx, w, "web", Success)
	if err != nil {
		t.Fatalf("End: %v", err)
	}
	if len(out.Resumed) != 1 || out.Resumed[0] != "vm1" {
		t.Fatalf("Resumed = %v; want vm1 resumed beside a shared lease", out.Resumed)
	}
	wantNoRecord(t, s, "web", "gpu-0")
}

// End fails naming the holder of a lease lock another live process holds, and changes nothing.
func TestEndNamesTheHolderOfATakenLeaseLock(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	w.add("web", Stopped, Node{})
	put(t, s, spec.LeaseState{Claimant: "web", Resource: "gpu-0", Mode: Exclusive, Process: deadOf(t), Progress: Held})
	rel, err := s.hold("gpu-0")
	if err != nil {
		t.Fatalf("hold: %v", err)
	}
	defer func() { _ = rel() }()
	_, err = s.End(ctx, w, "web", Success)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("pid %d", os.Getpid())) {
		t.Fatalf("End = %v, want a conflict naming the lock holder", err)
	}
	if mustRead(t, s, "web", "gpu-0").Progress != Held {
		t.Fatal("record changed while its lease lock was held elsewhere")
	}
}

// A bad outcome, an empty claim and a duplicate ask are refused as invalid.
func TestClaimInputIsChecked(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	w := newFakeWorld()
	if _, err := s.Claim(ctx, w, Claim{Asks: []Ask{{Resource: "gpu-0", Mode: Exclusive}}}); err == nil {
		t.Fatal("Claim without a claimant = nil error, want invalid")
	}
	if _, err := s.Claim(ctx, w, Claim{Claimant: "web"}); err == nil {
		t.Fatal("Claim without asks = nil error, want invalid")
	}
	if _, err := s.Claim(ctx, w, Claim{Claimant: "web", Asks: []Ask{{Resource: "gpu-0", Mode: "sole"}}}); err == nil {
		t.Fatal("Claim with mode sole = nil error, want invalid")
	}
	if _, err := s.Claim(ctx, w, Claim{Claimant: "web", Asks: []Ask{{Resource: "gpu-0", Mode: Shared}, {Resource: "gpu-0", Mode: Exclusive}}}); err == nil {
		t.Fatal("Claim asking one resource twice = nil error, want invalid")
	}
	if _, err := s.End(ctx, w, "web", "maybe"); err == nil {
		t.Fatal("End with outcome maybe = nil error, want invalid")
	}
}
