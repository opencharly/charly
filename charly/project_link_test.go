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
	dir := writeTree(t, map[string]string{"charly.yml": "import: {lib: {path: lib}}\n" + root, "lib/charly.yml": lib + "\nrepo: acme/lib\n"})
	r, err := parsedFrom(dir, nil)
	if err != nil {
		return nil, nil, err
	}
	p := r.Scopes[0].Project
	l, err := r.link(hostStep{body: local, kinds: r.Scopes[0].Project.kinds})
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
		"app.guest:7 -> lib/tool", "app.guest:7 -> tool.part", "app:12 -> codex", "app:6 -> web",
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

// TestAMountMayNameAVolumeToCome (D-VOL-2): only a name without a dot may name no node yet, and only in a mount.
func TestAMountMayNameAVolumeToCome(t *testing.T) {
	const lib, box = "data: {volume: {description: d}}\n", "web: {description: d, from: lib.base, mount: {m: {path: /m}}}\nstore: {volume: {description: d}}\n"
	for name, want := range map[string]string{
		"store": "", "lib.data": "", "later": "",
		"web":       `"web" is of the kind box, and this field names volume`,
		"lib":       `"lib" is a namespace and names no node of it`,
		"lib.later": `"lib.later" names no node: `,
		"web.later": `"web.later" names no node: `,
	} {
		_, _, err := linked(t, "app: {pod: {description: d, from: web, mount: {m: {name: "+name+"}}}}\n"+box, lib+"base: {source: {url: 'https://example.com/x'}}\n")
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: want %q, got %v", name, want, err)
		}
	}
	const from = `"later" names no node: `
	if _, _, err := linked(t, "more: {volume: {description: d, from: later}}\n", lib); err == nil || !strings.Contains(err.Error(), from) {
		t.Errorf("the source of a volume: want %q, got %v", from, err)
	}
}

// TestLinkRefusesAnInstanceOfItself (D-VAL-3): it would take the nodes inside its source without end. What is wrong
// elsewhere is reported too.
func TestLinkRefusesAnInstanceOfItself(t *testing.T) {
	const lib, web = "base: {source: {url: 'https://example.com/x'}}\n", "web: {description: d, from: lib.base}\n"
	pod := func(from string, inner ...string) string {
		return "{pod: {" + strings.Join(append([]string{"description: d", "from: " + from}, inner...), ", ") + "}}"
	}
	// Each of the pods holds an instance of every other one.
	each := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	all := make([]string, 0, len(each))
	for _, name := range each {
		inner := make([]string, 0, len(each))
		for _, other := range each {
			if other != name {
				inner = append(inner, "in-"+other+": "+pod(other))
			}
		}
		all = append(all, name+": "+pod("web", inner...))
	}
	for _, c := range []struct {
		nodes []string
		want  string // the errors, without that of the node other; a * stands for the rest of a line
	}{
		{[]string{"app: " + pod("web", "side: "+pod("app")), "b: " + pod("app"), "c: " + pod("b")},
			"an instance would hold itself without end (D-VAL-3): app.side (charly.yml:3) -> app.side (charly.yml:3)"},
		{[]string{"a: " + pod("b"), "b: " + pod("a"), "c: " + pod("a")},
			"the references form a circle: a (charly.yml:3) -> b (charly.yml:4) -> a (charly.yml:3)"},
		{[]string{"c: " + pod("a"), "a: " + pod("b"), "b: " + pod("a")},
			"the references form a circle: a (charly.yml:4) -> b (charly.yml:5) -> a (charly.yml:4)"},
		{[]string{"a: " + pod("a")},
			"the references form a circle: a (charly.yml:3) -> a (charly.yml:3)"},
		{[]string{"x: " + pod("x.y.y", "y: "+pod("x", "y: "+pod("web"))), "b: " + pod("x.y"), "z: " + pod("web", "k: "+pod("b.y.y"))},
			"the references form a circle: x.y (charly.yml:3) -> x (charly.yml:3) -> x.y (charly.yml:3)"},
		{[]string{"z: " + pod("p.n"), "p: " + pod("s", "n: {pod: {description: d}}"), "s: " + pod("web", "n: "+pod("z"))},
			"the references form a circle: z (charly.yml:3) -> s.n (charly.yml:5) -> z (charly.yml:3)"},
		{[]string{"a: " + pod("web", "x: "+pod("b")), "b: " + pod("web", "y: "+pod("a"))},
			"an instance would hold itself without end (D-VAL-3): a.x (charly.yml:3) -> b.y (charly.yml:4) -> a.x (charly.yml:3)"},
		{[]string{"a: " + pod("web", "x: "+pod("web", "x: "+pod("a.x", "x: "+pod("a"))))},
			"an instance would hold itself without end (D-VAL-3): *"},
		{all, "an instance would hold itself without end (D-VAL-3): *"},
		// The c of q has an m only while w has none, and w is that m. The nodes v and u only follow q, and
		// p has the node that y names only while w has an answer.
		{[]string{"w: " + pod("q.c.m"), "q: " + pod("p.n"), "p: " + pod("w", "n: "+pod("r")), "r: " + pod("web", "c: "+pod("f")),
			"f: " + pod("web", "m: "+pod("web", "n: "+pod("web", "c: "+pod("web")), "only: "+pod("web"))), "y: " + pod("p.only"), "v: " + pod("q"), "u: " + pod("v")},
			"what the `from:` of these nodes names depends on itself (D-VAL-3): w (charly.yml:3), q (charly.yml:4), p (charly.yml:5)"},
		{[]string{"s: " + pod("web", "n: {local: {description: d}}"), "q: " + pod("s", "n: "+pod("web")), "p: " + pod("q"), "p2: " + pod("p")},
			"charly.yml:4: q.n is a pod, and takes from s.n (charly.yml:3), a local"},
	} {
		root := strings.Join(c.nodes, "\n") + "\nother: {description: d, from: nowhere}\n"
		_, _, err := linked(t, web+root, lib)
		if err == nil {
			t.Errorf("%s: accepted", root)
			continue
		}
		lines := strings.Split(regexp.MustCompile(`/[^ ()]*/`).ReplaceAllString(err.Error(), ""), "\n")
		other := lines[len(lines)-1]
		if !strings.HasPrefix(other, fmt.Sprintf(`charly.yml:%d: other: "nowhere" names no node`, 3+len(c.nodes))) {
			t.Errorf("%s: it does not say that nowhere names no node: %v", root, err)
		}
		if len(lines) > len(c.nodes)+1 {
			t.Fatalf("%d errors of %d nodes", len(lines), len(c.nodes))
		}
		for _, line := range lines[:len(lines)-1] {
			if start, any := strings.CutSuffix(c.want, "*"); line != c.want && (!any || !strings.HasPrefix(line, start)) {
				t.Errorf("got  %s\nwant %s", line, c.want)
			}
		}
		if !strings.HasSuffix(c.want, "*") && len(lines) != 2 {
			t.Errorf("not one error for one mistake: %v", err)
		}
	}
}

