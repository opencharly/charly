package lease

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/lock"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/storeroot"
)

// leaseLockWait is how long taking a busy lease lock waits, and so the time it takes to learn and
// name from the kernel the process that holds it (D-HW-12). A lease lock guards one short advance
// of a record, so a lock still held after this waits for no one and fails the caller naming the
// holder.
var leaseLockWait = 5 * time.Millisecond

// Store is the lease directory of the state root: one record and one lease lock per leased
// resource (D-HW-12).
type Store struct{ dir string }

// At returns the store whose records and lease locks live in dir.
func At(dir string) *Store { return &Store{dir: dir} }

// Default returns the store in the state root (D-DEP-5), under its leases directory.
func Default() (*Store, error) {
	state, err := storeroot.Dir(storeroot.RootState)
	if err != nil {
		return nil, err
	}
	return At(filepath.Join(state, "leases")), nil
}

// recordPath is the record of one claim's lease on one resource: one record per leased resource
// of a claim (D-HW-12), so two claims that share a resource each keep their own.
func (s *Store) recordPath(claimant, resource spec.Name) string {
	return filepath.Join(s.dir, string(claimant)+"."+string(resource)+".json")
}

func (s *Store) lockPath(resource spec.Name) string {
	return filepath.Join(s.dir, string(resource)+".lock")
}

// read returns the record of claimant's lease on resource, when there is one.
func (s *Store) read(claimant, resource spec.Name) (spec.LeaseState, bool, error) {
	b, err := os.ReadFile(s.recordPath(claimant, resource))
	if errors.Is(err, fs.ErrNotExist) {
		return spec.LeaseState{}, false, nil
	}
	if err != nil {
		return spec.LeaseState{}, false, err
	}
	var st spec.LeaseState
	if err := json.Unmarshal(b, &st); err != nil {
		return spec.LeaseState{}, false, fmt.Errorf("lease record of %s on %s: %w", claimant, resource, err)
	}
	if st.Resource == "" {
		st.Resource = resource
	}
	if st.Claimant == "" {
		st.Claimant = claimant
	}
	return st, true, nil
}

// write replaces the record of st.Resource atomically: the bytes go to a temporary file, synced,
// and are renamed over the record.
func (s *Store) write(st spec.LeaseState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	tmp := s.recordPath(st.Claimant, st.Resource) + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, s.recordPath(st.Claimant, st.Resource))
}

// drop removes the record of claimant's lease on resource.
func (s *Store) drop(claimant, resource spec.Name) error {
	err := os.Remove(s.recordPath(claimant, resource))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// recordsOf returns the records of one claimant, sorted by resource name.
func (s *Store) recordsOf(claimant spec.Name) ([]spec.LeaseState, error) {
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	out := make([]spec.LeaseState, 0, len(all))
	for _, rec := range all {
		if rec.Claimant == claimant {
			out = append(out, rec)
		}
	}
	return out, nil
}

// List returns every record, sorted by resource name and then claimant name.
func (s *Store) List() ([]spec.LeaseState, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]spec.LeaseState, 0, len(entries))
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || e.IsDir() {
			continue
		}
		claimant, resource, ok := strings.Cut(name, ".")
		if !ok {
			continue
		}
		rec, ok, err := s.read(spec.Name(claimant), spec.Name(resource))
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Resource != out[j].Resource {
			return out[i].Resource < out[j].Resource
		}
		return out[i].Claimant < out[j].Claimant
	})
	return out, nil
}

// recordsOn returns the records of every claim on one resource, sorted by claimant name.
func (s *Store) recordsOn(resource spec.Name) ([]spec.LeaseState, error) {
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	out := make([]spec.LeaseState, 0, len(all))
	for _, rec := range all {
		if rec.Resource == resource {
			out = append(out, rec)
		}
	}
	return out, nil
}

