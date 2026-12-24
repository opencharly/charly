package main

import (
	"os"
	"path/filepath"

	"testing"
)

// TestDiscoverBakedPluginWordsRecordsEveryClass: a plugin directory records the program of a word of every
// class, and registers only commands and verbs for the command line.
func TestDiscoverBakedPluginWordsRecordsEveryClass(t *testing.T) {
	dir := t.TempDir()
	// Discovery never executes the binary — it records the path beside the manifest — so a plain
	// file is enough to prove the wiring, and no plugin is launched by this test.
	bin := filepath.Join(dir, "plugin-deploy-pod")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin+".providers", []byte("kind:pod\nverb:mise\nsubcommand:settings\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHARLY_PLUGIN_DIR", dir)
	// CHARLY_PLUGIN_ONLY drops the FHS path, so the search is exactly this directory: the test
	// asserts what the FIX does, not what an installed package happens to bake on this host.
	t.Setenv("CHARLY_PLUGIN_ONLY", "1")

	deployKey := providerKey(ClassKind, "pod", "")
	verbKey := providerKey(ClassVerb, "mise", "")
	cmdKey := providerKey(ClassCommand, "settings", "")
	defer func() {
		for _, k := range []string{deployKey, verbKey, cmdKey} {
			delete(bakedPluginBinaries, k)
		}
	}()

	discoverBakedPluginWords()

	// A word of the kind class is recorded.
	if got, ok := bakedPluginBinaries[deployKey]; !ok || got != bin {
		t.Errorf("the baked manifest's `kind:pod` was not recorded (got %q, present=%v, want %q).\n"+
			"  Without it a bed cannot witness a local kind-class plugin: the same directory works\n"+
			"  for `verb:` and is silently inert for `deploy:` (opencharly/charly#831).", got, ok, bin)
	}

	// The eager surfaces are unchanged: a verb and a command still register, and the deploy word
	// must NOT have been registered as either (recording is not registering).
	if got, ok := bakedPluginBinaries[verbKey]; !ok || got != bin {
		t.Errorf("the baked manifest's `verb:mise` stopped being recorded (got %q, present=%v)", got, ok)
	}
	if got, ok := bakedPluginBinaries[cmdKey]; !ok || got != bin {
		t.Errorf("the baked manifest's `subcommand:settings` stopped being recorded (got %q, present=%v)", got, ok)
	}
	declaredDeployMu.Lock()
	verbRegistered := declaredExternalVerb["pod"]
	declaredDeployMu.Unlock()
	if verbRegistered {
		t.Error("the deploy word was registered as an external VERB: classes must not gain an eager " +
			"surface they did not have — a `kind:pod` is resolved on demand, never from the CLI grammar")
	}
}
