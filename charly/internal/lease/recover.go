package lease

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/opencharly/spec/spec"
)

// Recover runs recovery (D-HW-13). It examines every record under its lease lock and leaves as it
// is a record whose process is alive, a record whose lease lock is held by a live process, and a
// `held` record whose claimant is running. It ends every other record it acts on: it writes
// `ending` (keeping the outcome the record already has or none) on the records of one claim before
// it resumes the first holder, then resumes, leaves or holds back each listed holder as D-HW-13
// and D-HW-14 say, and drops a record once every listed holder is resumed or left. By progress, a
// `planned` record is dropped only when every holder it lists is still running, so none was
// stopped; otherwise it is kept and each listed holder that is not running is reported, never
// resumed. A record kept for doubt about its process, for a `planned` record with a holder that is
// not running, or for a held-back holder is reported `stranded`, with the reason derived here
// (D-HW-13). A stranded record is ended by name with Resume (D-HW-14).
//
// It returns every record that remains, the holders it resumed, and every holder it reported
// without touching, left or held back, with its reason.
func (s *Store) Recover(ctx context.Context, w World) (spec.LeaseOutput, error) {
	recs, err := s.List()
	if err != nil {
		return spec.LeaseOutput{}, err
	}
	byClaimant := map[spec.Name][]spec.LeaseState{}
	claimants := []spec.Name{}
	for _, rec := range recs {
		if _, seen := byClaimant[rec.Claimant]; !seen {
			claimants = append(claimants, rec.Claimant)
		}
		byClaimant[rec.Claimant] = append(byClaimant[rec.Claimant], rec)
	}
	sort.Slice(claimants, func(i, j int) bool { return claimants[i] < claimants[j] })
	resumed := []spec.Ref{}
	left := []spec.LeaseLeft{}
	kept := map[recKey]string{}
	for _, claimant := range claimants {
		group := byClaimant[claimant] // sorted by resource name
		// Recovery takes the lease locks of the records it examines, in the order of the resource
		// names (D-HW-12). A lock a live process holds leaves the claim's records as they are.
		releases, busy, err := s.tryLockAll(group)
		if err != nil {
			return spec.LeaseOutput{}, err
		}
		if busy {
			continue
		}
		// Read the records again under their lease locks.
		fresh := make([]spec.LeaseState, 0, len(group))
		for _, rec := range group {
			cur, ok, rerr := s.read(rec.Claimant, rec.Resource)
			if rerr != nil {
				releaseAll(releases)
				return spec.LeaseOutput{}, rerr
			}
			if ok && cur.Claimant == claimant {
				fresh = append(fresh, cur)
			}
		}
		r, l, k, err := s.recoverGroupLocked(ctx, w, fresh)
		releaseAll(releases)
		if err != nil {
			return spec.LeaseOutput{}, err
		}
		resumed = append(resumed, r...)
		left = append(left, l...)
		for key, why := range k {
			kept[key] = why
		}
	}
	out, err := s.output(ctx, w, kept)
	if err != nil {
		return spec.LeaseOutput{}, err
	}
	out.Resumed = resumed
	out.Left = left
	return out, nil
}

func releaseAll(releases []func() error) {
	for i := len(releases) - 1; i >= 0; i-- {
		_ = releases[i]()
	}
}

// recoveryAction is what recovery makes of a record (D-HW-13, D-HW-14).
type recoveryAction int

const (
	recLeave recoveryAction = iota // left as it is: not stranded
	recEnd                         // dead and act-able: `ending`, then its holders' fates
	recDrop                        // a planned record whose holders all run: dropped
	recKeep                        // kept stranded: reason holds why, report the holders reported
)

// judgement is what recovery makes of one record (D-HW-13, D-HW-14).
type judgement struct {
	action        recoveryAction
	reason        string
	report        []spec.LeaseLeft
	claimantDoubt bool // kept for doubt about its claimant's state
}

