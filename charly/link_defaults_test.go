package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/opencharly/spec/spec"
)

// writeLocalDocument points the local document (spec.DeployConfigEnv) at a fresh file holding body.
func writeLocalDocument(t *testing.T, body string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "charly.yml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(spec.DeployConfigEnv, path)
}

// TestMergeDefaultStep_ByShape pins D-DEF-3's merge: maps per key, lists of named entries per
// name, any other value replaced, an explicit null clearing (D-DEF-5).
func TestMergeDefaultStep_ByShape(t *testing.T) {
	base := map[string]any{
		"image_registry": "ghcr.io/project",
		"update_gate":    "project-gate",
		"publish":        map[string]any{"web": map[string]any{"port": 80}, "api": map[string]any{"port": 81}},
		"list":           []any{map[string]any{"name": "a", "v": 1}, map[string]any{"name": "b", "v": 2}},
		"plain":          []any{"x", "y"},
	}
	over := map[string]any{
		"image_registry": "registry.local:5000",
		"update_gate":    nil,
		"publish":        map[string]any{"web": map[string]any{"port": 8080}},
		"list":           []any{map[string]any{"name": "b", "v": 20}, map[string]any{"name": "c", "v": 3}},
		"plain":          []any{"z"},
	}
	got := mergeDefaultStep(base, over)
	want := map[string]any{
		"image_registry": "registry.local:5000",
		"publish":        map[string]any{"web": map[string]any{"port": 8080}, "api": map[string]any{"port": 81}},
		"list":           []any{map[string]any{"name": "a", "v": 1}, map[string]any{"name": "b", "v": 20}, map[string]any{"name": "c", "v": 3}},
		"plain":          []any{"z"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mergeDefaultStep =\n%#v\nwant\n%#v", got, want)
	}
	if mergeDefaultStep(nil, nil) != nil {
		t.Fatal("two absent steps must merge to absent")
	}
}

// TestLinkDocumentDefaults_LocalOverProject proves D-CANDY-10 through the loader: the local
// document's `default:` overrides the project document's per field, on the root project and on
// every mounted namespace, and a field only the project sets survives.
func TestLinkDocumentDefaults_LocalOverProject(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", `default:
  image_registry: ghcr.io/project
  update_gate: project-gate
import:
  - ns: ./ns.yml
`)
	writeFixture(t, root, "ns.yml", `default:
  image_registry: ghcr.io/namespace
nsbox:
  description: namespace box
  from: basebox
`)
	writeLocalDocument(t, "default:\n  image_registry: registry.local:5000\n")

	uf, _, err := LoadUnified(root)
	if err != nil {
		t.Fatalf("LoadUnified: %v", err)
	}
	if uf.Default == nil || uf.Default.ImageRegistry != "registry.local:5000" {
		t.Fatalf("root Default = %+v, want the local document's image_registry", uf.Default)
	}
	if uf.Default.UpdateGate != "project-gate" {
		t.Fatalf("root Default.UpdateGate = %q, want the project's value kept beside the local override", uf.Default.UpdateGate)
	}
	ns := uf.Namespaces["ns"]
	if ns == nil || ns.Default == nil || ns.Default.ImageRegistry != "registry.local:5000" {
		t.Fatalf("namespace Default = %+v, want the local document's image_registry", ns)
	}
}

// TestLinkDocumentDefaults_ExplicitNullClears pins D-DEF-5 across documents: the local document's
// explicit null clears the project's value.
func TestLinkDocumentDefaults_ExplicitNullClears(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", "default:\n  image_registry: ghcr.io/project\n  update_gate: g\n")
	writeLocalDocument(t, "default:\n  image_registry: null\n")
	uf, _, err := LoadUnified(root)
	if err != nil {
		t.Fatalf("LoadUnified: %v", err)
	}
	if uf.Default == nil || uf.Default.ImageRegistry != "" || uf.Default.UpdateGate != "g" {
		t.Fatalf("Default = %+v, want image_registry cleared and update_gate kept", uf.Default)
	}
}

// TestLinkDocumentDefaults_LocalChangeReKeysCache proves the step runs on the walk envelope the
// materialized-tree cache keys on: two loads of the SAME project under two local documents see two
// effective registries, never the first load's cached tree.
func TestLinkDocumentDefaults_LocalChangeReKeysCache(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", "default:\n  image_registry: ghcr.io/project\n")
	for _, reg := range []string{"first.local:5000", "second.local:5000"} {
		writeLocalDocument(t, "default:\n  image_registry: "+reg+"\n")
		uf, _, err := LoadUnified(root)
		if err != nil {
			t.Fatalf("LoadUnified: %v", err)
		}
		if uf.Default == nil || string(uf.Default.ImageRegistry) != reg {
			t.Fatalf("Default = %+v, want image_registry %q (a stale cached tree?)", uf.Default, reg)
		}
	}
}

// TestLinkDocumentDefaults_ReachesThePluginWalkLeg proves a plugin's executor-driven load sees the
// resolved value: the loader-walk reverse leg (what loaderkit.LoadUnifiedViaExecutor calls) returns
// an envelope whose root document carries the effective `default:`.
func TestLinkDocumentDefaults_ReachesThePluginWalkLeg(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", "default:\n  image_registry: ghcr.io/project\n")
	writeLocalDocument(t, "default:\n  image_registry: registry.local:5000\n")
	data, err := os.ReadFile(filepath.Join(root, "charly.yml"))
	if err != nil {
		t.Fatal(err)
	}
	req, err := json.Marshal(spec.LoaderWalkRequest{Dir: root, RootData: data})
	if err != nil {
		t.Fatal(err)
	}
	out, err := hostBuildLoaderWalk(context.Background(), req, buildEngineContext{})
	if err != nil {
		t.Fatalf("loader-walk: %v", err)
	}
	var lp spec.LoadedProject
	if err := json.Unmarshal(out, &lp); err != nil {
		t.Fatal(err)
	}
	v, ok, err := directiveValue(lp.Docs[0].Directives, defaultKey)
	if err != nil || !ok {
		t.Fatalf("root document carries no default: (ok=%v err=%v)", ok, err)
	}
	if got := v.(map[string]any)["image_registry"]; got != "registry.local:5000" {
		t.Fatalf("walk envelope image_registry = %v, want the local document's", got)
	}
}

// TestLinkDocumentDefaults_NoLocalDocumentLeavesProject: with no local document the project's own
// `default:` is the effective one, unchanged.
func TestLinkDocumentDefaults_NoLocalDocumentLeavesProject(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", "default:\n  image_registry: ghcr.io/project\n")
	t.Setenv(spec.DeployConfigEnv, filepath.Join(t.TempDir(), "absent.yml"))
	uf, _, err := LoadUnified(root)
	if err != nil {
		t.Fatalf("LoadUnified: %v", err)
	}
	if uf.Default == nil || uf.Default.ImageRegistry != "ghcr.io/project" {
		t.Fatalf("Default = %+v, want the project's image_registry", uf.Default)
	}
}