// hold takes the lease lock of one resource for the caller. A lock already taken fails at once
// naming the process that holds it (D-HW-12).
func (s *Store) hold(resource spec.Name) (func() error, error) {
	path := s.lockPath(resource)
	release, err := lock.AcquireFileLock(path, false)
	if err == nil {
		return release, nil
	}
	if !errors.Is(err, lock.ErrLockBusy) {
		return nil, callerror.Errorf("unavailable", "the lease lock of resource %s: %s", resource, err)
	}
	// Taken: the bounded wait is only the time it takes to learn the holder from the kernel and name
	// it (D-HW-12).
	release, err = lock.AcquireFileLockWithin(path, true, leaseLockWait)
	if err == nil {
		return release, nil
	}
	return nil, callerror.Errorf("conflict", "the lease lock of resource %s is held: %s", resource, err)
}

// tryHold takes the lease lock of one resource without waiting, reporting false when a live
// process holds it.
func (s *Store) tryHold(resource spec.Name) (func() error, bool, error) {
	release, err := lock.AcquireFileLock(s.lockPath(resource), false)
	if err == nil {
		return release, true, nil
	}
	if errors.Is(err, lock.ErrLockBusy) {
		return nil, false, nil
	}
	return nil, false, err
}

// tryLockAll takes the lease locks of a claim's records in the order of the resource names (D-HW-12),
// without waiting: when a live process holds one of them it releases what it took and reports busy.
func (s *Store) tryLockAll(recs []spec.LeaseState) (releases []func() error, busy bool, err error) {
	releases = make([]func() error, 0, len(recs))
	releaseAll := func() {
		for i := len(releases) - 1; i >= 0; i-- {
			_ = releases[i]()
		}
	}
	for _, rec := range recs {
		rel, got, err := s.tryHold(rec.Resource)
		if err != nil {
			releaseAll()
			return nil, false, err
		}
		if !got {
			releaseAll()
			return nil, true, nil
		}
		releases = append(releases, rel)
	}
	return releases, false, nil
}

// conflict reports whether two lease modes on one resource conflict (D-HW-8): shared leases
// coexist, and an exclusive lease coexists with none.
func conflict(asked, held string) bool { return asked == Exclusive || held == Exclusive }

func validMode(mode string) bool { return mode == Shared || mode == Exclusive }

// Ask is one resource a claim asks for and the mode it asks at (D-HW-8): the stricter of the
// need's request and the grant's mechanism.
type Ask struct {
	Resource spec.Name
	Mode     string // Shared or Exclusive
}

// Claim is one claim over host resources by a deployment (D-HW-4, D-HW-8, D-HW-12).
type Claim struct {
	Claimant spec.Name
	Asks     []Ask
}

// Claiming is a claim whose records are written and whose lease locks are held (D-HW-12). Every
// Claiming ends in Granted or Refused; until then the lease locks stay held.
type Claiming struct {
	store    *Store
	world    World
	claimant spec.Name
	order    []spec.Name
	records  map[spec.Name]spec.LeaseState
	locked   map[spec.Name]bool
	releases []func() error
	done     bool

	// Resumed and Left are the holders the claim resumed and those it reported without touching:
	// during its recovery, when it stopped a yielded holder, and when it ended.
	Resumed []spec.Ref
	Left    []spec.LeaseLeft
}

