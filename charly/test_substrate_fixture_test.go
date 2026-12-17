package main

import (
	"context"
	"encoding/json"
	"fmt"
	"testing/fstest"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/storekit"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// testSubstrateSchema is the minimal self-contained schema the test-owned substrate provider
// serves: the authored kind bodies are open structs (the core tests using them exercise the
// loader/linker mechanisms, not plugin-substrate's own closed schemas), and #Vm carries the
// firmware default the core default-fill tests assert.
const testSubstrateSchema = `#PodValue: {...}
#LocalValue: {...}
#KubernetesValue: {...}
#KindclusterValue: {...}
#Vm: {
    firmware: *"bios" | string
    backend: *"auto" | string
    autostart: *false | bool
    ...
}
#VmValue: #Vm
#SubstrateProvider: {...}
`

type testSubstrateServer struct{ *sdk.Meta }

func newTestSubstrateMeta() *sdk.Meta {
	schemaFS := fstest.MapFS{"schema/kinds.cue": &fstest.MapFile{Data: []byte(testSubstrateSchema)}}
	caps := []sdk.ProvidedCapability{
		{Class: "kind", Word: "pod", InputDef: "#PodValue", Structural: true, DeployTraits: &spec.DeployTraits{Venue: "container", ImageBacked: true, ImageContext: true, BracketedLifecycle: true, BedTarget: true}},
		{Class: "kind", Word: "vm", InputDef: "#VmValue", Structural: true, DeployTraits: &spec.DeployTraits{Venue: "ssh", MachineVenue: true, ExclusiveVenue: true, BedTarget: true, SupportsEphemeral: true, SupportsFromSnapshot: true}},
		{Class: "kind", Word: "local", InputDef: "#LocalValue", Structural: true, DeployTraits: &spec.DeployTraits{Venue: "shell", MachineVenue: true, BedTarget: true}},
		{Class: "kind", Word: "kubernetes", InputDef: "#KubernetesValue", Structural: true, DeployTraits: &spec.DeployTraits{Venue: "shell", ImageContext: true, LeafOnly: true}},
		{Class: "kind", Word: "kindcluster", InputDef: "#KindclusterValue", Structural: true, DeployTraits: &spec.DeployTraits{Venue: "none", ImageContext: true, LeafOnly: true, BedTarget: true, SupportsEphemeral: true}},
	}
	return sdk.NewMeta(caps, schemaFS)
}

func (s testSubstrateServer) Resolve(_ context.Context, in *pb.ResolveInput) (*pb.ResolveOutput, error) {
	var node spec.NodeInput
	if len(in.GetResolve()) > 0 {
		if err := json.Unmarshal(in.GetResolve(), &node); err != nil {
			return nil, err
		}
	}
	body := map[string]any(node.Body)
	if body == nil {
		body = map[string]any{}
	}
	value := spec.Opaque(body)
	for _, word := range []string{"local", "vm", "pod", "kubernetes", "kindcluster"} {
		inner, ok := body[word].(map[string]any)
		if !ok {
			continue
		}
		if raw, ok := inner[word]; ok {
			value = spec.Opaque(map[string]any{"resolved": raw})
			break
		}
	}
	valueBytes, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	digest, err := storekit.DigestOf(valueBytes)
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(spec.ResolveOutput{Value: value, Digest: spec.Digest(digest)})
	if err != nil {
		return nil, err
	}
	return &pb.ResolveOutput{Resolve: out}, nil
}

// installTestSubstrateKinds registers the test-owned substrate provider for the core unit
// tests that use pod/vm/local/kubernetes kinds. The real provider is plugin-substrate, an
// external plugin; core tests exercise the loader/linker/deploy mechanisms against this
// self-contained stub rather than requiring that plugin to be compiled in.
func installTestSubstrateKinds() error {
	if _, ok := providerRegistry.ResolveKind("pod"); ok {
		return nil
	}
	unit, err := buildUnitInProc(testSubstrateServer{newTestSubstrateMeta()})
	if err != nil {
		return fmt.Errorf("test substrate fixture: %w", err)
	}
	// Register as a builtin unit so the normal builtin-gate pass materializes its schema, and the
	// lazy-miss helper (which skips that pass) materializes it on demand through the same list.
	RegisterBuiltinPluginUnit(*unit)
	return nil
}
