package main

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestTheLifecycleCommandsAreBuiltIn: the binary serves these commands and kinds with no project, each from the
// plugin it carries (D-PLUG-11).
func TestTheLifecycleCommandsAreBuiltIn(t *testing.T) {
	t.Setenv("CHARLY_REPO_OVERRIDE", "")
	r, err := builtinsAlone(builtinPlugins)
	if err != nil {
		t.Fatal(err)
	}
	commands := r.commands()
	for _, word := range []string{"alias", "console", "cp", "log", "marketplace", "restart", "start", "stop", "udev"} {
		if served, ok := commands[word]; !ok || served.Err != nil {
			t.Errorf("%s is served by no built-in plugin (%v)", word, served.Err)
		}
	}
	for _, word := range []spec.Key{"kind:marketplace", "kind:pod"} {
		if p, err := r.serving(word); err != nil || p.Key == "" {
			t.Errorf("%s is served by no built-in plugin (%v)", word, err)
		}
	}
}
