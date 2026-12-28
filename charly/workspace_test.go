package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestWorkspaceHasOneMemberAndNoLock: go.work has the one member ./charly, and its go.sum carries every checksum the
// build needs. A committed go.work.sum would be a second lock that no tool keeps clean. Go itself writes one for modules
// that no build uses, so the file may be there.
func TestWorkspaceHasOneMemberAndNoLock(t *testing.T) {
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
		t.Fatalf("go.work has %d member(s) (%v), want exactly 1 — a second member needs a go.work.sum, which nothing keeps clean", len(members), members)
	}
	if want := "./charly"; members[0] != want {
		t.Errorf("go.work's member is %q, want %q", members[0], want)
	}
	if tracked, err := exec.Command("git", "-C", root, "ls-files", "go.work.sum").Output(); err != nil {
		t.Fatalf("ask git for go.work.sum: %v", err)
	} else if len(tracked) > 0 {
		t.Error("go.work.sum is committed: go.sum carries every hash the build needs, so take it out of git")
	}
	if out, err := exec.Command("git", "-C", root, "check-ignore", "--no-index", "go.work.sum").CombinedOutput(); err != nil {
		t.Errorf("git does not ignore the go.work.sum that Go writes: %v %s", err, out)
	}
}