// judge decides what recovery makes of rec, and changes nothing. It leaves a record as it is when
// its process is alive, when its progress is held and its claimant is running, and when a lease
// lock of its resource is held by a live process (the caller's to leave). It acts on a record whose
// process is dead: a planned record whose holders all run is dropped, and any other is ended. It
// keeps a record stranded for doubt about its process or its claimant's state, for a planned record
// with a holder that is not running, and for a holder that is held back (D-HW-13, D-HW-14).
func (s *Store) judge(ctx context.Context, w World, rec spec.LeaseState) (judgement, error) {
	if rec.Progress == Held {
		st, err := w.State(ctx, spec.Ref(rec.Claimant))
		if err != nil {
			return judgement{action: recKeep, reason: "its claimant's state cannot be read: " + err.Error(), claimantDoubt: true}, nil
		}
		if st == Running {
			return judgement{action: recLeave}, nil // a held lease whose claimant runs is left as it is
		}
	}
	dead, derr := Dead(rec.Process)
	if derr != nil {
		// any other doubt is neither dead nor alive and keeps the record stranded (D-HW-14)
		return judgement{action: recKeep, reason: "its process cannot be told dead or alive: " + derr.Error()}, nil
	}
	if !dead {
		return judgement{action: recLeave}, nil // left to its process
	}
	switch rec.Progress {
	case Planned:
		left, allRunning := s.plannedHolders(ctx, w, rec)
		if allRunning {
			return judgement{action: recDrop}, nil
		}
		return judgement{action: recKeep, reason: holderReasons(left), report: left}, nil
	case Held, Cleared:
		return judgement{action: recEnd}, nil
	case Ending:
		// A record kept `ending` is stranded while a listed holder is held back or in doubt (D-HW-13).
		reasons := make([]string, 0, len(rec.Holder))
		for i, v := range s.judgeHolders(ctx, w, rec) {
			if v.action == actHeldBack || v.action == actDoubt {
				reasons = append(reasons, fmt.Sprintf("holder %s: %s", rec.Holder[i], v.reason))
			}
		}
		return judgement{action: recEnd, reason: strings.Join(reasons, "; ")}, nil
	default:
		return judgement{}, fmt.Errorf("lease record of %s on %s has progress %q", rec.Claimant, rec.Resource, rec.Progress)
	}
}

// recoverGroupLocked runs recovery over the records of one claim, whose lease locks are held: it
// writes `ending` on every record it ends before it resumes the first holder, so the records of
// one claim end together (D-HW-12).
func (s *Store) recoverGroupLocked(ctx context.Context, w World, group []spec.LeaseState) (resumed []spec.Ref, left []spec.LeaseLeft, kept map[recKey]string, err error) {
	resumed = []spec.Ref{}
	left = []spec.LeaseLeft{}
	kept = map[recKey]string{}
	proc, err := Self()
	if err != nil {
		return nil, nil, nil, err
	}
	ended := make([]spec.LeaseState, 0, len(group))
	for _, rec := range group {
		j, err := s.judge(ctx, w, rec)
		if err != nil {
			return nil, nil, nil, err
		}
		key := recKey{rec.Claimant, rec.Resource}
		switch j.action {
		case recLeave:
		case recDrop:
			if err := s.drop(rec.Claimant, rec.Resource); err != nil {
				return nil, nil, nil, err
			}
		case recKeep:
			kept[key] = j.reason
			left = append(left, j.report...)
		case recEnd:
			rec.Progress = Ending
			rec.Process = proc
			if err := s.write(rec); err != nil {
				return nil, nil, nil, err
			}
			ended = append(ended, rec)
		}
	}
	for _, rec := range ended {
		r, l, stranded, err := s.finishEndedLocked(ctx, w, rec)
		if err != nil {
			return nil, nil, nil, err
		}
		resumed = append(resumed, r...)
		left = append(left, l...)
		if stranded != "" {
			kept[recKey{rec.Claimant, rec.Resource}] = stranded
		}
	}
	return resumed, left, kept, nil
}

// recoverResource recovers the records on one resource under the lease lock a claim holds on it,
// before the claim is granted (D-HW-13). It reports the holders it resumed and left.
func (l *Claiming) recoverResource(ctx context.Context, resource spec.Name) error {
	on, err := l.store.recordsOn(resource)
	if err != nil {
		return err
	}
	for _, rec := range on {
		if err := l.recoverRecord(ctx, rec); err != nil {
			return err
		}
	}
	return nil
}

