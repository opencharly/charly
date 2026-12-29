package main

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

var treeOf = regexp.MustCompile(`[^ (]+/(charly\.yml)`)

// TestCoreJudgesANodeAndItsStack: a document that breaks a rule core states is refused, naming the node and the
// place, and its neighbour that keeps the rule is not (D-VAL-13, D-VAL-14, D-VAL-15, D-VAL-33).
func TestCoreJudgesANodeAndItsStack(t *testing.T) {
	const web = `src: {source: {url: 'https://example.com/x'}}
api: {description: d, provide: {endpoint: {api: {port: 8080, protocol: http, path: /api}}}}
app: {description: d, from: src, require: [api], provide: {endpoint: {hello: {port: 8080, protocol: http, path: /hello}, admin: {port: 9000}}}}
`
	for name, c := range map[string]struct {
		root string
		want []string // one error each
	}{
		"a need beside a use of another name": {"a: {description: d, need: {env: {A: {}}}, use: {env: {B: {}}}}\n", nil},
		"a need and a use of one name": {"a: {description: d, need: {env: {A: {}}}, use: {env: {A: {}}}}\n",
			[]string{"charly.yml:2: a: names env A under both need: and use:"}},
		"a need taken back for a use, and the other way round": {"a: {description: d, need: {env: {A: null, B: {}}}, use: {env: {A: {}, B: null}}}\n", nil},
		"one address, in the candies of a host": {"a: {description: d, provide: {endpoint: {x: {port: 80}}}}\nrun: {local: {connect: {shell: {}}, require: [a], b: {description: d, provide: {endpoint: {y: {port: 80}}}}}}\n",
			[]string{"charly.yml:2: run: endpoints y (charly.yml:3) and x have the same address"}},
		"one address, in the candies an instance takes and adds": {"plain: {description: d, from: src}\nsrc: {source: {url: 'https://example.com/x'}}\nhost: {pod: {from: plain, in: {local: {b: {description: d, provide: {endpoint: {x: {port: 80}}}}}}}}\nrun: {pod: {from: host, in: {local: {c: {description: d, provide: {endpoint: {y: {port: 80}}}}}}}}\n",
			[]string{"charly.yml:5: run.in: endpoints x (charly.yml:4) and y have the same address"}},
		"one address, in a deployment and its source": {"plain: {description: d, from: src}\nsrc: {source: {url: 'https://example.com/x'}}\nbase: {pod: {from: plain, provide: {endpoint: {x: {port: 80}}}}}\nrun: {pod: {from: base, provide: {endpoint: {y: {port: 80}}}}}\n",
			[]string{"charly.yml:4: run: endpoints y (charly.yml:5) and x have the same address"}},
		"two endpoints whose port nobody wrote": {"a: {description: d, provide: {endpoint: {x: {}, y: {}}}}\n", nil},
		"one account each":                      {"a: {description: d, step: [{run: r, command: c, guard: {test: t}, run_as: redis}], file: {/x: {content: a, scope: user}}}\n", nil},
		"two accounts": {"a: {description: d, step: [{run: r, command: c, guard: {test: t}, scope: user, run_as: redis}], file: {/x: {content: a, scope: user, owner: redis}}}\n",
			[]string{"a: run: r: writes both scope and run_as", "a: file /x: writes both scope and owner"}},
		"endpoints told apart by path": {web, nil},
		"one address, in one candy": {"a: {description: d, provide: {endpoint: {x: {port: 80}, y: {port: 80, transport: tcp}}}}\n",
			[]string{"charly.yml:2: a: endpoints x (charly.yml:2) and y have the same address"}},
		"one address, in one stack and all built on it": {web + "twin: {description: d, provide: {endpoint: {other: {port: 9000}}}}\nboth: {description: d, from: app, require: [twin]}\nmore: {description: d, from: both}\nrun: {pod: {from: more}}\n",
			[]string{"charly.yml:5: both: endpoints admin (charly.yml:4) and other have the same address"}},
		"published": {web + "run: {pod: {from: app, publish: {hello: {port: 80}, api: {port: 80}, admin: {port: auto}}}}\n", nil},
		"one address, its port in two spellings": {"a: {description: d, provide: {endpoint: {x: {port: 80}, y: {port: 0x50}}}}\n",
			[]string{"charly.yml:2: a: endpoints x (charly.yml:2) and y have the same address"}},
		"one guest port in two spellings, at two host ports": {strings.Replace(web, "hello: {port: 8080", "hello: {port: 0x1F90", 1) + "run: {pod: {from: app, publish: {hello: {port: 80}, api: {port: 81}}}}\n",
			[]string{"charly.yml:5: run: publishes hello at 80 and api at 81, and both are port 8080 of the guest"}},
		"one host port in two spellings": {web + "run: {pod: {from: app, publish: {hello: {port: 80}, api: {port: 0x50}}}}\n", nil},
		"published, and not provided": {web + "run: {pod: {from: app, publish: {helo: {port: 80}}}}\n",
			[]string{`charly.yml:5: run: publishes "helo", and its stack provides no such endpoint`}},
		"one guest port at two host ports": {web + "run: {pod: {from: app, publish: {hello: {port: 80}, api: {port: 81}}}}\n",
			[]string{"charly.yml:5: run: publishes hello at 80 and api at 81, and both are port 8080 of the guest"}},
	} {
		l, _, err := linked(t, c.root, "x: {description: d}\n")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		errs := l.rules()
		if len(errs) != len(c.want) {
			t.Errorf("%s: %d errors, want %d: %v", name, len(errs), len(c.want), errors.Join(errs...))
			continue
		}
		for i, want := range c.want {
			if !strings.Contains(treeOf.ReplaceAllString(errs[i].Error(), "$1"), want) {
				t.Errorf("%s: got %v, want %s", name, errs[i], want)
			}
		}
	}
}

