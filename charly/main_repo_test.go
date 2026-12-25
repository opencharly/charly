package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestCharlyRepo_DirConflict verifies --repo and --dir together fast-fail.
func TestCharlyRepo_DirConflict(t *testing.T) {
	bin := buildCharlyBinary(t)
	scratch := t.TempDir()

	cmd := exec.Command(bin, "--repo", "foo/bar@main", "--dir", scratch, "version")
	cmd.Dir = os.TempDir()
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected non-zero exit, got success; output:\n%s", out)
	}
	if !strings.Contains(string(out), "mutually exclusive") {
		t.Errorf("expected mutually-exclusive error, got: %s", out)
	}
}
