package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// generatedCleanScript resolves scripts/check-generated-clean.sh — the guard that keeps
// pluginsgen + the workspace `go build` from leaving a tracked file dirty. It is resolved
// by PATH and a missing script FAILS the test, rather than t.Skip: a guard whose coverage
// skips when the guard is absent proves nothing, and this test is the only coverage the
// guard has (scripts/bootstrap-charly.sh itself needs a full build to reach it).
func generatedCleanScript(t *testing.T) string {
	t.Helper()
	script, err := filepath.Abs(filepath.Join("..", "scripts", "check-generated-clean.sh"))
	if err != nil {
		t.Fatalf("resolving check-generated-clean.sh path: %v", err)
	}
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("scripts/check-generated-clean.sh is missing (%v) — it is the guard that keeps a build from leaving the tracked generated files dirty, and this test cannot pass without it", err)
	}
	return script
}

// generatedCleanFiles is what the fixture commits. It is written out rather than read from --list, so a file
// dropped from the script fails the test of the list. go.work.sum is in it because only a tracked file could
// trip the script, and the script does not watch that one.
var generatedCleanFiles = []string{
	"go.work",
	"go.work.sum",
	"charly/plugins_generated.go",
	"charly/builtin/plugin-fake/charly.yml",
}

// runGitIn runs a git command in dir and fails the test if it does not succeed.
func runGitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// generatedCleanFixture builds a temp git repo holding those files, committed and
// clean — the state a checkout is in before a build.
func generatedCleanFixture(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	runGit := func(args ...string) { runGitIn(t, dir, args...) }
	runGit("init", "-q")
	runGit("config", "user.email", "t@example.com")
	runGit("config", "user.name", "Test")
	for _, rel := range generatedCleanFiles {
		writeGeneratedCleanFile(t, dir, rel, committedBody(rel))
	}
	runGit("add", ".")
	runGit("commit", "-q", "-m", "fixture")
	return dir
}

func committedBody(rel string) string { return "# committed " + rel + "\n" }

func writeGeneratedCleanFile(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readGeneratedCleanFile(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type generatedCleanRun struct {
	stdout string
	stderr string
	code   int
}

func runGeneratedCleanScript(t *testing.T, dir string, args ...string) generatedCleanRun {
	t.Helper()
	cmd := exec.Command("bash", append([]string{generatedCleanScript(t)}, args...)...)
	cmd.Dir = dir
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("running check-generated-clean.sh: %v", err)
		}
		code = exitErr.ExitCode()
	}
	return generatedCleanRun{stdout: stdout.String(), stderr: stderr.String(), code: code}
}

// TestGeneratedCleanScriptNamesEveryRewrittenFile pins the list of files the script watches, and its silence
// on a clean tree.
func TestGeneratedCleanScriptNamesEveryRewrittenFile(t *testing.T) {
	dir := generatedCleanFixture(t)
	got := runGeneratedCleanScript(t, dir, "--list")
	if got.code != 0 {
		t.Fatalf("--list exit = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	want := []string{"go.work", "charly/plugins_generated.go", "charly/builtin"}
	if gotList := strings.TrimRight(got.stdout, "\n"); gotList != strings.Join(want, "\n") {
		t.Fatalf("--list =\n%s\nwant\n%s", gotList, strings.Join(want, "\n"))
	}

	// A clean tree passes silently — no notice, no diff, nothing for a reader to triage.
	clean := runGeneratedCleanScript(t, dir)
	if clean.code != 0 {
		t.Fatalf("clean tree: exit = %d, want 0\nstderr: %s", clean.code, clean.stderr)
	}
	if clean.stderr != "" || clean.stdout != "" {
		t.Fatalf("clean tree printed output — a passing guard must stay silent\nstdout: %q\nstderr: %q", clean.stdout, clean.stderr)
	}
}

// TestGeneratedCleanScriptFailsOnDrift: a changed file fails the run and is named with its difference, and it
// stays as it is, because whether to commit it is a decision.
func TestGeneratedCleanScriptFailsOnDrift(t *testing.T) {
	dir := generatedCleanFixture(t)
	for _, rel := range []string{"go.work", "charly/plugins_generated.go", "charly/builtin/plugin-fake/charly.yml"} {
		writeGeneratedCleanFile(t, dir, rel, "# drift "+rel+"\n")
		got := runGeneratedCleanScript(t, dir)
		if got.code != 1 {
			t.Fatalf("%s drifted: exit = %d, want 1\nstderr: %s", rel, got.code, got.stderr)
		}
		if !strings.Contains(got.stderr, rel) {
			t.Errorf("%s drifted: stderr does not name it\n%s", rel, got.stderr)
		}
		if !strings.Contains(got.stderr, "STALE") {
			t.Errorf("%s drifted: stderr does not call it stale\n%s", rel, got.stderr)
		}
		if body := readGeneratedCleanFile(t, dir, rel); body != "# drift "+rel+"\n" {
			t.Errorf("%s drifted: the guard rewrote it (%q) — it must be left for review", rel, body)
		}
		// Restore the fixture for the next iteration.
		writeGeneratedCleanFile(t, dir, rel, committedBody(rel))
	}
}

// TestGeneratedCleanScriptIgnoresTheWorkspaceSum: the workspace has one member, whose go.sum carries every
// hash, so go.work.sum is no file of the build; TestWorkspaceHasOneMemberAndNoSumFile keeps it out of the tree.
// The fixture tracks it and changes it without staging, because `git diff` sees nothing else.
func TestGeneratedCleanScriptIgnoresTheWorkspaceSum(t *testing.T) {
	dir := generatedCleanFixture(t)
	const rel = "go.work.sum"
	writeGeneratedCleanFile(t, dir, rel, "# drift "+rel+"\n")

	got := runGeneratedCleanScript(t, dir)
	if got.code != 0 {
		t.Fatalf("a drifted go.work.sum: exit = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if strings.Contains(got.stdout+got.stderr, rel) {
		t.Errorf("a drifted go.work.sum: the guard named it\nstdout: %s\nstderr: %s", got.stdout, got.stderr)
	}
}

// TestGeneratedCleanScriptReportsNoLineageOutsideGit: from a source export with no .git
// there is nothing to compare a working tree against, so the guard says so with its own exit
// code instead of silently reporting "clean" (a silent pass is the failure mode this whole
// file exists to prevent).
func TestGeneratedCleanScriptReportsNoLineageOutsideGit(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("bash", generatedCleanScript(t))
	cmd.Dir = dir
	// A t.TempDir() under a checked-out repository would otherwise find that repository's
	// .git by walking up, making this case vacuous.
	cmd.Env = append(os.Environ(), "GIT_CEILING_DIRECTORIES="+dir)
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("outside a git worktree: err = %v (want a non-zero exit)\n%s", err, out)
	}
	if exitErr.ExitCode() != 2 {
		t.Fatalf("outside a git worktree: exit = %d, want 2\n%s", exitErr.ExitCode(), out)
	}
	if !strings.Contains(string(out), "not inside a git worktree") {
		t.Errorf("outside a git worktree: output does not explain the exit code\n%s", out)
	}
}
