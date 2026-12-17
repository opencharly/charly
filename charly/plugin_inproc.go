package main

import (
	"context"
	"fmt"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"

	"github.com/opencharly/charly/charly/internal/hostsvc"
)

// plugin_inproc.go — the COMPILED-IN plugin placement (D-PROTO-3): a compiled-in plugin serves the
// same pb.CharlyServer rows as a fetched one; in-proc it is reached through hostsvc.NewInProcClient
// (a pb.CharlyClient over the server value, no socket). Placement is invisible above the registry.

// inprocProvider is a Provider backed by a compiled-in plugin's pb.CharlyServer, called in-process
// through a pb.CharlyClient. It embeds capMeta (the shared class/word + carrier methods).
type inprocProvider struct {
	capMeta
	client pb.CharlyClient
}

// Invoke sends the operation's row to the compiled-in plugin's server.
func (p *inprocProvider) Invoke(ctx context.Context, op *Operation) (*Result, error) {
	ctx = withHostCaller(ctx, providerKey(p.class, p.word, p.cmdParent))
	raw, err := invokeRow(ctx, p.client, p.class, p.word, p.cmdParent, op.Identity, op.Op, op.Params, op.Env)
	if err != nil {
		return nil, err
	}
	return &Result{JSON: raw}, nil
}

// buildUnitInProc lifts a compiled-in plugin's Describe reply into a *PluginUnit: the in-proc
// Providers and the served CUE schema.
func buildUnitInProc(srv pb.CharlyServer) (*PluginUnit, error) {
	caps, err := srv.Describe(context.Background(), &pb.Empty{})
	if err != nil {
		return nil, fmt.Errorf("compiled-in plugin describe: %w", err)
	}
	client := hostsvc.NewInProcClient(srv)
	providers, inputDefs, err := liftCapabilities(caps.GetProvided(), "compiled-in plugin", func(meta capMeta, _ *pb.ProvidedCapability) Provider {
		return &inprocProvider{capMeta: meta, client: client}
	})
	if err != nil {
		return nil, err
	}
	requires, err := liftRequirements(caps.GetRequires(), "compiled-in plugin")
	if err != nil {
		return nil, err
	}
	return &PluginUnit{
		Providers: providers,
		Schema:    PluginSchema{CueSource: caps.GetSchemaCue(), InputDefs: inputDefs},
		Requires:  requires,
	}, nil
}

// registerCompiledPlugin registers a COMPILED-IN plugin candy's server in-process. Called from the
// generated plugins_generated.go init() for each candy in the charly.yml `compiled_plugins:`
// selection. A Describe/schema failure here is a build-time invariant violation, so it panics.
func registerCompiledPlugin(srv pb.CharlyServer, _ func([]string) int) {
	// Core owns the loader (DESIGN §3.1): a compiled-in module that implements the
	// spec.ProjectLoader seam is core's parse/walk/scan/load front-end, not a method-table
	// provider, so wiring its seams is its whole registration (D-ROLE-6: no non-role key).
	if _, ok := srv.(spec.ProjectLoader); ok {
		registerLoaderSeams(srv)
		return
	}
	unit, err := buildUnitInProc(srv)
	if err != nil {
		panic("registerCompiledPlugin: " + err.Error())
	}
	RegisterBuiltinPluginUnit(*unit)
	registerLoaderSeams(srv)
}

// registerLoaderSeams wires the typed parse/walk/scan/load seams a compiled-in loader module
// exposes on its server value (spec.DocParser, spec.ProjectWalker, spec.CandyScanner,
// spec.Materializer, spec.ProjectLoader).
func registerLoaderSeams(srv any) {
	if dp, ok := srv.(spec.DocParser); ok {
		activeLoaderParser = dp
	}
	if pw, ok := srv.(spec.ProjectWalker); ok {
		activeProjectWalker = pw
	}
	if cs, ok := srv.(spec.CandyScanner); ok {
		activeCandyScanner = cs
	}
	if mz, ok := srv.(spec.Materializer); ok {
		activeMaterializer = mz
	}
	if pl, ok := srv.(spec.ProjectLoader); ok {
		activeProjectLoader = pl
	}
}