// recoverRecord recovers one record under the lease lock of its resource, as recovery does
// (D-HW-13).
func (l *Claiming) recoverRecord(ctx context.Context, rec spec.LeaseState) error {
	j, err := l.store.judge(ctx, l.world, rec)
	if err != nil {
		return err
	}
	switch j.action {
	case recLeave:
		return nil
	case recDrop:
		return l.store.drop(rec.Claimant, rec.Resource)
	case recKeep:
		l.Left = append(l.Left, j.report...)
		return nil
	case recEnd:
		proc, err := Self()
		if err != nil {
			return err
		}
		rec.Progress = Ending
		rec.Process = proc
		if err := l.store.write(rec); err != nil {
			return err
		}
		resumed, left, _, err := l.store.finishEndedLocked(ctx, l.world, rec)
		l.Resumed = append(l.Resumed, resumed...)
		l.Left = append(l.Left, left...)
		return err
	}
	return nil
}

// Resume ends, by name, a claimant's records (D-HW-14): `charly preempt resume <claimant>` applies
// to every stranded record of that claimant, and the operator's naming replaces the test that a
// record's process is dead. A record whose process is alive is left to that process, and a record
// whose lease lock a live process holds is left as it is: neither recovery nor a named end ends
// them. Resume acts on every other record of the claimant: of a `planned` record it resumes
// nothing, reports each listed holder that is not running and drops the record; every other record
// it acts on is ended as D-HW-13 says, keeping the outcome the record already has or none,
// resuming a listed holder that is stopped and whose resume is `always`, or `on_success` when the
// record's outcome is `success`, leaving and reporting any other, holding a holder back as D-HW-14
// says, and dropping the record when every listed holder is resumed or left. A held record whose
// claimant is running is not stranded and is left as it is; a claimant with no record to act on is
// answered with its records as they are and nothing resumed or left.
func (s *Store) Resume(ctx context.Context, w World, claimant spec.Name) (spec.LeaseOutput, error) {
	group, err := s.recordsOf(claimant)
	if err != nil {
		return spec.LeaseOutput{}, err
	}
	if len(group) == 0 {
		return s.output(ctx, w, nil)
	}
	releases, busy, err := s.tryLockAll(group)
	if err != nil {
		return spec.LeaseOutput{}, err
	}
	if busy {
		// a lease lock of one of the records is held by a live process: they are left as they are
		return s.output(ctx, w, nil)
	}
	defer releaseAll(releases)
	resumed := []spec.Ref{}
	left := []spec.LeaseLeft{}
	kept := map[recKey]string{}
	proc, err := Self()
	if err != nil {
		return spec.LeaseOutput{}, err
	}
	ended := make([]spec.LeaseState, 0, len(group))
	for _, rec := range group {
		// Read the record again under its lease lock.
		cur, ok, err := s.read(rec.Claimant, rec.Resource)
		if err != nil {
			return spec.LeaseOutput{}, err
		}
		if !ok || cur.Claimant != claimant {
			continue
		}
		rec = cur
		j, err := s.judge(ctx, w, rec)
		if err != nil {
			return spec.LeaseOutput{}, err
		}
		key := recKey{rec.Claimant, rec.Resource}
		if j.action == recLeave {
			continue // left to its process, or for a held lease whose claimant runs
		}
		if j.claimantDoubt {
			// the naming replaces only the test of the process: doubt about the claimant stays stranded
			kept[key] = j.reason
			continue
		}
		if rec.Progress == Planned {
			// of a planned record it resumes nothing, reports each listed holder that is not
			// running and drops the record (D-HW-14)
			l, _ := s.plannedHolders(ctx, w, rec)
			left = append(left, l...)
			if err := s.drop(rec.Claimant, rec.Resource); err != nil {
				return spec.LeaseOutput{}, err
			}
			continue
		}
		rec.Progress = Ending
		rec.Process = proc
		if err := s.write(rec); err != nil {
			return spec.LeaseOutput{}, err
		}
		ended = append(ended, rec)
	}
	for _, rec := range ended {
		r, l, stranded, err := s.finishEndedLocked(ctx, w, rec)
		if err != nil {
			return spec.LeaseOutput{}, err
		}
		resumed = append(resumed, r...)
		left = append(left, l...)
		if stranded != "" {
			kept[recKey{rec.Claimant, rec.Resource}] = stranded
		}
	}
	out, err := s.output(ctx, w, kept)
	if err != nil {
		return spec.LeaseOutput{}, err
	}
	out.Resumed = resumed
	out.Left = left
	return out, nil
}

