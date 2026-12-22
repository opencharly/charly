package main

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestTheCommandModelHasCoresAndThePluginsCommands: what `charly __cli-model` prints has each command a user can
// type, those of the plugins included.
func TestTheCommandModelHasCoresAndThePluginsCommands(t *testing.T) {
	r, err := openProject("", filepath.Join(t.TempDir(), "charly.yml"), []builtinPlugin{builtinCommand("box")}, repoSource{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	model, err := buildCLIModel(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"version", "box"} {
		if !slices.ContainsFunc(model.Leaves, func(l spec.CLILeaf) bool { return l.Path == want }) {
			t.Errorf("no command %q in %+v", want, model.Leaves)
		}
	}
}