// Claim takes the lease on the resources of one claim (D-HW-4, D-HW-8, D-HW-12). It takes the lease
// locks of the claim's resources in the order of their names, failing at once naming the process
// that holds a busy one; recovers the records on them (D-HW-13); and refuses a conflict naming the
// holder (D-HW-8) unless the holder is preemptible and this claim is not (D-HW-4). It writes the
// claim's records: at `held` when the claim stops no holder, otherwise at `planned` listing each
// running holder the claim means to stop, taking the lease locks of the other records of every
// holder it stops (D-HW-12) and stopping each holder through its kind — stopping a holder ends its
// own lease with outcome Failure (D-HW-13) — and then advancing the claim's records to `cleared`.
//
// The caller holds the claimant's deployment lock for the whole claim: the command's deployment
// lock, the lease locks, the holder's deployment lock (D-HW-12). The lease locks stay held until
// Granted or Refused; a claim whose holder cannot be stopped is refused and ended with outcome
// Failure.
func (s *Store) Claim(ctx context.Context, w World, c Claim) (*Claiming, error) {
	asks, err := claimAsks(c)
	if err != nil {
		return nil, err
	}
	l := &Claiming{
		store: s, world: w, claimant: c.Claimant,
		order:    make([]spec.Name, 0, len(asks)),
		records:  map[spec.Name]spec.LeaseState{},
		locked:   map[spec.Name]bool{},
		releases: []func() error{},
		Resumed:  []spec.Ref{},
		Left:     []spec.LeaseLeft{},
	}
	failed := func(err error) (*Claiming, error) {
		l.unlock()
		return nil, err
	}
	// The claimant takes the lease locks of its resources in the order of the resource names (D-HW-12).
	for _, a := range asks {
		if err := l.hold(a.Resource); err != nil {
			return failed(err)
		}
		l.order = append(l.order, a.Resource)
	}
	// Recovery runs under the same locks, before core grants a lease (D-HW-13).
	for _, a := range asks {
		if err := l.recoverResource(ctx, a.Resource); err != nil {
			return failed(err)
		}
	}
	self, err := w.Node(ctx, spec.Ref(c.Claimant))
	if err != nil {
		return failed(err)
	}
	candidates, firstOf, err := s.conflictingHolders(ctx, w, asks, c.Claimant, self)
	if err != nil {
		return failed(err)
	}
	// It lists each running holder the claim means to stop; a holder already stopped is never listed (D-HW-12).
	listed, stop, err := runningHolders(ctx, w, candidates, firstOf)
	if err != nil {
		return failed(err)
	}
	if len(stop) > 0 {
		if err := l.lockHolders(stop); err != nil {
			return failed(err)
		}
	}
	progress := Held
	if len(stop) > 0 {
		progress = Planned
	}
	proc, err := Self()
	if err != nil {
		return failed(err)
	}
	for _, a := range asks {
		holders := listed[a.Resource]
		if holders == nil {
			holders = []spec.Ref{}
		}
		rec := spec.LeaseState{Claimant: c.Claimant, Resource: a.Resource, Mode: a.Mode, Process: proc, Progress: progress, Holder: holders}
		if err := s.write(rec); err != nil {
			return failed(err)
		}
		l.records[a.Resource] = rec
	}
	if len(stop) == 0 {
		return l, nil
	}
	// The holders are listed before any is stopped; now stop each through its kind (D-HW-12, D-HW-13).
	for _, holder := range stop {
		if terr := w.Transition(ctx, holder, Stopped); terr != nil {
			// The claim is refused after its record was written: it ends with outcome Failure (D-HW-12).
			if _, endErr := l.refuseLocked(ctx, Failure); endErr != nil {
				return nil, errors.Join(terr, endErr)
			}
			return nil, terr
		}
		// Stopping the claimant ends its lease (D-HW-12, D-HW-13).
		if err := l.endHolderLocked(ctx, holder, Failure); err != nil {
			if _, endErr := l.refuseLocked(ctx, Failure); endErr != nil {
				return nil, errors.Join(err, endErr)
			}
			return nil, err
		}
	}
	// The listed holders are stopped and the claim is not yet granted: advance to `cleared` (D-HW-12).
	proc, err = Self()
	if err != nil {
		return failed(err)
	}
	for _, a := range asks {
		rec := l.records[a.Resource]
		rec.Progress = Cleared
		rec.Process = proc
		if err := s.write(rec); err != nil {
			return failed(err)
		}
		l.records[a.Resource] = rec
	}
	return l, nil
}

