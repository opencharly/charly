package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"

	"cuelang.org/go/cue"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/lock"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/storeroot"
)

// deploymentLocks are the deployment locks one command holds, on its context (D-DEP-4): every method the command
// calls runs under that one lock, so a method that asks for a lock the command already holds does not take it
// again. A plugin's methods may call core concurrently for one command (D-PROTO-9), so the locks are guarded.
type deploymentLocks struct {
	mu   sync.Mutex // never held while a lock is taken: a wait for one lock leaves the others usable
	held map[spec.Ref]*heldLock
	// volumes are the turns of the command's realizations of each volume: one at a time holds it.
	volumes map[spec.Ref]chan struct{}
}

// heldLock is one lock of a command, from the start of its take: taken closes when release or err is set.
type heldLock struct {
	taken   chan struct{}
	release func() error
	err     error
}

// deploymentLocksKey is the context key of the locks a command holds.
type deploymentLocksKey struct{}

// withDeploymentLocks answers ctx with the locks of its command, which is the one it already carries or a new,
// empty set, so every holder of the context — a receipt, a later call — finds the one set (D-CONC-1).
func withDeploymentLocks(ctx context.Context) context.Context {
	if held, _ := ctx.Value(deploymentLocksKey{}).(*deploymentLocks); held != nil {
		return ctx
	}
	return context.WithValue(ctx, deploymentLocksKey{}, &deploymentLocks{held: map[spec.Ref]*heldLock{}, volumes: map[spec.Ref]chan struct{}{}})
}

// lockDeployment holds a deployment's lock until release (D-DEP-4). The lock is one file of the state root
// (D-LAW-6), keyed by the deployment's identity; a second mutator fails at once, naming the process that holds it.
func lockDeployment(identity spec.Ref) (release func() error, err error) {
	return lockNode(identity, func(path string) (release func() error, err error) {
		ungate, err := gateLock(path)
		if err != nil {
			return nil, err
		}
		defer func() { err = errors.Join(err, ungate()) }()
		return lock.AcquireFileLock(path, false)
	})
}

// awaitNode holds the lock of a node until release, and waits for a command that holds it: whoever fills a volume
// holds its lock, and every other mount waits until it is ready (D-VOL-4, D-LAW-5).
func awaitNode(identity spec.Ref) (release func() error, err error) {
	return lockNode(identity, func(path string) (func() error, error) { return lock.AcquireFileLock(path, true) })
}

// lockNode takes the one lock file of a node with acquire.
func lockNode(identity spec.Ref, acquire func(path string) (func() error, error)) (release func() error, err error) {
	if identity == "" || identity == "." || identity == ".." || strings.ContainsAny(string(identity), "/\\") {
		return nil, callerror.Errorf("invalid", "the deployment name %q is not a name", identity)
	}
	state, err := storeroot.Dir(storeroot.RootState)
	if err != nil {
		return nil, err
	}
	path := deploymentLockPath(state, identity)
	release, err = acquire(path)
	if errors.Is(err, lock.ErrLockBusy) {
		return nil, callerror.Errorf("unavailable", "deployment %s is held by %s", identity, lock.Holder(path))
	}
	if err != nil {
		return nil, callerror.Errorf("unavailable", "deployment %s: %s", identity, err)
	}
	return release, nil
}

// deploymentLockPath is the lock file of identity below the state root (D-LAW-6).
func deploymentLockPath(state string, identity spec.Ref) string {
	return filepath.Join(state, "deployments", string(identity)+".lock")
}

// gateLock holds the short lock under which a deployment's lock is taken without waiting, or probed, so that a probe
// is never seen as a command that holds the deployment. Its name has a leading dot, which no identity's lock has.
func gateLock(path string) (release func() error, err error) {
	dir, file := filepath.Split(path)
	return lock.AcquireFileLock(filepath.Join(dir, "."+strings.TrimSuffix(file, ".lock")+".gate"), true)
}

