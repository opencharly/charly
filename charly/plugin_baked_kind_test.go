package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A kind word in a `.providers` file of a plugin directory is recorded as a declared kind.
func TestDiscoverBakedPluginWordsThreadsKindWords(t *testing.T) {
	dir := t.TempDir()
	// Discovery never executes the binary, so a plain file proves the wiring.
	bin := filepath.Join(dir, "plugin-zzfront")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The real manifest shape plugin-pipeline ships: a command, a verb and a kind from one plugin.
	if err := os.WriteFile(bin+".providers", []byte("subcommand:zzfront\nverb:zzfront\nkind:zzfront\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHARLY_PLUGIN_DIR", dir)
	// CHARLY_PLUGIN_ONLY drops the FHS path so the search is exactly this directory: the assertion
	// is about what THIS fix does, not about what an installed package happens to bake on this host.
	t.Setenv("CHARLY_PLUGIN_ONLY", "1")

	defer func() {
		declaredDeployMu.Lock()
		delete(declaredKind, "zzfront")
		declaredDeployMu.Unlock()

		for _, k := range []string{
			providerKey(ClassCommand, "zzfront", ""),
			providerKey(ClassVerb, "zzfront", ""),
			providerKey(ClassKind, "zzfront", ""),
		} {
			delete(bakedPluginBinaries, k)
		}
	}()

	discoverBakedPluginWords()

	// THE FIX: the kind word reaches the parse-time set, so an authored `zzfront:` entity parses.
	if !isDeclaredExternalKind("zzfront") {
		t.Fatalf("the baked manifest's `kind:zzfront` never reached `declaredKind`.\n" +
			"  Without it a project authoring a `zzfront:` entity fails to parse with\n" +
			"  `no kind discriminator … not a recognized kind` in EVERY project that does not\n" +
			"  re-declare the plugin the image already serves (opencharly/charly#1006).")
	}
	// …and it is in the DATA snapshot the loader actually hands the parser.
	if !loaderThreaded().Kinds["zzfront"] {
		t.Fatal("kind:zzfront reached declaredKind but not spec.Threaded.Kinds — the parser reads the snapshot, not the map")
	}

	// The pre-existing eager surfaces are unchanged: recording is not registering for the other
	// classes, and neither must a kind word leak into them.
	if _, registered := declaredExternalCommand[providerKey(ClassCommand, "zzfront", "")]; !registered {
		t.Error("the baked `subcommand:zzfront` word stopped being registered in the kong grammar")
	}
	if !isDeclaredExternalVerb("zzfront") {
		t.Error("the baked `verb:zzfront` word stopped being registered")
	}
	declaredDeployMu.RLock()
	leakedDeploy := declaredDeploySubstrate["zzfront"]
	declaredDeployMu.RUnlock()
	if leakedDeploy {
		t.Error("the baked `kind:zzfront` word was registered as a DEPLOY SUBSTRATE — a kind must not gain that surface")
	}
}
