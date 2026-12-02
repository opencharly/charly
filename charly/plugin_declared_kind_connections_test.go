package main

// plugin_declared_kind_connections_test.go — the DECLARED kind-connection error-retention contract.
//
// Moved here verbatim from plugin_build_cache_test.go when that file's plugin-build-cache tests were
// deleted with the loader's cache cluster (the phase-1 store cutover, charly#896): this test is
// about the declared-kind CONNECT registry, not about a cache path, so it must not be deleted along
// with its former file-mates.

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestFinalizeDeclaredKindConnectionsRetainsUnconnectedCause(t *testing.T) {
	const word = "test-unconnected-kind"
	original := declaredKindConnectErr
	declaredKindConnectErr = map[string]error{word: fmt.Errorf("original connection failure")}
	t.Cleanup(func() { declaredKindConnectErr = original })

	finalizeDeclaredKindConnections(map[string]struct{}{word: {}})
	if got := declaredKindConnectError(word); got == nil || got.Error() != "original connection failure" {
		t.Fatalf("unconnected declared kind lost its causal error: %v", got)
	}
}

// TestClaimKindConnectsTriesEachWordOncePerDir pins the opencharly/charly#1340 contract: a declared
// kind word that never connects is handed to the connect pass ONCE per boundary dir, not at every
// walk boundary (each hand-off costs two full project loads). A different dir is tried again,
// because the connect scans that dir's own candy map; a connected word is never handed off.
func TestClaimKindConnectsTriesEachWordOncePerDir(t *testing.T) {
	resetDeclaredPrescanRegistries()
	t.Cleanup(resetDeclaredPrescanRegistries)
	never := func(string) bool { return false }
	a, b := t.TempDir(), t.TempDir()

	if got := claimKindConnects(a, []string{"unconnectable"}, never); len(got) != 1 {
		t.Fatalf("first boundary in %s: want the word handed to the connect, got %v", a, got)
	}
	for i := 0; i < 3; i++ {
		if got := claimKindConnects(a, []string{"unconnectable"}, never); len(got) != 0 {
			t.Fatalf("boundary %d in the same dir re-ran the connect for an attempted word: %v", i+2, got)
		}
	}
	if got := claimKindConnects(a+"/.", []string{"unconnectable"}, never); len(got) != 0 {
		t.Fatalf("an equivalent spelling of the same dir re-ran the connect: %v", got)
	}
	if got := claimKindConnects(b, []string{"unconnectable"}, never); len(got) != 1 {
		t.Fatalf("another project's dir must still try the word (its candy map may serve it), got %v", got)
	}
	if got := claimKindConnects(t.TempDir(), []string{"served"}, func(w string) bool { return w == "served" }); len(got) != 0 {
		t.Fatalf("a connected word was handed to the connect: %v", got)
	}
}

// TestConnectDeclaredKindsLoadsItsDirOnce pins the opencharly/charly#1024 contract on the connect
// pass: a declared-kind connect loads its boundary dir ONCE, sharing that load between the config
// projection and the candy scan. It loaded the dir twice (LoadConfig, then the scan's own
// LoadUnified), at every boundary the connect ran.
func TestConnectDeclaredKindsLoadsItsDirOnce(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "charly.yml"), []byte("defaults: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := loadUnifiedCalls.Load()
	if err := connectDeclaredKindsFromProject(dir, map[string]struct{}{"test-no-such-kind": {}}); err != nil {
		t.Fatalf("connect: %v", err)
	}
	if got := loadUnifiedCalls.Load() - before; got != 1 {
		t.Fatalf("a declared-kind connect made %d full project loads of %s, want 1", got, dir)
	}
}
