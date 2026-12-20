package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// writeDoc writes a charly.yml into dir.
func writeDoc(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, spec.UnifiedFileName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestClosureOfWalksDeclarationsUnderOverride walks a project that declares one plugin whose own
// document declares a second one, both served from working trees (D-REF-9): each plugin is one
// entry with its word, repository, override path, declaring paths and provided keys.
func TestClosureOfWalksDeclarationsUnderOverride(t *testing.T) {
	tmp := t.TempDir()
	box := filepath.Join(tmp, "plugin-box")
	foo := filepath.Join(tmp, "plugin-foo")
	writeDoc(t, box, "plugin:\n  foo: {repo: github.com/opencharly/plugin-foo, release: v2026.1.1}\nplugin-box:\n  module: github.com/opencharly/plugin-box\n  provide:\n    subcommand: {box: {}}\n")
	writeDoc(t, foo, "plugin-foo:\n  module: github.com/opencharly/plugin-foo\n  provide:\n    kind: {foo: {}}\n    verb: {foo: {}}\n")
	t.Setenv("CHARLY_REPO_OVERRIDE", "github.com/opencharly/plugin-box="+box+",github.com/opencharly/plugin-foo="+foo)

	out, err := closureOf(&spec.Config{Plugin: map[string]spec.PluginRef{
		"box": {Repo: "github.com/opencharly/plugin-box", Release: "v2026.1.1"},
		"foo": {Repo: "github.com/opencharly/plugin-foo", Release: "v2026.1.1"},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(out)
	t.Logf("closure: %s", got)
	if len(out.Plugin) != 2 {
		t.Fatalf("want 2 plugins, got %d: %s", len(out.Plugin), got)
	}
	byWord := map[spec.Name]spec.ClosurePlugin{}
	for _, p := range out.Plugin {
		byWord[p.Word] = p
	}
	if b := byWord["box"]; string(b.Override) != box || b.Release != "" || len(b.Provide) != 1 || b.Provide[0] != "subcommand:box" {
		t.Errorf("box entry: %+v", b)
	}
	if f := byWord["foo"]; len(f.Via) != 2 || len(f.Provide) != 2 {
		t.Errorf("foo entry wants two declaring paths (project, box.foo) and two keys: %+v", f)
	}
}

// TestClosureOfEmptyIsAnEmptyList answers a project with no plugin with an initialized empty list.
func TestClosureOfEmptyIsAnEmptyList(t *testing.T) {
	out, err := closureOf(&spec.Config{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(out)
	if string(got) != `{"plugin":[]}` {
		t.Fatalf("empty closure marshals as %s", got)
	}
}

// TestClosureOfWalksTheImportsUnderTheirNamespace: a plugin an import declares is in the closure,
// its declaring path led by the import's namespace.
func TestClosureOfWalksTheImportsUnderTheirNamespace(t *testing.T) {
	tmp := t.TempDir()
	box := filepath.Join(tmp, "plugin-box")
	writeDoc(t, box, "plugin-box:\n  module: github.com/opencharly/plugin-box\n  provide:\n    subcommand: {box: {}}\n")
	t.Setenv("CHARLY_REPO_OVERRIDE", "github.com/opencharly/plugin-box="+box)
	out, err := closureOf(&spec.Config{Namespaces: map[string]*spec.Config{
		"lib": {Plugin: map[string]spec.PluginRef{"box": {Repo: "github.com/opencharly/plugin-box", Release: "v2026.1.1"}}},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Plugin) != 1 || len(out.Plugin[0].Via) != 1 || len(out.Plugin[0].Via[0]) != 2 || out.Plugin[0].Via[0][0] != "lib" {
		t.Fatalf("closure = %+v", out.Plugin)
	}
}

// TestRunOfMatchesTheEmbeddedModuleRelease: a plugin runs in-process only when the binary embeds
// that exact module at that exact release (D-CORE-4).
func TestRunOfMatchesTheEmbeddedModuleRelease(t *testing.T) {
	embedded := map[string]string{"github.com/opencharly/plugin-loader/candy/plugin-loader": "v0.2026351.1423"}
	if got := runOf(embedded, "github.com/opencharly/plugin-loader", "v2026.351.1423"); got != "in_process" {
		t.Errorf("exact match: %s", got)
	}
	if got := runOf(embedded, "github.com/opencharly/plugin-loader", "v2026.351.1424"); got != "binary" {
		t.Errorf("another release: %s", got)
	}
	if got := runOf(embedded, "github.com/opencharly/plugin-box", "v2026.351.1423"); got != "binary" {
		t.Errorf("not embedded: %s", got)
	}
	if got := moduleVersionOf("main"); got != "" {
		t.Errorf("a branch has no module version: %q", got)
	}
}

// TestRunOfMatchesAReleaseBeforeTenInTheMorning: the system list names each compiled-in plugin by
// its repository release, and a release cut before 10:00 has a leading zero its module version
// does not (`v2026.351.0103` is `v0.2026351.103`), so it still runs in-process (D-CORE-4).
func TestRunOfMatchesAReleaseBeforeTenInTheMorning(t *testing.T) {
	embedded := map[string]string{
		"github.com/opencharly/plugin-harness-kind/candy/plugin-harness-kind": "v0.2026351.103",
		"github.com/opencharly/plugin-init/candy/plugin-init":                 "v0.2026350.1002",
		"github.com/opencharly/plugin-clean/candy/plugin-clean":               "v0.2026352.5",
	}
	for _, c := range []struct{ repo, release, want string }{
		{"github.com/opencharly/plugin-harness-kind", "v2026.351.0103", "in_process"},
		{"github.com/opencharly/plugin-init", "v2026.350.1002", "in_process"},
		{"github.com/opencharly/plugin-clean", "v2026.352.0005", "in_process"},
		{"github.com/opencharly/plugin-harness-kind", "v2026.351.0104", "binary"},
	} {
		if got := runOf(embedded, c.repo, c.release); got != c.want {
			t.Errorf("%s@%s: %s, want %s", c.repo, c.release, got, c.want)
		}
	}
	for _, tag := range []string{"v2026.351.103", "v2026.35.0103", "v2026.351.01a3", "v2026.351.0103.1"} {
		if got := moduleVersionOf(tag); got != "" {
			t.Errorf("%s is not a release tag: %q", tag, got)
		}
	}
}

// TestHostClosureRowDeniesAnotherCall: only a call serving `charly box validate` may ask for the
// closure; a core-issued call for any other key is denied (D-PROTO-12).
func TestHostClosureRowDeniesAnotherCall(t *testing.T) {
	recordCoreCall("call-closure-deny", "subcommand:doctor", "proj-deny", "")
	_, err := hostClosureRow(context.Background(), nil, []byte(`{"call_id":"call-closure-deny"}`))
	if err == nil || !strings.Contains(err.Error(), "serves subcommand:doctor, not subcommand:box") {
		t.Fatalf("err = %v", err)
	}
	_, err = hostClosureRow(context.Background(), nil, []byte(`{"call_id":"no-such-call"}`))
	if err == nil || !strings.Contains(err.Error(), "not a core-issued call") {
		t.Fatalf("unknown call: err = %v", err)
	}
}

// TestProjectClosureOfAnEmptyProject: a real project that declares no plugin and writes no plugin
// word answers an initialized empty list through the loader's word walk.
func TestProjectClosureOfAnEmptyProject(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "# a project with no plugin\n")
	out, err := projectClosure(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(out)
	t.Logf("closure: %s", got)
	if string(got) != `{"plugin":[]}` {
		t.Fatalf("closure = %s", got)
	}
}

// TestClosureOfTakesTheSystemConfigurationAsARoot: a plugin of the system configuration is in the
// closure with the `system` provenance, and the project declaring the same plugin adds its own path
// to the one entry (D-PLUG-4, D-PLUG-5).
func TestClosureOfTakesTheSystemConfigurationAsARoot(t *testing.T) {
	tmp := t.TempDir()
	box := filepath.Join(tmp, "plugin-box")
	writeDoc(t, box, "plugin-box:\n  module: github.com/opencharly/plugin-box\n  provide:\n    subcommand: {box: {}}\n")
	t.Setenv("CHARLY_REPO_OVERRIDE", "github.com/opencharly/plugin-box="+box)
	ref := spec.PluginRef{Repo: "github.com/opencharly/plugin-box", Release: "v2026.1.1"}
	out, err := closureOf(&spec.Config{Plugin: map[string]spec.PluginRef{"box": ref}}, map[string]spec.PluginRef{"box": ref})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(out)
	t.Logf("closure: %s", got)
	if len(out.Plugin) != 1 || len(out.Plugin[0].Via) != 2 || out.Plugin[0].Via[0][0] != "system" || len(out.Plugin[0].Via[1]) != 1 {
		t.Fatalf("closure = %s", got)
	}
}
