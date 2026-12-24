package main

import (
	"encoding/json"
	"slices"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/spec/spec"
)

// box is a box of a project, made from the box or image that from names.
func box(from string) []byte { return []byte(`{"from": "` + from + `"}`) }

// TestFindImageByLeaf covers the discovery dual used by ensure-image's
// build-fallback: a bare basename (extracted from a full registry ref) must be
// found wherever it lives — root or an imported namespace — and returned as the
// qualified ref the build/resolve paths accept.
func TestFindImageByLeaf(t *testing.T) {
	cfg := &spec.Config{
		Box:        spec.BoxMap{"app": box("x")},
		Namespaces: map[string]*spec.Config{"sub": {Box: spec.BoxMap{"widget": box("x")}}},
	}

	if got, ok := cfg.FindBoxByLeaf("app"); !ok || got != "app" {
		t.Errorf("FindBoxByLeaf(\"app\") = %q,%v; want \"app\",true (root hit, bare)", got, ok)
	}
	if got, ok := cfg.FindBoxByLeaf("widget"); !ok || got != "sub.widget" {
		t.Errorf("FindBoxByLeaf(\"widget\") = %q,%v; want \"sub.widget\",true (namespaced hit, qualified)", got, ok)
	}
	if got, ok := cfg.FindBoxByLeaf("absent"); ok {
		t.Errorf("FindBoxByLeaf(\"absent\") = %q,true; want \"\",false", got)
	}
}

// TestImageNames: the names are sorted, and a disabled box is not among them.
func TestImageNames(t *testing.T) {
	cfg := &spec.Config{Box: spec.BoxMap{"b": box("x"), "a": box("x"), "disabled-image": []byte(`{"enabled": false}`)}}
	if names := cfg.BoxNames(); !slices.Equal(names, []string{"a", "b"}) {
		t.Errorf("BoxNames() = %v, want [a b]", names)
	}
}

// TestResolveImageRef_Qualified: a plain name resolves in the project, a qualified one in its namespace.
func TestResolveImageRef_Qualified(t *testing.T) {
	sub := &spec.Config{Box: spec.BoxMap{"widget": box("fedora-src")}}
	cfg := &spec.Config{Box: spec.BoxMap{"app": box("sub.widget")}, Namespaces: map[string]*spec.Config{"sub": sub}}
	if _, _, ok := cfg.ResolveBoxRef("app"); !ok {
		t.Error("bare ref 'app' did not resolve in root")
	}
	img, in, ok := cfg.ResolveBoxRef("sub.widget")
	if !ok {
		t.Fatal("qualified ref 'sub.widget' did not resolve")
	}
	if img.From != "fedora-src" {
		t.Errorf("sub.widget from = %q, want fedora-src", img.From)
	}
	if in != sub {
		t.Error("the qualified ref did not resolve in its namespace")
	}
}

// TestWalkBaseChain_RootInternalOnly: the walk follows a base of the same project and stops at one of a namespace,
// which is an image of its own.
func TestWalkBaseChain_RootInternalOnly(t *testing.T) {
	cfg := &spec.Config{
		Box:        spec.BoxMap{"parent": box("fedora-src"), "child": box("parent"), "nschild": box("sub.widget")},
		Namespaces: map[string]*spec.Config{"sub": {Box: spec.BoxMap{"widget": box("fedora-src")}}},
	}
	for name, want := range map[string][]string{"child": {"child", "parent"}, "nschild": {"nschild"}} {
		var got []string
		for _, n := range cfg.WalkBaseChain(name) {
			got = append(got, n.Name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("WalkBaseChain(%q) = %v; want %v", name, got, want)
		}
	}
}

// TestProjectTemplates_NamespaceQualified: a cluster of an imported project is there under its qualified name only.
func TestProjectTemplates_NamespaceQualified(t *testing.T) {
	uf := &spec.UnifiedFile{Namespaces: map[string]*spec.UnifiedFile{"fedora": {
		PluginKinds: map[string]map[string]json.RawMessage{"kubernetes": {"prod-cluster": []byte(`{"kubeconfig_context":"fedora-prod-ctx"}`)}},
	}}}
	tpl := uf.ProjectTemplates()
	if tpl == nil {
		t.Fatal("ProjectTemplates returned nil")
	}
	if _, ok := tpl.Kubernetes["prod-cluster"]; ok {
		t.Error("prod-cluster is visible without its namespace")
	}
	if len(tpl.Kubernetes["fedora.prod-cluster"]) == 0 {
		t.Errorf("fedora.prod-cluster is missing or empty: %v", tpl.Kubernetes)
	}
}

// TestProjectConfig: the project keeps the registry of its document and its boxes.
func TestProjectConfig(t *testing.T) {
	uf := &spec.UnifiedFile{Default: &spec.DocumentDefault{ImageRegistry: "r.example.com"}, Box: spec.BoxMap{"foo": box("alpine-src")}}
	cfg := uf.ProjectConfig()
	if cfg.Default == nil || cfg.Default.ImageRegistry != "r.example.com" {
		t.Errorf("Default = %+v", cfg.Default)
	}
	if foo, _ := cfg.BoxConfig("foo"); foo.From != "alpine-src" {
		t.Errorf("Box.foo.From = %q, want alpine-src", foo.From)
	}
}

// TestNodeForm_KindNamedEntity: a box named like a kind is still a node.
func TestNodeForm_KindNamedEntity(t *testing.T) {
	var node yaml.Node
	if err := yaml.Unmarshal([]byte("kubernetes:\n  description: kubernetes box\n  from: fedora\n"), &node); err != nil {
		t.Fatal(err)
	}
	if shape, err := spec.ClassifyDoc(&node); err != nil || shape != spec.DocShapeNode {
		t.Errorf("ClassifyDoc = %v (err %v), want DocShapeNode", shape, err)
	}
}
