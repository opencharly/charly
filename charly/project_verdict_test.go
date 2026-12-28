package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/opencharly/charly/charly/internal/sweeptest"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/spec"
)

func TestASweepTakesNoVerdict(t *testing.T) {
	store := storekit.OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	stop := sweeptest.Start(t, store)
	for n := range 400 {
		warning := fmt.Sprint("warning ", n)
		if err := record(store, spec.Digest("sha256:load"), loadVerdict{Warning: []string{warning}}); err != nil {
			t.Fatal(err)
		}
		if verdict, err := recalled(store, "sha256:load"); err != nil || verdict == nil || verdict.Warning[0] != warning {
			t.Fatalf("%v, %v", verdict, err)
		}
	}
	stop()
}

// TestADamagedVerdictIsMadeAgain: the verdict itself, and the manifest and the record of its entry.
func TestADamagedVerdictIsMadeAgain(t *testing.T) {
	said := loadVerdict{Warning: []string{"a warning"}}
	for i := range 3 {
		store := storekit.OpenStoreDir(filepath.Join(t.TempDir(), "store"))
		if err := record(store, "sha256:load", said); err != nil {
			t.Fatal(err)
		}
		blobs, err := store.Blobs()
		if err != nil || len(blobs) != 3 {
			t.Fatalf("the store has %v, %v, want three files", blobs, err)
		}
		file, err := store.BlobPath(blobs[i])
		if err != nil {
			t.Fatal(err)
		}
		for how, damage := range map[string]func() error{
			"damaged": func() error {
				return errors.Join(os.Chmod(file, 0o600), os.WriteFile(file, []byte("damaged"), 0o600))
			},
			"lost": func() error { return os.Remove(file) },
		} {
			if err := damage(); err != nil {
				t.Fatal(err)
			}
			if verdict, err := recalled(store, "sha256:load"); err != nil || verdict != nil {
				t.Errorf("%s: %v, %v", how, verdict, err)
			}
			if err := record(store, "sha256:load", said); err != nil {
				t.Fatal(err)
			}
			if verdict, err := recalled(store, "sha256:load"); err != nil || verdict == nil || verdict.Warning[0] != "a warning" {
				t.Errorf("%s, the new one: %v, %v", how, verdict, err)
			}
		}
	}
}

// TestAVerdictThatMayRestOnAnAnswerIsNotRead: a store can have one, under the word `load`.
func TestAVerdictThatMayRestOnAnAnswerIsNotRead(t *testing.T) {
	store := storekit.OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	payload, err := store.PutBlob([]byte(`{"warning":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutEntry(storekit.Entry{Key: storekit.KeyOf("load", "sha256:load"), MediaType: mediaTypeLoad, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	if verdict, err := recalled(store, "sha256:load"); err != nil || verdict != nil {
		t.Errorf("%v, %v", verdict, err)
	}
}

// TestOnlyADamagedVerdictIsMadeAgain: anything else that is wrong with the store ends the load.
func TestOnlyADamagedVerdictIsMadeAgain(t *testing.T) {
	store := storekit.OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	if err := record(store, "sha256:load", loadVerdict{}); err != nil {
		t.Fatal(err)
	}
	entry, _, err := store.LookupEntry(verdictKey("sha256:load"))
	if err != nil {
		t.Fatal(err)
	}
	file, err := store.BlobPath(entry.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(file), os.Mkdir(file, 0o700)); err != nil {
		t.Fatal(err)
	}
	if verdict, err := recalled(store, "sha256:load"); err == nil {
		t.Errorf("a directory in the place of the verdict: %v", verdict)
	}
}

func TestEachLoadHasItsOwnVerdict(t *testing.T) {
	store := storekit.OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	for _, load := range []spec.Digest{"sha256:one", "sha256:two"} {
		if err := record(store, load, loadVerdict{Warning: []string{string(load)}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, load := range []spec.Digest{"sha256:one", "sha256:two"} {
		if verdict, err := recalled(store, load); err != nil || verdict == nil || verdict.Warning[0] != string(load) {
			t.Errorf("%s: %v, %v", load, verdict, err)
		}
	}
	if key := verdictKey("sha256:one"); !regexp.MustCompile(`^verdict/[0-9a-f]{64}$`).MatchString(key) {
		t.Errorf("the key %s is no digest", key)
	}
	if verdict, err := recalled(store, "sha256:three"); err != nil || verdict != nil {
		t.Errorf("a load nobody judged: %v, %v", verdict, err)
	}
}
