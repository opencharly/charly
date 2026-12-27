package main

import (
	"errors"
	"os"
	"testing"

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
