package main

import "testing"

// TestRestartIsBuiltIn: the binary serves `restart` with no project, from the plugin it carries (D-PLUG-11).
func TestRestartIsBuiltIn(t *testing.T) {
	t.Setenv("CHARLY_REPO_OVERRIDE", "")
	r, err := builtinsAlone(builtinPlugins)
	if err != nil {
		t.Fatal(err)
	}
	if served, ok := r.commands()["restart"]; !ok || served.Err != nil {
		t.Errorf("restart is served by no built-in plugin (%v)", served.Err)
	}
}
