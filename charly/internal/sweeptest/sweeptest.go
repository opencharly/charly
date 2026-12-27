// Package sweeptest runs a sweep of the store beside a test that writes into the store.
package sweeptest

import (
	"errors"
	"sync"
	"testing"

	"github.com/opencharly/sdk/storekit"
)

// Start removes what no entry has, over and over until stop, which fails the test when there was nothing to remove.
func Start(t *testing.T, store *storekit.Store) (stop func()) {
	t.Helper()
	end := make(chan struct{})
	taken := 0
	var sweeper sync.WaitGroup
	sweeper.Go(func() {
		for last := false; !last; {
			select {
			case <-end:
				last = true // one round more, for what became free since the round before
			default:
			}
			free, err := store.UnreferencedBlobs()
			if err != nil {
				t.Error(err)
				return
			}
			for _, blob := range free {
				if err := store.RemoveBlob(blob.Digest); err == nil {
					taken++
				} else if !errors.Is(err, storekit.ErrInUse) && !errors.Is(err, storekit.ErrBusy) { // a round after this one may take it
					t.Error(err)
				}
			}
		}
	})
	stop = sync.OnceFunc(func() {
		close(end)
		sweeper.Wait()
		if taken == 0 {
			t.Error("the sweep took nothing, so this test shows nothing")
		}
	})
	t.Cleanup(stop) // a test that failed before its stop
	return stop
}
