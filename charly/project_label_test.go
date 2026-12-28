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
	if err := os.WriteFile(filepath.Join(dir, "new"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want(here, "")
	rev := strings.Repeat("a", 40)
	want(&project{Key: "github.com/o/lib@" + rev, Dir: dir}, rev)
	want(&project{Key: pluginKey("github.com/o/lib", overrideKey), Dir: dir}, "")
}

// TestTheTagOfAProject is the one it was reached by. One that a rev names has none.
func TestTheTagOfAProject(t *testing.T) {
	revs := map[string]string{"a": strings.Repeat("a", 40), "b": strings.Repeat("b", 40)}
	trees := map[string][2]string{}
	for name, at := range map[string]string{"a": "v1", "b": revs["b"]} {
		repo := "github.com/o/" + name
		trees[repo+":"+at] = [2]string{writeTree(t, map[string]string{"charly.yml": "repo: o/" + name + "\n"}), repo + "@" + revs[name]}
	}
	root := writeTree(t, map[string]string{"charly.yml": "repo: o/app\nimport:\n  a: '@github.com/o/a:v1'\n  b: '@github.com/o/b:" + revs["b"] + "'\n"})
	p, err := readProjects(root, repoSource{}, fetching(trees))
	if err != nil {
		t.Fatal(err)
	}
	if p.Tag != "" || p.Imports["a"].Tag != "v1" || p.Imports["b"].Tag != "" {
		t.Errorf("got %q, %q and %q", p.Tag, p.Imports["a"].Tag, p.Imports["b"].Tag)
	}
}
