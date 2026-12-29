package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestWorkspaceHasOneMemberAndCommitsNoSumFile: go.work has the one member ./charly, and its go.sum is the one lock.
// Go writes a go.work.sum for what it reads of the whole module graph, which go.sum does not have. No tool takes an old
// line out of that file, so it is never committed.
func TestWorkspaceHasOneMemberAndCommitsNoSumFile(t *testing.T) {
	root := ".."
	work, err := os.ReadFile(filepath.Join(root, "go.work"))
	if err != nil {
		t.Fatalf("read go.work: %v", err)
	}
	var members []string
	for _, line := range strings.Split(string(work), "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && fields[0] == "use" {
			members = append(members, fields[1])
		}
	}
	if len(members) != 1 {
		t.Fatalf("go.work has %d member(s) (%v), want exactly 1 — go.sum of the one is the lock", len(members), members)
	}
	if want := "./charly"; members[0] != want {
		t.Errorf("go.work's member is %q, want %q", members[0], want)
	}
	// A path that is committed is not ignored, whatever .gitignore says.
	check := exec.Command("git", "check-ignore", "--quiet", "go.work.sum")
	check.Dir = root
	if out, err := check.CombinedOutput(); err != nil {
		t.Errorf("go.work.sum is committed, or .gitignore does not name it: %v %s", err, out)
	}
}