// claimAsks checks a claim's asks and returns them in the order of the resource names (D-HW-12).
func claimAsks(c Claim) ([]Ask, error) {
	if c.Claimant == "" {
		return nil, callerror.Errorf("invalid", "a claim names its claimant")
	}
	if len(c.Asks) == 0 {
		return nil, callerror.Errorf("invalid", "a claim asks for at least one resource")
	}
	asks := append([]Ask(nil), c.Asks...)
	sort.Slice(asks, func(i, j int) bool { return asks[i].Resource < asks[j].Resource })
	for i, a := range asks {
		if a.Resource == "" {
			return nil, callerror.Errorf("invalid", "a claim's ask names no resource")
		}
		if !validMode(a.Mode) {
			return nil, callerror.Errorf("invalid", "resource %s: lease mode %q is neither %s nor %s", a.Resource, a.Mode, Shared, Exclusive)
		}
		if i > 0 && asks[i-1].Resource == a.Resource {
			return nil, callerror.Errorf("invalid", "resource %s is asked twice", a.Resource)
		}
	}
	return asks, nil
}

// conflictingHolders checks the asks against the records on their resources (D-HW-8): a conflicting
// request fails before realization naming the holder, unless the holder is preemptible and the claim
// is not (D-HW-4). It returns the preemptible holders the claim may stop, in resource-name order,
// and for each the first resource in name order whose record lists it (D-HW-12).
func (s *Store) conflictingHolders(ctx context.Context, w World, asks []Ask, claimant spec.Name, self Node) (candidates []spec.Ref, firstOf map[spec.Ref]spec.Name, err error) {
	firstOf = map[spec.Ref]spec.Name{}
	for _, a := range asks {
		on, err := s.recordsOn(a.Resource)
		if err != nil {
			return nil, nil, err
		}
		for _, rec := range on {
			if rec.Claimant == claimant || !conflict(a.Mode, rec.Mode) {
				continue
			}
			holder := spec.Ref(rec.Claimant)
			if _, seen := firstOf[holder]; seen {
				continue // listed in the record of the first of its resources in name order (D-HW-12)
			}
			if !self.Preemptible {
				node, err := w.Node(ctx, holder)
				if err != nil {
					return nil, nil, err
				}
				if node.Preemptible {
					firstOf[holder] = a.Resource
					candidates = append(candidates, holder)
					continue
				}
			}
			return nil, nil, callerror.Errorf("conflict", "resource %s is held by %s at lease mode %s (D-HW-8)", a.Resource, rec.Claimant, rec.Mode)
		}
	}
	return candidates, firstOf, nil
}

// runningHolders keeps, of the conflicting preemptible holders, each that is running — the holders
// the claim means to stop, listed in the record of the first of its resources in name order. A
// holder already stopped is never listed, and one that is not running cannot yield: the request
// conflicts naming it (D-HW-4, D-HW-8, D-HW-12).
func runningHolders(ctx context.Context, w World, candidates []spec.Ref, firstOf map[spec.Ref]spec.Name) (listed map[spec.Name][]spec.Ref, stop []spec.Ref, err error) {
	listed = map[spec.Name][]spec.Ref{}
	stop = make([]spec.Ref, 0, len(candidates))
	for _, holder := range candidates {
		st, err := w.State(ctx, holder)
		if err != nil {
			return nil, nil, err
		}
		if st != Running {
			return nil, nil, callerror.Errorf("conflict", "resource %s is held by %s, which is in state %q and yields to no claim (D-HW-4, D-HW-8)", firstOf[holder], holder, st)
		}
		listed[firstOf[holder]] = append(listed[firstOf[holder]], holder)
		stop = append(stop, holder)
	}
	return listed, stop, nil
}

// hold takes one resource's lease lock and keeps its release for unlock.
func (l *Claiming) hold(resource spec.Name) error {
	release, err := l.store.hold(resource)
	if err != nil {
		return err
	}
	l.releases = append(l.releases, release)
	l.locked[resource] = true
	return nil
}

// unlock releases the lease locks the claim holds.
func (l *Claiming) unlock() {
	for i := len(l.releases) - 1; i >= 0; i-- {
		_ = l.releases[i]()
	}
	l.releases = nil
	l.locked = map[spec.Name]bool{}
}

