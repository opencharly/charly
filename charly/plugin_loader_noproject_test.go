package main

import (
	"os"
	"testing"

	"github.com/opencharly/spec/proc"
)

// A directory with no charly.yml holds no plugin closure, so the deploy connect has nothing to
// do there: a deployment the local document alone holds is served on demand at dispatch.
func TestLoadDeployPluginsWithoutAProject(t *testing.T) {
	if err := loadDeployPlugins(t.TempDir(), "local-only", nil); err != nil {
		t.Fatalf("loadDeployPlugins without a project: %v", err)
	}
}

// With no project and no baked binary, the on-demand connect serves a provider from its
// canonical ref alone. It fetches and builds the real fixture plugin.
func TestConnectPluginByWordRefWithoutAProject(t *testing.T) {
	if testing.Short() {
		t.Skip("fetches and builds the external example-deploy plugin (slow); runs in the full gate")
	}
	t.Cleanup(snapshotProviderState())
	before := registeredCloserCount()
	t.Cleanup(func() { _ = closeClosersFrom(before) })
	isolatePluginSearch(t, t.TempDir())
	t.Setenv("CHARLY_PLUGIN_ONLY", "1")
	repo := writeExternalProbeRepo(t)
	t.Setenv(proc.RepoOverrideEnv, "opencharly/plugin-example-deploy="+repo)
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(old) }()

	if _, ok := connectPluginByWordRef(ClassKind, "exampledeploy", "", "@github.com/opencharly/plugin-example-deploy/candy/plugin-example-deploy"); !ok {
		t.Fatal("no provider for deploy:exampledeploy outside a project")
	}
}