// deploymentHeld reports whether a command holds the deployment's lock (D-DEP-4).
func deploymentHeld(identity spec.Ref) (held bool, err error) {
	state, err := storeroot.Dir(storeroot.RootState)
	if err != nil {
		return false, err
	}
	path := deploymentLockPath(state, identity)
	ungate, err := gateLock(path)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, ungate()) }()
	release, err := lock.AcquireFileLock(path, false)
	if errors.Is(err, lock.ErrLockBusy) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, release()
}

// holdDeployment takes the lock of identity for the command ctx belongs to, unless that command already holds it,
// and answers ctx carrying the command's locks (D-DEP-4). The release it answers ends the lock once; for a lock
// the command already held it does nothing, and the call that took the lock ends it.
func holdDeployment(ctx context.Context, identity spec.Ref) (context.Context, func() error, error) {
	return holdNode(ctx, identity, lockDeployment)
}

// holdVolume holds the lock of a volume for one realization (D-VOL-4): every other realization of it, of the same
// command or of another one, waits until release.
func holdVolume(ctx context.Context, identity spec.Ref) (release func() error, err error) {
	ctx = withDeploymentLocks(ctx)
	held, _ := ctx.Value(deploymentLocksKey{}).(*deploymentLocks)
	turn := held.turn(identity)
	turn <- struct{}{}
	_, unlock, err := holdNode(ctx, identity, awaitNode)
	if err != nil {
		<-turn
		return nil, err
	}
	var once sync.Once
	var ended error
	return func() error {
		once.Do(func() {
			ended = unlock()
			<-turn
		})
		return ended
	}, nil
}

// turn is the channel whose one place a realization of the volume identity holds.
func (l *deploymentLocks) turn(identity spec.Ref) chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.volumes[identity] == nil {
		l.volumes[identity] = make(chan struct{}, 1)
	}
	return l.volumes[identity]
}

// holdNode is holdDeployment with the take of the lock it uses.
func holdNode(ctx context.Context, identity spec.Ref, take func(spec.Ref) (func() error, error)) (context.Context, func() error, error) {
	ctx = withDeploymentLocks(ctx)
	held, _ := ctx.Value(deploymentLocksKey{}).(*deploymentLocks)
	held.mu.Lock()
	entry, ok := held.held[identity]
	if !ok {
		entry = &heldLock{taken: make(chan struct{})}
		held.held[identity] = entry
	}
	held.mu.Unlock()
	if ok {
		<-entry.taken
		if entry.err != nil {
			return ctx, nil, entry.err
		}
		return ctx, func() error { return nil }, nil
	}
	entry.release, entry.err = take(identity)
	if entry.err != nil {
		held.forget(identity)
	}
	close(entry.taken)
	if entry.err != nil {
		return ctx, nil, entry.err
	}
	var once sync.Once
	var ended error
	return ctx, func() error {
		once.Do(func() {
			held.mu.Lock()
			defer held.mu.Unlock()
			ended = entry.release()
			delete(held.held, identity)
		})
		return ended
	}, nil
}

// forget drops the lock of identity from the command's set.
func (l *deploymentLocks) forget(identity spec.Ref) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.held, identity)
}

// mutatedDeployment is the deployment a command that mutates locks: the value of the first argument in `place`,
// where that is a reference (D-CLI-8, D-DEP-4). A command that does not mutate, or whose first argument in
// `place` is no reference, names none.
func (c commandCall) mutatedDeployment() (spec.Ref, bool) {
	if c.Row == nil || !c.Row.Mutates || len(c.Row.Place) == 0 {
		return "", false
	}
	a, ok := c.Row.argument(c.Row.Place[0])
	if !ok || len(referenceKinds([]cue.Value{a.Type})) == 0 {
		return "", false
	}
	config := c.Config
	if len(c.Row.Path) > 0 {
		var inner spec.Opaque
		switch value := config[strings.Join(c.Row.Path, " ")].(type) {
		case spec.Opaque:
			inner = value
		case map[string]any:
			inner = value
		default:
			return "", false
		}
		config = inner
	}
	name, ok := config[a.Name].(string)
	if !ok || name == "" {
		return "", false
	}
	return spec.Ref(name), true
}
