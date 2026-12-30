package main

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"cuelang.org/go/cue"
	"github.com/opencharly/spec/spec"
)

// schemaPlugin is a plugin repository with the schema body, its CUE module at the root.
func schemaPlugin(name, body string, keys ...spec.Key) wordPlugin {
	return wordPlugin{Label: "plugin-" + name, Keys: keys, Tree: fstest.MapFS{
		"charly.yml":              {},
		"cue.mod/module.cue":      {Data: []byte("module: \"github.com/opencharly/plugin-" + name + "\"\nlanguage: version: \"v0.18.0\"\ndeps: \"github.com/opencharly/spec@v0\": v: \"v0.0.0\"\n")},
		"schema/" + name + ".cue": {Data: []byte("package schema\n\nimport \"github.com/opencharly/spec/schema\"\n\n" + body + "\n_text: schema.#Text\n")},
	}}
}

func schemaScope() []wordPlugin {
	return []wordPlugin{
		schemaPlugin("candy", `#CandyFields: {description!: schema.#Text, module?: schema.#Module, require?: schema.#RefSet @ref(candy), step?: [...schema.#Step], need?: schema.#Need, use?: schema.#Use, provide?: schema.#Provide, mount?: {[schema.#Name]: {path!: schema.#GuestPath}}, file?: {[schema.#AbsPath]: schema.#File}, default?: schema.#NodeDefault}
#Candy: {
	#CandyFields...
	from?: schema.#Ref @ref(source, box, pod, vm)
	if from != _|_ {#BoxFields...}
	[schema.#InnerCandyName]: #InnerCandy
}
#InnerCandy: {#CandyFields..., [schema.#InnerCandyName]: #InnerCandy}
#BoxFields: {platform?: [...("amd64" | "arm64")], build_with?: {[schema.#Name]: schema.#Ref} @ref(candy)}
#ContentFields: {require?: schema.#RefSet @ref(candy)}
`, "kind:candy"),
		schemaPlugin("command", "#CommandCheck: schema.#Text\n#CommandSubcommand: {args!: [...string]}\n", "verb:command", "subcommand:command"),
		schemaPlugin("kernel", "#KernelParamCheck: {name!: schema.#Text}\n#StatusCheck: {}\n", "verb:kernel_param"),
		schemaPlugin("source", "#Source: or([for _, a in #SourceAlt {a}])\n#SourceAlt: {url: {url!: schema.#Url, description?: string}, oci: {oci!: string, description?: string}}\n", "kind:source"),
		schemaPlugin("harness", "#Harness: {}\n", "kind:harness"),
		schemaPlugin("doc", "#Doc: {landing?: schema.#Text}\n", "kind:doc"),
		schemaPlugin("pod", `#PodKind: {create: {schema.#MachineFields...}, top: ["create"], admit: ["pod", "local", "inlet"], beside: ["pod"], host: schema.#EngineHost}
`, "kind:pod"),
		schemaPlugin("inlet", "#InletKind: {create: {}, admit: []}\n", "kind:inlet"),
		schemaPlugin("cluster", `#ClusterKind: {create: {from?: schema.#Ref @ref(cluster), default?: schema.#NodeDefault}, top: ["create"], admit: ["pod", "inlet"], drive: ["pod"]}
`, "kind:cluster"),
		schemaPlugin("kubernetes", `#KubernetesKind: {create: {}, top: ["create"], admit: ["pod"], drive: ["pod"], host: schema.#EngineHost}
`, "kind:kubernetes"),
		schemaPlugin("local", `#LocalKind: {create: {install_opt?: schema.#Text}, connect: ["shell"], top: ["connect"], admit: ["candy", "kubernetes"], content: true, connect_create: true}
#LampDriverDriver: {}
`, "kind:local", "driver:lamp_driver"),
		schemaPlugin("volume", "#VolumeKind: {create: #VolumeFields, top: [\"create\"]}\n#VolumeFields: {description!: schema.#Text, from?: schema.#Ref @ref(source, box, volume)}\n", "kind:volume"),
		schemaPlugin("lamp", "#LampType: {key: schema.#Name, need: {watt!: int}, use: {watt?: int}, provide: {watt!: int}, lease: true}\n#GlowCheck: {lit!: bool}\n", "type:lamp", "verb:glow"),
	}
}

