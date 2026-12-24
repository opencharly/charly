package main

import "testing"

// cliModelLeafPaths builds the host CLI model (the `charly __cli-model` seam) and returns the
// set of leaf command paths.
func cliModelLeafPaths(t *testing.T) map[string]bool {
	t.Helper()
	m, err := buildCLIModel()
	if err != nil {
		t.Fatalf("buildCLIModel: %v", err)
	}
	out := make(map[string]bool, len(m.Leaves))
	for _, l := range m.Leaves {
		out[l.Path] = true
	}
	return out
}

// TestCLIModel_CoversCoreCommands proves the model holds the commands of core.
func TestCLIModel_CoversCoreCommands(t *testing.T) {
	paths := cliModelLeafPaths(t)
	for _, want := range []string{"version"} {
		if !paths[want] {
			t.Errorf("CLI model missing core leaf %q", want)
		}
	}
}