// lockHolders takes the lease locks of the records of the holders a claim stops, in the order of
// the resource names, beyond the claim's own lease locks (D-HW-12).
func (l *Claiming) lockHolders(stop []spec.Ref) error {
	need := map[spec.Name]bool{}
	for _, h := range stop {
		recs, err := l.store.recordsOf(spec.Name(h))
		if err != nil {
			return err
		}
		for _, rec := range recs {
			if !l.locked[rec.Resource] {
				need[rec.Resource] = true
			}
		}
	}
	names := make([]spec.Name, 0, len(need))
	for n := range need {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { return names[i] < names[j] })
	for _, n := range names {
		if err := l.hold(n); err != nil {
			return err
		}
	}
	return nil
}

// endHolderLocked ends the lease of a holder the claim stopped, with outcome, under the lease
// locks the claim holds (D-HW-12, D-HW-13).
func (l *Claiming) endHolderLocked(ctx context.Context, holder spec.Ref, outcome string) error {
	recs, err := l.store.recordsOf(spec.Name(holder))
	if err != nil {
		return err
	}
	if len(recs) == 0 {
		return nil
	}
	for _, rec := range recs {
		if !l.locked[rec.Resource] {
			return fmt.Errorf("lease record of %s on %s appeared after its holder was listed", holder, rec.Resource)
		}
	}
	resumed, left, _, err := l.store.endClaimLocked(ctx, l.world, recs, outcome)
	l.Resumed = append(l.Resumed, resumed...)
	l.Left = append(l.Left, left...)
	return err
}

// Granted advances the claim's records to `held` after the realization that granted it (D-HW-12)
// and releases the lease locks. A claim that stops no holder already wrote its records at `held`.
func (l *Claiming) Granted(ctx context.Context) error {
	if l.done {
		return callerror.Errorf("invalid", "the claim of %s has ended", l.claimant)
	}
	proc, err := Self()
	if err != nil {
		return err
	}
	l.done = true
	defer l.unlock()
	for _, r := range l.order {
		rec := l.records[r]
		if rec.Progress == Held {
			continue
		}
		rec.Progress = Held
		rec.Process = proc
		if err := l.store.write(rec); err != nil {
			return err
		}
		l.records[r] = rec
	}
	return nil
}

// Refused ends a claim the command refuses after its record was written (D-HW-12): it writes
// `ending` with outcome Failure on every record of the claim together, resumes, leaves or holds
// back each holder the claim stopped as D-HW-13 and D-HW-14 say, drops each record whose listed
// holders are all resumed or left, and releases the lease locks.
func (l *Claiming) Refused(ctx context.Context) (spec.LeaseOutput, error) {
	if l.done {
		return spec.LeaseOutput{}, callerror.Errorf("invalid", "the claim of %s has ended", l.claimant)
	}
	return l.refuseLocked(ctx, Failure)
}

// refuseLocked ends the claim's records with outcome under the lease locks it holds, and releases
// them (D-HW-12).
func (l *Claiming) refuseLocked(ctx context.Context, outcome string) (spec.LeaseOutput, error) {
	recs := make([]spec.LeaseState, 0, len(l.order))
	for _, r := range l.order {
		recs = append(recs, l.records[r])
	}
	l.done = true
	defer l.unlock()
	resumed, left, kept, err := l.store.endClaimLocked(ctx, l.world, recs, outcome)
	l.Resumed = append(l.Resumed, resumed...)
	l.Left = append(l.Left, left...)
	if err != nil {
		return spec.LeaseOutput{}, err
	}
	out, err := l.store.output(ctx, l.world, kept)
	if err != nil {
		return spec.LeaseOutput{}, err
	}
	out.Resumed = resumed
	out.Left = left
	return out, nil
}

