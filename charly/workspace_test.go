package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWorkspaceHasOneMemberAndNoSumFile: go.work has the one member ./charly, and its go.sum carries every
// checksum the build needs. A go.work.sum beside it would be a second lock that no tool keeps clean.
func TestWorkspaceHasOneMemberAndNoSumFile(t *testing.T) {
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
	sum := filepath.Join(root, "go.work.sum")
	if _, err := os.Stat(sum); err == nil {
		t.Errorf("%s sits beside go.work — the single member's go.sum carries every hash the build needs, so the workspace has no checksum lock of its own. Delete it.", sum)
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat %s: %v", sum, err)
	}
}