// TestTheDocumentSchemaHoldsAScopesWords: the words a document may write are those of the plugins of its
// scope, in every place a word stands (D-PAT-2, D-SCH-12).
func TestTheDocumentSchemaHoldsAScopesWords(t *testing.T) {
	schema, err := composeDocumentSchema(schemaScope())
	if err != nil {
		t.Fatal(err)
	}
	if drive := schema.Kinds.Kinds["cluster"].Drive; !slices.Equal(drive, []string{"pod"}) {
		t.Errorf("the driver of a cluster drives %v inside it, want what its row says", drive)
	}
	at := func(path cue.Path, node string) error {
		alternative := schema.Instance.Value.LookupPath(path)
		if err := alternative.Err(); err != nil {
			return err
		}
		return alternative.Unify(schema.Instance.Ctx.CompileString(node)).Validate(cue.Concrete(true))
	}
	step := func(s string) string { return `{description: "d", step: [` + s + `]}` }
	for _, c := range []struct {
		kind, node string
		ok         bool
	}{
		{"candy", `{description: "d", from: "fedora"}`, true},
		{"candy", step(`{run: "r", command: "true", guard: creates: "/t"}`), true},
		{"candy", step(`{check: "c", command: "true"}`), true},
		{"candy", step(`{check: "c", command: "true", phase: "artifact"}`), true},
		{"candy", step(`{check: "c", kernel_param: name: "x"}`), true},
		{"candy", step(`{check: "c", kernel_param: nam: "x"}`), false},
		{"candy", step(`{check: "c", glow: lit: true}`), true},
		{"candy", step(`{check: "c", glow: lit: true, phase: "artifact"}`), false},
		{"candy", step(`{check: "c", file: path: "/x"}`), false},
		{"candy", step(`{check: "c"}`), false},
		{"candy", step(`{check: "c", command: "true", glow: lit: true}`), false},
		{"candy", `{description: "d", need: lamp: desk: watt: 5}`, true},
		{"candy", `{description: "d", need: lamp: desk: {watt: 5, exclusive: true}}`, true},
		{"candy", `{description: "d", need: lamp: desk: {}}`, false},
		{"candy", `{description: "d", need: gpu: amd: {}}`, true},
		{"candy", `{description: "d", need: torch: desk: {}}`, false},
		{"candy", `{description: "d", provide: lamp: desk: watt: 5}`, true},
		{"doc", `{doc: landing: "README.md"}`, true},
		{"doc", `{doc: land: "README.md"}`, false},
		{"pod", `{pod: {description: "d", from: "web"}}`, true},
		{"pod", `{pod: {description: "d"}}`, false},
		{"pod", `{pod: {description: "d", from: "web", require: ["a"]}}`, false},
		{"pod", `{pod: {description: "d", from: "web", step: [{check: "c", command: "true", phase: "artifact"}]}}`, false},
		{"local", `{local: {description: "d", connect: shell: {}, require: ["a"], install_opt: "x"}}`, true},
		{"local", `{local: {description: "d"}}`, false},
		{"vm", `{vm: {description: "d"}}`, false},
	} {
		if err := at(cue.ParsePath("#NodeAlt."+c.kind), c.node); (err == nil) != c.ok {
			t.Errorf("%s %s: accepted=%v, want %v: %v", c.kind, c.node, err == nil, c.ok, err)
		}
	}
	doc, err := schema.Kinds.parseDocument("charly.yml", []byte("web:\n  pod:\n    description: d\n    from: box\n    host: {local: {description: d}}\n  db: {pod: {description: d, from: box}}\nbox: {description: d}\n"), true)
	if err != nil {
		t.Fatal(err)
	}
	if got := nodeForm(doc.Nodes[0]) + "; " + nodeForm(doc.Nodes[1]); got != "web:pod[description from] in(host:local[description]) by(db:pod[description from]); box:candy[description]" {
		t.Error(got)
	}
}

// TestANamespacedWordIsWrittenWithItsNamespace: the plugin defines the word, the project the namespace
// it writes it under (D-PLUG-7).
func TestANamespacedWordIsWrittenWithItsNamespace(t *testing.T) {
	strata := schemaPlugin("strata", "#StatusCheck: {}\n", "verb:strata.status")
	schema, err := composeDocumentSchema(append(schemaScope(), strata))
	if err != nil {
		t.Fatal(err)
	}
	for node, ok := range map[string]bool{`{check: "c", "strata.status": {}}`: true, `{check: "c", status: {}}`: false} {
		err := schema.Instance.Value.LookupPath(cue.ParsePath("#Step")).Unify(schema.Instance.Ctx.CompileString(node)).Validate(cue.Concrete(true))
		if (err == nil) != ok {
			t.Errorf("%s: %v", node, err)
		}
	}
}

