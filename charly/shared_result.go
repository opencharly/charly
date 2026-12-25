package main

import (
	"context"
	"sync"
	"time"
)

// sharedWork makes each result once, for every call that asks for its key. A result, also one that is an error, is
// kept. Work that is ended before it has one leaves nothing, and the next call begins it again.
type sharedWork[K comparable, T any] struct {
	mu    sync.Mutex
	byKey map[K]*sharedResult[T]
}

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
// deadline of the call that began it. It does not end with that call while another one waits; it ends with the last.
func (w *sharedWork[K, T]) get(ctx context.Context, key K, produce func(context.Context) (T, error)) (T, error) {
	for {
		r := w.join(ctx, key, produce)
		select {
		case <-r.done:
		case <-ctx.Done():
		}
		w.leave(r)
		select {
		case <-r.done:
			if !r.ended {
				return r.value, r.err
			}
		default:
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

func (w *sharedWork[K, T]) join(ctx context.Context, key K, produce func(context.Context) (T, error)) *sharedResult[T] {
	w.mu.Lock()
	defer w.mu.Unlock()
	r := w.byKey[key]
	if r == nil {
		r = &sharedResult[T]{done: make(chan struct{})}
		var work context.Context
		if deadline, bounded := ctx.Deadline(); bounded {
			work, r.end = context.WithDeadline(context.WithoutCancel(ctx), deadline)
		} else {
			work, r.end = context.WithCancel(context.WithoutCancel(ctx))
		}
		if w.byKey == nil {
			w.byKey = map[K]*sharedResult[T]{}
		}
		w.byKey[key] = r
		go w.make(work, key, r, produce)
	}
	r.waiting++
	return r
}

func (w *sharedWork[K, T]) make(ctx context.Context, key K, r *sharedResult[T], produce func(context.Context) (T, error)) {
	defer r.end()
	r.value, r.err = produce(ctx)
	w.mu.Lock()
	defer w.mu.Unlock()
	if r.err != nil && ctx.Err() != nil {
		r.ended = true
		if w.byKey[key] == r {
			delete(w.byKey, key)
		}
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

// close ends all work, waits for it, and gives the results there are. Nothing is kept.
func (w *sharedWork[K, T]) close() []T {
	w.mu.Lock()
	all := w.byKey
	w.byKey = nil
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
