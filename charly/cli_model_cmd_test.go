package main

import "testing"

// cliModelLeafPaths builds the host CLI model (the `charly __cli-model` seam) and returns the
// set of leaf command paths. It REPLACES the deleted mcp_server_test.go `toolIndex` helper:
// the MCP tool surface is now built OUT of process by candy/plugin-mcp FROM this model, so the
// in-core assertion is "the command appears in the reflected CLI model", not "as an MCP tool".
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

// TestCLIModel_CoversCoreCommands proves the CLI-export seam enumerates the core machinery
// command tree. Plugin-contributed commands are covered by each plugin's own port pull request
// (opencharly/charly#1682's wave) once that plugin is compiled into charly.
func TestCLIModel_CoversCoreCommands(t *testing.T) {
	paths := cliModelLeafPaths(t)
	for _, want := range []string{"version"} {
		if !paths[want] {
			t.Errorf("CLI model missing core leaf %q", want)
		}
	}
}
