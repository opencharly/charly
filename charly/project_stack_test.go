package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// stackedLink links a project that reads its one import, lib, and the repositories of trees at their tags.
func stackedLink(t *testing.T, root string, trees map[string]string) (*projectLink, error) {
	t.Helper()
	r, err := parsedFrom(writeTree(t, map[string]string{"charly.yml": root}), func(repo, at string) (string, string, error) {
		tree, ok := trees[repo+"@"+at]
		if !ok {
			return "", "", fmt.Errorf("%s has no tag %q", repo, at)
		}
		return writeTree(t, map[string]string{"charly.yml": tree + "\nrepo: " + strings.TrimPrefix(repo, "github.com/") + "\n"}), pluginKey(repo, at), nil
	})
	if err != nil {
		return nil, err
	}
	return r.link(hostStep{})
}

func stackedNames(l *projectLink, name string) []string {
	for _, n := range l.Order {
		if n.Identity != name {
			continue
		}
		var out []string
		for _, s := range l.stacks[n] {
			_, rev, _ := strings.Cut(s.Project.Key, "@")
			out = append(out, strings.TrimSuffix(s.Identity+"@"+rev, "@"))
		}
		return out
	}
	return nil
}

const stackSource = "src: {source: {url: 'https://example.com/x'}}\n"

// TestACandyIsInstalledAfterWhatItRequires: a stack is the chain of its `from:`, the required candies, the inner
// ones and the box, and one that two candies require comes before both (D-CANDY-2).
func TestACandyIsInstalledAfterWhatItRequires(t *testing.T) {
	l, err := stackedLink(t, stackSource+`c: {description: d}
a: {description: d, require: [c]}
b: {description: d, require: [c]}
base: {description: d, from: src, require: [c]}
web: {description: d, from: src, require: [a, b], part: {description: d, require: [late]}}
late: {description: d}
over: {description: d, from: base, require: [a]}
run: {pod: {from: over}}
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{
		"web":  {"c", "a", "b", "late", "web.part", "web"},
		"over": {"c", "base", "a", "over"},
		"run":  {"c", "base", "a", "over"},
	} {
		if got := stackedNames(l, name); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}

// TestACandyEntersAStackAtOneRev: a box that reaches a candy at two revs takes the one its own `require:` names, and
// is refused when it names none, names two, or is from a box that carries another (D-CANDY-2).
func TestACandyEntersAStackAtOneRev(t *testing.T) {
	const repo = "github.com/example/kit"
	trees := map[string]string{
		repo + "@v1":                  "kit: {description: d, require: [old]}\nold: {description: d}\n",
		repo + "@v2":                  "kit: {description: d}\n",
		"github.com/example/user@v1":  "import: {kit: '@" + repo + ":v1'}\nuser: {description: d, require: [kit.kit]}\n",
		"github.com/example/other@v1": "import: {kit: '@" + repo + ":v2'}\nother: {description: d, require: [kit.kit]}\n",
	}
	const imports = "import: {one: '@" + repo + ":v1', two: '@" + repo + ":v2', user: '@github.com/example/user:v1', other: '@github.com/example/other:v1'}\n" + stackSource
	l, err := stackedLink(t, imports+"web: {description: d, from: src, require: [user.user, other.other, two.kit]}\n", trees)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := stackedNames(l, "web"), []string{"kit@v2", "user@v1", "other@v1", "web"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	inDirectory := regexp.MustCompile(` \(/[^)]*\)`) // where a candy of a working tree is
	for name, c := range map[string]struct{ nodes, one, other string }{
		"a host reaches both": {
			"host: {local: {description: d, connect: {shell: {}}, require: [user.user, other.other]}}\n",
			"host -> user (github.com/example/user@v1) -> kit (" + repo + "@v1)", "host -> other (github.com/example/other@v1) -> kit (" + repo + "@v2)",
		},
		"none is named": {
			"web: {description: d, from: src, require: [user.user, other.other]}\n",
			"web -> user (github.com/example/user@v1) -> kit (" + repo + "@v1)", "web -> other (github.com/example/other@v1) -> kit (" + repo + "@v2)",
		},
		"a candy inside it reaches one": {
			"web: {description: d, from: src, require: [user.user], part: {description: d, require: [other.other]}}\n",
			"web -> user (github.com/example/user@v1) -> kit (" + repo + "@v1)", "web -> web.part -> other (github.com/example/other@v1) -> kit (" + repo + "@v2)",
		},
		"two are named": {
			"web: {description: d, from: src, require: [one.kit, two.kit]}\n",
			"web -> kit (" + repo + "@v1)", "web -> kit (" + repo + "@v2)",
		},
		"its from carries another": {
			"base: {description: d, from: src, require: [one.kit]}\nweb: {description: d, from: base, require: [two.kit]}\n",
			"web -> base -> kit (" + repo + "@v1)", "web -> kit (" + repo + "@v2)",
		},
	} {
		_, err := stackedLink(t, imports+c.nodes, trees)
		if err == nil || !strings.Contains(inDirectory.ReplaceAllString(err.Error(), ""), c.one+", and "+c.other+";") || strings.Count(err.Error(), "reaches one candy at two revs") != 1 {
			t.Errorf("%s: %v", name, err)
		}
	}
}
