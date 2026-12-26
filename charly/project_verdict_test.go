package main

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/opencharly/charly/charly/internal/sweeptest"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/spec"
)

func TestASweepTakesNoVerdict(t *testing.T) {
	store := storekit.OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	stop := sweeptest.Start(t, store)
	for n := range 60 {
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
