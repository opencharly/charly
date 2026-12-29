package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"go.yaml.in/yaml/v4"
)

const judgedSchema = `
#Entry: {at?: string}
#Judged: {
	description?: string
	port?:        int & >0 & <65536
	origin?:      {oci!: string, tag?: string} | {disk!: string, size?: string}
	place?:       [...({path!: string} | {url!: string, sha256?: string})]
	entry?:       {[string]: {role!: "a" | "b"}}
	word?:        "one" | "two"
	size?:        {percent!: int} | {least?: int, most?: int}
	show?:        *["one", "two"] | [...("one" | "two")]
	step?:        [...{run!: string, guard!: string}]
	mounts?:      *{default: {}} | {[=~"^[a-z]+$"]: #Entry}
}
`

func judgedErrors(t *testing.T, body string) string {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	ctx := cuecontext.New()
	forms, err := bodyForms(ctx.CompileString(judgedSchema).LookupPath(cue.ParsePath("#Judged")))
	if err != nil {
		t.Fatal(err)
	}
	j := schemaJudge{ctx: ctx, file: "charly.yml", name: "web"}
	j.value(doc.Content[0], forms, "")
	out := make([]string, 0, len(j.errs))
	for _, err := range j.errs {
		out = append(out, err.Error())
	}
	return strings.Join(out, "\n")
}

// TestAValueIsJudgedByTheAlternativeItIsWrittenAs: a refusal names the line and the part at fault, and
// never an alternative the author did not choose (D-LOAD-5).
func TestAValueIsJudgedByTheAlternativeItIsWrittenAs(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"right":                                 {"port: 80\norigin: {disk: d, size: 1G}\nplace: [{path: /a}, {url: u}]\nentry: {x: {role: a}}\nword: two\n", ""},
		"a wrong value":                         {"description: d\nport: 70000\n", "charly.yml:2: web: port: invalid value 70000 (out of bound <65536)"},
		"an unknown field":                      {"prot: 80\n", `charly.yml:1: web: "prot" is no field here`},
		"no tag":                                {"origin: {size: 1G}\n", "charly.yml:1: web: origin: exactly one of: disk, oci"},
		"two tags":                              {"origin:\n  oci: a\n  disk: b\n", "charly.yml:2: web: origin: exactly one of: disk, oci"},
		"another tag's field":                   {"origin:\n  oci: a\n  size: 1G\n", `charly.yml:3: web: origin: "size" is no field here`},
		"in a list":                             {"place:\n  - path: /a\n  - url: 3\n", "charly.yml:3: web: place[1].url: conflicting values"},
		"in a named entry":                      {"entry:\n  x: {role: a}\n  y: {role: c}\n", "charly.yml:3: web: entry.y.role: "},
		"a missing field":                       {"entry:\n  x: {}\n", `charly.yml:2: web: entry.x: "role" is missing`},
		"a missing field in a list":             {"step:\n  - run: a\n", `charly.yml:2: web: step[0]: "guard" is missing`},
		"a missing field later in a list":       {"step:\n  - {run: a, guard: b}\n  - run: c\n", `charly.yml:3: web: step[1]: "guard" is missing`},
		"a wrong word in a list with a default": {"show:\n- one\n- three\n", "charly.yml:3: web: show[1]: is none of: one, two"},
		"a wrong word":                          {"word: three\n", "charly.yml:1: web: word: is none of: one, two"},
		"the form with no tag":                  {"size: {most: 3}\n", ""},
		"its wrong value":                       {"size: {most: big}\n", "charly.yml:1: web: size.most: conflicting values"},
		"of no form":                            {"size: {medium: 3}\n", "charly.yml:1: web: size: write percent, or a field of the form without it: least, most"},
		"a named entry's unknown field":         {"mounts: {data: {sise: 1}}\n", `charly.yml:1: web: mounts.data: "sise" is no field here`},
		"a mapping":                             {"port: {a: 1}\n", "charly.yml:1: web: port: is a mapping, where none can be"},
		"a list":                                {"port: [1]\n", "charly.yml:1: web: port: is a list, where none can be"},
		"a single value":                        {"place: /a\n", "charly.yml:1: web: place: is a single value, where only a list can be"},
	} {
		got := judgedErrors(t, c.body)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) || strings.Contains(got, "\n") {
			t.Errorf("%s:\n got %s\nwant %s", name, got, c.want)
		}
	}
}

