package main

import (
	"os"
	"path/filepath"

	"testing"
)

// TestDiscoverBakedPluginWordsRecordsEveryClass: a plugin directory records the program of a word of every
// class.
func TestDiscoverBakedPluginWordsRecordsEveryClass(t *testing.T) {
	dir := t.TempDir()
	// Discovery does not run the program, so a plain file is enough.
	bin := filepath.Join(dir, "plugin-deploy-pod")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin+".providers", []byte("kind:pod\nverb:mise\nsubcommand:settings\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHARLY_PLUGIN_DIR", dir)
	// CHARLY_PLUGIN_ONLY leaves out the directory of an installed package.
	t.Setenv("CHARLY_PLUGIN_ONLY", "1")

	kindKey := providerKey(ClassKind, "pod", "")
	verbKey := providerKey(ClassVerb, "mise", "")
	cmdKey := providerKey(ClassCommand, "settings", "")
	defer func() {
		for _, k := range []string{kindKey, verbKey, cmdKey} {
			delete(bakedPluginBinaries, k)
		}
	}()

	discoverBakedPluginWords()

	// A word of the kind class is recorded.
	if got, ok := bakedPluginBinaries[kindKey]; !ok || got != bin {
		t.Errorf("the `kind:pod` of the manifest was not recorded (got %q, present=%v, want %q)", got, ok, bin)
	}

	// So are the verb and the command.
	if got, ok := bakedPluginBinaries[verbKey]; !ok || got != bin {
		t.Errorf("the baked manifest's `verb:mise` stopped being recorded (got %q, present=%v)", got, ok)
	}
	if got, ok := bakedPluginBinaries[cmdKey]; !ok || got != bin {
		t.Errorf("the baked manifest's `subcommand:settings` stopped being recorded (got %q, present=%v)", got, ok)
	}
}
