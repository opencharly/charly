package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/opencharly/charly/charly/internal/stage"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// askedKinds answers for every kind of a load and records what each node was asked with.
type askedKinds struct {
	mu       sync.Mutex
	order    []string
	validate map[string]spec.ValidateInput
	resolve  map[string]spec.NodeInput
	say      map[string][]spec.Diagnostic
}

func (a *askedKinds) call(_ context.Context, _ servingPlugin, method, _ string, identity spec.Ref, in, out any) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.order = append(a.order, method+" "+string(identity))
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	switch out := out.(type) {
	case *spec.ValidateOutput:
		var got spec.ValidateInput
		err = json.Unmarshal(data, &got)
		a.validate[string(identity)], out.Diagnostic = got, a.say[string(identity)]
	case *spec.ResolveOutput:
		var got spec.NodeInput
		err = json.Unmarshal(data, &got)
		a.resolve[string(identity)] = got
		out.Value, out.Digest = spec.Opaque{"resolved": string(identity)}, spec.Digest("sha256:"+strings.Repeat("0", 64))
	default:
		err = errors.New("no method of a kind")
	}
	return err
}

func loadOf(t *testing.T, root, lib string) (*loadedProject, *askedKinds) {
	t.Helper()
	return loadWith(t, schemaBuiltins(), root, lib)
}

