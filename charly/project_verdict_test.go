package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

func TestADamagedVerdictIsMadeAgain(t *testing.T) {
	store := storekit.OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	said := loadVerdict{Warning: []string{"a warning"}}
	if err := record(store, "sha256:load", said); err != nil {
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
	if err := errors.Join(os.Chmod(file, 0o600), os.WriteFile(file, []byte("damaged"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if verdict, err := recalled(store, "sha256:load"); err != nil || verdict != nil {
		t.Errorf("the damaged one: %v, %v", verdict, err)
	}
	if err := record(store, "sha256:load", said); err != nil {
		t.Fatal(err)
	}
	if verdict, err := recalled(store, "sha256:load"); err != nil || verdict == nil || verdict.Warning[0] != "a warning" {
		t.Errorf("the new one: %v, %v", verdict, err)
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
	if verdict, err := recalled(store, "sha256:three"); err != nil || verdict != nil {
		t.Errorf("a load nobody judged: %v, %v", verdict, err)
	}
}
