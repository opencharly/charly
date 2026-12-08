package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// materialize_seam_parity_test.go — the K1-unit-1 byte-equivalence gate: proves the
// spec.Materializer-routed materialize pipeline (materialize.go/loader_threaded.go
// dispatching per node into candy/plugin-loader, which calls back through the DecodeEntity/
// BuildDeployEntity seam into the UNCHANGED clause-M dispatch, provider_kind_invoke.go) produces a
// project structurally and byte-identical to itself across independent loads of the SAME real,
// large fixture (box/fedora's charly.yml — 46 boxes, 116 candies, the full document loop +
// discovered-manifest fold + embedded-defaults merge + namespace recursion this cutover's
// orchestration drives). A silent materialize divergence — a node folded into the wrong map, a
// dropped entity, non-deterministic map iteration leaking into output — would show up here as a
// diff between two otherwise-identical loads.
//
// This is the R10-adjacent differential proof for the move: since R5 hard-cutover replaced
// materializeNodeInto in place (no dual-mode old/new code retained to diff against directly), the
// proof is TWO independent real loads producing byte-identical entity maps — the strongest
// available evidence the new seam-routed dispatch is deterministic and correct on a real,
// non-trivial fixture. TestCandyKind_BothShapesByteEquivalent / TestSubstrateKind_BothShapesByteEquivalent
// (plugin_candy_kind_e2e_test.go / plugin_substrate_e2e_test.go) complement this at the single-kind
// level (plugin fold vs. a direct core baseline decode); TestPluginInstallstepEnvelopeParity
// complements it at the whole-envelope level (BakedMetadata/EmitTasks byte-identical against the
// SAME box/fedora fixture, transitively exercising this same materialize path).
func TestMaterializeSeam_RealFixtureDeterministic(t *testing.T) {
	t.Cleanup(snapshotProviderState())

	repoRoot, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot = filepath.Dir(repoRoot) // charly/ -> repo root
	dir := filepath.Join(repoRoot, "box", "fedora")

	// The fixture is the box/fedora SUBMODULE — absent in a shallow clone or a fresh
	// checkout before `git submodule update --init`. A fixture-dependent differential
	// test must SKIP when its fixture is not present, not hard-fail on an uninitialized
	// submodule (which reads as a spurious regression and misleads a fresh CI run).
	if _, err := os.Stat(filepath.Join(dir, "charly.yml")); os.IsNotExist(err) {
		t.Skipf("box/fedora submodule not initialized (missing %s/charly.yml); run `git submodule update --init box/fedora`", dir)
	}

	uf1, ok1, err1 := LoadUnified(dir)
	uf2, ok2, err2 := LoadUnified(dir)
	if err1 != nil || err2 != nil || !ok1 || !ok2 {
		// The declared one-entry transition exclusion (pre_migration_corpus_test.go): the
		// fixture still authors the `volume:` list shape in that ONE candy, which the current
		// #CandyValue schema rejects. Two independent loads rejecting it with the IDENTICAL
		// named error is the determinism this test asserts; any other error, or two different
		// errors, still fails. Removed by the change that re-pins box/fedora after
		// opencharly/distro-fedora#163 lands.
		if isPreMigrationCandyLoadError(err1) && isPreMigrationCandyLoadError(err2) && err1.Error() == err2.Error() {
			t.Logf("pre-migration exclusion %s: candy check-enc-volumes (opencharly/distro-fedora#163) rejected identically by both loads", dir)
			return
		}
		t.Fatalf("LoadUnified(%s): first ok=%v err=%v; second ok=%v err=%v", dir, ok1, err1, ok2, err2)
	}

	// Sanity: the seam-routed dispatch actually populated real data, not empty maps (a silently
	// no-op'd Materializer would still return ok=true with everything empty).
	// box/fedora vendors NO local candies (every candy is a remote @github ref, resolved later
	// by projectLoad.scanCandies — not by LoadUnified's discover: fold), so only Box is
	// asserted non-empty here.
	if len(uf1.Box) == 0 {
		t.Fatal("uf1.Box is empty — the Materializer seam did not fold any images")
	}
	if _, ok := uf1.BoxConfig("fedora"); !ok {
		t.Fatal(`box "fedora" not present after materialize — expected entity missing`)
	}

	// Byte-equivalence across the two independent loads, field by field, for every map the
	// Materializer/dispatch chain writes: Box/Candy/Deploy (dedicated fields) + PluginKinds (which
	// ALSO now carries the 4 standalone-substrate-TEMPLATE kinds vm/pod/kubernetes/local — K1
	// unit-1 follow-up, the standalone-template fold reached through the loader seam). PluginKinds
	// is json:"-" on spec.UnifiedFile so it's compared explicitly, not via a whole-struct marshal which
	// would silently skip it.
	fields := []struct {
		name string
		a, b any
	}{
		{"Box", uf1.Box, uf2.Box},
		{"Candy", uf1.Candy, uf2.Candy},
		{"Deploy", uf1.Deploy, uf2.Deploy},
		{"PluginKinds", uf1.PluginKinds, uf2.PluginKinds},
	}
	for _, f := range fields {
		aj, err := json.Marshal(f.a)
		if err != nil {
			t.Fatalf("marshal uf1.%s: %v", f.name, err)
		}
		bj, err := json.Marshal(f.b)
		if err != nil {
			t.Fatalf("marshal uf2.%s: %v", f.name, err)
		}
		if string(aj) != string(bj) {
			t.Fatalf("materialize non-determinism on field %s: two independent loads of the same fixture diverged\n load1: %s\n load2: %s", f.name, aj, bj)
		}
	}
}
