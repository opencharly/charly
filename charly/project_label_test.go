package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestTheRevOfAProject is the one its reference resolved to, or the commit of a checkout without changes; no other
// project has one (D-REF-9, D-REF-11).
func TestTheRevOfAProject(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := writeTree(t, map[string]string{"charly.yml": "repo: o/app\n"})
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.org"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	want := func(p *project, rev string) {
		t.Helper()
		if got, err := p.rev(t.Context()); err != nil || got != spec.Rev(rev) {
			t.Errorf("%s: got %q, %v, want %q", p.Key, got, err, rev)
		}
	}
	here := &project{Key: dir, Dir: dir}
	want(here, "") // no checkout
	git("init", "--quiet")
	want(here, "") // with changes
	git("add", ".")
	git("commit", "--quiet", "-m", "one")
	want(here, git("rev-parse", "HEAD"))
	if err := os.Mkdir(filepath.Join(dir, "in"), 0o700); err != nil {
		t.Fatal(err)
	}
	want(&project{Key: filepath.Join(dir, "in"), Dir: filepath.Join(dir, "in")}, git("rev-parse", "HEAD"))
	file := filepath.Join(dir, "charly.yml", "in")
	if got, err := (&project{Key: file, Dir: file}).rev(t.Context()); err == nil || !strings.HasPrefix(err.Error(), "unavailable: lstat ") {
		t.Errorf("below a file: got %q, %v", got, err)
	}
	git("config", "status.showUntrackedFiles", "no")
	if err := os.WriteFile(filepath.Join(dir, "untracked"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want(here, "") // with a file git does not have, whatever the user has it say
	if err := os.Remove(filepath.Join(dir, "untracked")); err != nil {
		t.Fatal(err)
	}
	override := &project{Key: pluginKey("github.com/o/lib", overrideKey), Dir: dir}
	want(override, "")
	if err := os.WriteFile(filepath.Join(dir, "new"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want(here, "")
	rev := strings.Repeat("a", 40)
	want(&project{Key: "github.com/o/lib@" + rev, Dir: dir}, rev)
}

// TestTheTagOfAProject is the one it was reached by, the first of two. One that a rev names has none, and neither has a
// working tree in the place of a repository (D-REF-9).
func TestTheTagOfAProject(t *testing.T) {
	revs := map[string]string{"a": strings.Repeat("a", 40), "b": strings.Repeat("b", 40)}
	trees := map[string][2]string{}
	for name, at := range map[string]string{"a": "v1", "b": revs["b"]} {
		repo := "github.com/o/" + name
		trees[repo+":"+at] = [2]string{writeTree(t, map[string]string{"charly.yml": "repo: o/" + name + "\n"}), repo + "@" + revs[name]}
	}
	trees["github.com/o/a:v2"] = trees["github.com/o/a:v1"]
	trees["github.com/o/c:v1"] = [2]string{writeTree(t, map[string]string{"charly.yml": "repo: o/c\n"}), pluginKey("github.com/o/c", overrideKey)}
	root := writeTree(t, map[string]string{"charly.yml": "repo: o/app\nimport:\n  a: '@github.com/o/a:v1'\n  b: '@github.com/o/b:" + revs["b"] + "'\n  c: '@github.com/o/c:v1'\n  z: '@github.com/o/a:v2'\n"})
	p, err := readProjects(root, repoSource{}, fetching(trees))
	if err != nil {
		t.Fatal(err)
	}
	if p.Tag != "" || p.Imports["a"].Tag != "v1" || p.Imports["b"].Tag != "" || p.Imports["c"].Tag != "" || p.Imports["z"] != p.Imports["a"] {
		t.Errorf("got %q, %q, %q and %q", p.Tag, p.Imports["a"].Tag, p.Imports["b"].Tag, p.Imports["c"].Tag)
	}
}

// TestAnImportThatCannotBeReadIsAnError: reading a project always gives one, with its errors, so the entry that binds
// it reports them.
func TestAnImportThatCannotBeReadIsAnError(t *testing.T) {
	broken := writeTree(t, map[string]string{"charly.yml": "repo: [\n"})
	trees := map[string][2]string{"github.com/o/a:v1": {broken, "github.com/o/a@" + strings.Repeat("a", 40)}}
	root := writeTree(t, map[string]string{"charly.yml": "repo: o/app\nimport: {a: '@github.com/o/a:v1'}\n"})
	p, err := readProjects(root, repoSource{}, fetching(trees))
	if err == nil || !strings.Contains(err.Error(), "github.com/o/a@") || p.Imports["a"] == nil {
		t.Errorf("got %v, %v", p, err)
	}
}