// action is what ending a record does with one of its listed holders (D-HW-13, D-HW-14).
type action int

const (
	actResume   action = iota // stopped, its resume says yes, and nothing holds it back: resume it
	actLeft                   // reported and not touched; the record may still drop
	actHeldBack               // stays stopped and keeps the record stranded (D-HW-14)
	actDoubt                  // a question cannot be answered: reported and keeps the record stranded
)

// holderVerdict is the fate of one listed holder of a record being ended.
type holderVerdict struct {
	action action
	reason string
}

// judgeHolders decides for each listed holder of a record being ended whether it is resumed,
// left, held back or left in doubt (D-HW-13, D-HW-14). It reads, and changes nothing.
func (s *Store) judgeHolders(ctx context.Context, w World, rec spec.LeaseState) []holderVerdict {
	out := make([]holderVerdict, len(rec.Holder))
	if len(rec.Holder) == 0 {
		return out
	}
	all, err := s.List()
	if err != nil {
		for i := range out {
			out[i] = holderVerdict{actDoubt, "the other lease records cannot be read: " + err.Error()}
		}
		return out
	}
	others := make([]spec.LeaseState, 0, len(all))
	for _, o := range all {
		// the records of the claim being ended never hold a holder back (D-HW-14)
		if o.Claimant == rec.Claimant {
			continue
		}
		others = append(others, o)
	}
	for i, h := range rec.Holder {
		out[i] = judgeHolder(ctx, w, rec, h, others)
	}
	return out
}

// judgeHolder decides the fate of one listed holder h of a record being ended (D-HW-13, D-HW-14):
// only a holder in the state the record's progress expects — stopped — is resumed, and only when
// its resume says so and no lease of another claim holds a resource its own needs name in a
// conflicting mode (D-HW-8). others are the records of other claims.
func judgeHolder(ctx context.Context, w World, rec spec.LeaseState, h spec.Ref, others []spec.LeaseState) holderVerdict {
	st, err := w.State(ctx, h)
	if err != nil {
		return holderVerdict{actDoubt, "its state cannot be read: " + err.Error()}
	}
	if st != Stopped {
		return holderVerdict{actLeft, fmt.Sprintf("it is in state %q, not the stopped state the lease left it in (D-HW-14)", st)}
	}
	node, err := w.Node(ctx, h)
	if err != nil {
		return holderVerdict{actDoubt, "its resume policy cannot be read: " + err.Error()}
	}
	resumes := node.Resume == ResumeAlways || (node.Resume == ResumeOnSuccess && rec.Outcome == Success)
	if !resumes {
		return holderVerdict{actLeft, fmt.Sprintf("its resume is %q and the record's outcome is not %s (D-HW-13)", node.Resume, Success)}
	}
	needs, err := w.Needs(ctx, h)
	if err != nil {
		return holderVerdict{actDoubt, "its needs cannot be read: " + err.Error()}
	}
	for _, n := range needs {
		for _, o := range others {
			if o.Resource == n.Resource && conflict(n.Mode, o.Mode) {
				return holderVerdict{actHeldBack, fmt.Sprintf("held back: the lease of %s on %s conflicts with its need (D-HW-8, D-HW-14)", o.Claimant, o.Resource)}
			}
		}
	}
	return holderVerdict{action: actResume}
}

