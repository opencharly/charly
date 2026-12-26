package main

import (
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/opencharly/spec/spec"
)

// schemaBuiltins are the plugins of schemaScope as built-in ones, each at its own rev, the candy first.
func schemaBuiltins() []builtinPlugin {
	scope := schemaScope()
	out := make([]builtinPlugin, 0, len(scope))
	for _, p := range scope {
		out = append(out, builtinOf(p))
	}
	return out
}

// builtinOf is p as a built-in plugin, with a manifest that provides its words.
func builtinOf(p wordPlugin) builtinPlugin {
	manifest := p.Label + ":\n  module: m\n  provide:\n"
	for _, key := range p.Keys {
		role, word, _ := strings.Cut(string(key), ":")
		manifest += "    " + role + ": {" + word + ": {}}\n"
	}
	tree := maps.Clone(p.Tree.(fstest.MapFS))
	tree["charly.yml"] = &fstest.MapFile{Data: []byte(manifest)}
	return builtinPlugin{Repo: "github.com/opencharly/" + p.Label, Rev: revOf(p.Label), Tag: "v2026.001.0000", Tree: tree}
}

// TestADocumentsWordsStandWhereTheSchemaHasThem: a kind, a verb, a capability type and a driver are found
// at every depth the composed schema gives them, and the same names elsewhere are none.
func TestADocumentsWordsStandWhereTheSchemaHasThem(t *testing.T) {
	root := writeTree(t, map[string]string{"charly.yml": `driver: {pod: podman}
web:
  description: glow
  step:
    - run: command
      command: "true"
    - check: kernel_param
      kernel_param: {name: command}
      timeout: 5s
  need:
    lamp: {desk: {watt: 5}}
    gpu: {amd: {}}
  inner:
    description: d
    use: {driver_api: {podman: {}}}
app:
  pod:
    description: d
    from: web
    step:
      - {check: lit, glow: {lit: true}}
    side:
      local:
        description: d
  db:
    pod: {description: d, from: web, provide: {env: {A: {value: lamp}}}}
`})
	r, err := parsedFrom(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	words := r.Scopes[0].Project.Words[0].Words
	got := make([]string, 0, len(words))
	for _, w := range words {
		got = append(got, fmt.Sprintf("%d %s:%s", w.Line, w.Class, w.Word))
	}
	want := []string{"1 driver:podman", "2 kind:candy", "8 verb:kernel_param", "11 type:lamp", "12 type:gpu", "13 kind:candy", "15 type:driver_api", "15 driver:podman", "16 kind:pod", "21 verb:glow", "22 kind:local", "25 kind:pod", "26 type:env"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("words:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestTheWordsUnderARoleAreWordsOfThatRole (D-CAP-2): the role is core's, so no plugin serves it. The words a
// plugin candy provides are its own, and one that a candy needs is a word like any other.
func TestTheWordsUnderARoleAreWordsOfThatRole(t *testing.T) {
	project := func(need string) error {
		files := map[string]string{}
		for name, file := range schemaPlugin("lit", "#LitCheck: {}\n", "verb:lit").Tree.(fstest.MapFS) {
			files[name] = string(file.Data)
		}
		files["charly.yml"] = "repo: acme/plugin-lit\nplugin-lit:\n  description: d\n  module: github.com/acme/plugin-lit\n  provide:\n    verb: {lit: {}}\n" + need
		_, err := projectClosure(writeTree(t, files), schemaBuiltins())
		return err
	}
	for name, tc := range map[string]struct{ need, want string }{
		"provided":      {"", ""},
		"served":        {"  need: {verb: {command: {}}}\n", ""},
		"used api":      {"  use: {api: {nowhere: {}}}\n", ""},
		"needed api":    {"  need: {api: {nowhere: {}}}\n", `charly.yml:7: api word "nowhere" is served by no plugin`},
		"used verb":     {"  use: {verb: {nowhere: {}}}\n", `charly.yml:7: verb word "nowhere" is served by no plugin`},
		"core's row":    {"  need: {host: {transition: {}}}\n", ""},
		"nobody has it": {"  need: {verb: {nowhere: {}}}\n", `charly.yml:7: verb word "nowhere" is served by no plugin`},
	} {
		if err := project(tc.need); (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

// TestProjectClosureJudgesTheWordsOfItsDocuments loads a project end to end: the built-in plugins its
// words use are reported, and a word nothing serves is an error at its line (D-PLUG-6, D-VAL-16).
func TestProjectClosureJudgesTheWordsOfItsDocuments(t *testing.T) {
	dir := writeTree(t, map[string]string{"charly.yml": "discover: [candy]\n", "candy/web/charly.yml": "web:\n  description: d\n  step:\n    - {check: c, command: 'true'}\n"})
	out, err := projectClosure(dir, schemaBuiltins())
	if err != nil {
		t.Fatal(err)
	}
	used := make([]spec.Name, 0, len(out.Plugin))
	for _, p := range out.Plugin {
		used = append(used, p.Word)
	}
	if fmt.Sprint(used) != "[candy command]" {
		t.Errorf("used = %v", used)
	}
	dir = writeTree(t, map[string]string{"charly.yml": "web:\n  description: d\n  step:\n    - check: c\n      ghost: {}\n"})
	if _, err := projectClosure(dir, schemaBuiltins()); err == nil || !strings.Contains(err.Error(), filepath.Join(dir, "charly.yml")+`:5: verb word "ghost"`) {
		t.Errorf("err = %v", err)
	}
}
