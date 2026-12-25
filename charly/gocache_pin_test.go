package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestPinGoBuildCacheSurvivesAnXDGCacheMove: a `go` started after a test moved XDG_CACHE_HOME to an empty directory
// uses the build cache of this host.
func TestPinGoBuildCacheSurvivesAnXDGCacheMove(t *testing.T) {
	t.Setenv("GOCACHE", "")
	if err := pinGoBuildCache(); err != nil {
		t.Fatalf("pinGoBuildCache: %v", err)
	}
	pinned := os.Getenv("GOCACHE")
	if pinned == "" {
		t.Fatal("pinGoBuildCache left GOCACHE empty")
	}

	moved := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", moved)
	out, err := exec.Command("go", "env", "GOCACHE").Output()
	if err != nil {
		t.Fatalf("go env GOCACHE: %v", err)
	}
	got := strings.TrimSpace(string(out))
	if got != pinned {
		t.Fatalf("a child go reports GOCACHE %q after XDG_CACHE_HOME moved, want the pinned %q", got, pinned)
	}
	if strings.HasPrefix(got, filepath.Clean(moved)) {
		t.Fatalf("GOCACHE %q is inside the moved XDG_CACHE_HOME %q: every build would start cold", got, moved)
	}
}

// TestPinGoBuildCacheKeepsAGivenGOCACHE: a GOCACHE the run was given is not replaced.
func TestPinGoBuildCacheKeepsAGivenGOCACHE(t *testing.T) {
	given := t.TempDir()
	t.Setenv("GOCACHE", given)
	if err := pinGoBuildCache(); err != nil {
		t.Fatalf("pinGoBuildCache: %v", err)
	}
	if got := os.Getenv("GOCACHE"); got != given {
		t.Fatalf("GOCACHE = %q, want the given %q", got, given)
	}
}

// TestMainPinsTheGoBuildCache: the process the tests run in has a GOCACHE, its own or the one it was given.
func TestMainPinsTheGoBuildCache(t *testing.T) {
	if os.Getenv("GOCACHE") == "" {
		t.Fatal("GOCACHE is unset: TestMain did not pin the real Go build cache, so every plugin host-build starts cold")
	}
}
