package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/opencharly/charly/charly/internal/stage"
	"github.com/opencharly/spec/spec"
)

const capabilitySource = "src: {source: {url: 'https://example.com/x'}}\nplain: {description: d, from: src}\n"

// TestADeploymentHasTheNeedsAndUsesOfItsStack: what a deployment, its box and their candies need and use, each bound
// by the one provide the deployment sees, or left to its driver, its default or its type's owner (D-CAP-3, D-CAP-4,
// D-CAP-6, D-NEST-7).
func TestADeploymentHasTheNeedsAndUsesOfItsStack(t *testing.T) {
	const needs = "web: {description: d, from: src, need: {env: {DB: {}}}}\n"
	const gives = "db: {description: d, from: src, provide: {env: {DB: {value: x}}}}\n"
	const bound = `{"need":{"type":"env","name":"DB","config":{}},"provide":{"node":"db","config":{"value":"x"}},"deployment":"%s"}`
	const engine = `"device":{"fuse":{},"tun":{}},"isolation":{"userns":{}}`
	for _, c := range []struct{ name, doc, lib, of, bind, need, use, without string }{
		{name: "a candy of the box provides it", of: "run",
			doc:  "db: {description: d, provide: {env: {DB: {value: x}}}}\nweb: {description: d, from: src, require: [db], need: {env: {DB: {}}}}\nrun: {pod: {from: web}}\n",
			bind: bound},
		{name: "a deployment around it provides it", of: "run.in", doc: needs + gives + "run: {pod: {from: db, in: {pod: {from: web}}}}\n", bind: bound},
		{name: "two deployments out", of: "run.mid.in", doc: needs + gives + "run: {pod: {from: db, mid: {pod: {from: plain, in: {pod: {from: web}}}}}}\n", bind: bound},
		{name: "the node it stands beside provides it", of: "run.side", doc: needs + gives + "run: {pod: {from: db}, side: {pod: {from: web}}}\n", bind: bound},
		{name: "another one beside the same node", of: "run.side", doc: needs + gives + "run: {pod: {from: plain}, side: {pod: {from: web}}, other: {pod: {from: db}}}\n", bind: bound},
		{name: "a node beside it provides it", of: "run", doc: needs + gives + "run: {pod: {from: web}, side: {pod: {from: db}}}\n", bind: bound},
		{name: "one that stands beside another provides its own", of: "run.side", doc: gives + "run: {pod: {from: plain}, side: {pod: {from: db, need: {env: {DB: {}}}}}}\n", bind: bound},
		{name: "one inside a node beside does not see past that", of: "run.side.in", without: "env DB of run.side.in",
			doc: gives + "run: {pod: {from: db}, side: {pod: {from: plain, in: {pod: {from: plain, use: {env: {DB: {}}}}}}}}\n"},
		{name: "a use without a provide takes its default", of: "run", doc: "run: {pod: {from: plain, use: {env: {DB: {default: y}}}}}\n",
			bind: `{"need":{"type":"env","name":"DB","config":{"default":"y"}},"deployment":"run"}`},
		{name: "a name that is a node's too, of a type that names none", of: "run", doc: "db: {description: d, from: src}\nrun: {pod: {from: db, use: {env: {db: {default: y}}}}}\n",
			bind: `{"need":{"type":"env","name":"db","config":{"default":"y"}},"deployment":"run"}`},
		{name: "a use without either goes without", of: "run", doc: "run: {pod: {from: plain, use: {env: {DB: {}}}}}\n", without: "env DB of run"},
		{name: "the box's use goes without", of: "run", doc: "web: {description: d, from: src, use: {env: {DB: {}}}}\nrun: {pod: {from: web}}\n", without: "env DB of web"},
		{name: "two provides that nothing asks for", of: "run", doc: gives + "run: {pod: {from: db, provide: {env: {DB: {value: y}}}}}\n"},
		{name: "two defaults, and a provide", of: "run",
			doc:  "a: {description: d, use: {env: {DB: {default: z}}}}\ndb: {description: d, from: src, require: [a], provide: {env: {DB: {value: x}}}}\nrun: {pod: {from: db, use: {env: {DB: {default: y}}}, in: {pod: {from: plain}}}}\n",
			bind: `{"need":{"type":"env","name":"DB","config":{"default":"z"}},"provide":{"node":"db","config":{"value":"x"}},"deployment":"run"}`,
			need: `{` + engine + `}`},
		{name: "a secret is its driver's", of: "run", doc: "run: {pod: {from: plain, need: {secret: {token: {}}}}}\n",
			bind: `{"need":{"type":"secret","name":"token","config":{}},"deployment":"run"}`},
		{name: "a harness is the node it names", of: "run", doc: "codex: {harness: {}}\nrun: {pod: {from: plain, need: {harness: {codex: {}}}}}\n",
			bind: `{"need":{"type":"harness","name":"codex","config":{}},"provide":{"node":"codex","config":{}},"deployment":"run"}`},
		{name: "a harness that two projects name", of: "run", lib: "codex: {harness: {}}\na: {description: d, need: {harness: {codex: {}}}}\n",
			doc:  "web: {description: d, from: src, require: [lib.a], need: {harness: {lib.codex: {}}}}\nrun: {pod: {from: web}}\n",
			bind: `{"need":{"type":"harness","name":"lib.codex","config":{}},"provide":{"node":"lib.codex","config":{}},"deployment":"run"}`},
		{name: "the driver grants the others", of: "run", doc: "a: {description: d, from: src, use: {outbound: {internet: {}}, device: {kvm: {}}}}\nrun: {pod: {from: a, need: {device: {kvm: {}}}}}\n",
			need: `{"device":{"kvm":{}}}`, use: `{"outbound":{"internet":{}}}`},
		{name: "a parameter is chosen at build", of: "run", doc: "a: {description: d, from: src, need: {parameter: {size: {description: d, one_of: [s, l]}}}}\nrun: {pod: {from: a}}\n"},
		{name: "core answers for its own rows", of: "run", doc: "a: {description: d, from: src, need: {host: {transition: {}}}}\nrun: {pod: {from: a}}\n"},
		{name: "a pod inside", of: "run", doc: "run: {pod: {from: plain, in: {pod: {from: plain}}}}\n", need: `{` + engine + `}`},
		{name: "a pod inside, and what it needs written", of: "run", doc: "run: {pod: {from: plain, need: {device: {fuse: {exclusive: true}}}, in: {pod: {from: plain}}}}\n",
			need: `{"device":{"fuse":{"exclusive":true},"tun":{}},"isolation":{"userns":{}}}`},
		{name: "a pod beside", of: "run", doc: "run: {pod: {from: plain}, side: {pod: {from: plain}}}\n"},
		{name: "a cluster on a host", of: "run", doc: "run: {local: {connect: {shell: {}}, in: {kubernetes: {}}}}\n"},
		{name: "a pod in a cluster, which its driver drives", of: "run", doc: "run: {kubernetes: {in: {pod: {from: plain}}}}\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, _ := loadOf(t, capabilitySource+c.doc, c.lib)
			var d stage.Deployment
			without, err := p.capabilitiesOf(p.named[spec.Ref(c.of)], &d)
			if err != nil {
				t.Fatal(err)
			}
			bind, left := make([]string, 0, len(d.Bind)), make([]string, 0, len(without))
			for _, b := range d.Bind {
				if want := spec.Key("type:" + b.Input.Need.Type); b.Key != want {
					t.Errorf("the request goes to %s, want %s", b.Key, want)
				}
				bind = append(bind, jsonOf(t, b.Input))
			}
			for _, w := range without {
				left = append(left, w.Type+" "+w.Name+" of "+w.Entry.By.Identity)
			}
			for _, got := range [][3]string{
				{"bind", strings.Join(bind, "\n"), strings.ReplaceAll(c.bind, "%s", c.of)},
				{"need", jsonOf(t, d.Need), orEmpty(c.need)}, {"use", jsonOf(t, d.Use), orEmpty(c.use)},
				{"without", strings.Join(left, "\n"), c.without},
			} {
				if got[1] != got[2] {
					t.Errorf("%s:\n%s\nwant\n%s", got[0], got[1], got[2])
				}
			}
		})
	}
}

