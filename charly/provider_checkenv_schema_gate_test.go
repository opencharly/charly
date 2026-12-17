package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"cuelang.org/go/cue"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// schemaGateCheckServer uses the same typed transport adapter as a
// compiled-in plugin without requiring that a specific candy be in the build.
type schemaGateCheckServer struct {
	pb.UnimplementedCharlyServer
	calls int
}

func (s *schemaGateCheckServer) Describe(context.Context, *pb.Empty) (*pb.Capabilities, error) {
	return &pb.Capabilities{
		Provided:  []*pb.ProvidedCapability{{Class: "verb", Word: "s3gateprobe", InputDef: "#S3GateProbeInput"}},
		SchemaCue: "#S3GateProbeInput: {marker!: string & !=\"\"}\n",
	}, nil
}

func (s *schemaGateCheckServer) Check(_ context.Context, req *pb.CheckInput) (*pb.CheckOutput, error) {
	s.calls++
	var in spec.CheckInput
	if err := json.Unmarshal(req.GetCheck(), &in); err != nil {
		return nil, err
	}
	marker, _ := in.Config["marker"].(string)
	raw, err := json.Marshal(spec.CheckOutput{Stdout: marker})
	if err != nil {
		return nil, err
	}
	return &pb.CheckOutput{Check: raw}, nil
}

// TestRunPluginVerb_GatesBuiltinSchemaBeforeAuthoredInputValidation reproduces and
// gates the box-mode schema-registration ORDERING gap: a COMPILED-IN plugin unit
// registers its PROVIDERS at init() (RegisterBuiltinPluginUnit) but its SERVED SCHEMA
// only through the sync.Once loadBuiltinPluginUnits gate. A box-mode check run inside
// a fresh container (charly check live on a deployed bed) reaches runPluginVerb
// through an entry path that runs NO project plugin load, so connectBakedPlugin
// resolves the init-registered builtin provider IMMEDIATELY (registry hit) and
// validation then ran against an EMPTY input-def registry — every `plugin verb:*`
// check step failed with "no input def registered (schema not loaded)" while the
// deploy phase (whose loadDeployPlugins path runs the gate, plugin_loader.go)
// passed. The kind-class dispatch already gates before validating
// (provider_kind_invoke.go runPluginKind); this pins the SAME ordering on the verb
// path.
//
// The test simulates the production state by clearing the process-wide plugin
// schema set (as if no gate had run) and re-arming the once-gate TestMain spent
// (which exists precisely because this state is otherwise unobservable in-process
// — see test_main_test.go). Before the fix this test FAILS with the production
// message; after it, the in-dispatch gate re-registers the builtin schemas and the
// verb passes.
func TestRunPluginVerb_GatesBuiltinSchemaBeforeAuthoredInputValidation(t *testing.T) {
	// Snapshot + clear the process-wide schema set: the "fresh container" state.
	// The DECLARATION-IDENTITY index (defOwners/srcSeen — the charly#770 collision
	// gate's state) is part of that set and must be cleared with it: a fresh process has
	// neither, and leaving a stale index behind would make the re-registration below look
	// like a second declaration by a different source.
	pluginSchemas.mu.Lock()
	savedUnits := pluginSchemas.units
	savedDefs := pluginSchemas.inputDefs
	savedDefOwners := pluginSchemas.defOwners
	savedSrcSeen := pluginSchemas.srcSeen
	savedDefSources := pluginSchemas.defSources
	savedUnified := pluginSchemas.unified
	pluginSchemas.units = nil
	pluginSchemas.inputDefs = map[string]string{}
	pluginSchemas.defOwners = map[string]defDeclarer{}
	pluginSchemas.srcSeen = map[string]bool{}
	pluginSchemas.defSources = map[string]string{}
	pluginSchemas.unified = cue.Value{}
	pluginSchemas.mu.Unlock()

	// Reset the once-gate so the dispatch's own load can re-run (TestMain spent it).
	savedRegistry, savedBuiltinUnits := providerRegistry, builtinPluginUnits
	savedGateErr := builtinGateErr
	providerRegistry = newRegistry()
	builtinPluginUnits = nil
	builtinGateOnce = sync.Once{}
	builtinGateErr = nil
	defer func() {
		// Restore the pre-test data and re-arm the gate against the restored
		// builtin units, not against the removed probe.
		pluginSchemas.mu.Lock()
		pluginSchemas.units = savedUnits
		pluginSchemas.inputDefs = savedDefs
		pluginSchemas.defOwners = savedDefOwners
		pluginSchemas.srcSeen = savedSrcSeen
		pluginSchemas.defSources = savedDefSources
		pluginSchemas.unified = savedUnified
		pluginSchemas.mu.Unlock()
		builtinGateOnce = sync.Once{}
		builtinGateErr = savedGateErr
		providerRegistry = savedRegistry
		builtinPluginUnits = savedBuiltinUnits
	}()

	server := &schemaGateCheckServer{}
	unit, err := buildUnitInProc(server)
	if err != nil {
		t.Fatalf("describe builtin check provider: %v", err)
	}
	RegisterBuiltinPluginUnit(*unit)

	// The dispatch must load the served schema before validating authored input.
	r := &hostVerbResolver{cc: &hostCheckCarrier{mode: spec.CheckModeBox}}
	step := &spec.Step{Verb: "s3gateprobe", Input: map[string]any{"marker": "gate-marker"}}
	res := r.runPluginVerb(context.Background(), step)
	if res.Status != spec.StatusPass {
		t.Fatalf("plugin verb after schema-gate clearing: status=%v msg=%q, want pass; dispatch must register builtin schema before validation", res.Status, res.Message)
	}
	if res.CapturedValue != "gate-marker" || server.calls != 1 {
		t.Fatalf("typed check round-trip: captured=%q calls=%d, want gate-marker and one call", res.CapturedValue, server.calls)
	}

	bad := r.runPluginVerb(context.Background(), &spec.Step{Verb: step.Verb, Input: map[string]any{}})
	if bad.Status != spec.StatusFail || !strings.Contains(bad.Message, "marker") || server.calls != 1 {
		t.Fatalf("missing required marker: status=%v msg=%q calls=%d, want schema rejection before a second call", bad.Status, bad.Message, server.calls)
	}
}
