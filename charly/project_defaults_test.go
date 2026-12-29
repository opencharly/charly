package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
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
shared:
  volume: {description: d}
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

// TestABodyHasTheSchemasOwnDefaults: a plugin receives each field no step of the chain gives with the default of
// its definition, in a map entry too, and never one that was written or that has no default (D-DEF-3).
func TestABodyHasTheSchemasOwnDefaults(t *testing.T) {
	l, _, err := linkedWith(t, `
app: {pod: {description: d, from: web, publish: {page: {port: 8080}, api: {address: 0.0.0.0}}}}
web:
  description: d
  from: lib.base
  provide: {endpoint: {page: {port: 80, protocol: http}, api: {port: 81, protocol: http}}}
`, defaultsLib, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range l.Order {
		if n.Identity != "app" {
			continue
		}
		body, err := n.body()
		if err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(body.Value["publish"])
		if err != nil {
			t.Fatal(err)
		}
		if want := `{"api":{"address":"0.0.0.0"},"page":{"address":"127.0.0.1","port":8080}}`; string(got) != want {
			t.Errorf("publish is %s, want %s", got, want)
		}
		if mount, _ := json.Marshal(body.Value["mount"]); string(mount) != `{}` {
			t.Errorf("the box declares no mount point, and mount is %s", mount)
		}
		if _, given := body.Value["placement"]; given {
			t.Errorf("the body has a placement nobody wrote: %v", body.Value)
		}
		return
	}
	t.Fatal("no node app")
}

// TestANullClearsWhatStandsBelowItsStep (D-DEF-5): what a step clears does not come back when a more specific step writes
// the same field, and what that step writes stays.
func TestANullClearsWhatStandsBelowItsStep(t *testing.T) {
	const base = "a: {pod: {description: d, from: web, mount: {data: {writable: false}}, placement: {priority: low, namespace: apps}}}\n" +
		"web: {description: d, from: lib.base, mount: {data: {path: /data}, cache: {path: /cache}}, default: {placement: {pull_secret: [s]}}}\n"
	for _, c := range []struct{ name, middle, own, field, want string }{
		{"a map", "placement: null", "placement: {priority: high}", "placement", `{"priority":"high"}`},
		{"a map that is not written again", "placement: null", "", "placement", ``},
		{"a field of a map", "placement: {namespace: null}", "placement: {priority: high}", "placement", `{"priority":"high","pull_secret":["s"]}`},
		{"an entry", "mount: {data: null}", "mount: {data: {type: bind}}", "mount", `{"cache":{},"data":{"type":"bind"}}`},
		{"an entry, and the entry default fills it", "mount: {data: null, default: {type: bind}}", "mount: {data: {writable: true}}", "mount", `{"cache":{"type":"bind"},"data":{"type":"bind","writable":true}}`},
		{"a map, and the schema's own default of it", "mount: null", "mount: {data: {writable: true}}", "mount", `{"data":{"writable":true}}`},
		{"nothing", "", "placement: {priority: high}", "placement", `{"namespace":"apps","priority":"high","pull_secret":["s"]}`},
	} {
		root := base + "b: {pod: {description: d, from: a, " + c.middle + "}}\nrun: {pod: {description: d, from: b, " + c.own + "}}\n"
		l, _, err := linkedWith(t, root, defaultsLib, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := resolvedField(t, l, "run", c.field); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// TestAReferenceOverANullStaysOne (D-ROLE-8, D-DEF-5): what clears a name in a less specific step leaves the reference
// that the node writes there.
func TestAReferenceOverANullStaysOne(t *testing.T) {
	const web = "shared: {volume: {description: d}}\nweb: {description: d, from: lib.base, mount: {data: {path: /data}}}\n"
	const own = "mount: {data: {name: shared}}"
	for name, c := range map[string]struct{ source, own, local string }{
		"in the source":           {"mount: {data: {name: null}}", own, "{}"},
		"in the local document":   {"", own, "{mount: {data: {name: null}}}"},
		"in the entry default":    {"", "mount: {default: {name: null}, data: {name: shared}}", "{}"},
		"of the map that has it":  {"mount: null", own, "{}"},
		"nowhere, for comparison": {"", own, "{}"},
	} {
		root := web + "b: {pod: {description: d, from: web, " + c.source + "}}\nrun: {pod: {description: d, from: b, " + c.own + "}}\n"
		var local yaml.Node
		if err := yaml.Unmarshal([]byte(c.local), &local); err != nil {
			t.Fatal(err)
		}
		l, _, err := linkedWith(t, root, defaultsLib, local.Content[0])
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		at := slices.IndexFunc(l.Order, func(n *linkedNode) bool { return n.Identity == "run" })
		if !slices.ContainsFunc(l.Order[at].Refs, func(ref nodeReference) bool { return ref.To.Identity == "shared" }) {
			t.Errorf("a null %s: run has the references %v, and none to shared", name, l.Order[at].Refs)
		}
	}
}

// TestANullClearsTheSchemasDefault (D-DEF-5, D-DEF-3): a null the node writes takes away the value a less specific
// step supplied, the schema's own default included, and a field nobody writes keeps it.
func TestANullClearsTheSchemasDefault(t *testing.T) {
	l, _, err := linkedWith(t, `
app: {pod: {description: d, from: web, publish: {page: {port: 8080, address: null}, api: {address: 0.0.0.0}}}}
web:
  description: d
  from: lib.base
  provide: {endpoint: {page: {port: 80, protocol: http}, api: {port: 81, protocol: http}}}
`, defaultsLib, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range l.Order {
		if n.Identity != "app" {
			continue
		}
		body, err := n.body()
		if err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(body.Value["publish"])
		if err != nil {
			t.Fatal(err)
		}
		if want := `{"api":{"address":"0.0.0.0"},"page":{"port":8080}}`; string(got) != want {
			t.Errorf("publish is %s, want %s", got, want)
		}
		return
	}
	t.Fatal("no node app")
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
shared: {volume: {description: d}}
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

// TestANullAtNoFieldIsRefused: a null clears a field or an entry, so at any other key of a node or of a box's
// default it is an error (D-DEF-5).
func TestANullAtNoFieldIsRefused(t *testing.T) {
	for _, c := range []struct{ name, pod, box, refusal string }{
		{"in a node", "placement: {namspace: null}", "", `"namspace" is no field here`},
		{"in the default of a box", "", "default: {placement: {namspace: null}}", `"namspace" is no field here`},
		{"at a key of the default of a box", "", "default: {plcement: null}", `"plcement" is no field here`},
		{"a field of a node", "placement: {namespace: null}", "", ""},
		{"a field of the default of a box", "", "default: {placement: {namespace: null}}", ""},
	} {
		l, _, err := linkedWith(t, "app: {pod: {description: d, from: web, "+c.pod+"}}\nweb: {description: d, from: lib.base, "+c.box+"}\n", defaultsLib, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var errs []error
		for _, n := range l.all {
			if n.Identity == "app" || n.Identity == "web" {
				errs = append(errs, n.judge())
			}
		}
		if err := errors.Join(errs...); (err == nil) != (c.refusal == "") || err != nil && !strings.Contains(err.Error(), c.refusal) {
			t.Errorf("%s: %v, want an error with %q", c.name, err, c.refusal)
		}
	}
}

// TestADocumentsDefaultClearsWithANull: a null in a document's default clears what a less specific step
// supplies, for a field, an entry and a whole map; at a key that is no field it is an error (D-DEF-5).
func TestADocumentsDefaultClearsWithANull(t *testing.T) {
	const nodes = `
app: {pod: {description: d, from: web}}
web: {description: d, from: lib.base, mount: {data: {path: /data}, cache: {path: /cache}}}
`
	for _, c := range []struct{ name, written, field, want, refusal string }{
		{"a field of a map", `{placement: {priority: low, namespace: null}}`, "placement", `{"priority":"low"}`, ""},
		{"an entry", `{mount: {cache: null}}`, "mount", `{"data":{}}`, ""},
		{"a whole map", `{mount: null}`, "mount", `{}`, ""},
		{"a key that is no field", `{plcement: null}`, "placement", "", `"plcement" is no field here`},
		{"a key inside that is no field", `{placement: {namspace: null}}`, "placement", "", `"namspace" is no field here`},
		{"a value of another type", `{placement: {namespace: 7}}`, "placement", "", "default.placement.namespace"},
	} {
		l, p, err := linkedWith(t, "default: "+c.written+nodes, defaultsLib, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		switch err := p.Docs[0].judge(p.kinds); {
		case c.refusal == "" && err != nil:
			t.Errorf("%s is refused: %v", c.name, err)
		case c.refusal != "" && (err == nil || !strings.Contains(err.Error(), c.refusal)):
			t.Errorf("%s: %v, want an error with %s", c.name, err, c.refusal)
		}
		if got := resolvedField(t, l, "app", c.field); c.refusal == "" && got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// TestAStepGivesOnlyWhatTheValueStillTakes: a step whose value has another form is left out alone, and those around it still
// give what they have. A null ends the value it stands at, in a map and in a named element of a list, and no other (D-DEF-5).
func TestAStepGivesOnlyWhatTheValueStillTakes(t *testing.T) {
	form := cuecontext.New().CompileString(`#Pull: {source!: string, to?: string, note?: string} | {command!: string, guard!: string}
#At: {x?: int, y?: int}
#Body: {pull?: #Pull, list?: [...{name!: string, at?: #At, note?: string}], map?: [string]: #At}`).LookupPath(cue.ParsePath("#Body"))
	for _, c := range []struct {
		name  string
		steps []string // most specific first
		want  string
	}{
		{"another form comes last", []string{"pull: {source: a}", "pull: {to: b}", "pull: {command: c, guard: d}"}, `{"pull":{"source":"a","to":"b"}}`},
		{"another form stands between", []string{"pull: {source: a}", "pull: {command: c, guard: d}", "pull: {to: b}"}, `{"pull":{"source":"a","to":"b"}}`},
		{"a null stands between", []string{"pull: {source: a}", "pull: null", "pull: {to: b}"}, `{"pull":{"source":"a"}}`},
		{"a null of a field stands between", []string{"pull: {source: a}", "pull: {to: null}", "pull: {to: b, note: n}"}, `{"pull":{"note":"n","source":"a"}}`},
		{"a null stands in an element of a list", []string{"list: [{name: n, at: {x: 1}}]", "list: [{name: n, at: null}]", "list: [{name: n, at: {y: 2}, note: a}]"}, `{"list":[{"at":{"x":1},"name":"n","note":"a"}]}`},
		{"a null of one entry, and both are one alias", []string{"map: {ka: &v {x: 1}, kb: *v}", "map: {ka: null}", "map: {ka: {y: 2}, kb: {y: 2}}"}, `{"map":{"ka":{"x":1},"kb":{"x":1,"y":2}}}`},
	} {
		var nodes []*linkedNode
		for _, step := range c.steps {
			var body yaml.Node
			if err := yaml.Unmarshal([]byte(step), &body); err != nil {
				t.Fatal(err)
			}
			nodes = append(nodes, &linkedNode{Project: &project{}, documentNode: &documentNode{Body: body.Content[0], forms: []cue.Value{form}}})
		}
		nodes[0].Source = nodes[1:]
		var got any
		if err := (&projectLink{}).withDefaults(nodes[0]).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if raw, err := json.Marshal(got); err != nil || string(raw) != c.want {
			t.Errorf("%s: %s, %v; want %s", c.name, raw, err, c.want)
		}
	}
}

// TestANullInAnOpenValueStays: what an open value holds stays as written, for only its owner knows what a null
// means there; at an entry of a map a null clears (D-DEF-5).
func TestANullInAnOpenValueStays(t *testing.T) {
	form := cuecontext.New().CompileString(`#Open: {...}
#Body: {config?: #Open, section?: [string]: #Open, label?: [string]: string}`).LookupPath(cue.ParsePath("#Body"))
	var body yaml.Node
	const written = "{config: {x: null, y: {z: null}}, section: {a: {k: null}}, label: {c: null, d: e}}"
	if err := yaml.Unmarshal([]byte(written), &body); err != nil {
		t.Fatal(err)
	}
	var got any
	if err := (&projectLink{}).expand(&linkedNode{}, body.Content[0], []cue.Value{form}).Decode(&got); err != nil {
		t.Fatal(err)
	}
	const want = `{"config":{"x":null,"y":{"z":null}},"label":{"d":"e"},"section":{"a":{"k":null}}}`
	if raw, err := json.Marshal(got); err != nil || string(raw) != want {
		t.Errorf("%s, %v; want %s", raw, err, want)
	}
}

// TestAnEntryDefaultMergesAListByName: an entry and the default of its map join the elements of one name (D-DEF-4).
func TestAnEntryDefaultMergesAListByName(t *testing.T) {
	form := cuecontext.New().CompileString(`#Body: {entry?: [string]: {list?: [...{name!: string, a?: int, b?: int}]}}`).LookupPath(cue.ParsePath("#Body"))
	var body yaml.Node
	if err := yaml.Unmarshal([]byte("{entry: {default: {list: [{name: x, b: 2}]}, one: {list: [{name: x, a: 1}]}}}"), &body); err != nil {
		t.Fatal(err)
	}
	var got any
	if err := (&projectLink{}).expand(&linkedNode{}, body.Content[0], []cue.Value{form}).Decode(&got); err != nil {
		t.Fatal(err)
	}
	const want = `{"entry":{"one":{"list":[{"a":1,"b":2,"name":"x"}]}}}`
	if raw, err := json.Marshal(got); err != nil || string(raw) != want {
		t.Errorf("%s, %v; want %s", raw, err, want)
	}
}

// TestAMisspelledFieldOfAnEntryDefaultIsRefused (D-DEF-4): also where an entry stands beside the default.
func TestAMisspelledFieldOfAnEntryDefaultIsRefused(t *testing.T) {
	const web = "w: {description: d, from: src, provide: {endpoint: {http: {port: 80, protocol: http}}}, use: {env: {DB: {}}}}\n"
	for field, written := range map[string]string{
		"prot": "publish: {default: {prot: 8080}, http: {}}",
		"watt": "need: {env: {default: {watt: 3}, DB: {}}}",
		"wat":  "use: {env: {default: {wat: 3}, DB: {default: y}}}",
	} {
		p, _ := loadOf(t, capabilitySource+web+"app: {pod: {description: d, from: w, "+written+"}}\n", "")
		var errs []error
		for _, n := range p.Order {
			errs = append(errs, n.judge())
		}
		if err := errors.Join(errs...); err == nil || !strings.Contains(err.Error(), "\""+field+"\" is no field here") {
			t.Errorf("%s: %v", written, err)
		}
	}
}