// TestANodeIsNamedAndPlacedAsTheSchemaLetsIt: a name is one the schema has where the node stands, and a kind
// without a form for the top of a document stands inside another node only (D-SCH-6, D-NEST-6).
func TestANodeIsNamedAndPlacedAsTheSchemaLetsIt(t *testing.T) {
	for root, want := range map[string]string{
		"web: {description: d}\n":     "",
		"Web: {description: d}\n":     `charly.yml:2: Web: "Web" cannot name a node here`,
		"a_b: {description: d}\n":     `charly.yml:2: a_b: "a_b" cannot name a node here`,
		"pod: {description: d}\n":     `charly.yml:2: pod: "pod" cannot name a node here`,
		"check-x: {description: d}\n": `charly.yml:2: check-x: "check-x" cannot name a node here`,
		"a: {pod: {description: d, from: x, part: {local: {description: d}}}}\n":     "",
		"a: {pod: {description: d, from: x, Part: {local: {}}}}\n":                   `charly.yml:2: a.Part: "Part" cannot name a node here`,
		"a: {pod: {description: d, from: x, inlet: {inlet: {}}}}\n":                  `charly.yml:2: a.inlet: "inlet" cannot name a node here`,
		"a: {pod: {description: d, from: x, part: {inlet: {description: d}}}}\n":     "",
		"a: {description: d, helper: {description: e, deeper: {description: f}}}\n":  "",
		"a: {description: d, a_b: {description: e}}\n":                               `charly.yml:2: a.a_b: "a_b" cannot name a node here`,
		"a: {description: d, helper: {description: e, from: x}}\n":                   `charly.yml:2: a.helper: "from" is no field here`,
		"a: {description: d, from: x, platform: [amd64]}\n":                          "",
		"a:\n  description: d\n  from: x\n  platform: [mips]\n":                      "charly.yml:5: a: platform[0]: is none of: amd64, arm64",
		"a: {pod: {description: d, from: x, platform: {local: {description: d}}}}\n": "",
		"a: {pod: {description: d, from: x, connect: {local: {description: d}}}}\n":  `charly.yml:2: a.connect: "connect" cannot name a node here`,
		"a: {source: {oci: x, description: d}}\n":                                    "",
		"a: {source: {url: 'https://example.com/a', oci: x}}\n":                      "charly.yml:2: a: exactly one of: oci, url",
		"a: {source: {description: d, oci: x, url: 'https://example.com/a'}}\n":      "charly.yml:2: a: exactly one of: oci, url",
		"a: {source: {description: d}}\n":                                            "charly.yml:2: a: exactly one of: oci, url",
		"part: {inlet: {}}\n":                                                        "charly.yml:2: part: a node of the kind inlet stands inside another node only",
	} {
		l, _, err := linked(t, root+"x: {description: d, from: lib.y}\n", "y: {source: {url: 'https://example.com/y'}}\n")
		if err != nil {
			t.Errorf("%s%v", root, err)
			continue
		}
		var said []string
		for _, n := range l.all {
			if err := errors.Join(n.judgeName(), n.judge()); err != nil {
				said = append(said, err.Error())
			}
		}
		if got := strings.Join(said, "\n"); (got == "") != (want == "") || !strings.Contains(got, want) {
			t.Errorf("%s got  %s\nwant %s", root, got, want)
		}
	}
}

// TestOnlyAMapOfEntriesLosesItsDefault: `default` is an entry default where a map covers declarations (D-DEF-6), and a
// field like any other elsewhere.
func TestOnlyAMapOfEntriesLosesItsDefault(t *testing.T) {
	ctx := cuecontext.New()
	shape := ctx.CompileString(`{knob?: {default?: int, turn: *1 | int}, env?: {[string]: int} @covers(declare=env)}`)
	var value yaml.Node
	if err := yaml.Unmarshal([]byte("{knob: {default: 5}, env: {A: 1, default: 2}}"), &value); err != nil {
		t.Fatal(err)
	}
	full, err := completedBy(ctx, []cue.Value{shape}, value.Content[0])
	if got := fmt.Sprint(full); err != nil || got != "map[env:map[A:1] knob:map[default:5 turn:1]]" {
		t.Errorf("%s, error %v", got, err)
	}
}