// TestAReferenceThroughACircleIsNotMissing: what stands behind a circle is unknown, so only the circle is an error.
func TestAReferenceThroughACircleIsNotMissing(t *testing.T) {
	const root = `
web: {description: d, from: lib.base}
a: {pod: {description: d, from: web, x: {pod: {description: d, from: a}}, y: {pod: {description: d, from: a.x.y}}}}
c: {pod: {description: d, from: a.x.y}}
d: {pod: {description: d, from: c.x.y.y.x}}
`
	_, _, err := linked(t, root, "base: {source: {url: 'https://example.com/x'}}\n")
	if err == nil || !strings.Contains(err.Error(), "the references form a circle: a.y") || strings.Contains(err.Error(), "names no node") {
		t.Errorf("%v", err)
	}
}

// TestAllCirclesAreReported: every circle is reported, in whatever order the document writes the nodes. A node whose
// `from:` has no answer is not reported as a circle.
func TestAllCirclesAreReported(t *testing.T) {
	const lib = "base: {source: {url: 'https://example.com/x'}}\n"
	const web = "web: {description: d, from: lib.base}\n"
	a := "a: {pod: {description: d, from: a, x: {pod: {description: d, from: b}}}}\n"
	b := "b: {pod: {description: d, from: b.x, x: {pod: {description: d, from: a}}}}\n"
	for _, root := range []string{web + a + b, web + b + a} {
		if _, _, err := linked(t, root, lib); err == nil || strings.Count(err.Error(), "the references form a circle: ") != 2 {
			t.Errorf("not both circles: %v", err)
		}
	}
	open := web + `
w: {pod: {description: d, from: q.c.m}}
q: {pod: {description: d, from: p.n}}
p: {pod: {description: d, from: w, n: {pod: {description: d, from: r}}, x: {pod: {description: d, from: q.x}}, k: {pod: {description: d, from: b.y}}}}
r: {pod: {description: d, from: web, c: {pod: {description: d, from: f}}}}
f:
  pod:
    description: d
    from: web
    m: {pod: {description: d, from: web, n: {pod: {description: d, from: web, c: {pod: {description: d, from: web}}}}, x: {pod: {description: d, from: b.x.y}}}}
a: {pod: {description: d, from: b}}
b:
  pod:
    description: d
    from: p
    x: {pod: {description: d, from: b.x, y: {pod: {description: d, from: b.x}}}}
    y: {pod: {description: d, from: web, x: {pod: {description: d, from: web}}, y: {pod: {description: d, from: web}}}}
    k: {pod: {description: d, from: web}}
`
	if _, _, err := linked(t, open, lib); err == nil || !strings.Contains(err.Error(), "depends on itself") || strings.Contains(err.Error(), "circle: f.m.x ") {
		t.Errorf("a false circle: %v", err)
	}
}