// TestAnInnerNodesNeedNamesThatNode: an error about it leads to the node that adds it (D-NEST-7).
func TestAnInnerNodesNeedNamesThatNode(t *testing.T) {
	p, _ := loadOf(t, capabilitySource+"run: {pod: {from: plain, in: {pod: {from: plain}}}}\n", "")
	needs := p.named["run"].innerNeeds()
	if len(needs) != 3 {
		t.Errorf("%d needs, want 3: %v", len(needs), needs)
	}
	for c, e := range needs {
		if got := e.String(); !strings.HasPrefix(got, "run.in (") || !strings.HasSuffix(got, "charly.yml:4) in run") {
			t.Errorf("the need %s %s is of %s", c.Type, c.Name, got)
		}
	}
}

func orEmpty(s string) string {
	if s == "" {
		return "{}"
	}
	return s
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestTheLoadRefusesACapabilityNoOneProvideBinds: an unbound need, two provides, and two entries that say different
// things are errors that name the nodes (D-CAP-3).
func TestTheLoadRefusesACapabilityNoOneProvideBinds(t *testing.T) {
	const web = "web: {description: d, from: src, require: [a], need: {env: {DB: {}}}}\nrun: {pod: {from: web}}\n"
	for _, c := range []struct {
		name, doc string
		want      []string
	}{
		{"no provide", "a: {description: d}\n" + web, []string{"run: no node provides the env DB, which web (", " in run needs"}},
		{"only a node inside it provides it", "a: {description: d, need: {env: {DB: {}}}}\ndb: {description: d, from: src, provide: {env: {DB: {value: x}}}}\nweb: {description: d, from: src, require: [a]}\nrun: {pod: {from: web, in: {pod: {from: db}}}}\n",
			[]string{"run: no node provides the env DB, which a ("}},
		{"a need of what another uses", "a: {description: d, use: {env: {DB: {default: y}}}}\n" + web, []string{"run: no node provides the env DB, which web ("}},
		{"two provides", "a: {description: d, provide: {env: {DB: {value: x}}}}\n" + strings.Replace(web, "from: web", "from: web, provide: {env: {DB: {value: y}}}", 1),
			[]string{"run: two nodes it sees provide the env DB: a (", ", and run ("}},
		{"two provides and two defaults", "a: {description: d, provide: {env: {DB: {value: x}}}, use: {env: {DB: {default: y}}}}\nweb: {description: d, from: src, require: [a], use: {env: {DB: {default: z}}}}\nrun: {pod: {from: web, provide: {env: {DB: {value: y}}}}}\n",
			[]string{"run: two nodes it sees provide the env DB: a (", ", and run ("}},
		{"two defaults", "a: {description: d, use: {env: {DB: {default: y}}}}\nweb: {description: d, from: src, require: [a], use: {env: {DB: {default: z}}}}\nrun: {pod: {from: web}}\n",
			[]string{"run: a (", " and web (", " say different things of the env DB"}},
		{"two defaults of what another needs", "a: {description: d, use: {env: {DB: {default: y}}}}\nb: {description: d, use: {env: {DB: {default: z}}}}\nweb: {description: d, from: src, require: [a, b], need: {env: {DB: {}}}}\nrun: {pod: {from: web}}\n",
			[]string{"run: no node provides the env DB, which web (", "run: a (", " and b (", " say different things of the env DB"}},
		{"two protocols, one provided", "a: {description: d, provide: {endpoint: {q: {port: 1, protocol: http}}}, use: {endpoint: {q: {protocol: http}}}}\nweb: {description: d, from: src, require: [a], use: {endpoint: {q: {protocol: mcp}}}}\nrun: {pod: {from: web}}\n",
			[]string{"run: a (", " and web (", " say different things of the endpoint q"}},
		{"two sizes", "web: {description: d, from: src, need: {memory: {ram: {size: 2G}}}}\nrun: {pod: {from: web, need: {memory: {ram: {size: 4G}}}}}\n",
			[]string{"run: web (", ":3) in run and run (", ":4) say different things of the memory ram"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, err := stackedLink(t, capabilitySource+c.doc, nil)
			if err != nil {
				t.Fatal(err)
			}
			said := fmt.Sprint(errors.Join(l.rules()...))
			for _, want := range c.want {
				if !strings.Contains(said, want) {
					t.Errorf("it says %q, want %q", said, want)
				}
			}
			if n, want := strings.Count(said, "D-CAP-3"), strings.Count(strings.Join(c.want, ""), "run: "); n != want {
				t.Errorf("%d errors, want %d: %s", n, want, said)
			}
		})
	}
}
