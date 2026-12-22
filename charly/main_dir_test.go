package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestCharlyDir_Errors covers the error paths of -C/--dir: a non-existent directory and a
// file passed as the directory fail loudly.
func TestCharlyDir_Errors(t *testing.T) {
	bin := buildCharlyBinary(t)

	scratch := t.TempDir()
	notADir := filepath.Join(scratch, "not-a-dir")
	if err := os.WriteFile(notADir, []byte("x"), 0644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	missing := filepath.Join(scratch, "missing")

	cases := []struct {
		name string
		dir  string
		want string
	}{
		{name: "missing dir", dir: missing, want: missing + ": no such file or directory"},
		{name: "file not dir", dir: notADir, want: notADir + ": not a directory"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(bin, "-C", tc.dir, "version")
			cmd.Dir = os.TempDir()
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.want) {
				t.Errorf("want an error with %q, got %v: %s", tc.want, err, out)
			}
		})
	}
}

// buildCharlyBinary compiles charly into the test temp dir. Cached per-test via
// t.TempDir. Go build is <1s on a warm module cache, well within test
// budget.
//
// Every build of charly passes -buildvcs=false: the VCS stamp has no reader, and taking it fails in a linked
// worktree outside the main repository.
func buildCharlyBinary(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "charly")
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", out, ".")
	if buildOut, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, buildOut)
	}
	return out
}
