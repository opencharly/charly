package main

import "testing"

// TestTheLifecycleCommandsAreBuiltIn: the binary serves the commands that change the state of a deployment with no
// project, each from the plugin it carries (D-PLUG-11).
func TestTheLifecycleCommandsAreBuiltIn(t *testing.T) {
	t.Setenv("CHARLY_REPO_OVERRIDE", "")
	r, err := builtinsAlone(builtinPlugins)
	if err != nil {
		t.Fatal(err)
	}
	commands := r.commands()
	for _, word := range []string{"console", "cp", "log", "restart", "start", "stop"} {
		if served, ok := commands[word]; !ok || served.Err != nil {
			t.Errorf("%s is served by no built-in plugin (%v)", word, served.Err)
		}
	}
}
