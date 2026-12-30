package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"cuelang.org/go/cue/cuecontext"
	"go.yaml.in/yaml/v4"
)

// parseTestSchema has the names core's document schema has, with a few kinds: candy, a source, a pod
// whose body has two forms, a vm and an agent that stands only inside a node.
const parseTestSchema = `package document
#Candy: {description!: string, step?: [...], module?: string, provide?: {...}, package?: [...], from?: =~"^[a-z]+$", if from != _|_ {platform?: [...string]}}
#Pod: {from!: string, mount?: {...}, config?: {...}} | {connect!: {...}, name?: string}
#NodeAlt: {
	candy:  #Candy
	source: {source!: {url?: string}, description?: string}
	pod: {pod!: #Pod}
	vm: {vm!: {from!: string}}
}
#Document: {repo?: string, import?: {...}, discover?: [...string]}
_deploymentKind: {
	pod: {admit: ["vm", "agent"], beside: ["pod"], drive: ["agent"]}
	vm: {admit: [], beside: ["pod"]}
}
_#InnerNode: {vm: {vm!: {from!: string}}, agent: {agent!: {from!: string}}}
_checkField: {check?: string}
_boundType: {}
_driver: {}
_capabilityType: {}
_driverRow: {}
_verb: {}
_stepAlt: {}
`

func parseTestTable(t *testing.T) kindTable {
	t.Helper()
	ctx := cuecontext.New()
	v := ctx.CompileString(parseTestSchema)
	if v.Err() != nil {
		t.Fatal(v.Err())
	}
	table, err := kindTableOf(ctx, v, ":document")
	if err != nil {
		t.Fatal(err)
	}
	return table
}

func nodeForm(n *documentNode) string {
	s := n.Name + ":" + n.Kind + "["
	for i := 0; i < len(n.Body.Content); i += 2 {
		s += strings.Repeat(" ", min(i, 1)) + n.Body.Content[i].Value
	}
	s += "]"
	for _, c := range n.Inner {
		s += " in(" + nodeForm(c) + ")"
	}
	for _, c := range n.Beside {
		s += " by(" + nodeForm(c) + ")"
	}
	return s
}

// TestParseDocumentSortsFieldsFromNodes covers the rules for a node and its body: the kind word decides
// the kind, a declared field stays in the body, and a node the kind's row admits is taken out of it.
func TestParseDocumentSortsFieldsFromNodes(t *testing.T) {
	table := parseTestTable(t)
	for doc, want := range map[string]string{
		"web:\n  description: d\n  step: []\n":                                      "web:candy[description step]",
		"box:\n  description: d\n  module: m\n  provide: {subcommand: {x: {}}}\n":   "box:candy[description module provide]",
		"a:\n  description: d\n  b: {description: e}\n":                             "a:candy[description] in(b:candy[description])",
		"p:\n  pod:\n    from: x\n    v: {vm: {from: y}}\n":                         "p:pod[from] in(v:vm[from])",
		"p:\n  pod: {from: x}\n  q: {pod: {from: y}}\n":                             "p:pod[from] by(q:pod[from])",
		"p:\n  pod: {from: x}\n  q: {pod: {from: y}, r: {pod: {from: z}}}\n":        "p:pod[from] by(q:pod[from] by(r:pod[from]))",
		"p:\n  pod:\n    connect: {}\n    name: n\n    v: {vm: {from: y}}\n":        "p:pod[connect name] in(v:vm[from])",
		"p:\n  pod: {connect: {}}\n":                                                "p:pod[connect]",
		"p:\n  pod:\n    from: x\n    config: {vm: {a: 1}}\n":                       "p:pod[from config]",
		"p:\n  pod:\n    from: x\n    a: {agent: {from: h}}\n":                      "p:pod[from] in(a:agent[from])",
		"x:\n  description: d\n  b: &b {description: e}\n  c: *b\n":                 "x:candy[description] in(b:candy[description]) in(c:candy[description])",
		"b:\n  description: d\n  platform: [x]\n  from: a\n  c: {description: e}\n": "b:candy[description platform from] in(c:candy[description])",
		"# nothing\n": "",
	} {
		got, err := table.parseDocument("charly.yml", []byte(doc), false)
		if err != nil {
			t.Errorf("%s: %v", doc, err)
			continue
		}
		forms := make([]string, 0, len(got.Nodes))
		for _, n := range got.Nodes {
			forms = append(forms, nodeForm(n))
		}
		if form := strings.Join(forms, "; "); form != want {
			t.Errorf("%s: %s, want %s", doc, form, want)
		}
	}
}

