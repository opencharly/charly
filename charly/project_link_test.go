package main

import (
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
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
	r, err := parsedFrom(dir, nil)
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
	return r, r.parse()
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
		`charly.yml:2: a: "b" names no node: `:                                                       "a: {description: d, from: b}\n",
		`charly.yml:2: a: "base" names no node: `:                                                    "a: {description: d, from: base}\n",
		`charly.yml:2: a: "lib.bas" names no node: `:                                                 "a: {description: d, from: lib.bas}\n",
		`charly.yml:2: a: "lib" is a namespace and names no node of it`:                              "a: {description: d, from: lib}\n",
		`charly.yml:2: a: "b" is of the kind candy, and this field names source or box or pod or vm`: "a: {description: d, from: b}\nb: {description: d}\n",
		`charly.yml:2: a: "b" is of the kind box, and this field names candy`:                        "a: {description: d, require: [b]}\nb: {description: d, from: lib.base}\n",
		`charly.yml:2: a: "b" is of the kind candy, and this field names harness`:                    "a: {description: d, need: {harness: {b: {}}}}\nb: {description: d}\n",
		`charly.yml:2: "lib" is a namespace of `:                                                     "lib: {description: d}\n",
		`the references form a circle: a (`:                                                          "a: {description: d, require: [b]}\nb: {description: d, require: [a]}\n",
		"charly.yml:2: a: \"@github.com/o/kit:v1\" is a repository, and a reference names a node":    "a: {description: d, require: ['@github.com/o/kit:v1']}\n",
		`charly.yml:3) -> a (`: "a: {description: d, require: [b]}\nb: {description: d, require: [a]}\n",
	} {
		if _, _, err := linked(t, root, lib); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

// TestLinkRefusesAnInstanceOfItself (D-VAL-3): it would take the nodes inside its source without end.
func TestLinkRefusesAnInstanceOfItself(t *testing.T) {
	const lib, web = "base: {source: {url: 'https://example.com/x'}}\n", "web: {description: d, from: lib.base}\n"
	for want, root := range map[string]string{
		"app app.side app": "app: {pod: {description: d, from: web, side: {pod: {description: d, from: app}}}}\n",
		"a b a":            "a: {pod: {description: d, from: b}}\nb: {pod: {description: d, from: a}}\n",
		"a a.x b b.y a":    "a: {pod: {description: d, from: web, x: {pod: {description: d, from: b}}}}\nb: {pod: {description: d, from: web, y: {pod: {description: d, from: a}}}}\n",
	} {
		_, _, err := linked(t, web+root, lib)
		if err == nil {
			t.Errorf("%s: accepted", root)
			continue
		}
		circle, _ := strings.CutPrefix(err.Error(), "the references form a circle: ")
		if got := regexp.MustCompile(` \([^)]*:\d+\)( ->)?`).ReplaceAllString(circle, ""); got != want {
			t.Errorf("want the circle %q, got %v", want, err)
		}
	}
}

// TestAnInstanceTakesTheNodesOfItsSource (D-DEP-9), those that source takes from its own included, however the
// nodes reach each other and in whatever order they are written.
func TestAnInstanceTakesTheNodesOfItsSource(t *testing.T) {
	const lib, web = "base: {source: {url: 'https://example.com/x'}}\n", "web: {description: d, from: lib.base}\n"
	for _, c := range []struct {
		nodes []string
		want  map[string]string // a taken node and the one it stands in for
	}{
		{[]string{
			"p: {pod: {description: d, from: s}}\n",
			"s: {pod: {description: d, from: web, n: {pod: {description: d, from: q.a}}}}\n",
			"q: {pod: {description: d, from: tt}}\n",
			"tt: {pod: {description: d, from: web, a: {pod: {description: d, from: web, k: {pod: {description: d, from: web, concurrency: 5}}}}, b: {pod: {description: d, from: p}}}}\n",
		}, map[string]string{"s.n.k": "q.a.k", "p.n.k": "s.n.k", "tt.b.n.k": "p.n.k", "q.a.k": "tt.a.k", "q.b.n.k": "tt.b.n.k"}},
		{[]string{
			"a: {pod: {description: d, from: web, c: {pod: {description: d, from: b.x}}, x: {pod: {description: d, from: web, k: {pod: {description: d, from: web, concurrency: 5}}}}}}\n",
			"b: {pod: {description: d, from: a}}\n",
		}, map[string]string{"a.c.k": "b.x.k", "b.c.k": "a.c.k", "b.x.k": "a.x.k"}},
		{[]string{
			"s: {pod: {description: d, from: s.x.y, x: {pod: {description: d, from: t, y: {pod: {description: d, from: web, k: {pod: {description: d, from: web, concurrency: 5}}}}}}}}\n",
			"t: {pod: {description: d, from: web}}\n",
		}, map[string]string{"s.k": "s.x.y.k"}},
		{[]string{
			"c: {pod: {description: d, from: b, x: {pod: {description: d, from: web}}}}\n",
			"b: {pod: {description: d, from: a}}\n",
			"a: {pod: {description: d, from: web, x: {pod: {description: d, from: web, k: {pod: {description: d, from: web, concurrency: 5}}}}}}\n",
			"r: {pod: {description: d, from: c.x.k}}\n",
		}, map[string]string{"c.x.k": "b.x.k", "b.x.k": "a.x.k", "r": "c.x.k"}},
	} {
		for range c.nodes {
			c.nodes = append(c.nodes[1:], c.nodes[0])
			backward := slices.Clone(c.nodes)
			slices.Reverse(backward)
			for _, nodes := range [][]string{c.nodes, backward} {
				l, p, err := linked(t, web+strings.Join(nodes, ""), lib)
				if err != nil {
					t.Fatalf("%v\n%s", err, nodes)
				}
				got := map[string]string{}
				for _, n := range l.all {
					if _, ok := c.want[n.Identity]; !ok || n.Project != p {
						continue
					}
					if got[n.Identity] = n.Origin.Identity; field(n.Resolved, "concurrency") == nil {
						t.Errorf("%s has no concurrency", n.Identity)
					}
				}
				if !maps.Equal(got, c.want) {
					t.Errorf("got  %v\nwant %v\nof %s", got, c.want, nodes)
				}
			}
		}
	}
}