// TestANodeNamesACapabilityOnce: two names of one node are one capability (D-VAL-14).
func TestANodeNamesACapabilityOnce(t *testing.T) {
	for wants, want := range map[string]string{
		"need: {harness: {lib.codex: {}}}, use: {harness: {lob.codex: {}}}": "names one harness twice, as lib.codex under need: and as lob.codex under use: (D-VAL-14)",
		"need: {harness: {lib.codex: {}, lob.codex: {}}}":                   "names one harness twice, as lib.codex under need: and as lob.codex under need: (D-VAL-14)",
		"need: {harness: {codex: {}, codex: {}}}":                           "names harness codex twice under need: (D-VAL-14)",
		"need: {harness: {codex: {}}}, use: {harness: {codex: {}}}":         "names harness codex under both need: and use: (D-VAL-14)",
		"need: {harness: {lib.codex: {}, lob.codex: null}}":                 "",
		"need: {harness: {lib.codex: {}}}, use: {harness: {codex: {}}}":     "",
		"need: {env: {A: {}}}, use: {secret: {A: {}}}":                      "",
	} {
		dir := writeTree(t, map[string]string{
			"charly.yml":     "import: {lib: {path: lib}, lob: {path: lib}}\ncodex: {harness: {}}\na: {description: d, " + wants + "}\n",
			"lib/charly.yml": "repo: acme/lib\ncodex: {harness: {}}\n",
		})
		r, err := parsedFrom(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		l, err := r.link(hostStep{kinds: r.Scopes[0].Project.kinds})
		if err != nil {
			t.Fatal(err)
		}
		if errs := l.rules(); len(errs) != min(len(want), 1) || want != "" && !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%s: got %v, want %q", wants, errs, want)
		}
	}
}

// TestADefaultSaysOneStrength (D-VAL-14): a `default:` names a capability under `need:` or under `use:` too.
func TestADefaultSaysOneStrength(t *testing.T) {
	// A type written without a name is a capability too.
	p, _ := loadOf(t, capabilitySource+"run: {pod: {description: d, from: plain, need: {gpu: {}}, use: {gpu: {}}}}\n", "")
	if err := errors.Join(p.rules()...); err == nil || !strings.Contains(err.Error(), "names gpu under both need: and use:") {
		t.Errorf("a type without a name: %v", err)
	}
	const both = "default: {need: {env: {DB: {}}}, use: {env: {DB: {default: y}}}}"
	for where, doc := range map[string]string{
		"a document": both + "\nrun: {pod: {description: d, from: plain}}\n",
		"a candy":    "a: {description: d, " + both + "}\nrun: {pod: {description: d, from: plain}}\n",
	} {
		p, _ := loadOf(t, capabilitySource+doc, "")
		if err := errors.Join(p.rules()...); err == nil || !strings.Contains(err.Error(), "names env DB under both need: and use:") {
			t.Errorf("%s: %v", where, err)
		}
	}
}