// TestTheFieldsOfACandyNameNoInnerCandy: those a box alone has are among them (D-CANDY-1, D-CANDY-2).
func TestTheFieldsOfACandyNameNoInnerCandy(t *testing.T) {
	schema, err := composeDocumentSchema(schemaScope())
	if err != nil {
		t.Fatal(err)
	}
	name := schema.Instance.Value.LookupPath(cue.ParsePath("#InnerCandyName"))
	for word, ok := range map[string]bool{"helper": true, "description": false, "platform": false, "from": false, "pod": false, "source": false} {
		if err := name.Unify(schema.Instance.Ctx.Encode(word)).Err(); (err == nil) != ok {
			t.Errorf("%s: %v", word, err)
		}
	}
}

// TestALabelHoldsTheChecksOfItsScope: a step of a label is a check or a harness check, with the verbs of the
// project's plugins and no other (D-SCH-12).
func TestALabelHoldsTheChecksOfItsScope(t *testing.T) {
	schema, err := composeDocumentSchema(schemaScope())
	if err != nil {
		t.Fatal(err)
	}
	step := schema.Instance.Value.LookupPath(cue.ParsePath("#LabelStep"))
	for node, ok := range map[string]bool{
		`{check: "c", kernel_param: name: "x"}`: true,
		`{check: "c", kernel_param: nam: "x"}`:  false,
		`{check: "c", file: path: "/x"}`:        false,
		`{check: "c", glow: lit: true}`:         true,
		`{harness_check: "h"}`:                  true,
		`{harness_run: "h"}`:                    false,
		`{run: "r", command: "true"}`:           false,
	} {
		if err := step.Unify(schema.Instance.Ctx.CompileString(node)).Validate(cue.Concrete(true)); (err == nil) != ok {
			t.Errorf("%s: %v", node, err)
		}
	}
}

