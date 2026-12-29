package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/lock"
	"github.com/opencharly/spec/storeroot"
)

// lockHost holds what of this host, a store that every charly writes, until release. The lock is a file of the state
// root (D-LAW-6). The wait for another holder ends with ctx, whose end is then the answer (D-PROTO-8).
func lockHost(ctx context.Context, what string) (release func() error, err error) {
	if over := ctx.Err(); over != nil {
		return nil, fmt.Errorf("%s: %w", what, over)
	}
	state, err := storeroot.Dir(storeroot.RootState)
	if err != nil {
		return nil, err
	}
	wait := openDeadline
	if deadline, bounded := ctx.Deadline(); bounded {
		wait = time.Until(deadline) + time.Second // ctx ends first
	}
	type held struct {
		release func() error
		err     error
	}
	got := make(chan held, 1)
	go func() {
		release, err := lock.AcquireFileLockWithin(filepath.Join(state, what+".lock"), true, wait)
		got <- held{release, err}
	}()
	select {
	case h := <-got:
		if over := ctx.Err(); over != nil { // the call ended while the lock was being taken (D-PROTO-8)
			if h.err != nil {
				return nil, fmt.Errorf("%s: %w", what, over)
			}
			return nil, errors.Join(fmt.Errorf("%s: %w", what, over), h.release())
		}
		if h.err != nil {
			return nil, callerror.Errorf("unavailable", "%s: %s", what, h.err)
		}
		return h.release, nil
	case <-ctx.Done():
		go func() {
			if h := <-got; h.err == nil {
				_ = h.release()
			}
		}()
		return nil, fmt.Errorf("%s: another charly holds it: %w", what, ctx.Err())
	}
}