// finishEndedLocked acts on a record already written `ending`, under its lease lock: it resumes,
// leaves or holds back each listed holder as D-HW-13 and D-HW-14 say, drops the record when every
// listed holder is resumed or left, and returns the holders resumed, the holders left and the
// stranded reason when the record is kept.
func (s *Store) finishEndedLocked(ctx context.Context, w World, rec spec.LeaseState) (resumed []spec.Ref, left []spec.LeaseLeft, stranded string, err error) {
	vs := s.judgeHolders(ctx, w, rec)
	reasons := make([]string, 0, len(rec.Holder))
	kept := false
	for i, h := range rec.Holder {
		v := vs[i]
		switch v.action {
		case actResume:
			if terr := w.Transition(ctx, h, Running); terr != nil {
				left = append(left, spec.LeaseLeft{Claimant: rec.Claimant, Holder: h, Reason: spec.Text("resuming it failed: " + terr.Error())})
				reasons = append(reasons, fmt.Sprintf("holder %s: resuming it failed: %s", h, terr))
				kept = true
				continue
			}
			resumed = append(resumed, h)
		case actLeft:
			left = append(left, spec.LeaseLeft{Claimant: rec.Claimant, Holder: h, Reason: spec.Text(v.reason)})
		case actHeldBack, actDoubt:
			left = append(left, spec.LeaseLeft{Claimant: rec.Claimant, Holder: h, Reason: spec.Text(v.reason)})
			reasons = append(reasons, fmt.Sprintf("holder %s: %s", h, v.reason))
			kept = true
		}
	}
	if kept {
		return resumed, left, strings.Join(reasons, "; "), nil
	}
	if err := s.drop(rec.Claimant, rec.Resource); err != nil {
		return resumed, left, "", err
	}
	return resumed, left, "", nil
}

// plannedHolders reports each listed holder of a `planned` record that is not running, and whether
// every listed holder is still running: a planned record does not say which holders the lease
// stopped, so a holder that is not running is reported and never resumed, and the record is kept
// (D-HW-13).
func (s *Store) plannedHolders(ctx context.Context, w World, rec spec.LeaseState) (left []spec.LeaseLeft, allRunning bool) {
	allRunning = true
	for _, h := range rec.Holder {
		st, err := w.State(ctx, h)
		if err != nil {
			allRunning = false
			left = append(left, spec.LeaseLeft{Claimant: rec.Claimant, Holder: h, Reason: spec.Text("its state cannot be read: " + err.Error())})
			continue
		}
		if st != Running {
			allRunning = false
			left = append(left, spec.LeaseLeft{Claimant: rec.Claimant, Holder: h, Reason: spec.Text(fmt.Sprintf("its record's progress is planned, which does not say which holders the lease stopped, and it is in state %q: it is reported and not resumed (D-HW-13)", st))})
		}
	}
	return left, allRunning
}

// holderReasons names the reported holders of a kept record in its stranded reason.
func holderReasons(left []spec.LeaseLeft) string {
	reasons := make([]string, 0, len(left))
	for _, l := range left {
		reasons = append(reasons, fmt.Sprintf("holder %s: %s", l.Holder, l.Reason))
	}
	return strings.Join(reasons, "; ")
}

// recKey names one record: one claim's lease on one resource.
type recKey struct {
	claimant spec.Name
	resource spec.Name
}

// output builds the answer of a lease call: every record that remains, sorted by resource name,
// each this call kept given the stranded reason the call derived, and the rest judged here
// (D-HW-13).
func (s *Store) output(ctx context.Context, w World, kept map[recKey]string) (spec.LeaseOutput, error) {
	recs, err := s.List()
	if err != nil {
		return spec.LeaseOutput{}, err
	}
	out := spec.LeaseOutput{
		Lease:   make([]spec.LeaseReport, 0, len(recs)),
		Resumed: []spec.Ref{},
		Left:    []spec.LeaseLeft{},
	}
	for _, rec := range recs {
		why, known := kept[recKey{rec.Claimant, rec.Resource}]
		if !known {
			why, err = s.whyStranded(ctx, w, rec)
			if err != nil {
				return spec.LeaseOutput{}, err
			}
		}
		out.Lease = append(out.Lease, spec.LeaseReport{State: rec, Stranded: spec.Text(why)})
	}
	return out, nil
}

// whyStranded derives, without changing anything, the reason a record that remains is kept
// stranded, and "" for a record that is not (D-HW-13): a record left for a live process, a held
// lease lock or a running `held` claimant is not stranded, nor one recovery would act on.
func (s *Store) whyStranded(ctx context.Context, w World, rec spec.LeaseState) (string, error) {
	j, err := s.judge(ctx, w, rec)
	if err != nil {
		return "", err
	}
	switch j.action {
	case recKeep:
		return j.reason, nil
	case recEnd:
		// an `ending` record kept for a held-back or doubtful holder carries its reason (D-HW-13)
		return j.reason, nil
	default:
		return "", nil
	}
}