// TestAPluginOwesTheDefinitionOfEachWord names the word and the missing definition (D-SCH-10).
func TestAPluginOwesTheDefinitionOfEachWord(t *testing.T) {
	for want, plugins := range map[string][]wordPlugin{
		"plugin-odd: it serves verb:kernel_param, and its schema does not define #KernelParamCheck":   append(schemaScope(), schemaPlugin("odd", "#KernelCheck: {}\n", "verb:kernel_param")),
		"plugin-odd: it serves kind:pipeline, and its schema does not define #Pipeline":               append(schemaScope(), schemaPlugin("odd", "#Pipe: {}\n", "kind:pipeline")),
		"plugin-odd: it serves type:lamp, and its schema does not define #LampType":                   append(schemaScope(), schemaPlugin("odd", "#Lamp: {}\n", "type:lamp")),
		"plugin-odd: it serves subcommand:odd.greet, and its schema does not define #GreetSubcommand": append(schemaScope(), schemaPlugin("odd", "#Greet: {}\n", "subcommand:odd.greet")),
		"plugin-odd: it serves api:image_load, and its schema does not define #ImageLoadApi":          append(schemaScope(), schemaPlugin("odd", "#ImageLoad: {}\n", "api:image_load")),
		"plugin-odd: it serves driver:odd.odd, and its schema does not define #OddDriver":             append(schemaScope(), schemaPlugin("odd", "#Odd: {}\n", "driver:odd.odd")),
		"plugin-odd: its schema: it holds no CUE module":                                              append(schemaScope(), wordPlugin{Label: "plugin-odd", Keys: []spec.Key{"verb:odd"}, Tree: fstest.MapFS{"charly.yml": {}}}),
		"plugin-lamp: another plugin of the scope declares the CUE module":                            append(schemaScope(), schemaScope()[len(schemaScope())-1]),
		"no plugin of the scope serves kind:candy":                                                    schemaScope()[1:],
	} {
		if _, err := composeDocumentSchema(plugins); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

// TestTheFormOfADriverComesFromItsRow (D-FORM-3, D-DRV-1), whether spec has the row or the driver's own plugin.
func TestTheFormOfADriverComesFromItsRow(t *testing.T) {
	schema, err := composeDocumentSchema(append(schemaScope(), schemaPlugin("odd", "#OddDriver: {subsystem: \"pod\", form: [\"disk\"]}\n", "driver:odd.odd")))
	if err != nil {
		t.Fatal(err)
	}
	for driver, want := range map[string][]string{"podman": {"image"}, "libvirt": {"disk"}, "kind": nil, "odd.odd": {"disk"}} {
		if got := schema.Kinds.driverForms[driver]; !slices.Equal(got, want) {
			t.Errorf("%s runs %v, want %v", driver, got, want)
		}
	}
}

// TestAScopeNeedsNoKindBeyondTheCandy: a scope without a deployment kind, a driver or a source composes,
// parses the document of a plugin repository and judges its nodes.
func TestAScopeNeedsNoKindBeyondTheCandy(t *testing.T) {
	scope := slices.Concat(schemaScope()[:2], []wordPlugin{schemaPlugin("box", "#BoxSubcommand: {args!: [...string]}\n", "subcommand:box"),
		schemaPlugin("skill", "#Skill: {location!: schema.#Text}\n", "kind:skill")})
	schema, err := composeDocumentSchema(scope)
	if err != nil {
		t.Fatal(err)
	}
	for kind, nodes := range map[string]map[string]bool{
		"candy": {
			`{description: "d", provide: {subcommand: {box: {}}}, step: [{check: "c", command: "true"}]}`: true,
			`{description: "d", step: [{check: "c", glow: lit: true}]}`:                                   false,
		},
		"skill": {`{skill: location: "skills/guide"}`: true, `{skill: place: "skills/guide"}`: false},
		"pod":   {`{pod: {description: "d", from: "web"}}`: false},
	} {
		for node, ok := range nodes {
			err := schema.Instance.Value.LookupPath(cue.ParsePath("#NodeAlt." + kind)).Unify(schema.Instance.Ctx.CompileString(node)).Validate(cue.Concrete(true))
			if (err == nil) != ok {
				t.Errorf("%s: accepted=%v, want %v: %v", node, err == nil, ok, err)
			}
		}
	}
	doc, err := schema.Kinds.parseDocument("charly.yml", []byte("box:\n  description: d\n  provide: {subcommand: {box: {}}}\nguide: {skill: {location: skills/guide}}\n"), true)
	if err != nil || len(doc.Nodes) != 2 {
		t.Fatalf("%+v, %v", doc, err)
	}
}

// TestASchemaIsComposedOnce: for the same CUE the process has one document schema, however often and by how many at once
// it is asked for, and another CUE gives another.
func TestASchemaIsComposedOnce(t *testing.T) {
	t.Parallel()
	with := func(field string) []wordPlugin {
		return append(schemaScope(), schemaPlugin("once", "#Once: {"+field+"?: schema.#Text}\n", "kind:once"))
	}
	got := make([]*documentSchema, 4)
	var all sync.WaitGroup
	for i := range got {
		all.Go(func() {
			schema, err := composeDocumentSchema(with("old"))
			if err != nil {
				t.Error(err)
				return
			}
			got[i] = schema
			if doc, err := schema.Kinds.parseDocument("charly.yml", []byte("a: {once: {old: x}}\n"), true); err != nil {
				t.Errorf("%v, %v", doc, err)
			}
		})
	}
	all.Wait()
	if slices.ContainsFunc(got, func(s *documentSchema) bool { return s != got[0] }) {
		t.Errorf("the same CUE has the schemas %p", got)
	}
	other, err := composeDocumentSchema(with("new"))
	if err != nil {
		t.Fatal(err)
	}
	if fields := other.Kinds.Kinds["once"].Fields; other == got[0] || !fields["new"] {
		t.Errorf("the schema of another CUE has the fields %v", fields)
	}
	candy := func(field string) []string {
		fields, err := candyFields(schemaPlugin("candy", "#Candy: {from?: schema.#Text, "+field+"?: schema.#Text}\n").Tree)
		if err != nil {
			t.Fatal(err)
		}
		return fields
	}
	if once, again, another := candy("old"), candy("old"), candy("new"); &once[0] != &again[0] || !slices.Contains(another, "new") {
		t.Errorf("the fields of a candy: %p, again %p, and of another %v", once, again, another)
	}
	for range 2 {
		if _, err := composeDocumentSchema(with("broken?: schema.#NoSuchThing, old")); err == nil || !strings.Contains(err.Error(), "NoSuchThing") {
			t.Errorf("a schema that does not compose: %v", err)
		}
	}
}
