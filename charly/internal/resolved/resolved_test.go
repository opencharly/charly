package resolved

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/opencharly/sdk/storekit"
)

// TestAReplacedValueIsNoDamage: a refresh replaces what a tag is, a sweep takes the one before, and a reader that comes
// in between still finds a value.
func TestAReplacedValueIsNoDamage(t *testing.T) {
	r := Tags{Store: storekit.OpenStoreDir(t.TempDir()), Of: "thing", MediaType: "application/vnd.example"}
	if err := r.Store.EnsureLayout(); err != nil {
		t.Fatal(err)
	}
	put := func(n int) string {
		written, err := r.Store.Writing()
		if err != nil {
			t.Fatal(err)
		}
		rev, err := r.Store.PutBlob(fmt.Appendf(nil, "%040d", n))
		if err != nil {
			t.Fatal(err)
		}
		_, err = r.Store.PutEntry(storekit.Entry{Key: "tag", MediaType: r.MediaType, Payload: rev})
		if err := errors.Join(err, written()); err != nil {
			t.Fatal(err)
		}
		return rev
	}
	before := put(0)
	var read sync.WaitGroup
	end := make(chan struct{})
	for range 8 {
		read.Go(func() {
			for {
				select {
				case <-end:
					return
				default:
				}
				if rev, ok, err := r.stored("tag"); err != nil || !ok || len(rev) != 40 {
					t.Errorf("%q, %t, %v", rev, ok, err)
					return
				}
			}
		})
	}
	for n := range 300 {
		now := put(n + 1)
		if err := r.Store.RemoveBlob(before); err != nil {
			t.Error(err)
			break
		}
		before = now
	}
	close(end)
	read.Wait()
}
