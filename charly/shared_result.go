package main

import (
	"context"
	"errors"
	"sync"
	"time"
)

// sharedWork makes each result once, for every call that asks for its key. A result is kept, and an error too unless
// forgetful is set. Work that is ended before it has one leaves nothing, and the next call begins it again.
type sharedWork[K comparable, T any] struct {
	mu     sync.Mutex
	byKey  map[K]*sharedResult[T]
	closed bool
	// forgetful gives an error to the calls that wait for it, and to no later one.
	forgetful bool
}

// errClosed is what a call gets that asks for shared work after its end, or waits for it then.
var errClosed = errors.New("charly is ending")

// sharedResult is one result, or the work on it while done is open.
type sharedResult[T any] struct {
	done    chan struct{}
	value   T
	err     error
	ended   bool // the work was ended before it had a result
	waiting int  // the calls that wait for it
	end     context.CancelFunc
}

// get is the result of key, which produce makes when nobody has. The work runs in a context with the values and the
// deadline of the call that began it, so it never has more time than that call (D-PROTO-8). When that call is
// cancelled, the work goes on for the others that wait, and ends with the last of them. A call that is over begins none.
func (w *sharedWork[K, T]) get(ctx context.Context, key K, produce func(context.Context) (T, error)) (T, error) {
	for {
		r, err := w.join(ctx, key, produce)
		if err != nil {
			var none T
			return none, err
		}
		select {
		case <-r.done:
		case <-ctx.Done():
		}
		// Asked before this call leaves: the last one to leave ends the work, which may then finish at once.
		came := false
		select {
		case <-r.done:
			came = true
		default:
		}
		w.leave(r)
		if came && !r.ended {
			return r.value, r.err
		}
		// The work may have had the deadline of this call, and its timer fired first.
		if deadline, bounded := ctx.Deadline(); bounded && !time.Now().Before(deadline) {
			<-ctx.Done()
		}
		if err := ctx.Err(); err != nil {
			var none T
			return none, err
		}
	}
}

func (w *sharedWork[K, T]) join(ctx context.Context, key K, produce func(context.Context) (T, error)) (*sharedResult[T], error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil, errClosed
	}
	r := w.byKey[key]
	if r == nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		work, end := withDeadlineOf(context.WithoutCancel(ctx), ctx)
		r = &sharedResult[T]{done: make(chan struct{}), end: end}
		if w.byKey == nil {
			w.byKey = map[K]*sharedResult[T]{}
		}
		w.byKey[key] = r
		go w.make(work, key, r, produce)
	}
	r.waiting++
	return r, nil
}

// withDeadlineOf is ctx with the deadline of another context, if that has one, and a way to end it.
func withDeadlineOf(ctx, other context.Context) (context.Context, context.CancelFunc) {
	if deadline, bounded := other.Deadline(); bounded {
		return context.WithDeadline(ctx, deadline)
	}
	return context.WithCancel(ctx)
}

func (w *sharedWork[K, T]) make(ctx context.Context, key K, r *sharedResult[T], produce func(context.Context) (T, error)) {
	defer r.end()
	r.value, r.err = produce(ctx)
	w.mu.Lock()
	defer w.mu.Unlock()
	r.ended = r.err != nil && ctx.Err() != nil
	if r.ended || r.err != nil && w.forgetful {
		delete(w.byKey, key)
	}
	close(r.done)
}

func (w *sharedWork[K, T]) leave(r *sharedResult[T]) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if r.waiting--; r.waiting == 0 {
		r.end()
	}
}

// close ends all work, waits for it, and gives the results there are. Nothing is kept and nothing begins again.
func (w *sharedWork[K, T]) close() []T {
	w.mu.Lock()
	all := w.byKey
	w.byKey, w.closed = nil, true
	w.mu.Unlock()
	var results []T
	for _, r := range all {
		r.end()
	}
	for _, r := range all {
		if <-r.done; r.err == nil {
			results = append(results, r.value)
		}
	}
	return results
}
