package main

import (
	"encoding/json"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// resolvedField is a field of a linked node as compact JSON, with its keys sorted.
func resolvedField(t *testing.T, l *projectLink, identity, name string) string {
	t.Helper()
	for _, n := range l.Order {
		if n.Identity != identity {
			continue
		}
		at := field(n.Resolved, name)
		if at == nil {
			return ""
		}
		var value any
		if err := at.Decode(&value); err != nil {
			t.Fatal(err)
		}
		out, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	t.Fatalf("no node %s", identity)
	return ""
}

const defaultsLib = `
base: {source: {url: 'https://example.com/x'}}
tool: {description: d, default: {update_gate: smoke, placement: {priority: tool}}}
`

// TestAFieldTakesTheMostSpecificStep takes one step of the chain away at a time (DESIGN's heading "Defaults").
func TestAFieldTakesTheMostSpecificStep(t *testing.T) {
	steps := []struct{ priority, text string }{
		{"own", "placement: {priority: own}"},
		{"cluster", "default: {placement: {priority: cluster}}"},
		{"box", "default: {placement: {priority: box}}"},
		{"inner", "default: {placement: {priority: inner}}"},
		{"required", "default: {placement: {priority: required}}"},
		{"tool", "lib.tool"},
		{"local", "{placement: {priority: local}}"},
		{"document", "default: {placement: {priority: document}}"},
	}
	for first := range len(steps) + 1 {
		text := func(i int, before string) string {
			if i < first {
				return ""
			}
			return before + steps[i].text
		}
		var local *yaml.Node
		if first <= 6 {
			var doc yaml.Node
			if err := yaml.Unmarshal([]byte(steps[6].text), &doc); err != nil {
				t.Fatal(err)
			}
			local = doc.Content[0]
		}
		root := text(7, "") + "\nkube:\n  cluster:\n    description: d\n    " + text(1, "") + "\n    app: {pod: {description: d, from: web" + text(0, ", ") + "}}\n" +
			"web:\n  description: d\n  from: lib.base\n  require: [needed" + text(5, ", ") + "]\n  part: {description: d" + text(3, ", ") + "}\n  " + text(2, "") + "\n" +
			"needed: {description: d" + text(4, ", ") + "}\n"
		l, _, err := linkedWith(t, root, defaultsLib, local)
		if err != nil {
			t.Fatal(err)
		}
		want := ""
		// The stack has the last required candy nearest, so lib.tool comes before needed.
		order := []int{0, 1, 2, 3, 5, 4, 6, 7}
		for _, i := range order {
			if i >= first {
				want = `{"priority":"` + steps[i].priority + `"}`
				break
			}
		}
		if got := resolvedField(t, l, "kube.app", "placement"); got != want {
			t.Errorf("without the first %d steps: %s, want %s", first, got, want)
		}
	}
}

// TestDefaultsMergeByShape: a map merges per key, a list of named entries by name, any other value is replaced, a null clears, and an
// entry default reaches the written and the covered entries (D-DEF-3, D-DEF-5, D-DEF-6).
func TestDefaultsMergeByShape(t *testing.T) {
	const box = `
web:
  description: d
  from: lib.base
  provide: {endpoint: {page: {port: 80, protocol: http}, api: {port: 81, protocol: http}}}
  mount: {data: {path: /data}, cache: {path: /cache}}
`
	for _, c := range []struct{ name, pod, box, field, want string }{
		{"every declared mount point is mounted", ``, ``, "mount", `{"cache":{},"data":{}}`},
		{"a null clears one entry", `mount: {cache: null}`, ``, "mount", `{"data":{}}`},
		{"a null clears the whole map", `mount: null`, ``, "mount", `{}`},
		{"a mount that is written leaves the others mounted", `mount: {data: {name: shared}}`, ``, "mount", `{"cache":{},"data":{"name":"shared"}}`},
		{"nothing is published unasked", ``, ``, "publish", ``},
		{"an entry default publishes what the box provides", `publish: {default: {port: auto}}`, ``, "publish", `{"api":{"port":"auto"},"page":{"port":"auto"}}`},
		{"an entry keeps what it writes", `publish: {default: {port: auto}, page: {port: 8080}}`, ``, "publish", `{"api":{"port":"auto"},"page":{"port":8080}}`},
		{"the box's entry default fills the pod's entry", `publish: {page: {port: 8080}}`, `default: {publish: {default: {address: 0.0.0.0}}}`, "publish", `{"api":{"address":"0.0.0.0"},"page":{"address":"0.0.0.0","port":8080}}`},
		{"maps merge per key", `placement: {priority: high}`, `default: {placement: {priority: low, namespace: apps}}`, "placement", `{"namespace":"apps","priority":"high"}`},
		{"a null clears a field of a map", `placement: {namespace: null}`, `default: {placement: {priority: low, namespace: apps}}`, "placement", `{"priority":"low"}`},
		{"a list is replaced", `placement: {pull_secret: [a]}`, `default: {placement: {pull_secret: [b, c]}}`, "placement", `{"pull_secret":["a"]}`},
		{"a pod takes no field it cannot write", ``, `default: {placement: {priority: low}}`, "require", ``},
	} {
		pod := "app: {pod: {description: d, from: web, " + c.pod + "}}\n"
		root := pod + box
		if c.box != "" {
			root += "  " + c.box + "\n"
		}
		l, _, err := linkedWith(t, root, defaultsLib, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := resolvedField(t, l, "app", c.field); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// TestAnInstanceTakesItsSource: the source's body is a step of the chain, its inner and beside nodes
// included, and what is bound to the source's identity is not taken (D-DEP-9).
func TestAnInstanceTakesItsSource(t *testing.T) {
	const root = `
app:
  pod:
    description: d
    from: web
    concurrency: 3
    publish: {page: {port: 8080, address: 0.0.0.0}, api: {port: auto}}
    mount: {data: {host: /srv/app}, cache: {name: shared}}
    guest: {local: {description: d, require: [tool]}}
  side: {pod: {description: d, from: web, concurrency: 5}}
copy:
  pod: {description: d, from: app, disposable: true}
  side: {pod: {description: d, from: web, update_gate: smoke}}
again: {pod: {description: d, from: copy}}
web: {description: d, from: lib.base}
tool: {description: d}
check: {description: d, step: [{check: c, command: x, on: {node: again.guest}}]}
`
	l, _, err := linkedWith(t, root, defaultsLib, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ node, field, want string }{
		{"copy", "concurrency", "3"},
		{"copy", "publish", `{"api":{"port":"auto"},"page":{"address":"0.0.0.0"}}`},
		{"copy", "mount", `{"cache":{"name":"shared"},"data":{}}`},
		{"copy.guest", "require", `["tool"]`},
		{"copy.side", "concurrency", "5"},
		{"copy.side", "update_gate", `"smoke"`},
		{"again", "disposable", "true"},
		{"again.guest", "require", `["tool"]`},
		{"again.side", "concurrency", "5"},
		{"again.side", "update_gate", `"smoke"`},
		{"app", "publish", `{"api":{"port":"auto"},"page":{"address":"0.0.0.0","port":8080}}`},
	} {
		if got := resolvedField(t, l, c.node, c.field); got != c.want {
			t.Errorf("%s: %s is %s, want %s", c.node, c.field, got, c.want)
		}
	}
	if _, _, err := linkedWith(t, strings.Replace(root, "side: {pod: {description: d, from: web, update_gate: smoke}}", "guest: {pod: {description: d, from: web}}", 1), defaultsLib, nil); err == nil || !strings.Contains(err.Error(), "copy.guest is a pod, and takes from app.guest (") {
		t.Errorf("a node of another kind stands in for the source's: %v", err)
	}
}

// TestAnInstanceTakesWhatItsSourceWritesInside (D-DEP-9): a node that stands in the source stands in the instance with
// the same fields. What the source writes in it comes after a `default:` of the instance, and before the source's own.
func TestAnInstanceTakesWhatItsSourceWritesInside(t *testing.T) {
	const root = `
web: {description: d, from: lib.base}
one:
  cluster:
    description: d
    default: {concurrency: 1, update_gate: smoke, publish: {page: {port: 5}}}
    app: {pod: {description: d, from: web, concurrency: 5}}
two: {cluster: {description: d, from: one, default: {update_gate: none}}}
three: {cluster: {description: d, from: two, default: {concurrency: 9}, app: {pod: {description: d, from: web, update_gate: smoke}}}}
a: {pod: {description: d, from: web, c: {local: {description: d, tool: {description: a tool, from: lib.base}}}}}
b: {pod: {description: d, from: a}}
box: {pod: {description: d, from: b.c.tool}}
`
	l, _, err := linked(t, root, defaultsLib)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ node, field, want string }{
		{"one.app", "concurrency", "5"},
		{"two.app", "concurrency", "5"},
		{"one.app", "update_gate", `"smoke"`},
		{"two.app", "update_gate", `"none"`},
		{"three.app", "concurrency", "9"},
		{"three.app", "update_gate", `"smoke"`},
		{"one.app", "publish", `{"page":{"port":5}}`},
		{"two.app", "publish", `{"page":{}}`},
		{"b.c.tool", "description", `"a tool"`},
	} {
		if got := resolvedField(t, l, c.node, c.field); got != c.want {
			t.Errorf("%s of %s: %s, want %s", c.field, c.node, got, c.want)
		}
	}
}

// TestATakenNodeStandsInTheProjectOfItsInstance: the document whose `default:` it takes is that one, and not the
// document of its source.
func TestATakenNodeStandsInTheProjectOfItsInstance(t *testing.T) {
	const root = "default: {concurrency: 2}\nmine: {cluster: {description: d, from: lib.theirs}}\n"
	const lib = "default: {concurrency: 3}\nbase: {source: {url: 'https://example.com/x'}}\nweb: {description: d, from: base}\n" +
		"theirs: {cluster: {description: d, app: {pod: {description: d, from: web}}}}\n"
	l, _, err := linked(t, root, lib)
	if err != nil {
		t.Fatal(err)
	}
	if got := resolvedField(t, l, "mine.app", "concurrency"); got != "2" {
		t.Errorf("concurrency of mine.app: %s, want 2", got)
	}
}
