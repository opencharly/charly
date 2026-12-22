package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// linked loads the documents as one project, with lib as the project of the namespace lib, and links it.
func linked(t *testing.T, root, lib string) (*projectLink, *project, error) {
	t.Helper()
	return linkedWith(t, root, lib, nil)
}

// linkedWith gives the chain the `default:` of a local document as well.
func linkedWith(t *testing.T, root, lib string, local *yaml.Node) (*projectLink, *project, error) {
	t.Helper()
	dir := writeTree(t, map[string]string{"charly.yml": "import: {lib: {path: lib}}\n" + root, "lib/charly.yml": lib})
	r, err := parsedFrom(dir, func(repo, at string) (string, string, error) {
		trees := map[string]map[string]string{
			"github.com/example/kit":  {"charly.yml": "discover: [candy]\n", "candy/kit/charly.yml": "kit: {description: d, require: ['@github.com/example/more:v1']}\n"},
			"github.com/example/more": {"charly.yml": "more: {description: d}\nmore-box: {description: d, from: src}\nsrc: {source: {url: 'https://example.com/x'}}\n"},
			"github.com/example/two":  {"charly.yml": "one: {description: d}\ntwo: {description: d}\n"},
		}
		if trees[repo] == nil {
			return "", "", fmt.Errorf("%s has no tag %q", repo, at)
		}
		return writeTree(t, trees[repo]), pluginKey(repo, "v1"), nil
	})
	if err != nil {
		return nil, nil, err
	}
	p := r.Scopes[0].Project
	l, err := r.link(local)
	return l, p, err
}

// parsedFrom reads, registers and parses the project in dir.
func parsedFrom(dir string, fetch projectFetch) (*projectRegistry, error) {
	r, err := openProject(dir, filepath.Join(dir, "none.yml"), schemaBuiltins(), repoSource{}, fetch)
	if err != nil {
		return nil, err
	}
	return r.parsed()
}

// TestLinkConnectsEveryReference: a reference is found in a field, a list, a step and the keys of a
// need, and resolves to a node of its own project, inside another node or in an import (D-REF-1,
// D-REF-6). Each node comes after those it references.
func TestLinkConnectsEveryReference(t *testing.T) {
	l, p, err := linked(t, `
app:
  pod:
    description: d
    from: web
    guest: {local: {description: d, require: [tool.part, lib.tool]}}
web:
  description: d
  from: lib.base
  require: [tool]
  need: {harness: {codex: {}}}
  step:
    - {check: c, command: x, on: {node: app.guest}}
codex: {harness: {}}
tool:
  description: d
  part: {description: d}
`, "base: {description: d, from: root}\nroot: {source: {url: 'https://example.com/x'}}\ntool: {description: d}\n")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	place := map[*linkedNode]int{}
	for i, n := range l.Order {
		place[n] = i
	}
	for _, n := range l.Order {
		for _, ref := range n.Refs {
			if ref.To.Project != p {
				got = append(got, fmt.Sprintf("%s:%d -> lib/%s", n.Identity, ref.Line, ref.To.Identity))
			} else {
				got = append(got, fmt.Sprintf("%s:%d -> %s", n.Identity, ref.Line, ref.To.Identity))
			}
			if place[ref.To] >= place[n] {
				t.Errorf("%s comes before %s, which it references", n.Identity, ref.To.Identity)
			}
		}
	}
	slices.Sort(got)
	want := []string{
		"app.guest:7 -> lib/tool", "app.guest:7 -> tool.part", "app:6 -> web",
		"base:1 -> lib/root", "web:10 -> lib/base", "web:11 -> tool", "web:12 -> codex", "web:14 -> app.guest",
	}
	if p.Imports["lib"].Key == p.Key {
		t.Fatal("lib is a project of its own")
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if n := len(l.Order); n != 9 {
		t.Errorf("%d nodes are in order, want 9", n)
	}
}

// TestLinkRefusesAReferenceThatFails names the document, the line, the node and what is wrong
// (D-VAL-2, D-VAL-3, D-VAL-4).
func TestLinkRefusesAReferenceThatFails(t *testing.T) {
	const lib = "base: {source: {url: 'https://example.com/x'}}\n"
	for want, root := range map[string]string{
		`charly.yml:2: a: "b" names no node: `:                                         "a: {description: d, from: b}\n",
		`charly.yml:2: a: "base" names no node: `:                                      "a: {description: d, from: base}\n",
		`charly.yml:2: a: "lib.bas" names no node: `:                                   "a: {description: d, from: lib.bas}\n",
		`charly.yml:2: a: "lib" is a namespace and names no node of it`:                "a: {description: d, from: lib}\n",
		`charly.yml:2: a: "b" is a candy, and this field names a source, box, pod, vm`: "a: {description: d, from: b}\nb: {description: d}\n",
		`charly.yml:2: a: "b" is a box, and this field names a candy`:                  "a: {description: d, require: [b]}\nb: {description: d, from: lib.base}\n",
		`charly.yml:2: a: "b" is a candy, and this field names a harness`:              "a: {description: d, need: {harness: {b: {}}}}\nb: {description: d}\n",
		`charly.yml:2: "lib" is a namespace of `:                                       "lib: {description: d}\n",
		`the references form a circle: a (`:                                            "a: {description: d, require: [b]}\nb: {description: d, require: [a]}\n",
		`charly.yml:3) -> a (`:                                                         "a: {description: d, require: [b]}\nb: {description: d, require: [a]}\n",
	} {
		if _, _, err := linked(t, root, lib); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

// TestARequiredRepositoryIsItsCandy: a `require:` names a repository by its reference and means the one
// candy it holds (D-VAL-24). The repository is a project of the load, once, whatever tags name it.
func TestARequiredRepositoryIsItsCandy(t *testing.T) {
	l, p, err := linked(t, "a: {description: d, require: [b, '@github.com/example/kit:v1', '@github.com/example/kit:latest']}\nb: {description: d}\n", "x: {description: d}\n")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range l.Order {
		for _, ref := range n.Refs {
			got = append(got, n.Identity+" -> "+ref.To.Project.Key+" "+ref.To.Identity)
		}
	}
	slices.Sort(got)
	want := []string{"a -> " + p.Key + " b", "a -> github.com/example/kit@v1 kit", "a -> github.com/example/kit@v1 kit", "kit -> github.com/example/more@v1 more", "more-box -> github.com/example/more@v1 src"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	for want, root := range map[string]string{
		`charly.yml:2: a: "@github.com/example/two:v1" names a repository of 2 candies, not one (one, two)`: "a: {description: d, require: ['@github.com/example/two:v1']}\n",
		`charly.yml:2: a: github.com/example/none has no tag "v1"`:                                          "a: {description: d, require: ['@github.com/example/none:v1']}\n",
	} {
		if _, _, err := linked(t, root, "x: {description: d}\n"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}
