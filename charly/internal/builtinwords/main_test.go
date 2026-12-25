package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	designSchema = `package design

_role: {kind: {}, api: {}, host: {core: true}}
_capability: {kind: {}, api: {}, host: {}, gpu: {}}
_subsystemDefault: {pod: "podman"}
_kindWord: ["pod"]
_deploymentKindWord: ["pod", "agent"]
_verbWord: ["file"]
`
	designText = "# Design\n\n`other` is no command.\n\n## 22. Command line\n\n| Group | Commands |\n|---|---|\n" +
		"| boxes | `box build <box> [--emit]`, `box new` |\n| host | `local-install [--x]`, `agent …` (`run`), `version`, `help` |\n\n`late` is none either.\n"
)

// tree writes files below a new directory.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func plugin(provide string) string {
	return "repo: github.com/opencharly/plugin-x\nother:\n  description: A candy that is no plugin.\n  provide: {type: {gpu: {}}}\n" +
		"x:\n  module: github.com/opencharly/plugin-x\n  provide: {" + provide + "}\n"
}

const everything = "kind: {pod: {}, agent: {}, candy: {}}, verb: {file: {}}, driver: {podman: {}}, subcommand: {box: {}, local_install: {}, agent: {}, run: {}}"

func TestTheMissingWordsOfARelease(t *testing.T) {
	design := tree(t, map[string]string{"DESIGN.cue": designSchema, "DESIGN.md": designText})
	for name, c := range map[string]struct {
		plugins map[string]string
		want    string
	}{
		"a list that is complete": {map[string]string{"a/charly.yml": plugin(everything), "b/charly.yml": plugin("type: {gpu: {}}")}, ""},
		"one word is missing":     {map[string]string{"a/charly.yml": plugin(everything)}, "missing type:gpu"},
		"one plugin alone": {map[string]string{"a/charly.yml": plugin("kind: {pod: {}}")},
			"missing driver:podman, missing kind:agent, missing kind:candy, missing subcommand:agent, missing subcommand:box, missing subcommand:local_install, missing subcommand:run, missing type:gpu, missing verb:file"},
		"a plugin that is on demand":     {map[string]string{"a/charly.yml": plugin(everything + ", type: {gpu: {}}"), "b/charly.yml": plugin("verb: {acme.scan: {}}")}, "not built in: b"},
		"an api one needs":               {map[string]string{"a/charly.yml": plugin(everything+", type: {gpu: {}}") + "  need: {api: {sign: {}}}\n"}, "missing api:sign"},
		"the plugin of an api one needs": {map[string]string{"a/charly.yml": plugin(everything+", type: {gpu: {}}") + "  need: {api: {sign: {}}}\n", "b/charly.yml": plugin("api: {sign: {}}")}, ""},
		"two on demand that need each other": {map[string]string{"a/charly.yml": plugin(everything + ", type: {gpu: {}}"),
			"b/charly.yml": plugin("api: {one: {}}") + "  need: {api: {two: {}}}\n", "c/charly.yml": plugin("api: {two: {}}") + "  need: {api: {one: {}}}\n"},
			"not built in: b, not built in: c"},
	} {
		got, err := compare(design, tree(t, c.plugins))
		if err != nil || strings.Join(got, ", ") != c.want {
			t.Errorf("%s: %v, %v; want %q", name, got, err, c.want)
		}
	}
}

// TestAnUnreadableListIsNoCompleteOne: what cannot be read ends with an error, and never with an empty list.
func TestAnUnreadableListIsNoCompleteOne(t *testing.T) {
	plugins := tree(t, map[string]string{"a/charly.yml": plugin(everything + ", type: {gpu: {}}")})
	for _, table := range []string{"_role", "_capability", "_subsystemDefault", "_kindWord", "_deploymentKindWord", "_verbWord"} {
		design := tree(t, map[string]string{"DESIGN.cue": strings.Replace(designSchema, "\n"+table+":", "\n"+table+"Old:", 1), "DESIGN.md": designText})
		if got, err := compare(design, plugins); err == nil || !strings.Contains(err.Error(), table) {
			t.Errorf("without %s: %v, %v", table, got, err)
		}
	}
	for name, c := range map[string][2]string{
		"no design": {t.TempDir(), plugins},
		"no table of commands": {tree(t, map[string]string{"DESIGN.cue": designSchema,
			"DESIGN.md": strings.Replace(designText, "Command line", "Commands", 1)}), plugins},
		"no plugin": {tree(t, map[string]string{"DESIGN.cue": designSchema, "DESIGN.md": designText}), t.TempDir()},
	} {
		if got, err := compare(c[0], c[1]); err == nil {
			t.Errorf("%s: %v and no error", name, got)
		}
	}
}

// TestTheWordsOfTheCarriedPlugins: the documents the binary carries are read as they are.
func TestTheWordsOfTheCarriedPlugins(t *testing.T) {
	plugins, err := carriedPlugins("../../builtin")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range plugins {
		if p.name == "plugin-candy" && slices.Contains(p.provides, "kind:candy") && slices.Contains(p.provides, "subcommand:candy") {
			return
		}
	}
	t.Errorf("plugin-candy and its two keys are not in %v", plugins)
}
