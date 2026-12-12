package main

import "testing"

// A directory with no charly.yml holds no plugin closure, so the deploy connect has nothing to
// do there: a deployment the local document alone holds is served by the baked providers.
func TestLoadDeployPluginsWithoutAProject(t *testing.T) {
	if err := loadDeployPlugins(t.TempDir(), "local-only", nil); err != nil {
		t.Fatalf("loadDeployPlugins without a project: %v", err)
	}
}
