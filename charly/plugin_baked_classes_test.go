package main

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
)

// setCommandPrograms gives commandPrograms these entries until the test ends.
func setCommandPrograms(t *testing.T, programs map[string]string) {
	t.Helper()
	saved := commandPrograms
	commandPrograms = programs
	t.Cleanup(func() { commandPrograms = saved })
}

// TestDiscoverCommandPrograms: a plugin directory records the program of each `subcommand:<word>` line, and of no
// other line.
func TestDiscoverCommandPrograms(t *testing.T) {
	dir := t.TempDir()
	// Discovery does not run the program, so a list beside no program is enough.
	program := filepath.Join(dir, "plugin-settings")
	lines := "kind:pod\nverb:mise\nsubcommand:settings\nsubcommand:generate:box\nsubcommand:\n"
	if err := os.WriteFile(program+".providers", []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHARLY_PLUGIN_DIR", dir)
	// CHARLY_PLUGIN_ONLY leaves out the directory of an installed package.
	t.Setenv("CHARLY_PLUGIN_ONLY", "1")
	setCommandPrograms(t, map[string]string{})

	discoverCommandPrograms()

	if want := map[string]string{"settings": program}; !maps.Equal(commandPrograms, want) {
		t.Errorf("commandPrograms = %v, want %v", commandPrograms, want)
	}
}
