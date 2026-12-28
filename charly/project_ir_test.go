package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestTheKeysOfAnOperatingSystem (D-SRC-2): its name, its family, the words it inherits, each followed by those the
// `os` of that name adds. That `os` is the one of its own project before one of another.
func TestTheKeysOfAnOperatingSystem(t *testing.T) {
	const os = "{os: {description: d, package_manager: pacman, init: {container: sup, system: sup}, family: "
	documents := map[string]string{
		"charly.yml": "repo: acme/app\nimport: {lib: {path: lib}}\n" +
			"mine: " + os + "cachy, inherit: [arch, extra]}}\n" +
			"arch: " + os + "arch, inherit: [cachy, own]}}\n" +
			"sup: {init: {description: d, format: supervisord, unit_dir: /a}}\n",
		"lib/charly.yml": "cachy: " + os + "arch, inherit: [linux]}}\narch: " + os + "of-lib}}\nsup: {init: {description: d, format: supervisord, unit_dir: /a}}\n",
	}
	t.Setenv("CHARLY_CONFIG_HOME", t.TempDir())
	load, err := projectIn(t.Context(), writeTree(t, documents), false).loaded(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, err := load.overridesOf(load.named["mine"])
	if want := []spec.Name{"mine", "cachy", "arch", "of-lib", "linux", "extra"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("got %v, %v, want %v", got, err, want)
	}
}

// TestWhatABoxCopiesIsAFileOfItsRepository (D-IR-9).
func TestWhatABoxCopiesIsAFileOfItsRepository(t *testing.T) {
	for change, want := range map[[2]string]string{
		{"copy: files/a", "copy: files/none"}:                            "base: ${HOME}/a: invalid: ",
		{"copy: files/a", "copy: files"}:                                 "base: ${HOME}/a: invalid: ",
		{"base_user: ada", "base_user: eve"}:                             "no candy of the stack makes one",
		{"require: [tool]", "require: [tool], service: {pi: {exec: x}}"}: "both give the service pi an `exec`",
	} {
		_, _, build := bakery(t, strings.Replace(boxes, change[0], change[1], 1))
		if out, err := build(`{"identity":"web","form":"image"}`); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, %v, want %s", change[1], out, err, want)
		}
	}
}

// TestAnAgentDefinitionIsAFileOfItsName, in the `agent_dir` of a harness.
func TestAnAgentDefinitionIsAFileOfItsName(t *testing.T) {
	document := strings.NewReplacer("location: skills/use-tool/SKILL.md, ", "location: skills/agents/use-tool.md, agent: {}, ", "skill_dir:", "agent_dir:").Replace(boxes)
	b, _, build := bakery(t, document)
	if _, err := build(`{"identity":"web","form":"image"}`); err != nil {
		t.Fatal(err)
	}
	if got := actions(t, b.built[1].Ir); !strings.Contains(got, `"path":"/home/of-ada/skills/use-tool.md"`) || strings.Contains(got, "more") {
		t.Errorf("got %s", got)
	}
}
