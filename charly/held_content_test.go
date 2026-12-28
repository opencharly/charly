package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/opencharly/charly/charly/internal/sweeptest"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/spec"
)

// sweep takes every blob of the store of this host that a sweep may take, and says how many there were.
func sweep(t *testing.T) int {
	t.Helper()
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	free, err := store.UnreferencedBlobs()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range free {
		if err := store.RemoveBlob(b.Digest); err != nil {
			t.Error(err)
		}
	}
	return len(free)
}

// TestASweepLeavesTheContentOfARunningCommand (D-STORE-7): that of the files of a node and that a plugin put there,
// between the request that names it and the one that reads it.
func TestASweepLeavesTheContentOfARunningCommand(t *testing.T) {
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	st, err := openHostStore()
	if err != nil {
		t.Fatal(err)
	}
	reader, reading := contentCaller(t, st)
	host, ctx := askingIn(t, map[string]string{
		"charly.yml": "repo: acme/shop\nweb: " + copies + "a.conf}}}\n",
		"a.conf":     "a",
	})
	loadedHere(t)
	set, err := host.Get(ctx, nodeKey("candy"))
	if err != nil {
		t.Fatal(err)
	}
	wire := spec.Base64("AA==")
	put, err := reader.Put(reading, spec.PutInputWire{Content: &wire})
	if err != nil {
		t.Fatal(err)
	}
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutBlob([]byte("nobody uses it")); err != nil {
		t.Fatal(err)
	}
	if n := sweep(t); n != 1 {
		t.Errorf("the sweep took %d, want the one that nobody uses", n)
	}
	for what, dgst := range map[string]spec.Digest{"the file of a node": (*set.Node)["web"].File["a.conf"], "what a plugin put": put.Digest} {
		if err := store.RemoveBlob(string(dgst)); !errors.Is(err, storekit.ErrInUse) {
			t.Errorf("%s: %v, want ErrInUse", what, err)
		}
		if got, err := reader.Get(reading, spec.StoreKeyWire{Content: dgst}); err != nil || got.Content == nil {
			t.Errorf("%s: %v after a sweep", what, err)
		}
	}
}

// TestASweepNeverTakesWhatIsBeingStored (D-STORE-7): several requests store the same content while a sweep runs.
func TestASweepNeverTakesWhatIsBeingStored(t *testing.T) {
	store := storekit.OpenStoreDir(t.TempDir())
	stop := sweeptest.Start(t, store)
	var all sync.WaitGroup
	for w := range 8 {
		all.Go(func() {
			for n := range 60 {
				if _, err := store.PutBlob(fmt.Appendf(nil, "nobody uses %d of %d", n, w)); err != nil {
					t.Error(err)
				}
				content := fmt.Sprintf("content %d", n)
				dgst, err := (heldContent{store}).PutBlob([]byte(content))
				if err != nil {
					t.Errorf("%s: %v", content, err)
					continue
				}
				if got, err := store.ReadBlob(dgst); err != nil || string(got) != content {
					t.Errorf("%s: %q, %v", content, got, err)
				}
			}
		})
	}
	all.Wait()
	stop()
}

// TestAMendedContentIsHeldToo (D-STORE-7): storing a damaged blob again gives it a new file, which nobody held before.
func TestAMendedContentIsHeldToo(t *testing.T) {
	store := heldContent{storekit.OpenStoreDir(t.TempDir())}
	dgst, err := store.PutBlob([]byte("content"))
	if err != nil {
		t.Fatal(err)
	}
	path, err := store.BlobPath(dgst)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(path), os.WriteFile(path, []byte("damaged"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if again, err := store.PutBlob([]byte("content")); err != nil || again != dgst {
		t.Fatalf("%s, %v", again, err)
	}
	if err := store.RemoveBlob(dgst); !errors.Is(err, storekit.ErrInUse) {
		t.Errorf("%v, want ErrInUse", err)
	}
}

// TestAContentHasOneHold, however often it is stored: a hold keeps a file open, and the end of the newest is the end of all.
func TestAContentHasOneHold(t *testing.T) {
	store := heldContent{storekit.OpenStoreDir(t.TempDir())}
	dgst := ""
	for range 3 {
		var err error
		if dgst, err = store.PutBlob([]byte("content")); err != nil {
			t.Fatal(err)
		}
	}
	release := contentHolds.release[[2]string{store.Dir(), dgst}]
	if release == nil {
		t.Fatal("nobody can end the hold")
	}
	if err := errors.Join(release(), store.RemoveBlob(dgst)); err != nil {
		t.Errorf("another hold is left: %v", err)
	}
}

// TestContentThatCannotBeStoredHasNoDigest, and the error is the one of what went wrong first.
func TestContentThatCannotBeStoredHasNoDigest(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	taken := storekit.OpenStoreDir(t.TempDir())
	dgst, err := taken.PutBlob([]byte("content"))
	if err != nil {
		t.Fatal(err)
	}
	path, err := taken.BlobPath(dgst)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(path), os.MkdirAll(filepath.Join(path, "full"), 0o700)); err != nil {
		t.Fatal(err)
	}
	for what, store := range map[string]*storekit.Store{"no place for a store": storekit.OpenStoreDir(file), "a directory in the place of the blob": taken} {
		if dgst, err := (heldContent{store}).PutBlob([]byte("content")); err == nil || dgst != "" || strings.Contains(err.Error(), "hold blob") {
			t.Errorf("%s: %q, %v", what, dgst, err)
		}
	}
}