func loadWith(t *testing.T, builtin []builtinPlugin, root, lib string) (*loadedProject, *askedKinds) {
	t.Helper()
	dir := writeTree(t, map[string]string{"charly.yml": "import: {lib: {path: lib}}\n" + root, "lib/charly.yml": lib + "\nrepo: acme/lib\n"})
	r, err := openProject(dir, filepath.Join(dir, "none.yml"), builtin, repoSource{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	asked := &askedKinds{validate: map[string]spec.ValidateInput{}, resolve: map[string]spec.NodeInput{}, say: map[string][]spec.Diagnostic{}}
	p, err := r.load(filepath.Join(dir, "none.yml"), asked.call)
	if err != nil {
		t.Fatal(err)
	}
	return p, asked
}

// TestEachKindIsAskedWithTheWholeLoad: a kind validates each of its nodes after those the node references,
// with the body its defaults complete, every other node of the load and the stacks (D-ROLE-8, D-DEF-3,
// D-CANDY-2). A node of an import is named after its namespace and says what it is in its own project.
func TestEachKindIsAskedWithTheWholeLoad(t *testing.T) {
	p, asked := loadOf(t, `
default: {update_gate: skip, image_registry: ghcr.io/o}
app: {pod: {description: d, from: web}}
web: {description: d, from: lib.base, require: [tool], part: {description: d}}
tool: {description: d}
`, "base: {source: {url: 'https://example.com/x'}}\nspare: {pod: {description: d, from: base}}\n")
	if err := p.validate(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	at := func(call string) int { return slices.Index(asked.order, "validate "+call) }
	if len(asked.order) != 6 || max(at("lib.base"), at("tool")) > at("web") || at("web") > at("app") {
		t.Errorf("order = %v", asked.order)
	}
	app := asked.validate["app"]
	if app.Body["update_gate"] != "skip" || app.Reference["web"] != "web" || app.Node["web"].Body["description"] != "d" || app.Repo_root == "" {
		t.Errorf("app = %+v", app)
	}
	if got, want := slices.Sorted(maps.Keys(app.Node)), []string{"lib.base", "lib.spare", "tool", "web", "web.part"}; !slices.Equal(got, want) {
		t.Errorf("the other nodes = %v, want %v", got, want)
	}
	other := app.Node["lib.spare"]
	if other.Identity != "spare" || other.Kind != "pod" || other.Reference["base"] != "lib.base" || other.Body["update_gate"] == "skip" || other.Image_registry != "" {
		t.Errorf("lib.spare = %+v", other)
	}
	if spare := asked.validate["lib.spare"]; spare.Reference["base"] != "lib.base" || !strings.HasSuffix(string(spare.Repo_root), "/lib") {
		t.Errorf("lib.spare is asked with %+v", spare)
	}
	if web := app.Node["web"]; web.Kind != "candy" || web.Reference["lib.base"] != "lib.base" || web.Reference["tool"] != "tool" || web.Image_registry != "ghcr.io/o" {
		t.Errorf("web = %+v", web)
	}
	if stack := app.Stack["web"]; len(app.Stack) != 1 || !slices.Equal(stack, []spec.Ref{"tool", "web.part"}) {
		t.Errorf("stacks = %v", app.Stack)
	}
}

// TestAKindLearnsNoDirectoryOfAnotherProject: the request about a node has the root of its own project, and says of a
// node of the same kind in an import what it is, but not where (D-ROLE-8, D-PROTO-13).
func TestAKindLearnsNoDirectoryOfAnotherProject(t *testing.T) {
	p, asked := loadOf(t, "build: {pod: {description: mine, from: base}}\nbase: {source: {url: 'https://example.com/x'}}\n", "deploy: {pod: {description: theirs, from: base}}\nbase: {source: {url: 'https://example.com/x'}}\n")
	if err := p.validate(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	mine, other := asked.validate["build"], asked.validate["lib.deploy"]
	if mine.Node["lib.deploy"].Body["description"] != "theirs" || other.Node["build"].Body["description"] != "mine" {
		t.Fatalf("a node is asked about without the other: %+v, %+v", mine, other)
	}
	if string(other.Repo_root) != filepath.Join(string(mine.Repo_root), "lib") {
		t.Fatalf("the roots are %q and %q", mine.Repo_root, other.Repo_root)
	}
	for name, in := range map[string]spec.ValidateInput{"build": mine, "lib.deploy": other} {
		in.Repo_root = ""
		if text, err := json.Marshal(in); err != nil || strings.Contains(string(text), string(mine.Repo_root)) {
			t.Errorf("%s learns a directory besides its own root: %s %v", name, text, err)
		}
	}
}

// TestALoadReportsAllItsFaults: the faults of the schema and those the kinds find are one report, and a kind
// is asked about no node that is broken or that references a broken one, but is told of it.
func TestALoadReportsAllItsFaults(t *testing.T) {
	p, asked := loadOf(t, `
default: {update_gate: [skip]}
app: {pod: {description: d, from: web}}
web: {description: d, from: lib.base, require: tool}
tool: {description: d}
`, "base: {source: {url: 'https://example.com/x'}}\n")
	asked.say["tool"] = []spec.Diagnostic{{Severity: "error", Message: "is of no use"}, {Severity: "warning", Message: "is old"}}
	err := p.validate(t.Context(), nil)
	if err == nil {
		t.Fatal("a broken project is valid")
	}
	for _, want := range []string{"charly.yml:3: default.update_gate", "charly.yml:5: web: require", "charly.yml:6: tool: is of no use"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in:\n%v", want, err)
		}
	}
	if _, told := asked.validate["tool"].Node["web"]; !told {
		t.Error("the broken node is kept from the kinds")
	}
	if strings.Contains(err.Error(), "is old") || slices.Contains(asked.order, "validate web") || slices.Contains(asked.order, "validate app") {
		t.Errorf("asked %v and said:\n%v", asked.order, err)
	}
}

// TestNoKindIsAskedAboutAnImpossibleName: the author reads which name it is, and no kind refuses a request that
// has it as the name of another node.
func TestNoKindIsAskedAboutAnImpossibleName(t *testing.T) {
	p, asked := loadOf(t, "web: {description: d, a_b: {description: d}}\n", "x: {description: d}\n")
	err := p.validate(t.Context(), nil)
	if err == nil || !strings.Contains(err.Error(), `charly.yml:2: web.a_b: "a_b" cannot name a node here`) || len(asked.order) != 0 {
		t.Errorf("asked %v and said: %v", asked.order, err)
	}
}

// TestAnInvalidProjectIsReportedWhole: the answer to a plugin has every fault of the load, also when a kind found one
// of them, whose error would otherwise stand for all (D-PROTO-7).
func TestAnInvalidProjectIsReportedWhole(t *testing.T) {
	t.Cleanup(func() { theProject.outcome.Store(nil) })
	theProject.outcome.Store(&loadOutcome{err: errors.Join(errors.New("charly.yml:3: a fault"), fmt.Errorf("web: %w", callerror.Errorf("invalid", "refused")))})
	_, err := theProject.valid("project")
	got := callerror.Received(callerror.Answer(err), nil)
	if got == nil || !strings.HasPrefix(got.Error(), "unmet: ") || !strings.Contains(got.Error(), "charly.yml:3: a fault") || !strings.Contains(got.Error(), "web: invalid: refused") {
		t.Errorf("the plugin reads: %v", got)
	}
}

// TestABoxNamesItsBuildersByReference: a field a candy has only beside another holds references like any other.
func TestABoxNamesItsBuildersByReference(t *testing.T) {
	p, _ := loadOf(t, "web: {description: d, from: lib.base, build_with: {npm: tool}}\ntool: {description: d}\n", "base: {source: {url: 'https://example.com/x'}}\n")
	if refs := p.named["web"].Refs; !slices.ContainsFunc(refs, func(r nodeReference) bool { return r.Name == "tool" }) {
		t.Errorf("web references %v", refs)
	}
}

// TestAKindReadsTheWordOfItsKey: a kind outside the first-party set is written with its namespace, and is told to
// other kinds by the word of its registry key (D-PLUG-7, D-ROLE-8).
func TestAKindReadsTheWordOfItsKey(t *testing.T) {
	for written, want := range map[string]spec.Word{"skill": "skill", "strata.skill": "skill"} {
		if got := (&linkedNode{documentNode: &documentNode{Kind: written}}).word(); got != want {
			t.Errorf("%s is %s, want %s", written, got, want)
		}
	}
}

// TestANodeResolvesOnceAfterItsReferences: the resolved value of a node is made of those it references, each
// asked for once (DESIGN's heading "Resolution").
func TestANodeResolvesOnceAfterItsReferences(t *testing.T) {
	p, asked := loadOf(t, `
app: {pod: {description: d, from: web}}
web: {description: d, from: lib.base}
`, "base: {source: {url: 'https://example.com/x'}}\n")
	for range 2 {
		got, err := p.value(t.Context(), "app")
		if err != nil || got.Kind != "pod" || got.Value["resolved"] != "app" {
			t.Fatalf("%+v, %v", got, err)
		}
	}
	if !slices.Equal(asked.order, []string{"resolve lib.base", "resolve web", "resolve app"}) {
		t.Errorf("order = %v", asked.order)
	}
	if asked.resolve["web"].Reference["lib.base"].Value["resolved"] != "lib.base" {
		t.Errorf("web = %+v", asked.resolve["web"])
	}
	if _, err := p.value(t.Context(), "ap"); err == nil || !strings.Contains(err.Error(), `the nearest is "app"`) {
		t.Errorf("a name of no node: %v", err)
	}
}

// TestAnEndedCallLeavesNoCancelledValue: a call that is over gets no value, and the next one gets it.
func TestAnEndedCallLeavesNoCancelledValue(t *testing.T) {
	p, _ := loadOf(t, "web: {description: d}\n", "tool: {description: d}\n")
	ask := p.ask
	p.ask = func(ctx context.Context, by servingPlugin, method, kind string, identity spec.Ref, in, out any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return ask(ctx, by, method, kind, identity, in, out)
	}
	over, end := context.WithCancel(t.Context())
	end()
	_, _ = p.value(over, "web")
	if got, err := p.value(t.Context(), "web"); err != nil || got.Value["resolved"] != "web" {
		t.Errorf("%+v, %v", got, err)
	}
}

// TestTheLocalDocumentSaysWhereAProjectPublishes: its `image_registry` comes before that of the project
// (D-CANDY-10).
func TestTheLocalDocumentSaysWhereAProjectPublishes(t *testing.T) {
	dir := writeTree(t, map[string]string{"charly.yml": "default: {image_registry: ghcr.io/o}\nweb: {description: d}\n", "local.yml": "default: {image_registry: 'mirror.example.com:5000/x'}\n"})
	r, err := openProject(dir, filepath.Join(dir, "local.yml"), schemaBuiltins(), repoSource{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.load(filepath.Join(dir, "local.yml"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.registryOf(p.Scopes[0].Project); got != "mirror.example.com:5000/x" {
		t.Errorf("registry = %q", got)
	}
}

// TestANeedNamesWhatIsServed (D-CAP-3, D-API-2, D-VAL-16): a need of an api nothing provides, or of a row core does not
// have, ends the load where it stands, in a project and in the `default:` of the local document. A use of an api ends
// none.
func TestANeedNamesWhatIsServed(t *testing.T) {
	for written, want := range map[string][]string{
		"use: {api: {nowhere: {}}}":                                  nil,
		"need: {verb: {command: {}}}":                                nil,
		"need: {api: {nowhere: {}}, verb: {ghost: {}, command: {}}}": {`:2: api word "nowhere" is served by no plugin`, `:2: verb word "ghost" is served by no plugin`},
	} {
		for of, files := range map[string]map[string]string{
			"charly.yml": {"charly.yml": "web:\n  " + written + "\n  description: d\n"},
			"local.yml":  {"charly.yml": "web: {description: d}\n", "local.yml": "default:\n  " + written + "\n"},
		} {
			dir := writeTree(t, files)
			r, err := openProject(dir, filepath.Join(dir, "local.yml"), schemaBuiltins(), repoSource{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			p, err := r.load(filepath.Join(dir, "local.yml"), func(context.Context, servingPlugin, string, string, spec.Ref, any, any) error { return nil })
			if err == nil {
				err = p.validate(t.Context(), nil)
			}
			if (err == nil) != (want == nil) {
				t.Errorf("%s: %s: %v, want %q", of, written, err, want)
				continue
			}
			for _, part := range want {
				if !strings.Contains(err.Error(), of) || !strings.Contains(err.Error(), part) {
					t.Errorf("%s: %s: want %q in\n%v", of, written, part, err)
				}
			}
		}
	}
}

// TestAWordOfTheLocalDocumentIsTheHosts: what its `default:` writes is served and judged by what the host declares, in
// every project, whatever a project declares itself (D-PLUG-5).
func TestAWordOfTheLocalDocumentIsTheHosts(t *testing.T) {
	plugin := func(word, schema string) map[string]string {
		return map[string]string{
			"charly.yml":              "plugin-" + word + ":\n  module: example.com/" + word + "\n  provide: {kind: {" + word + ": {}}, type: {" + word + ": {}, " + word + "_two: {}}}\n",
			"cue.mod/module.cue":      "module: \"example.com/" + word + "@v0\"\nlanguage: version: \"v0.18.0\"\ndeps: \"github.com/opencharly/spec@v0\": v: \"v0.0.0\"\n",
			"schema/" + word + ".cue": "package schema\n\nimport \"github.com/opencharly/spec/schema\"\n\n" + schema + "\n",
		}
	}
	env, buzzer := plugin("env", "#Env: {}\n#EnvType: {}\n#EnvTwoType: {key: schema.#Name}"), plugin("buzzer", "#Buzzer: {}\n#BuzzerType: {key: schema.#Name, need: {watt!: int}, use: {watt?: int}}\n#BuzzerTwoType: {key: schema.#Name, use: {}}")
	desk := plugin("desk", "#DeskKind: {create: {}, top: [\"create\"], admit: []}\n_text: schema.#Text")
	desk["charly.yml"] = "plugin-desk:\n  module: example.com/desk\n  provide: {kind: {desk: {}}}\n"
	src := wordSource(t, map[string]map[string]string{
		"github.com/opencharly/plugin-desk:v1": desk,
		"github.com/opencharly/plugin-env:v1":  env, "github.com/opencharly/plugin-env:v2": env,
		"github.com/opencharly/plugin-buzzer:v1": buzzer, "github.com/opencharly/plugin-buzzer:v2": buzzer,
		"github.com/opencharly/plugin-buzzer:v3": plugin("buzzer", "#Buzzer: {}\n#BuzzerType: {key: schema.#Name, need: {watt!: int}, use: {watt?: int}, provide: {}}\n#BuzzerTwoType: {key: schema.#Name, use: {}}"),
		"github.com/opencharly/plugin-buzzer:v4": plugin("buzzer", "#Buzzer: {}\n_text: schema.#Text"),
	})
	const (
		inner    = ", buzzer: {description: only the host has a kind of this name}"
		pod      = "src: {source: {url: 'https://example.com/x'}}\nweb: {description: d, from: src" + inner + "}\napp: {pod: {description: d, from: web}}\n"
		buzzerOf = "buzzer: '@github.com/opencharly/plugin-buzzer:"
		envOf    = "env: '@github.com/opencharly/plugin-env:"
		onHost   = "default: {need: {buzzer: {desk: {watt: 3}}}, use: {buzzer: {door: {}}, buzzer.buzzer_two: {gate: {}}, env: {URL: {default: x}}}}\n"
		project  = "import: {lib: {path: lib}}\nplugin: {" + envOf + "v1'}\n" + pod
	)
	dir := t.TempDir()
	loadWith := func(root, lib, local string) (*loadedProject, error) {
		t.Helper()
		for name, body := range map[string]string{"charly.yml": root, "lib/charly.yml": lib + "repo: acme/lib\n", "local.yml": local} {
			if err := errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700), os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600)); err != nil {
				t.Fatal(err)
			}
		}
		r, err := openProject(dir, filepath.Join(dir, "local.yml"), schemaBuiltins(), src, nil)
		if err != nil {
			t.Fatal(err)
		}
		p, err := r.load(filepath.Join(dir, "local.yml"), func(context.Context, servingPlugin, string, string, spec.Ref, any, any) error { return nil })
		if err == nil {
			err = p.validate(t.Context(), nil)
		}
		return p, err
	}
	load := func(root, local string) (*loadedProject, error) { return loadWith(root, pod, local) }
	digests := map[spec.Digest]bool{}
	for _, declared := range []string{ // the one plugin differs, then the other
		envOf + "v2', " + buzzerOf + "v1'", envOf + "v1', " + buzzerOf + "v1'", envOf + "v2', " + buzzerOf + "v2'"} {
		p, err := load(project, "plugin: {"+declared+"}\n"+onHost)
		if err != nil {
			t.Fatalf("%s: %v", declared, err)
		}
		digests[p.Digest] = true
		for _, name := range []spec.Ref{"app", "lib.app"} {
			var d stage.Deployment
			if err := p.capabilitiesOf(p.named[name], &d); err != nil {
				t.Fatal(err)
			}
			if buzzers, _ := d.Need["buzzer"].(map[string]any); buzzers["desk"] == nil {
				t.Errorf("%s needs %v, and the host says a buzzer", name, d.Need)
			}
			if len(d.Bind) != 1 || d.Bind[0].Key != "type:env" || d.Bind[0].By != "" {
				t.Errorf("%s binds %+v, want the env of the local document", name, d.Bind)
			}
		}
	}
	if len(digests) != 3 {
		t.Errorf("three versions on the host give %d loads (D-LOAD-4)", len(digests))
	}
	for _, c := range []struct{ name, root, local, want string }{
		{"the host has none", strings.Replace(project, "plugin: {", "plugin: {"+buzzerOf+"v1', ", 1), "default: {need: {buzzer: {desk: {watt: 3}}}}\n", `local.yml:1: default.need: "buzzer" is no field here`},
		{"a project writes the word of the host", strings.Replace(project, "from: web}", "from: web, need: {buzzer: {desk: {watt: 3}}}}", 1), "plugin: {" + envOf + "v1', " + buzzerOf + "v1'}\n" + onHost, `charly.yml:5: type word "buzzer" is served by no plugin`},
		{"a schema that is none", project, "plugin: {" + buzzerOf + "v4'}\n" + onHost, "does not define #BuzzerType"},
		{"a driver the host has no plugin of", project, "default: {need: {driver_api: {containerd: {}}}}\n", `local.yml:1: driver word "containerd" is served by no plugin`},
		{"an unknown version", project, "plugin: {" + buzzerOf + "v5'}\n" + onHost, "plugin buzzer: file does not exist"},
	} {
		if _, err := load(c.root, c.local); err == nil || strings.Count(err.Error(), c.want) != 1 {
			t.Errorf("%s: want %q once in\n%v", c.name, c.want, err)
		}
	}
	// In v3 a node provides the type, in v1 none does: whoever writes a need says which holds, the host or an import.
	v3 := strings.Replace(project, "plugin: {", "plugin: {"+buzzerOf+"v3', ", 1)
	for name, c := range map[string][3]string{
		"the host":  {v3, pod, "plugin: {" + buzzerOf + "v1'}\ndefault: {need: {buzzer: {desk: {watt: 3}}}, use: {buzzer: {door: {}}}}\n"},
		"an import": {strings.Replace(v3, "from: web}", "from: lib.web}", 1), "plugin: {" + buzzerOf + "v1'}\n" + strings.Replace(pod, "from: src", "from: src, need: {buzzer: {desk: {watt: 3}}}, use: {buzzer: {door: {}}}", 1), "{}\n"},
	} {
		p, err := loadWith(strings.Replace(c[0], inner, "", 1), strings.Replace(c[1], inner, "", 1), c[2])
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var d stage.Deployment
		if err := p.capabilitiesOf(p.named["app"], &d); err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(d.Need, d.Use); got != "map[buzzer:map[desk:map[watt:3]]] map[buzzer:map[door:map[]]]" {
			t.Errorf("%s: app has %s", name, got)
		}
	}
	// The host judges its entry at a node of a kind that only the project has a plugin of, too.
	p, err := load(strings.Replace(project+"stand: {desk: {description: d}}\n", "plugin: {", "plugin: {desk: '@github.com/opencharly/plugin-desk:v1', ", 1), "plugin: {"+buzzerOf+"v1'}\ndefault: {use: {buzzer: {default: {watt: 3}, door: {}}}}\n")
	if err != nil {
		t.Fatal(err)
	}
	var d stage.Deployment
	if err := p.capabilitiesOf(p.named["stand"], &d); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(d.Use); got != "map[buzzer:map[door:map[watt:3]]]" {
		t.Errorf("stand uses %s", got)
	}
	local := filepath.Join(dir, "local.yml")
	if err := os.WriteFile(local, []byte("default: {need: {driver_api: {containerd: {}}}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := openProject("", local, schemaBuiltins(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err = r.load(local, nil)
	if err == nil {
		err = p.validate(t.Context(), nil)
	}
	if err == nil || strings.Count(err.Error(), `driver word "containerd"`) != 1 {
		t.Errorf("outside a project, where the local document is the project: want its error once in\n%v", err)
	}
}

// TestAWordIsServedByTheProjectThatWritesIt: an instance of an imported deployment has nodes of that project and words of
// its own. Each word has the row and the plugin of the project that writes it, whatever the others declare (D-REF-6).
func TestAWordIsServedByTheProjectThatWritesIt(t *testing.T) {
	plugin := func(word, provide, schema string) map[string]string {
		return map[string]string{
			"charly.yml":              "plugin-" + word + ":\n  module: example.com/" + word + "\n  provide: " + provide + "\n",
			"cue.mod/module.cue":      "module: \"example.com/" + word + "@v0\"\nlanguage: version: \"v0.18.0\"\ndeps: \"github.com/opencharly/spec@v0\": v: \"v0.0.0\"\n",
			"schema/" + word + ".cue": "package schema\n\nimport \"github.com/opencharly/spec/schema\"\n\n" + schema + "\n",
		}
	}
	env := plugin("env", "{type: {env: {}}}", "#EnvType: {}\n_text: schema.#Text")
	buzzer := func(more string) map[string]string {
		return plugin("buzzer", "{type: {buzzer: {}}}", "#BuzzerType: {key: schema.#Name, need: {watt!: int}, use: {watt?: int}"+more+"}")
	}
	inlet := func(host string) map[string]string {
		return plugin("inlet", "{kind: {inlet: {}}}", "#InletKind: {create: {}, admit: [], host: "+host+"}\n_text: schema.#Text")
	}
	src := wordSource(t, map[string]map[string]string{
		"github.com/opencharly/plugin-env:v1": env, "github.com/opencharly/plugin-env:v2": env,
		"github.com/opencharly/plugin-buzzer:v1": buzzer(""), "github.com/opencharly/plugin-buzzer:v2": buzzer(", provide: {}"),
		"github.com/opencharly/plugin-buzzer:v6": plugin("buzzer", "{type: {buzzer: {}}}", "#BuzzerType: {key: schema.#Name, need: {volt!: int}, use: {}}"), "github.com/opencharly/plugin-buzzer:v7": plugin("buzzer", "{type: {buzzer: {}}}", "#BuzzerType: {key: schema.#Name, need: {watt!: int, tone: *1 | int}, use: {}}"),
		"github.com/opencharly/plugin-buzzer:v8": plugin("buzzer", "{type: {buzzer: {}}}", "#BuzzerType: {key: schema.#Name, need: {watt!: int, tone: *2 | int}, use: {}}"),
		"github.com/opencharly/plugin-buzzer:v9": plugin("buzzer", "{type: {buzzer: {}}}", "#BuzzerType: {key: schema.#Name, need: {watt?: int, lamp?: {hue?: int}, tune?: int}, use: {}}"), "github.com/opencharly/plugin-buzzer:v10": plugin("buzzer", "{type: {buzzer: {}}}", "#BuzzerType: {key: schema.#Name, need: {watt?: int, tone: *2 | int, lamp?: {hue?: int, glow?: int}, tune?: string}, use: {}}"),
		"github.com/opencharly/plugin-buzzer:v5":  plugin("buzzer", "{type: {buzzer: {}, chime: {}}}", "#BuzzerType: {key: schema.#Name, need: {watt!: int}, use: {watt?: int}}\n#ChimeType: {key: schema.#Name, need: {}, use: {}}"),
		"github.com/opencharly/plugin-buzzer:v11": plugin("buzzer", "{type: {buzzer: {}}}", "#BuzzerType: {key: schema.#Ref, need: {}, use: {}, ref: [\"harness\"]}"),
		"github.com/opencharly/plugin-inlet:v1":   inlet("{}"), "github.com/opencharly/plugin-inlet:v2": inlet("device: kvm: {}"),
		"github.com/opencharly/plugin-inlet:v3": inlet("device: kvm: exclusive: true"), "github.com/opencharly/plugin-inlet:v4": inlet("buzzer: desk: watt: 3"),
		"github.com/opencharly/plugin-driver-api:v1": plugin("driver_api", "{type: {driver_api: {}}}", "#DriverApiType: {key: schema.#Name, need: {}}"),
		"github.com/opencharly/plugin-torch:v1":      plugin("torch", "{driver: {torch: {}}}", "_text: schema.#Text"),
		"github.com/opencharly/plugin-buzzer:v3":     plugin("buzzer", "{verb: {buzzer: {}}}", "#BuzzerCheck: {}\n_text: schema.#Text"), "github.com/opencharly/plugin-buzzer:v4": plugin("buzzer", "{type: {buzzer: {}}}", "_text: schema.#Text"),
	})
	declare := func(words ...string) string {
		out := make([]string, 0, len(words))
		for _, w := range words {
			name, _, _ := strings.Cut(w, ":")
			out = append(out, name+": '@github.com/opencharly/plugin-"+w+"'")
		}
		return "plugin: {" + strings.Join(out, ", ") + "}\n"
	}
	const (
		wants = "{need: {buzzer: {desk: {watt: 3}}}, use: {env: {URL: {default: x}}}}"
		lib   = "src: {source: {url: 'https://example.com/x'}}\nweb: {description: d, from: src}\n" +
			"app: {pod: {description: d, from: web, in: {pod: {description: d, from: web}}, plug: {inlet: {description: d}}}}\n" +
			"grid: {cluster: {description: d, in: {pod: {description: d, from: web}}}}\n"
	)
	byDefault := "default: " + wants + "\n"
	const both = "import: {lib: {path: lib}, more: {path: more}}\n"
	for _, c := range []struct{ name, root, lib, more, of, need, want string }{
		{"a default of a document, whose words the import has not", declare("env:v1", "buzzer:v1") + "default: " + wants + "\none: {pod: {from: lib.app}}\n", lib, "", "one.in", "buzzer", "map[desk:map[watt:3]] one v1"},
		{"one inside a deployment", declare("env:v1", "buzzer:v1") + "one: {cluster: {from: lib.grid, default: " + wants + "}}\n", lib, "", "one.in", "buzzer", "map[desk:map[watt:3]] one v1"},
		{"a default, whose words the import has in another version", declare("env:v1", "buzzer:v1") + "default: " + wants + "\none: {pod: {from: lib.app}}\n", declare("env:v2", "buzzer:v2") + lib, "", "one.in", "buzzer", "map[desk:map[watt:3]] one v1"},
		{"a node that the project writes into the instance", declare("env:v1") + "one: {pod: {from: lib.app, new: {pod: {description: d, from: lib.web, use: {env: {URL: {default: x}}}}}}}\n", declare("env:v2") + lib, "", "one.new", "buzzer", "<nil> one.new v1"},
		{"a word of the import", declare("env:v1") + "one: {pod: {from: lib.app}}\n", declare("env:v2") + strings.Replace(lib, "in: {pod: {description: d,", "in: {pod: {description: d, use: {env: {URL: {default: x}}},", 1), "", "one.in", "buzzer", "<nil> lib.app.in v2"},
		{"another import that has a version without the type", both + "one: {pod: {from: lib.app}}\n", declare("env:v1", "buzzer:v1") + byDefault + lib, declare("buzzer:v3"), "one.in", "buzzer", "<nil> <nil>"},
		{"a default of two importers, each with its version", both + declare("env:v1", "buzzer:v1") + byDefault + "one: {pod: {from: lib.app}}\n", lib, "import: {lib: {path: ../lib}}\n" + declare("env:v2", "buzzer:v2") + byDefault, "one.in", "buzzer", "map[desk:map[watt:3]] one v1"},
		{"an import that reaches two versions and names none", declare("env:v1", "buzzer:v1") + byDefault + "one: {pod: {from: lib.app}}\n", "import: {more: {path: ../more}, last: {path: ../last}}\n" + strings.Replace(lib, "in: {pod: {description: d,", "in: {pod: {description: d, use: {lamp: {l: {}}},", 1), declare("env:v2", "buzzer:v2"), "one.in", "buzzer", "map[desk:map[watt:3]] one v1"},
		{"a driver that only the importer has", declare("torch:v1", "driver-api:v1") + "default: {need: {driver_api: {torch: {}}}}\none: {pod: {from: lib.app}}\n", lib, "", "one.in", "driver_api", "map[torch:map[]] <nil>"},
		{"a type of the importer alone, whose names are nodes", declare("buzzer:v11") + "codex: {harness: {}}\ndefault: {need: {buzzer: {codex: {}}}}\none: {pod: {from: lib.app}}\n", lib, "", "one.in", "buzzer", "map[codex:map[]] <nil>"},
		{"a schema that is none", declare("buzzer:v4") + "one: {pod: {from: lib.app}}\n", lib, "", "", "", ": github.com/opencharly/plugin-buzzer@v4: it serves type:buzzer, and its schema does not define #BuzzerType"},
		{"a type that a node provides, needed by an inner node's kind", declare("env:v1") + "one: {pod: {from: lib.app}}\n", declare("buzzer:v2", "inlet:v4") + lib, "", "one", "buzzer", "one: no node provides the buzzer desk, which one.plug needs"},
		{"a type of a plugin, which a node provides", declare("env:v1", "buzzer:v2") + "one: {pod: {from: lib.app, need: {buzzer: {desk: {watt: 3}}}, provide: {buzzer: {desk: {}}}}}\n", lib, "", "one", "buzzer", "<nil> one v2"},
		{"one that no node provides", declare("env:v1", "buzzer:v2") + "one: {pod: {from: lib.app, need: {buzzer: {desk: {watt: 3}}}}}\n", lib, "", "one", "buzzer", "one: no node provides the buzzer desk, which one needs"},
		{"of two versions of a type, the deployment's decides that no node provides it", declare("env:v1", "buzzer:v1") + "one: {pod: {from: lib.app, need: {buzzer: {desk: {watt: 3}}}}}\n", declare("buzzer:v2") + strings.Replace(strings.Replace(lib, "in: {pod: {description: d, from: web}}, ", "", 1), "web: {description: d,", "web: {description: d, need: {buzzer: {desk: {watt: 3}}}, provide: {buzzer: {desk: {}}},", 1), "", "one", "buzzer", "map[desk:map[watt:3]] <nil>"},
		{"and what the deployment writes holds over the other version's", declare("env:v1", "buzzer:v1") + "one: {pod: {from: lib.app, need: {buzzer: {desk: {watt: 4}}}}}\n", declare("buzzer:v2") + strings.Replace(strings.Replace(lib, "in: {pod: {description: d, from: web}}, ", "", 1), "web: {description: d,", "web: {description: d, need: {buzzer: {desk: {watt: 3}}}, provide: {buzzer: {desk: {}}},", 1), "", "one", "buzzer", "map[desk:map[watt:4]] <nil>"},
		{"a word that only the importer has, in the import's own default", declare("env:v1", "buzzer:v1") + byDefault + "one: {pod: {from: lib.app}}\n", byDefault + lib, "", "one.in", "buzzer", `lib/charly.yml:1: type word "buzzer" is served by no plugin`},
		{"a word that is new in the version of the importer", declare("env:v1", "buzzer:v5") + "default: {need: {buzzer.chime: {x: {}}}}\none: {pod: {from: lib.app}}\n", declare("buzzer:v1") + lib, "", "one.in", "buzzer.chime", "map[x:map[]] <nil>"},
		{"a word that two imports have in two versions, beside a need of the instance", both + declare("env:v1") + "one: {pod: {from: lib.app, use: {env: {URL: {default: x}}}}}\n", declare("buzzer:v1") + strings.Replace(lib, "app: {pod: {description: d,", "app: {pod: {description: d, need: {buzzer: {desk: {watt: 3}}},", 1), declare("buzzer:v5"), "one", "buzzer", "map[desk:map[watt:3]] one v1"},
		{"an entry of the import, whose schema differs", declare("buzzer:v6") + "one: {pod: {from: lib.app}}\n", declare("buzzer:v1") + strings.Replace(lib, "in: {pod: {description: d,", "in: {pod: {description: d, need: {buzzer: {desk: {watt: 3}}},", 1), "", "one.in", "buzzer", "map[desk:map[watt:3]] <nil>"},
		{"one that takes a default of the import's schema", declare("buzzer:v8") + "one: {pod: {from: lib.app}}\n", declare("buzzer:v7") + strings.Replace(lib, "in: {pod: {description: d,", "in: {pod: {description: d, need: {buzzer: {desk: {watt: 3}}},", 1), "", "one.in", "buzzer", "map[desk:map[tone:1 watt:3]] <nil>"},
		{"one that the import completes in a default of all its entries", declare("buzzer:v6") + "one: {pod: {from: lib.app}}\n", declare("buzzer:v7") + strings.Replace(strings.Replace(lib, "in: {pod: {description: d,", "in: {pod: {description: d, need: {buzzer: {desk: {watt: 3}}},", 1), "web: {description: d,", "web: {description: d, default: {need: {buzzer: {default: {tone: 5}}}},", 1), "", "one.in", "buzzer", "map[desk:map[tone:5 watt:3]] <nil>"},
		{"one that is wrong for the import itself", declare("buzzer:v6") + "one: {pod: {from: lib.app}}\n", declare("buzzer:v1") + strings.Replace(lib, "in: {pod: {description: d,", "in: {pod: {description: d, need: {buzzer: {desk: {volt: 3}}},", 1), "", "one.in", "buzzer", `lib/charly.yml:4: one.in: need.buzzer.desk: "volt" is no field here`},
		{"a default that is wrong for the importer that writes it", declare("buzzer:v6") + "default: {need: {buzzer: {desk: {watt: 3}}}}\none: {pod: {from: lib.app}}\n", declare("buzzer:v1") + lib, "", "one.in", "buzzer", `charly.yml:3: default.need.buzzer.desk: "watt" is no field here`},
		{"one that the instance writes anew", declare("buzzer:v6") + "one: {pod: {from: lib.app, in: {pod: {need: {buzzer: {desk: {volt: 5}}}}}}}\n", declare("buzzer:v1") + strings.Replace(lib, "in: {pod: {description: d,", "in: {pod: {description: d, need: {buzzer: {desk: {watt: 3}}},", 1), "", "one.in", "buzzer", "map[desk:map[volt:5]] <nil>"},
		{"an entry default of the node, on an entry of the import that has less fields", declare("buzzer:v10") + "web: {description: d, from: lib.src, require: [lib.a]}\none: {pod: {description: d, from: web, need: {buzzer: {default: {tone: 7, watt: 4}, hall: {}}}}}\n", declare("buzzer:v9") + "a: {description: d, default: {need: {buzzer: {desk: {}}}}}\n" + lib, "", "one", "buzzer", "map[desk:map[watt:4] hall:map[tone:7 watt:4]] <nil>"},
		{"one with a field inside, and a value, that the entry cannot have", declare("buzzer:v10") + "web: {description: d, from: lib.src, require: [lib.a]}\none: {pod: {description: d, from: web, need: {buzzer: {default: {tune: high, lamp: {hue: 1, glow: 2}}}}}}\n", declare("buzzer:v9") + "a: {description: d, default: {need: {buzzer: {desk: {}}}}}\n" + lib, "", "one", "buzzer", "map[desk:map[lamp:map[hue:1]]] <nil>"},
		{"one with a map, beside an entry default of the import with it", declare("buzzer:v10") + "web: {description: d, from: lib.src, require: [lib.a]}\none: {pod: {description: d, from: web}}\ndefault: {need: {buzzer: {default: {lamp: {glow: 2}}, hall: {}}}}\n", declare("buzzer:v9") + "a: {description: d, default: {need: {buzzer: {default: {lamp: {hue: 1}}}}}}\n" + lib, "", "one", "buzzer", "map[hall:map[lamp:map[glow:2 hue:1] tone:2]] <nil>"},
		{"a null entry default of the import, which ends that of the document", declare("buzzer:v10") + "web: {description: d, from: lib.src, require: [lib.a]}\none: {pod: {description: d, from: web}}\ndefault: {need: {buzzer: {default: {tone: 7}, hall: {}}}}\n", declare("buzzer:v9") + "a: {description: d, default: {need: {buzzer: {default: null}}}}\n" + lib, "", "one", "buzzer", "map[hall:map[tone:2]] <nil>"},
		{"one of the document, beside an entry of the import", declare("buzzer:v10") + "web: {description: d, from: lib.src, require: [lib.a]}\none: {pod: {description: d, from: web}}\ndefault: {need: {buzzer: {default: {tone: 7}, hall: {watt: 2}}}}\n", declare("buzzer:v9") + "a: {description: d, default: {need: {buzzer: {desk: {watt: 3}}}}}\n" + lib, "", "one", "buzzer", "map[desk:map[watt:3] hall:map[tone:7 watt:2]] <nil>"},
		{"one of the document, beside an entry default of the import", declare("buzzer:v10") + "web: {description: d, from: lib.src, require: [lib.a]}\none: {pod: {description: d, from: web}}\ndefault: {need: {buzzer: {default: {tone: 7}, hall: {}}}}\n", declare("buzzer:v9") + "a: {description: d, default: {need: {buzzer: {default: {watt: 3}, desk: {}}}}}\n" + lib, "", "one", "buzzer", "map[desk:map[watt:3] hall:map[tone:7 watt:3]] <nil>"},
		{"a null for a type of the import that the importer reaches at two versions", both + declare("env:v1") + "web: {description: d, from: lib.src, require: [lib.a]}\none: {pod: {description: d, from: web, need: {env: {URL: {}}}, provide: {env: {URL: {value: x}}}}}\n", declare("buzzer:v1") + "a: {description: d, default: {need: {buzzer: null}}}\n" + lib, declare("buzzer:v5"), "one", "buzzer", "<nil> one v1"},
		{"no name of a type, for which nothing is asked", declare("env:v1", "buzzer:v2") + "one: {pod: {from: lib.app, need: {buzzer: {}}}}\n", lib, "", "one", "buzzer", "<nil> <nil>"},
		{"no name of a type, of which nothing is provided", declare("env:v1", "buzzer:v2") + "one: {pod: {from: lib.app, provide: {buzzer: {}}}}\n", declare("buzzer:v2") + strings.Replace(lib, "web: {description: d,", "web: {description: d, provide: {buzzer: {}},", 1), "", "one", "buzzer", "<nil> <nil>"},
		{"the host needs of an inner node's kind", declare("inlet:v1") + "one: {pod: {from: lib.app}}\n", declare("inlet:v2") + lib, "", "one", "device", "map[fuse:map[exclusive:false] kvm:map[exclusive:false] tun:map[exclusive:false]] <nil>"},
		{"two inner nodes whose kinds need one thing in two ways, which merge", declare("inlet:v3") + "one: {pod: {from: lib.app, own: {inlet: {description: d}}}}\n", declare("inlet:v2") + lib, "", "one", "device", "map[fuse:map[exclusive:false] kvm:map[exclusive:true] tun:map[exclusive:false]] <nil>"},
	} {
		root := c.root
		if !strings.HasPrefix(root, "import:") {
			root = "import: {lib: {path: lib}}\n" + root
		}
		dir := writeTree(t, map[string]string{"charly.yml": root, "lib/charly.yml": c.lib + "repo: acme/lib\n", "more/charly.yml": c.more + "repo: acme/more\n", "last/charly.yml": "repo: acme/last\n" + declare("env:v1", "buzzer:v1")})
		r, err := openProject(dir, filepath.Join(dir, "none.yml"), schemaBuiltins(), src, nil)
		if err != nil {
			t.Fatal(err)
		}
		p, err := r.load(filepath.Join(dir, "none.yml"), func(context.Context, servingPlugin, string, string, spec.Ref, any, any) error { return nil })
		if err == nil {
			err = p.validate(t.Context(), nil)
		}
		if err != nil {
			if said := regexp.MustCompile(` \([^)]*\)( in one)?`).ReplaceAllString(err.Error(), ""); !strings.Contains(said, c.want) {
				t.Errorf("%s: %s, want %s", c.name, said, c.want)
			}
			continue
		}
		var d stage.Deployment
		if err := p.capabilitiesOf(p.named[spec.Ref(c.of)], &d); err != nil {
			t.Fatal(err)
		}
		names, _ := d.Need[c.need].(map[string]any)
		for name := range names {
			if to := p.named[spec.Ref(name)]; to != nil && !slices.ContainsFunc(p.named[spec.Ref(c.of)].Refs, func(r nodeReference) bool { return r.To == to }) {
				t.Errorf("%s: %s does not refer to %s, which it needs", c.name, c.of, name)
			}
		}
		got := fmt.Sprint(d.Need[c.need], " ")
		for _, b := range d.Bind {
			owner, err := newStageHost(t.Context(), hostCoreCall{}, p, p.named[spec.Ref(c.of)]).typeOwner(b.Key, b.By)
			if err != nil {
				t.Fatal(err)
			}
			got += fmt.Sprint(b.By, " ", owner.Key[strings.LastIndexByte(owner.Key, '@')+1:])
		}
		if len(d.Bind) == 0 {
			got += "<nil>"
		}
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// TestAnEntryTakesWhatItsVersionCanHave (D-REF-6, D-DEF-3, D-DEF-4): an entry of an import with one version of a type gets
// the entry default of a project with another. What its schema refuses of that, once merged, stays out, and nothing else.
func TestAnEntryTakesWhatItsVersionCanHave(t *testing.T) {
	gong := func(need string) map[string]string {
		return map[string]string{
			"charly.yml":         "plugin-gong:\n  module: example.com/gong\n  provide: {type: {gong: {}, bell: {}}}\n",
			"cue.mod/module.cue": "module: \"example.com/gong@v0\"\nlanguage: version: \"v0.18.0\"\ndeps: \"github.com/opencharly/spec@v0\": v: \"v0.0.0\"\n",
			"schema/gong.cue":    "package schema\n\nimport \"github.com/opencharly/spec/schema\"\n\n#GongType: {key: schema.#Name, need: {a?: int, cfg?: schema.#Opaque, free?: {...}, " + need + "}, use: {}}\n#BellType: {key: schema.#Name, need: {}, use: {}}\n",
		}
	}
	src := wordSource(t, map[string]map[string]string{
		"github.com/opencharly/plugin-gong:v1": gong("pair?: {lo!: int, hi!: int}, u?: {x!: int} | {y!: int}, w?: int | {k?: int}, list?: [...{name!: string, r!: int, s?: int}], port?: [...int], only?: {k?: int}, top?: int, m?: {mode!: \"a\", p?: int, l?: [...{name!: string}]} | {mode!: \"b\", l?: [...{name!: string}]}"),
		"github.com/opencharly/plugin-gong:v2": gong("pair?: {lo!: int, hi!: string}, u?: {x?: int, y?: int}, w?: string | {k?: int, q?: int}, list?: [...{name!: string, r?: int, s?: int, q?: int}], port?: [...string], only?: {q?: int}, top?: string, m?: {mode!: \"a\", p?: int, l?: [...{name!: string}]} | {mode!: \"b\", l?: [...{name!: string}]}"),
	})
	for _, c := range []struct{ name, given, own, want string }{
		{"an open value", "cfg: {x: {y: 1}, l: [1, {k: v}]}, free: {x: {y: 1}, s: t}", "", "map[cfg:map[l:[1 map[k:v]] x:map[y:1]] free:map[s:t x:map[y:1]]]"},
		{"half of a map", "pair: {lo: 1, hi: high}, a: 1", "", "map[a:1]"},
		{"a map that the entry has", "pair: {lo: 1, hi: high}", "pair: {lo: 9, hi: 2}", "map[pair:map[hi:2 lo:9]]"},
		{"two alternatives", "u: {x: 1, y: 2}, a: 1", "", "map[a:1]"},
		{"a second alternative", "u: {x: 1, y: 2}, a: 1", "u: {y: 3}", "map[a:1 u:map[y:3]]"},
		{"a map, where a scalar can be too", "w: {k: 1, q: 2}", "", "map[w:map[k:1]]"},
		{"a scalar of another type", "w: text, top: text, a: 1", "", "map[a:1]"},
		{"an element that has less fields", "list: [{name: x, r: 1, q: 2}]", "", "map[list:[map[name:x r:1]]]"},
		{"an element that is not whole", "list: [{name: x, s: 5}, {name: y, r: 1}]", "", "map[list:[map[name:y r:1]]]"},
		{"an element that the entry's own makes whole", "list: [{name: x, s: 5}]", "list: [{name: x, r: 1}]", "map[list:[map[name:x r:1 s:5]]]"},
		{"elements of another type", "port: ['80'], a: 1", "", "map[a:1]"},
		{"a map of nothing that the entry can have", "free: {}, only: {q: 1}, a: 1", "", "map[a:1 free:map[]]"},
		{"an entry whose own value is refused", "list: [{name: y, s: 1}], a: 1", "list: [{name: x}]", `lib/charly.yml:2: one: need.gong.desk.list[0]: "r" is missing`},
		{"an element that is an alias", "free: {z: &e {name: x, r: 1, q: 2}}, list: [*e]", "", "map[free:map[z:map[name:x q:2 r:1]] list:[map[name:x r:1]]]"},
		{"a form that the given part does not fit", "m: {mode: a, p: 1, l: [{name: y}]}", "m: {mode: b, l: [{name: x}]}", "map[m:map[l:[map[name:x]] mode:b]]"},
		{"the parts of two steps", "top: text, a: 1}}}}}\ndefault: {need: {gong: {default: {cfg: {z: 1", "", "map[a:1 cfg:map[z:1]]"},
		{"a null of what the entry's version has not", "top: null, w: null", "top: 3", "map[top:3]"},
	} {
		dir := writeTree(t, map[string]string{
			"charly.yml": "import: {lib: {path: lib}}\nplugin: {gong: '@github.com/opencharly/plugin-gong:v2'}\nsrc: {source: {url: 'https://example.com/x'}}\nweb: {description: d, from: src, require: [lib.a]}\n" +
				"one: {pod: {description: d, from: web, step: [{check: c, command: x}], need: {gong.bell: {}, gong: {default: {" + c.given + "}}}}}\n",
			"lib/charly.yml": "plugin: {gong: '@github.com/opencharly/plugin-gong:v1'}\na: {description: d, default: {need: {gong: {desk: {" + c.own + "}}}}}\nrepo: acme/lib\n",
		})
		r, err := openProject(dir, filepath.Join(dir, "none.yml"), schemaBuiltins(), src, nil)
		if err != nil {
			t.Fatal(err)
		}
		p, err := r.load(filepath.Join(dir, "none.yml"), func(context.Context, servingPlugin, string, string, spec.Ref, any, any) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		if err := p.validate(t.Context(), nil); err != nil {
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v, want %s", c.name, err, c.want)
			}
			continue
		}
		body, err := p.named["one"].body()
		if err != nil {
			t.Fatal(err)
		}
		if got := jsonOf(t, body.Value["need"].(map[string]any)["gong.bell"]); got != "{}" || len(body.Value["step"].([]any)) != 1 {
			t.Errorf("%s: beside the entry of another project, the body has the bells %s and the steps %v", c.name, got, body.Value["step"])
		}
		if got := fmt.Sprint(body.Value["need"].(map[string]any)["gong"].(map[string]any)["desk"]); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// TestTheDefaultsOfTheLocalDocumentAreFinite: a value there that contains itself is an error that names the file.
func TestTheDefaultsOfTheLocalDocumentAreFinite(t *testing.T) {
	file := filepath.Join(writeTree(t, map[string]string{"local.yml": "default: &a {image_registry: *a}\n"}), "local.yml")
	if _, err := localDefault(file); err == nil || !strings.HasPrefix(err.Error(), file+": ") || !strings.Contains(err.Error(), "'a' value contains itself") {
		t.Errorf("%v", err)
	}
}

// TestEveryWordWithoutAPluginIsNamed: a word nothing serves is named where it stands, each one, and so is what is
// wrong elsewhere. Of the node or document that writes it the incomplete schema says nothing (D-VAL-16).
func TestEveryWordWithoutAPluginIsNamed(t *testing.T) {
	p, asked := loadOf(t, `
driver: {pod: ghost_driver}
web:
  description: d
  step:
    - {check: c, ghost: {name: x}}
    - {check: c, phantom: {}}
other: {description: [d]}
good: {description: d}
`, "x: {description: d, step: [{check: c, spook: 1}]}\n")
	err := p.validate(t.Context(), nil)
	if err == nil {
		t.Fatal("the load is valid")
	}
	for _, want := range []string{
		`charly.yml:3: driver word "ghost_driver" is served by no plugin`, `charly.yml:7: verb word "ghost" is served by no plugin`,
		`charly.yml:8: verb word "phantom" is served by no plugin`, `charly.yml:9: other: description`, `charly.yml:1: verb word "spook"`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("want %q in\n%v", want, err)
		}
	}
	if n := strings.Count(err.Error(), "\n"); n != 4 {
		t.Errorf("%d lines, want 5:\n%v", n+1, err)
	}
	if !slices.Equal(asked.order, []string{"validate good"}) {
		t.Errorf("asked = %v", asked.order)
	}
}

// TestAProjectIsNamedByTheShortestWay: a project reached by several ways has the namespace of the shortest,
// and the first by name of equally short ones (D-ROLE-8).
func TestAProjectIsNamedByTheShortestWay(t *testing.T) {
	deep, near := &project{Key: "deep"}, &project{Key: "near"}
	first := &project{Key: "first", Imports: map[string]*project{"x": {Key: "x", Imports: map[string]*project{"deep": deep}}, "both": near}}
	last := &project{Key: "last", Imports: map[string]*project{"deep": deep, "a": near}}
	got := map[string]string{}
	for _, s := range projectScopes(&project{Key: "root", Imports: map[string]*project{"first": first, "last": last}}) {
		got[s.Project.Key] = strings.Join(namesOf(s.Namespace), ".")
	}
	want := map[string]string{"root": "", "first": "first", "last": "last", "x": "first.x", "near": "first.both", "deep": "last.deep"}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// anImplicitVolume is a project that uses the kind volume and does not write it: its mount names no volume (D-VOL-2).
const anImplicitVolume = "app: {pod: {description: d, from: web, mount: {data: {path: /d}}}}\n" + aBox
const aBox = "web: {description: d, from: base}\nbase: {source: {url: 'https://example.com/x'}}\n"

// TestALoadIsNamedByTheRevsOfItsPlugins: the same documents and schemas with another rev of a plugin they use
// are another load, and one of a plugin they do not use is none (D-LOAD-4).
func TestALoadIsNamedByTheRevsOfItsPlugins(t *testing.T) {
	digest := func(dir, moved string) spec.Digest {
		plugins := schemaBuiltins()
		for i := range plugins {
			if strings.HasSuffix(plugins[i].Repo, "/"+moved) {
				plugins[i].Rev = revOf("another rev")
			}
		}
		r, err := openProject(dir, filepath.Join(dir, "none.yml"), plugins, repoSource{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		p, err := r.load(filepath.Join(dir, "none.yml"), nil)
		if err != nil {
			t.Fatal(err)
		}
		if !p.revs {
			t.Error("a plugin at a rev counts as one without")
		}
		return p.Digest
	}
	const candy = "web: {description: d}\n"
	for _, c := range []struct {
		document, moved string
		another         bool
	}{
		{candy, "plugin-candy", true},
		{candy, "plugin-pod", false},
		{anImplicitVolume, "plugin-volume", true},
		{anImplicitVolume, "plugin-inlet", false},
	} {
		dir := writeTree(t, map[string]string{"charly.yml": c.document})
		if got := digest(dir, c.moved) != digest(dir, ""); got != c.another {
			t.Errorf("%s: another rev of %s is another load: %v, want %v", c.document, c.moved, got, c.another)
		}
	}
}

// TestThePluginOfAnImplicitVolumeIsReported (D-PLUG-6): the closure has the plugin that serves the volume of a mount
// that names none, and has none that serves volumes for a pod without a mount.
func TestThePluginOfAnImplicitVolumeIsReported(t *testing.T) {
	for document, want := range map[string]bool{anImplicitVolume: true, "app: {pod: {description: d, from: web}}\n" + aBox: false} {
		p, _ := loadOf(t, document, "base: {description: d}\n")
		out, err := p.closure()
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.ContainsFunc(out.Plugin, func(e spec.ClosurePlugin) bool { return e.Word == "volume" && e.Used }); got != want {
			t.Errorf("%s: the volume plugin is used: %v, want %v", document, got, want)
		}
	}
}

// TestALoadIsNamedByTheLocalDefault: the `default:` of the local document reaches the nodes, so another one is another
// load, and the same one the same load (D-LOAD-4).
func TestALoadIsNamedByTheLocalDefault(t *testing.T) {
	dir := writeTree(t, map[string]string{"charly.yml": "web: {description: d}\n"})
	local := filepath.Join(dir, "local.yml")
	digest := func(written string) spec.Digest {
		t.Helper()
		if err := os.WriteFile(local, []byte(written), 0o600); err != nil {
			t.Fatal(err)
		}
		r, err := openProject(dir, local, schemaBuiltins(), repoSource{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		p, err := r.load(local, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !p.revs {
			t.Error("a load of plugins at a rev counts as one without")
		}
		return p.Digest
	}
	none, one, other := digest("{}\n"), digest("default: {image_registry: ghcr.io/o}\n"), digest("default: {image_registry: ghcr.io/x}\n")
	if none == "" || one == "" || none == one || one == other {
		t.Errorf("without a default %q, with one %q, with another %q", none, one, other)
	}
	if again := digest("# a comment\ndefault: {image_registry: ghcr.io/o}\n"); again != one {
		t.Errorf("the same default gives %q, then %q", one, again)
	}
}

// TestAKindSeesWhatADefaultNames: a node that a `default:` names is a reference of each node that gets it (D-DEF-4).
func TestAKindSeesWhatADefaultNames(t *testing.T) {
	p, _ := loadOf(t, "codex: {harness: {}}\nweb: {source: {url: 'https://example.com/x'}}\napp: {pod: {description: d, from: web}}\ndefault: {need: {harness: {codex: {}}}}\n", "z: {description: d}\n")
	if got := p.kindNode(p.named["app"], nil).Reference["codex"]; got != "codex" {
		t.Errorf("app refers to %q", got)
	}
}

// TestALoadIsNamedByTheFilesItsNodesName: a kind judges a node by the file it names, so another content, a file
// beside it under references/ and a file that is gone are each another load (D-LOAD-4).
func TestALoadIsNamedByTheFilesItsNodesName(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"charly.yml":     "web: {description: d, file: {/etc/web.conf: {copy: etc/web.conf}}}\n",
		"etc/web.conf":   "a",
		"etc/other.conf": "a",
	})
	digest := func() spec.Digest {
		t.Helper()
		r, err := openProject(dir, filepath.Join(dir, "none.yml"), schemaBuiltins(), repoSource{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		p, err := r.load(filepath.Join(dir, "none.yml"), nil)
		if err != nil {
			t.Fatal(err)
		}
		return p.Digest
	}
	write := func(name, data string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755), os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	first := digest()
	if write("etc/other.conf", "b"); digest() != first {
		t.Error("a file no node names changes the digest")
	}
	seen := map[spec.Digest]string{first: "the first load"}
	for _, step := range []struct {
		what string
		do   func()
	}{
		{"another content", func() { write("etc/web.conf", "b") }},
		{"a file under references/", func() { write("etc/references/x.md", "x") }},
		{"another content there", func() { write("etc/references/x.md", "y") }},
		{"no file", func() {
			if err := os.Remove(filepath.Join(dir, "etc/web.conf")); err != nil {
				t.Fatal(err)
			}
		}},
		{"a directory in its place", func() { write("etc/web.conf/part", "p") }},
	} {
		step.do()
		got := digest()
		if other, ok := seen[got]; ok {
			t.Errorf("%s has the digest of %s", step.what, other)
		}
		seen[got] = step.what
	}
}

// saidOnStderr is what do writes to the standard error.
func saidOnStderr(t *testing.T, do func()) string {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	terminal := os.Stderr
	os.Stderr = file
	defer func() { os.Stderr = terminal }()
	do()
	said, err := os.ReadFile(file.Name())
	if err := errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
	return string(said)
}

// TestALoadWithAWorkingTreeHasNoRevs: a plugin candy of the project itself is a working tree.
func TestALoadWithAWorkingTreeHasNoRevs(t *testing.T) {
	files := map[string]string{}
	for name, f := range schemaPlugin("mine", "#CommandCheck: schema.#Text\n", "verb:command").Tree.(fstest.MapFS) {
		files[name] = string(f.Data)
	}
	files["charly.yml"] = "repo: github.com/opencharly/plugin-command\nmine: {description: d, module: example.com/mine, provide: {verb: {command: {}}}}\nweb: {description: d, step: [{check: c, command: 'true'}]}\n"
	dir := writeTree(t, files)
	r, err := openProject(dir, filepath.Join(dir, "none.yml"), schemaBuiltins(), repoSource{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.load(filepath.Join(dir, "none.yml"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.revs {
		t.Error("a plugin without a rev counts as one at a rev")
	}
}

// TestTheKindsJudgeALoadOnce: a load the kinds accept is not put to them again, and its warnings are said again.
// One they refuse is, and so is one whose plugin has no rev (D-LOAD-4).
func TestTheKindsJudgeALoadOnce(t *testing.T) {
	root := "web: {description: d}\n"
	for name, tc := range map[string]struct {
		severity string
		tree     bool
		asked    int
	}{
		"accepted":       {"warning", false, 1},
		"refused":        {"error", false, 2},
		"a working tree": {"warning", true, 2},
	} {
		t.Run(name, func(t *testing.T) {
			store := storekit.OpenStoreDir(t.TempDir())
			p, asked := loadOf(t, root, "tool: {description: d}\n")
			p.revs = p.revs && !tc.tree
			asked.say["web"] = []spec.Diagnostic{{Severity: tc.severity, Message: "is odd"}}
			for range 2 {
				said := saidOnStderr(t, func() {
					if err := p.validate(t.Context(), store); (err != nil) != (tc.severity == "error") {
						t.Errorf("err = %v", err)
					}
				})
				if strings.Contains(said, "warning: ") != (tc.severity == "warning") {
					t.Errorf("said %q", said)
				}
			}
			if got := len(asked.order); got != 2*tc.asked {
				t.Errorf("%d calls for 2 nodes, want each asked %d times", got, tc.asked)
			}
		})
	}
}

// TestAnEntryIsJudgedWithItsDefaults (D-DEF-4): where one schema judges an entry and its default, nothing of the default is
// left out for the entry's sake, and the error is the node's.
func TestAnEntryIsJudgedWithItsDefaults(t *testing.T) {
	src := wordSource(t, map[string]map[string]string{"github.com/opencharly/plugin-gong:v1": {
		"charly.yml":         "plugin-gong:\n  module: example.com/gong\n  provide: {type: {gong: {}}}\n",
		"cue.mod/module.cue": "module: \"example.com/gong@v0\"\nlanguage: version: \"v0.18.0\"\ndeps: \"github.com/opencharly/spec@v0\": v: \"v0.0.0\"\n",
		"schema/gong.cue":    "package schema\n\nimport \"github.com/opencharly/spec/schema\"\n\n#GongType: {key: schema.#Name, need: {a?: int, top?: int}, use: {}}\n",
	}})
	dir := writeTree(t, map[string]string{"charly.yml": "plugin: {gong: '@github.com/opencharly/plugin-gong:v1'}\nsrc: {source: {url: 'https://example.com/x'}}\nweb: {description: d, from: src}\n" +
		"one: {pod: {description: d, from: web, need: {gong: {desk: {a: 1}}}}}\ndefault: {need: {gong: {desk: {top: text}}}}\n"})
	r, err := openProject(dir, filepath.Join(dir, "none.yml"), schemaBuiltins(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.load(filepath.Join(dir, "none.yml"), func(context.Context, servingPlugin, string, string, spec.Ref, any, any) error { return nil })
	if err == nil {
		err = p.validate(t.Context(), nil)
	}
	if err == nil || !strings.Contains(err.Error(), "one: need.gong.desk.top: ") {
		t.Errorf("it says %v, want the node's need", err)
	}
}

// TestTheSchemaOfTheHostsDefaultNamesTheLoad (D-LOAD-4): the same text read by another schema is another load.
func TestTheSchemaOfTheHostsDefaultNamesTheLoad(t *testing.T) {
	r, err := parsedFrom(writeTree(t, map[string]string{"charly.yml": ""}), nil)
	if err != nil {
		t.Fatal(err)
	}
	step := hostStep{body: &yaml.Node{Kind: yaml.MappingNode}}
	one, _, err := r.digest(step)
	step.kinds.digest[0]++
	other, _, errOther := r.digest(step)
	if err != nil || errOther != nil || one == other {
		t.Errorf("%s and %s, %v %v", one, other, err, errOther)
	}
}

// TestWhatCannotBeReadOfAScalar: a port that is not what its tag says keeps its text, beside one that does not; and no
// load is named after a local step that cannot be read.
func TestWhatCannotBeReadOfAScalar(t *testing.T) {
	bad := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "abc"}
	if got := plainText(bad) + " " + plainText(&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "0x10"}); got != "abc 16" {
		t.Errorf("they read %q", got)
	}
	r, err := parsedFrom(writeTree(t, map[string]string{"charly.yml": ""}), nil)
	if err != nil {
		t.Fatal(err)
	}
	if digest, _, err := r.digest(hostStep{body: bad}); err == nil {
		t.Errorf("the load is named %s", digest)
	}
}
