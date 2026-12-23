package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/opencharly/spec/spec"
)

// The pure localpkg-mechanism tests (TransferAndInstallPkgs, VenueHasPkgManager,
// ExecLocalPkgInstall, RenderLocalPkgImageInstall) live in
// sdk/deploykit/localpkg_test.go — they exercise ONLY
// deploykit.CandyModel/buildkit.ResolvedBox-adjacent SDK types, no
// *Config/registry. The source-build half lives plugin-side, so the plugin builds the package.
// What stays HERE needs the loader (LoadBuildConfigForBox).

// TestCompileLocalPkgStep / TestBuildDeployPlanLocalPkgOrdering live in
// candy/plugin-fleet — they assert
// deploykit.CompileLocalPkgStep/BuildDeployPlan directly, zero charly dep.

// TestLocalPkgInstallStepIR relocated to spec/spec/install_step_vocab_test.go
// (K3 cone2 test closure): pure IR-contract assertion on spec.LocalPkgInstallStep
// (Kind/Scope/Venue/RequiresGate/Reverse), zero charly-core dependency.

// TestLocalPkgMapRejectsScalar (the candy-manifest localpkg: field is REMOVED — nFPM cutover —
// a candy carrying it is a hard schema violation) relocated to sdk/loaderkit/decode_entity_test.go
// (K1 unit 1) — it exercises ONLY spec.CandyYAML + loaderkit.DecodeEntityViaCUE, zero charly-core
// dependency.

// TestBuildDepPkgsOnHost_EmptyAndDryRun relocated to candy/plugin-fleet (#55 decoupling,
// Batch A; fixture-reworked to a synthetic aur builder def, since every asserted case
// short-circuits before reading the def's fields) — it asserted deploykit.BuildDepPkgsOnHost
// directly.

// repoRootDir walks up from the test's working dir to the directory containing
// build.yml (the project root), so the round-trip test finds the real config
// regardless of the package-test cwd.
func repoRootDir(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for range 16 {
		// The repo root holds the unified charly.yml entry point. build.yml is no
		// longer a reliable marker — it's embedded in the binary, and the charly/
		// source dir carries the embed-source build.yml.
		if _, err := os.Stat(filepath.Join(dir, spec.UnifiedFileName)); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Skip("charly.yml not found walking up from test cwd; skipping round-trip")
	return ""
}
