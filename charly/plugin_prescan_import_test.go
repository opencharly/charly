package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The parse reads an imported box from its LOCAL submodule checkout when one exists (a failing
// box names box/<name>/charly.yml, not a cache dir). The prescan must read the SAME tree: the
// gitlink and the import pin drift routinely, and prescanning the pinned cache would register
// words from a different manifest than the one about to be parsed.
func TestResolveImportedProject_PrefersLocalCheckout(t *testing.T) {
	dir := t.TempDir()
	local := filepath.Join(dir, "box", "mydistro")
	if err := os.MkdirAll(local, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "charly.yml"), []byte("x: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := resolveImportedProject("mydistro", "github.com/opencharly/distro-mydistro:v2026.100.1200", dir)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got != local {
		t.Errorf("resolved %q, want the local checkout %q", got, local)
	}
}