// End ends a lease whose claimant stops (D-HW-12, D-HW-13): under the lease locks of the
// claimant's records, taken in the order of the resource names, it writes `ending` with outcome
// (Success or Failure, or "" to keep the outcome a record already has) on every record of the
// claim together, before it resumes the first holder; then it resumes each holder the claim
// stopped as the holder's resume says, leaves and reports any other, holds a holder back as
// D-HW-14 says, and drops each record whose listed holders are all resumed or left. It returns the
// records that remain, the holders it resumed and those it left.
func (s *Store) End(ctx context.Context, w World, claimant spec.Name, outcome string) (spec.LeaseOutput, error) {
	if outcome != "" && outcome != Success && outcome != Failure {
		return spec.LeaseOutput{}, callerror.Errorf("invalid", "outcome %q is neither %s nor %s", outcome, Success, Failure)
	}
	recs, err := s.recordsOf(claimant)
	if err != nil {
		return spec.LeaseOutput{}, err
	}
	if len(recs) == 0 {
		return s.output(ctx, w, nil)
	}
	releases := make([]func() error, 0, len(recs))
	releaseAll := func() {
		for i := len(releases) - 1; i >= 0; i-- {
			_ = releases[i]()
		}
	}
	for _, rec := range recs {
		rel, herr := s.hold(rec.Resource)
		if herr != nil {
			releaseAll()
			return spec.LeaseOutput{}, herr
		}
		releases = append(releases, rel)
	}
	locked := map[spec.Name]bool{}
	for _, rec := range recs {
		locked[rec.Resource] = true
	}
	// Read the records again under their locks.
	fresh := make([]spec.LeaseState, 0, len(recs))
	for _, rec := range recs {
		cur, ok, err := s.read(rec.Claimant, rec.Resource)
		if err != nil {
			releaseAll()
			return spec.LeaseOutput{}, err
		}
		if ok && cur.Claimant == claimant {
			fresh = append(fresh, cur)
		}
	}
	now, err := s.recordsOf(claimant)
	if err != nil {
		releaseAll()
		return spec.LeaseOutput{}, err
	}
	for _, rec := range now {
		if !locked[rec.Resource] {
			releaseAll()
			return spec.LeaseOutput{}, callerror.Errorf("conflict", "the lease record of %s on %s appeared while the claim was ending", claimant, rec.Resource)
		}
	}
	resumed, left, kept, err := s.endClaimLocked(ctx, w, fresh, outcome)
	releaseAll()
	if err != nil {
		return spec.LeaseOutput{}, err
	}
	out, err := s.output(ctx, w, kept)
	if err != nil {
		return spec.LeaseOutput{}, err
	}
	out.Resumed = resumed
	out.Left = left
	return out, nil
}

// endClaimLocked ends the claim's records, whose lease locks are held, with outcome (Success,
// Failure, or "" to keep each record's own): it writes `ending` on every record first, so the
// records of one claim end together (D-HW-12), then resumes, leaves or holds back each listed
// holder as D-HW-13 and D-HW-14 say, and drops each record whose listed holders are all resumed or
// left. A `planned` record is dropped only when every holder it lists is still running, and kept
// with the holder that is not running reported otherwise: in planned the record does not say which
// holders the lease had stopped, so none is resumed (D-HW-13, D-HW-14). It returns the holders
// resumed, the holders left and the stranded reason of each record it kept.
func (s *Store) endClaimLocked(ctx context.Context, w World, records []spec.LeaseState, outcome string) (resumed []spec.Ref, left []spec.LeaseLeft, kept map[recKey]string, err error) {
	resumed = []spec.Ref{}
	left = []spec.LeaseLeft{}
	kept = map[recKey]string{}
	proc, err := Self()
	if err != nil {
		return nil, nil, nil, err
	}
	ended := make([]spec.LeaseState, 0, len(records))
	for _, rec := range records {
		if rec.Progress == Planned {
			l, allRunning := s.plannedHolders(ctx, w, rec)
			if allRunning {
				if err := s.drop(rec.Claimant, rec.Resource); err != nil {
					return nil, nil, nil, err
				}
				continue
			}
			left = append(left, l...)
			kept[recKey{rec.Claimant, rec.Resource}] = holderReasons(l)
			continue
		}
		rec.Progress = Ending
		rec.Process = proc
		if outcome != "" {
			rec.Outcome = outcome
		}
		if err := s.write(rec); err != nil {
			return nil, nil, nil, err
		}
		ended = append(ended, rec)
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