// TestAKindSaysWhichInnerNodesItsDriverDrives (D-DRV-1): core has it from the row, and of a kind that says nothing it
// has nothing.
func TestAKindSaysWhichInnerNodesItsDriverDrives(t *testing.T) {
	kinds := parseTestTable(t).Kinds
	if pod, vm := kinds["pod"].Drive, kinds["vm"].Drive; !slices.Equal(pod, []string{"agent"}) || len(vm) != 0 {
		t.Errorf("a pod's driver drives %v, a vm's %v", pod, vm)
	}
}

// TestParseDocumentRefusals holds each refusal to its file and line, and to the word the author meant.
func TestParseDocumentRefusals(t *testing.T) {
	table := parseTestTable(t)
	for _, c := range []struct {
		doc  string
		want []string
	}{
		{"web:\n  description: d\n  stepp: []\n", []string{`f.yml:3: node "web": "stepp" is no field of the kind candy; the nearest is "step"`}},
		{"b:\n  description: d\n  platform: [x]\n", []string{`f.yml:3: node "b": "platform" is no field of the kind candy`}},
		{"b:\n  description: d\n  platform: [x]\n  from: A B\n", []string{`f.yml:4: node "b": from: `}},
		{"p:\n  pod: {from: x, mounts: {}}\n", []string{`f.yml:2: node "p": "mounts" is no field of the kind pod; the nearest is "mount"`}},
		{"p:\n  pod: {from: x}\n  vm: {from: y}\n", []string{`f.yml:1: node "p": exactly one of: pod, vm`}},
		{"p:\n  pod:\n    from: x\n    s: {source: {}}\n", []string{`f.yml:4: node "s": a source cannot stand inside a pod, which admits vm, agent`}},
		{"p:\n  pod:\n    from: x\n    c: {description: d}\n", []string{`f.yml:4: node "p": "c" is no field of the kind pod`}},
		{"s:\n  source: {}\n  p: {pod: {from: x}}\n", []string{`f.yml:3: node "s": "p" is no field of the kind source`}},
		{"v:\n  vm: {from: x}\n  w: {vm: {from: y}}\n", []string{`f.yml:3: node "w": a vm cannot stand beside a vm, which admits pod`}},
		{"p:\n  pod: x\n", []string{`f.yml:1: node "p": the body of pod is a mapping`}},
		{"a: {description: d}\na: {description: e}\n", []string{`f.yml:2: "a" is already written at line 1`}},
		{"a:\n  description: d\n  description: e\n", []string{`f.yml:3: "description" is already written at line 2`}},
		{"discovr: [x]\n", []string{`f.yml:1: "discovr" is no directive, and a node is a mapping; the nearest is "discover"`}},
		{"- a\n", []string{"f.yml:1: a document is a mapping"}},
		{"[a]: {}\n", []string{"f.yml:1: a key is one word"}},
		{"web: &a {candy: {description: d, x: *a}}\n", []string{"f.yml: ", "L1.", "'a' value contains itself"}},
		{"default: &a {*a : x}\n", []string{"f.yml: ", "L1.", "'a' value contains itself"}},
		{aliasesOfAliases(26), []string{"f.yml: ", "excessive aliasing"}},
		{"a:\n  stepp: []\nb:\n  packag: []\n", []string{`f.yml:2:`, `"step"`, `f.yml:4:`, `"package"`}},
	} {
		_, err := table.parseDocument("f.yml", []byte(c.doc), true)
		if err == nil {
			t.Errorf("%s: accepted", c.doc)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q does not say %q", c.doc, err, w)
			}
		}
	}
}

// aliasesOfAliases is a document of n nodes, each with the one before it in it twice.
func aliasesOfAliases(n int) string {
	doc := "a0: &a0 {description: d}\n"
	for i := 1; i < n; i++ {
		doc += fmt.Sprintf("a%d: &a%d {x: *a%d, y: *a%d}\n", i, i, i-1, i-1)
	}
	return doc
}

