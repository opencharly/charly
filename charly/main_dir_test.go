package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestCharlyDir_Errors covers the error paths of -C/--dir: a non-existent directory and a
// file passed as the directory fail loudly. The positive chdir cases use `charly box list
// boxes` and live with the plugin-box port pull request (opencharly/charly#1682's wave).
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
		{name: "missing dir", dir: missing, want: "cannot chdir"},
		{name: "file not dir", dir: notADir, want: "cannot chdir"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(bin, "-C", tc.dir, "version")
			cmd.Dir = os.TempDir()
			out, _ := cmd.CombinedOutput()
			if !strings.Contains(string(out), tc.want) {
				t.Errorf("expected error containing %q, got: %s", tc.want, out)
			}
		})
	}
}

// buildCharlyBinary compiles charly into the test temp dir. Cached per-test via
// t.TempDir. Go build is <1s on a warm module cache, well within test
// budget.
//
// -buildvcs=false (charly#178): a linked git worktree OUTSIDE the main repo
// path (e.g. /tmp/...) hits a deterministic Go VCS-status-walk bug ("error
// obtaining VCS status: exit status 128") on any `go build` invocation. The
// standing rule is that every charly binary build — production AND test —
// passes -buildvcs=false unconditionally; the VCS stamp has zero consumers
// (verified: no debug.ReadBuildInfo / vcs.revision / vcs.modified / vcs.time
// reader anywhere in this tree). The out-of-process PLUGIN build follows the
// same rule through sdk/buildcache.Build, which hardcodes the flag.
func buildCharlyBinary(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "charly")
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", out, ".")
	if buildOut, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, buildOut)
	}
	return out
}
