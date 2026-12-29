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

// TestTheDefaultDriverOfAPodIsBuiltIn: the binary serves the driver `podman`, which a pod has by default, with no
// project (D-PLUG-11, D-DRV-1).
func TestTheDefaultDriverOfAPodIsBuiltIn(t *testing.T) {
	t.Setenv("CHARLY_REPO_OVERRIDE", "")
	r, err := builtinsAlone(builtinPlugins)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.serving("driver:podman"); err != nil {
		t.Errorf("driver:podman is served by no built-in plugin: %v", err)
	}
}
