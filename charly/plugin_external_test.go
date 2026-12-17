package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/ops"
	"github.com/opencharly/spec/spec"

	"cuelang.org/go/cue/cuecontext"
)

const externalProbeFixture = "testdata/external-probe-fixture"

// externalProbeModule stages the test-owned child with the active host Go graph.
// No fetched plugin release determines which version of the wire it serves.
func externalProbeModule(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	if err := os.CopyFS(dst, os.DirFS(externalProbeFixture)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"go.mod", "go.sum"} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "go.mod" {
			_, rest, ok := strings.Cut(string(b), "\n")
			if !ok {
				t.Fatal("go.mod is missing its module directive")
			}
			b = []byte("module test.invalid/charly-external-probe\n" + rest)
		}
		if err := os.WriteFile(filepath.Join(dst, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dst
}

// TestExternalPluginEndToEnd checks the legacy host transport using a test-owned
// child built by the production build cache. Describe carries the schema, and
// LocalTransport routes the marker through the registry and child process.
// S3's replacement tests cover the released external plugin on the new wire.
func TestExternalPluginEndToEnd(t *testing.T) {
	t.Cleanup(snapshotProviderState())
	if testing.Short() {
		t.Skip("builds + execs the external plugin binary (slow)")
	}
	ctx := context.Background()

	srcDir := externalProbeModule(t)
	if _, err := os.Stat(filepath.Join(srcDir, "go.mod")); err != nil {
		t.Fatalf("external plugin module not found at %s: %v", srcDir, err)
	}

	// 1. Host-build the provider binary through the production build cache
	//    (buildcache.Build — the entry point the loader's host-build arm uses).
	bin := hostBuildPluginForTest(t, ctx, srcDir, "plugin-example-external-test")

	// 2. Connect OUT-OF-PROCESS via LocalTransport — providers AND schema arrive on
	//    the unit, both lifted from the Describe channel.
	unit, closer, err := (&LocalTransport{BinPath: bin}).Connect(ctx)
	if err != nil {
		t.Fatalf("LocalTransport.Connect: %v", err)
	}
	defer func() { _ = closer.Close() }()

	if len(unit.Providers) != 1 || unit.Providers[0].Class() != ClassVerb || unit.Providers[0].Reserved() != "externalprobe" {
		t.Fatalf("providers = %+v, want exactly one verb:externalprobe", unit.Providers)
	}
	// The schema travelled over the wire (NOT read from disk).
	if unit.Schema.CueSource == "" || unit.Schema.InputDefs["verb:externalprobe"] != "#ExternalprobeInput" {
		t.Fatalf("unit schema = %+v, want non-empty CueSource + #ExternalprobeInput input def", unit.Schema)
	}

	// 3. Register the served schema through the SAME gate a builtin runs, then the
	//    providers, and resolve through the registry (the runPluginVerb path).
	if err := registerPluginUnitSchema("plugin-example-external-test", unit.Schema); err != nil {
		t.Fatalf("registerPluginUnitSchema (served schema): %v", err)
	}
	reg := newRegistry()
	if err := reg.RegisterPluginProviders(unit.Providers, "test:external", nil); err != nil {
		t.Fatalf("RegisterPluginProviders: %v", err)
	}
	prov, ok := reg.ResolveVerb("externalprobe")
	if !ok {
		t.Fatal("externalprobe not resolvable after registration")
	}

	// 4. Invoke across the process boundary; the marker must survive the round-trip.
	out, err := prov.Invoke(ctx, &Operation{
		Reserved: "externalprobe", Op: ops.OpRun,
		Params: []byte(`{"plugin_input":{"marker":"external-plugin-ok"}}`), Env: []byte(`{}`),
	})
	if err != nil {
		t.Fatalf("Invoke (out-of-proc): %v", err)
	}
	got := checkResultFromVerbReply("externalprobe", out.JSON)
	if got.Status != spec.StatusPass || got.Message != "external-plugin-ok" {
		t.Fatalf("result = %+v, want pass + external-plugin-ok (marker round-trip)", got)
	}
}

// TestPluginSchemaEmptyRejectedUnconditionally pins the HOST gate's uniform rule: an
// EMPTY served schema is rejected no matter what, including a plugin declaring NO
// InputDef on any capability — a PluginSchema with an empty CueSource and nil
// InputDefs hard-fails. A non-empty DOC schema that declares no InputDef — the shape
// every pass-through command / substrate kind / deploy target ships — is ACCEPTED
// (the one allowance: the schema is present, the input def is optional), proving the
// rule rejects emptiness, not inputlessness.
func TestPluginSchemaEmptyRejectedUnconditionally(t *testing.T) {
	t.Cleanup(snapshotProviderState())
	// A negative control: empty schema, no input defs → REJECT (an empty schema is never accepted).
	if err := registerPluginUnitSchema("empty-schema-negative-control", PluginSchema{}); err == nil {
		t.Fatal("an EMPTY served schema must be rejected unconditionally (no schema-less plugin), got nil")
	}
	// Negative control: empty schema WITH input defs → still REJECT (unchanged).
	if err := registerPluginUnitSchema("empty-schema-with-defs-negative-control", PluginSchema{
		InputDefs: map[string]string{"verb:foo": "#FooInput"},
	}); err == nil {
		t.Fatal("an EMPTY served schema with a declared input def must be rejected, got nil")
	}
	// Positive control: a non-empty DOC schema with NO InputDefs → ACCEPT.
	docSchema := PluginSchema{
		CueSource: "#Docmarker: {\n\tmarker?: string\n}\n",
	}
	if err := registerPluginUnitSchema("doc-schema-only-accepted", docSchema); err != nil {
		t.Fatalf("a non-empty doc schema with no InputDefs must be accepted: %v", err)
	}
}

// TestPluginSchemaSpliceValidation proves the VALIDATION half of the per-plugin
// CUE contract through the REAL gate + validator (no disk read at runtime — the
// schema source here is the fixture, fed in as a unit would serve it). The
// external plugin's self-contained schema splices onto the charly base
// (base & plugin) and an authored externalprobe plugin_input is validated against
// #ExternalprobeInput — a non-empty marker passes, an empty or missing marker is a
// hard error (the `& !=""` / required constraint).
func TestPluginSchemaSpliceValidation(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(externalProbeFixture, "cmd", "serve", "schema", "externalprobe.cue"))
	if err != nil {
		t.Fatal(err)
	}
	schema := PluginSchema{
		CueSource: string(src),
		InputDefs: map[string]string{"verb:externalprobe": "#ExternalprobeInput"},
	}
	if err := registerPluginUnitSchema("externalprobe-schema-test", schema); err != nil {
		t.Fatalf("registerPluginUnitSchema: %v", err)
	}
	if err := validateAuthoredPluginInput(ClassVerb, "externalprobe", []byte(`{"marker":"external-plugin-ok"}`)); err != nil {
		t.Errorf("valid marker should pass base & plugin validation: %v", err)
	}
	if err := validateAuthoredPluginInput(ClassVerb, "externalprobe", []byte(`{"marker":""}`)); err == nil {
		t.Error("empty marker should FAIL (base & plugin enforces marker & !=\"\")")
	}
	if err := validateAuthoredPluginInput(ClassVerb, "externalprobe", []byte(`{}`)); err == nil {
		t.Error("missing marker should FAIL (required field)")
	}
}

// TestBuiltinPluginSchemasSplice is the deterministic CI gate for the symmetric
// builtin schema load gate: loadBuiltinPluginUnits must splice EVERY in-tree
// builtin unit's schema onto the base, so a broken builtin schema fails CI, not
// only a live run. It then validates the exampleprobe builtin's plugin_input
// through the same validator an external goes through (zero distinction).
func TestBuiltinPluginSchemasSplice(t *testing.T) {
	if err := loadBuiltinPluginUnits(); err != nil {
		t.Fatalf("builtin plugin schemas must splice onto the base: %v", err)
	}
	if err := validateAuthoredPluginInput(ClassVerb, "exampleprobe", []byte(`{"marker":"exampleprobe-ok"}`)); err != nil {
		t.Errorf("exampleprobe valid marker should pass: %v", err)
	}
	if err := validateAuthoredPluginInput(ClassVerb, "exampleprobe", []byte(`{"marker":""}`)); err == nil {
		t.Error("exampleprobe empty marker should FAIL (marker & !=\"\")")
	}
}

// TestExternalSchemaSelfContained proves the self-contained contract every plugin
// schema must honour: a schema that references a base def it does not itself define
// FAILS a standalone compile — the exact property `cue exp gengotypes` relies on to
// generate a plugin's Go params, and the reason the host's base & plugin splice is
// a collision check rather than a base-reference resolver.
func TestExternalSchemaSelfContained(t *testing.T) {
	if v := cuecontext.New().CompileString("#Bad: { x: #Step }\n"); v.Err() == nil {
		t.Error("a plugin schema referencing the base #Step must FAIL a standalone compile (not self-contained)")
	}
}
