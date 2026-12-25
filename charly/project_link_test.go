package main

import (
	"fmt"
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

// TestLinkRefusesAnInstanceOfItself (D-VAL-3): it would take the nodes inside its source without end. What is wrong
// elsewhere is reported too.
func TestLinkRefusesAnInstanceOfItself(t *testing.T) {
	const lib, web = "base: {source: {url: 'https://example.com/x'}}\n", "web: {description: d, from: lib.base}\n"
	for root, want := range map[string]string{
		"app: {pod: {description: d, from: web, side: {pod: {description: d, from: app}}}}\n": "charly.yml:3: app.side.side takes the nodes of app.side, in which it stands, without end (D-VAL-3)",
		"a: {pod: {description: d, from: b}}\nb: {pod: {description: d, from: a}}\n":          "the references form a circle: a (charly.yml:3) -> b (charly.yml:4) -> a (charly.yml:3)",
		"a: {pod: {description: d, from: a}}\n":                                               "the references form a circle: a (charly.yml:3) -> a (charly.yml:3)",
		"a: {pod: {description: d, from: web, x: {pod: {description: d, from: b}}}}\nb: {pod: {description: d, from: web, y: {pod: {description: d, from: a}}}}\n": "charly.yml:3: a.x.y.x takes the nodes of a.x, in which it stands, without end (D-VAL-3)\ncharly.yml:4: b.y.x.y takes the nodes of b.y, in which it stands, without end (D-VAL-3)",
		// The c of q has an m only while w has none, and w is that m.
		"w: {pod: {description: d, from: q.c.m}}\nq: {pod: {description: d, from: p.n}}\np: {pod: {description: d, from: w, n: {pod: {description: d, from: r}}}}\nr: {pod: {description: d, from: web, c: {pod: {description: d, from: f}}}}\nf: {pod: {description: d, from: web, m: {pod: {description: d, from: web, n: {pod: {description: d, from: web, c: {pod: {description: d, from: web}}}}}}}}\n": "charly.yml:4: q: the node its `from:` names is there only when it is not (D-VAL-3)\ncharly.yml:3: w: \"q.c.m\" names no node: ",
	} {
		_, _, err := linked(t, web+root+"other: {description: d, from: nowhere}\n", lib)
		if err == nil {
			t.Errorf("%s: accepted", root)
			continue
		}
		got, elsewhere, _ := strings.Cut(regexp.MustCompile(`/\S*/`).ReplaceAllString(err.Error(), ""), "\ncharly.yml:"+fmt.Sprint(3+strings.Count(root, "\n"))+": other: ")
		if !strings.HasPrefix(got, want) || !strings.HasPrefix(elsewhere, `"nowhere" names no node`) {
			t.Errorf("got  %v\nwant %s, and that nowhere names no node", err, want)
		}
	}
}

// TestAnInstanceTakesTheNodesOfItsSource (D-DEP-9), those that source takes from its own included, however the
// nodes reach each other and in whatever order they are written.
func TestAnInstanceTakesTheNodesOfItsSource(t *testing.T) {
	const lib, web = "base: {source: {url: 'https://example.com/x'}}\n", "web: {description: d, from: lib.base}\n"
	pod := func(from string, inner ...string) string {
		return "{pod: {" + strings.Join(append([]string{"description: d", "from: " + from}, inner...), ", ") + "}}"
	}
	five := pod("web", "concurrency: 5")
	for _, c := range []struct {
		nodes []string
		want  map[string]string // the written nodes a node takes from, nearest first, and its concurrency
	}{
		{[]string{"p: " + pod("s"), "s: " + pod("web", "n: "+pod("q.a")), "q: " + pod("tt"), "tt: " + pod("web", "a: "+pod("web", "k: "+five), "b: "+pod("p"))},
			map[string]string{"p.n": "s.n tt.a", "s.n.k": "tt.a.k=5", "p.n.k": "tt.a.k=5", "tt.b.n.k": "tt.a.k=5", "q.a.k": "tt.a.k=5", "q.b.n.k": "tt.a.k=5"}},
		{[]string{"a: " + pod("web", "c: "+pod("b.x"), "x: "+pod("web", "k: "+five)), "b: " + pod("a")},
			map[string]string{"a.c.k": "a.x.k=5", "b.c.k": "a.x.k=5", "b.x.k": "a.x.k=5"}},
		{[]string{"c: " + pod("b", "x: "+pod("web")), "b: " + pod("a"), "a: " + pod("web", "x: "+pod("web", "k: "+five)), "r: " + pod("c.x.k")},
			map[string]string{"c.x": "a.x", "c.x.k": "a.x.k=5", "r": "a.x.k=5"}},
		// An instance of a node inside itself, and two that reach into each other, end all the same.
		{[]string{"s: " + pod("s.x.y", "x: "+pod("t")), "t: " + pod("web", "y: "+pod("web", "k: "+five))},
			map[string]string{"s": "t.y", "s.k": "t.y.k=5", "s.x": "t", "s.x.y.k": "t.y.k=5"}},
		{[]string{"a: " + pod("b.k"), "b: " + pod("a", "k: "+five)},
			map[string]string{"a": "b.k=5", "b": "a b.k=5", "b.k": "=5"}},
		{[]string{"a: " + pod("web", "x: "+pod("b.y")), "b: " + pod("a.x", "y: "+five)},
			map[string]string{"a.x": "b.y=5", "b": "a.x b.y=5", "b.y": "=5"}},
		{[]string{"b: " + pod("b.x.k", "x: "+pod("web", "k: "+pod("a.k"))), "a: " + pod("web", "k: "+pod("web", "x: "+five))},
			map[string]string{"b": "b.x.k a.k", "b.x": "a.k.x=5", "b.x.k.x": "a.k.x=5"}},
		// One that is an instance of its own takes from both, and nothing its source has replaced by that.
		{[]string{"p: " + pod("s", "n: "+pod("z")), "s: " + pod("web", "n: "+pod("w")), "z: " + pod("web", "k: "+five), "w: " + pod("web", "gone: "+five)},
			map[string]string{"p.n": "s.n z", "p.n.k": "z.k=5", "p.n.gone": ""}},
	} {
		for range c.nodes {
			c.nodes = append(c.nodes[1:], c.nodes[0])
			backward := slices.Clone(c.nodes)
			slices.Reverse(backward)
			for _, nodes := range [][]string{c.nodes, backward} {
				l, p, err := linked(t, web+strings.Join(nodes, "\n")+"\n", lib)
				if err != nil {
					t.Errorf("%v\n%s", err, nodes)
					continue
				}
				got := map[string]string{}
				for _, n := range l.all {
					if n.Project != p {
						continue
					}
					var below []string
					for _, b := range n.Below {
						below = append(below, b.Identity)
					}
					got[n.Identity] = strings.Join(below, " ")
					if five := field(n.Resolved, "concurrency"); five != nil {
						got[n.Identity] += "=" + five.Value
					}
				}
				for name, want := range c.want {
					if got[name] != want {
						t.Errorf("%s takes from %q, want %q, of %s", name, got[name], want, nodes)
					}
				}
			}
		}
	}
}
