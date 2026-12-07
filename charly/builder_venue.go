package main

// builder_venue.go — the buildEngineContext DATA envelope. The VENUE-AGNOSTIC BuilderStep
// execution path lives in sdk/deploykit/venue_builder.go: it takes resolveImage/ensureImage as
// explicit parameters rather than the buildEngineContext struct, and the caller
// (plugin_executor_reverse.go's RunHostStep) builds the two closures from its own
// buildEngineContext and passes them in — the SAME shape deploykit.BuildDepPkgsOnHost takes.
//
// buildEngineContext ITSELF stays core: it carries *Config/*Generator/*buildkit.ResolvedBox
// (core-only types) and is threaded across a dozen already-floor host_build_*.go seams
// (unified_targets.go, build_overlay.go, provider_checkenv.go,
// plugin_executor_reverse.go) — a generic per-invoke DATA envelope no
// sdk plugin can hold itself (it names core project-loader types), same class as those seams'
// own floor justification.
//
// Generator (below) lives with buildEngineContext because that is its only consumer. The
// host-side build/render state is plugin-side: the candy-scan Generator the render seam consults,
// the builder OpResolve Invoke, the remote-candy staging, the bare-name candy lookup, and the
// FS-prep pair in candy/plugin-build/host_prep.go all live there, leaving exactly the two SCALARS
// the pod-overlay step-emit reads off this envelope. A separate file for a two-field struct would
// be dumping, not structure — so it lives with its owner.

import (
	"github.com/opencharly/spec/spec"
)

// Generator is the pod-overlay BUILD-emit scalar carrier hung on buildEngineContext.Generator.
// dispatchOCIStep (oci_step_emit.go) reads the two fields below to populate a class:step
// ops.OpEmit's spec.BuildEnv, and hostBuildOverlay (build_overlay.go) constructs it with just
// ExtraCandyRefs set. The host holds no candy map, box map, build dir, or Containerfile cache;
// candy/plugin-build owns the whole resolve+render over its own envelope-hydrated
// deploykit.Generator.
type Generator struct {
	// ExtraCandyRefs is the ORIGINAL spec.ResolveOpts.ExtraCandyRefs of the overlay build (a pod
	// deploy's add_candy: refs, possibly REMOTE/qualified — e.g. "@github.com/…:vTAG"). It must stay
	// the ORIGINAL qualified refs: a bare candy NAME re-passed as an ExtraCandyRefs entry is a silent
	// no-op for a remote candy (the scan's addRef gates on IsRemoteCandyRef), so the plugin's own
	// independent resolved-project re-fetch would never widen and the remote add_candy candy would be
	// absent from its envelope. RCA'd K1-alpha regression: an overlay build's OpStep emit failing
	// "task emit: candy %q not found" — see oci_step_emit.go's dispatchOCIStep.
	//
	// The TYPE is spec.ExtraCandyRef, not a bare string: the ref's composition SCOPE travels with it
	// (spec#188), so the arbiter never has to invent a label — inventing one is exactly what produced
	// the #739 constant-scope collision. collectOverlayCandies tags each with the overlay's own box.
	ExtraCandyRefs []spec.ExtraCandyRef

	// DevLocalPkg, when true, makes localpkg candies (the charly toolchain) build from LOCAL
	// in-development source instead of downloading the published release. Set ONLY for disposable
	// check-bed image builds (the check-bed runner passes `--dev-local-pkg`), so a bed always tests
	// the in-development charly; a production box build leaves it false.
	DevLocalPkg bool
}

// buildEngineContext is the host-ENGINE context the reverse channel carries so the
// host-served RunHostStep leg can run the in-core machinery a HOST-ENGINE step kind needs:
// a BuilderStep's host build (dispatchBuildEnsure + BuilderRun need the project Config + dir
// to resolve a short / namespace-qualified builder image and to fall back to a local
// `charly box build`), and a SystemPackagesStep's host package-install render (the format's
// phase.install.host template lives in the resolved DistroConfig). The deploy lifecycle
// supplies it (the DeployContext's Cfg + Dir + DistroCfg for an external deploy substrate;
// the Local/VM target's own Cfg + ProjectDir + DistroCfg for an external `run: plugin:`
// step). The ENGINE itself is never carried across the process boundary — only this
// descriptor is.
type buildEngineContext struct {
	Cfg        *spec.Config
	ProjectDir string
	// DistroCfg is the resolved distro: vocabulary the SystemPackagesStep host render
	// (deploykit.RenderHostPackageCommand) needs to look up the format's phase.install.host
	// template. Zero for an Invoke whose plan has no SystemPackagesStep.
	DistroCfg *spec.DistroConfig

	// The following are populated ONLY by the pod-overlay BUILD-emit path (the
	// buildEngineContext). The HOST-COUPLED system-packages/builder/local-pkg-install/op
	// step-emitters (C1.2-C1.5) render on candy/plugin-installstep's OWN
	// "resolved-project"-built deploykit.Generator: dispatchOCIStep (charly/oci_step_emit.go)
	// reads Generator/Box to populate the class:step ops.OpEmit's spec.BuildEnv scalars
	// (Image=Box.Name, DevLocalPkg=Generator.DevLocalPkg) so the plugin can render without a
	// per-render host round-trip. They are zero for every deploy-leg buildEngineContext — the
	// Builder DEPLOY leg is runVenueBuilderStep and the
	// LocalPkgInstall DEPLOY leg is deploykit.ExecLocalPkgInstall (separate host-engine paths
	// driven via RunHostStep), which read none of them.
	Generator *Generator
	Box       *spec.ResolvedBox
	// ImageBuildDir is the per-image (pod-overlay) build dir — rides the class:step ops.OpEmit's
	// BuildEnv.ImageBuildDir so candy/plugin-installstep's emitLocalPkgInstall can stage a
	// dev-mode locally-built package the SAME way deploykit's renderLocalPkgImageDevInstall did. It
	// is buildEngineContext.ImageBuildDir, NOT Generator.BuildDir (the overlay build dir differs
	// from the project .build root). Zero for every deploy-leg context.
	ImageBuildDir string
	// ContextRelPrefix is the build-context-relative prefix for staged inline content — rides the
	// class:step ops.OpEmit's BuildEnv.ContextRelPrefix so candy/plugin-installstep's emitOp can pass it
	// to dg.EmitTasks, staging a write: op's content-addressed COPY source under the correct
	// .build/<image>/_inline path. It is buildEngineContext.ContextRelPrefix. Zero for every
	// deploy-leg context.
	ContextRelPrefix string
}
