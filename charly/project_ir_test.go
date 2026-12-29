package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/opencharly/charly/charly/internal/ir"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// TestTheKeysOfAnOperatingSystem (D-SRC-2): its name, its family, the words it inherits, each followed by those the
// `os` of that name adds. That `os` is the one of its own project before one of another.
func TestTheKeysOfAnOperatingSystem(t *testing.T) {
	const os = "{os: {description: d, package_manager: pacman, init: {container: sup, system: sup}, family: "
	documents := map[string]string{
		"charly.yml": "repo: acme/app\nimport: {lib: {path: lib}}\n" +
			"mine: " + os + "cachy, inherit: [arch, extra, tool, other]}}\n" +
			"tool: {description: no os, package: [curl]}\n" +
			"arch: " + os + "arch, inherit: [cachy, own]}}\n" +
			"sup: {init: {description: d, format: supervisord, unit_dir: /a}}\n",
		"lib/charly.yml": "repo: acme/lib\ncachy: " + os + "arch, inherit: [linux]}}\narch: " + os + "of-lib}}\nother: {description: no os, package: [curl]}\nsup: {init: {description: d, format: supervisord, unit_dir: /a}}\n",
	}
	t.Setenv("CHARLY_CONFIG_HOME", t.TempDir())
	load, err := projectIn(t.Context(), writeTree(t, documents), false).loaded(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, err := load.overridesOf(load.named["mine"])
	if want := []spec.Name{"mine", "cachy", "arch", "of-lib", "linux", "extra", "tool", "other"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("got %v, %v, want %v", got, err, want)
	}
}

// TestTheNearestNodeSaysWhatANodeRefersTo: a field that the node itself does not write is that of the node it is made of.
func TestTheNearestNodeSaysWhatANodeRefersTo(t *testing.T) {
	written := func(text string) *yaml.Node {
		var document yaml.Node
		if err := yaml.Unmarshal([]byte(text), &document); err != nil {
			t.Fatal(err)
		}
		return document.Content[0]
	}
	far, near, other := &linkedNode{documentNode: &documentNode{Body: written("{from: a, os: a}")}}, &linkedNode{documentNode: &documentNode{Body: written("{from: b}")}}, &linkedNode{}
	n := &linkedNode{documentNode: &documentNode{Body: written("{description: d}")}, Same: []*linkedNode{near}, Source: []*linkedNode{far}}
	l := &projectLink{targets: map[*yaml.Node]*linkedNode{field(near.Body, "from"): near, field(far.Body, "from"): far, field(far.Body, "os"): other}}
	if l.refersTo(n, "from") != near || l.refersTo(n, "os") != other || l.refersTo(n, "owner") != nil {
		t.Errorf("got %p, %p and %p, want %p, %p and none", l.refersTo(n, "from"), l.refersTo(n, "os"), l.refersTo(n, "owner"), near, other)
	}
}

// TestAStartImageThatCannotBeReadHasNoAccount: the account the stack makes does not stand in for an error.
func TestAStartImageThatCannotBeReadHasNoAccount(t *testing.T) {
	stack := []ir.Candy{{Body: map[string]any{"user": map[string]any{"ada": map[string]any{}}}}}
	if got, err := (&loadedProject{}).nameOf("ada", stack, t.TempDir())("HOME"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("got %q, %v", got, err)
	}
}

// TestWhatABoxCopiesIsAFileOfItsRepository (D-IR-9).
func TestWhatABoxCopiesIsAFileOfItsRepository(t *testing.T) {
	for change, want := range map[[2]string]string{
		{"copy: files/a", "copy: files/none"}:                            "base: ${HOME}/a: ",
		{"copy: files/a", "copy: files"}:                                 "base: ${HOME}/a: ",
		{"base_user: ada", "base_user: eve"}:                             "no candy of the stack makes one",
		{"require: [tool]", "require: [tool], service: {pi: {exec: x}}"}: "both give the service pi an `exec`",
	} {
		_, _, build := bakery(t, strings.Replace(boxes, change[0], change[1], 1))
		if out, err := build(`{"identity":"web","form":"image"}`); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, %v, want %s", change[1], out, err, want)
		}
	}
}

// TestADownloadWithoutADigestGetsTheOneItHas (D-STORE-5): core resolves it before the build, and a second box finds it
// in the store.
func TestADownloadWithoutADigestGetsTheOneItHas(t *testing.T) {
	const content = "what is there"
	var asked atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		_, _ = io.WriteString(w, content)
	}))
	t.Cleanup(server.Close)
	before := http.DefaultClient.Transport
	t.Cleanup(func() { http.DefaultClient.Transport = before })
	http.DefaultClient.Transport = server.Client().Transport
	from := "file: {/x: {download: {url: '" + server.URL + "/x'}}}"
	b, _, build := bakery(t, boxes+"one: {description: d, from: src, "+from+"}\ntwo: {description: d, from: src, entrypoint: [/x], "+from+"}\n")
	for _, box := range []string{"one", "two"} {
		if _, err := build(`{"identity":"` + box + `","form":"image"}`); err != nil {
			t.Fatal(err)
		}
		want := `"sha256":"` + strings.TrimPrefix(contentDigest([]byte(content)), "sha256:") + `"`
		if got := actions(t, b.built[len(b.built)-1].Ir); !strings.Contains(got, want) {
			t.Errorf("%s has %s, want %s", box, got, want)
		}
	}
	if asked.Load() != 1 {
		t.Errorf("it was downloaded %d times", asked.Load())
	}
}

// TestAnAgentDefinitionIsAFileOfItsName, in the `agent_dir` of a harness.
func TestAnAgentDefinitionIsAFileOfItsName(t *testing.T) {
	document := strings.NewReplacer("location: skills/use-tool/SKILL.md, ", "location: skills/agents/use-tool.md, agent: {}, ", "skill_dir:", "agent_dir:").Replace(boxes)
	b, _, build := bakery(t, document)
	if _, err := build(`{"identity":"web","form":"image"}`); err != nil {
		t.Fatal(err)
	}
	if got := actions(t, b.built[1].Ir); !strings.Contains(got, `"path":"/home/of-ada/skills/use-tool.md"`) || strings.Contains(got, "references") {
		t.Errorf("got %s", got)
	}
}