// TestParseDocumentDirectives: the root document writes directives, and no other document does.
func TestParseDocumentDirectives(t *testing.T) {
	table := parseTestTable(t)
	doc := []byte("repo: github.com/o/r\nweb: {description: d}\n")
	got, err := table.parseDocument("charly.yml", doc, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Directives["repo"].Value != "github.com/o/r" || len(got.Nodes) != 1 || got.Nodes[0].Line != 2 {
		t.Errorf("directives %v, nodes %v", got.Directives, got.Nodes)
	}
	if _, err := table.parseDocument("inner/charly.yml", doc, false); err == nil || !strings.Contains(err.Error(), `inner/charly.yml:1: "repo" is a directive`) {
		t.Errorf("a directive in another document: %v", err)
	}
}

// TestParseDocumentLeavesTheSource: taking a node out of a body changes the node's own body only.
func TestParseDocumentLeavesTheSource(t *testing.T) {
	table := parseTestTable(t)
	var tree yaml.Node
	if err := yaml.Unmarshal([]byte("description: d\nb: {description: e}\n"), &tree); err != nil {
		t.Fatal(err)
	}
	p := &documentParser{table: table, file: "f.yml"}
	n := p.node(&yaml.Node{Kind: yaml.ScalarNode, Value: "a"}, tree.Content[0])
	if len(p.errs) > 0 || len(n.Body.Content) != 2 || len(tree.Content[0].Content) != 4 {
		t.Errorf("errors %v, body %d, source %d", p.errs, len(n.Body.Content), len(tree.Content[0].Content))
	}
}

// TestATableOfTheWrongFormIsRefused: each table that core reads from its document schema is refused where it has another
// form, and a kind whose row names no `host:` is no machine.
func TestATableOfTheWrongFormIsRefused(t *testing.T) {
	schema := parseTestSchema + "#Need: {env?: {...}}\n"
	table := func(of string) (kindTable, error) {
		ctx := cuecontext.New()
		v := ctx.CompileString(of)
		if v.Err() != nil {
			t.Fatal(v.Err())
		}
		return kindTableOf(ctx, v, ":document")
	}
	for name, c := range map[string][2]string{
		"the bound types":    {"_boundType: {}", "_boundType: 1"},
		"a row of a kind":    {`admit: ["vm", "agent"]`, "admit: 1"},
		"the host of a kind": {`drive: ["agent"]`, `drive: ["agent"], host: 1`},
		"the methods of one": {"_verb: {}", "_verb: {}\n_subsystem: {pod: {method: 1}}"},
	} {
		if _, err := table(strings.Replace(schema, c[0], c[1], 1)); err == nil || !strings.Contains(err.Error(), "document schema: ") {
			t.Errorf("%s: %v", name, err)
		}
	}
	read, err := table(schema)
	if err != nil {
		t.Fatal(err)
	}
	if host := read.Kinds["pod"].host; host != nil {
		t.Errorf("a pod whose row names no host has the host %v", host)
	}
}

// TestOnlyAKeyThatIsAnAliasIsPlaced: every other node of a document with aliases stays as it is written.
func TestOnlyAKeyThatIsAnAliasIsPlaced(t *testing.T) {
	tree, err := readYAML("f.yml", []byte("&k \"q\": &x v\nb: [*x, y, *x]\n*x : c\n"))
	if err != nil {
		t.Fatal(err)
	}
	top := tree.Content[0].Content
	if key := top[0]; key.Anchor != "k" || key.Style != yaml.DoubleQuotedStyle {
		t.Errorf("a key that is no alias: anchor %q, style %d", key.Anchor, key.Style)
	}
	for _, i := range []int{0, 2} {
		if element := top[3].Content[i]; element.Kind != yaml.AliasNode {
			t.Errorf("an element that is an alias: kind %d", element.Kind)
		}
	}
	if key := top[4]; key.Kind != yaml.ScalarNode || key.Value != "v" {
		t.Errorf("a key that is an alias: %d %q", key.Kind, key.Value)
	}
}
