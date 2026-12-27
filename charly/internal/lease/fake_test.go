package lease

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/opencharly/spec/spec"
)

// fakeNode is one deployment a test's World answers for.
type fakeNode struct {
	state    State
	preempt  bool
	resume   Resume
	needs    []Need
	stateErr error
	nodeErr  error
	needsErr error
	transErr error
	onTrans  func(ref spec.Ref, to State)
}

// fakeWorld is a World over a table of nodes that records every transition it is asked to make.
type fakeWorld struct {
	mu    sync.Mutex
	nodes map[spec.Ref]*fakeNode
	log   []string
}

func newFakeWorld() *fakeWorld { return &fakeWorld{nodes: map[spec.Ref]*fakeNode{}} }

func (w *fakeWorld) add(ref spec.Ref, state State, node Node, needs ...Need) *fakeNode {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := &fakeNode{state: state, preempt: node.Preemptible, resume: node.Resume, needs: needs}
	w.nodes[ref] = n
	return n
}

func (w *fakeWorld) get(ref spec.Ref) *fakeNode {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.nodes[ref]
}

func (w *fakeWorld) State(_ context.Context, ref spec.Ref) (State, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, ok := w.nodes[ref]
	if !ok {
		return "", fmt.Errorf("no deployment %s", ref)
	}
	if n.stateErr != nil {
		return "", n.stateErr
	}
	return n.state, nil
}

func (w *fakeWorld) Node(_ context.Context, ref spec.Ref) (Node, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, ok := w.nodes[ref]
	if !ok {
		return Node{}, fmt.Errorf("no deployment %s", ref)
	}
	if n.nodeErr != nil {
		return Node{}, n.nodeErr
	}
	return Node{Preemptible: n.preempt, Resume: n.resume}, nil
}

func (w *fakeWorld) Needs(_ context.Context, ref spec.Ref) ([]Need, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, ok := w.nodes[ref]
	if !ok {
		return nil, fmt.Errorf("no deployment %s", ref)
	}
	if n.needsErr != nil {
		return nil, n.needsErr
	}
	return n.needs, nil
}

func (w *fakeWorld) Transition(_ context.Context, ref spec.Ref, to State) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, ok := w.nodes[ref]
	if !ok {
		return fmt.Errorf("no deployment %s", ref)
	}
	if n.onTrans != nil {
		n.onTrans(ref, to)
	}
	if n.transErr != nil {
		return n.transErr
	}
	n.state = to
	w.log = append(w.log, fmt.Sprintf("%s -> %s", ref, to))
	return nil
}

func (w *fakeWorld) transitions() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.log...)
}

// deadOf returns the identity of a process that is not alive: this process's id and boot with a
// start time that is not its own, so D-HW-14's start-time test is what tells it dead.
func deadOf(t *testing.T) spec.LeaseProcess {
	t.Helper()
	self, err := Self()
	if err != nil {
		t.Fatalf("Self: %v", err)
	}
	self.Started = "1"
	return self
}

// alive is the identity of this live process.
func alive(t *testing.T) spec.LeaseProcess {
	t.Helper()
	self, err := Self()
	if err != nil {
		t.Fatalf("Self: %v", err)
	}
	return self
}

func newStore(t *testing.T) *Store {
	t.Helper()
	return At(t.TempDir())
}

func put(t *testing.T, s *Store, rec spec.LeaseState) {
	t.Helper()
	if rec.Holder == nil {
		rec.Holder = []spec.Ref{}
	}
	if err := s.write(rec); err != nil {
		t.Fatalf("write record %s: %v", rec.Resource, err)
	}
}

func mustRead(t *testing.T, s *Store, claimant, resource spec.Name) spec.LeaseState {
	t.Helper()
	rec, ok, err := s.read(claimant, resource)
	if err != nil {
		t.Fatalf("read record %s on %s: %v", claimant, resource, err)
	}
	if !ok {
		t.Fatalf("no lease record of %s on %s", claimant, resource)
	}
	return rec
}

func wantNoRecord(t *testing.T, s *Store, claimant, resource spec.Name) {
	t.Helper()
	if _, ok, err := s.read(claimant, resource); err != nil || ok {
		t.Fatalf("record of %s on %s: exists=%v err=%v; want no record", claimant, resource, ok, err)
	}
}