// TestACircleMakesNoFalseKind: a node in an instance is still known by what it is made of.
func TestACircleMakesNoFalseKind(t *testing.T) {
	const root = `
web: {description: d, from: lib.base}
a: {pod: {description: d, from: web, c: {local: {description: d, cc: {description: d, from: lib.base}}}}}
b: {pod: {description: d, from: a, c: {local: {description: d, cc: {description: e}}}}}
r: {pod: {description: d, from: b.c.cc}}
`
	const lib = "base: {source: {url: 'https://example.com/x'}}\n"
	if _, _, err := linked(t, root, lib); err != nil {
		t.Errorf("%v", err)
	}
	if _, _, err := linked(t, root+"g: {pod: {description: d, from: g}}\n", lib); err == nil || strings.Contains(err.Error(), "is of the kind") {
		t.Errorf("%v", err)
	}
}

// TestACircleIsNoOpenQuestion: a node that takes from one inside it is reported as a circle, and not as a `from:`
// without an answer.
func TestACircleIsNoOpenQuestion(t *testing.T) {
	const root = `
web: {description: d, from: lib.base}
a: {pod: {description: d, from: web, y: {pod: {description: d, from: a.y.y, y: {pod: {description: d, from: a}}, k: {pod: {description: d, from: web}}}}}}
`
	_, _, err := linked(t, root, "base: {source: {url: 'https://example.com/x'}}\n")
	if err == nil || !strings.HasPrefix(err.Error(), "the references form a circle: a.y ") || strings.Contains(err.Error(), "depends on itself") {
		t.Errorf("%v", err)
	}
}

// TestACircleHidesNoOtherFault: a node in a circle has its other faults reported, and a circle stands beside nodes without
// an answer.
func TestACircleHidesNoOtherFault(t *testing.T) {
	const root = `
web: {description: d, from: lib.base}
w: {pod: {description: d, from: q.c.m}}
q: {pod: {description: d, from: p.n}}
p: {pod: {description: d, from: w, n: {pod: {description: d, from: r}}}}
r: {pod: {description: d, from: web, c: {pod: {description: d, from: f}}}}
f:
  pod:
    description: d
    from: web
    m:
      pod:
        description: d
        from: web
        n: {pod: {description: d, from: web, c: {pod: {description: d, from: web}}}}
        k: {pod: {description: d, from: y}}
        l: {pod: {description: d, from: z}}
# y and z are in a circle only while w has an answer, and only while it has none.
y: {pod: {description: d, from: p.k}}
z: {pod: {description: d, from: q.c.m.l}}
g: {pod: {description: d, from: h}}
h: {pod: {description: d, from: g, step: [{check: c, command: x, on: {node: nowhere}}]}}
`
	_, _, err := linked(t, root, "base: {source: {url: 'https://example.com/x'}}\n")
	for _, want := range []string{"what the `from:` of these nodes names depends on itself (D-VAL-3): w ", "the references form a circle: g ", `h: "nowhere" names no node`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v\nwant %s", err, want)
		}
	}
	if err != nil && strings.Count(err.Error(), "\n") != 2 {
		t.Errorf("not three errors: %v", err)
	}
}

// TestANameLeadsIntoTheInstance (D-DEP-9): what an instance took from its source is a node of the instance, and a
// reference to it names that one and not the node of the source.
func TestANameLeadsIntoTheInstance(t *testing.T) {
	l, p, err := linked(t, "web: {description: d, from: lib.base}\ns: {pod: {description: d, from: web, n: {pod: {description: d, from: web}}}}\np: {pod: {description: d, from: s}}\nr: {pod: {description: d, from: p.n}}\n", "base: {source: {url: 'https://example.com/x'}}\n")
	if err != nil {
		t.Fatal(err)
	}
	nodes := l.Nodes[p]
	if got, want := l.targets[field(nodes["r"].Body, "from")], nodes["p"].Placed["n"]; want == nil || got != want || got == nodes["s"].Placed["n"] {
		t.Errorf("p.n names %p, want %p", got, want)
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
		// A node that is reached twice is taken from once.
		{[]string{"p: " + pod("s", "n: "+pod("s.n")), "s: " + pod("web", "n: "+five)},
			map[string]string{"p.n": "s.n=5"}},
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
					for _, b := range n.below() {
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
