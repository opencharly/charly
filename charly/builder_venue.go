package main

// builder_venue.go — the buildEngineContext DATA envelope threaded through the host build
// seams. The VENUE-AGNOSTIC BuilderStep execution path lives in sdk/deploykit/venue_builder.go:
// it takes resolveImage/ensureImage as explicit parameters rather than the buildEngineContext
// struct, and the caller builds the two closures from its own buildEngineContext and passes them
// in — the SAME shape deploykit.BuildDepPkgsOnHost takes.
//
// buildEngineContext ITSELF stays core: it carries *spec.Config and *spec.DistroConfig
// (core-only types) and is threaded across host_build_*.go seams — a generic per-invoke DATA
// envelope no sdk plugin can hold itself (it names core project-loader types), same class as
// those seams' own floor justification.
//
// The host-side build/render state is plugin-side: the candy-scan Generator the render seam
// consults, the builder OpResolve Invoke, the remote-candy staging, the bare-name candy lookup,
// and the FS-prep pair in candy/plugin-build/host_prep.go all live there.

import (
	"github.com/opencharly/spec/spec"
)

// buildEngineContext is the host-ENGINE context the reverse channel carries so the
// host-served RunHostStep leg can run the in-core machinery a HOST-ENGINE step kind needs:
// a BuilderStep's host build (which needs the project Config + dir to resolve a short /
// namespace-qualified builder image and to fall back to a local `charly box build`), and a
// SystemPackagesStep's host package-install render (the format's phase.install.host template
// lives in the resolved DistroConfig). The deploy lifecycle supplies it (the DeployContext's
// Cfg + Dir + DistroCfg for an external deploy substrate; the Local/VM target's own Cfg +
// ProjectDir + DistroCfg for an external `run: plugin:` step). The ENGINE itself is never
// carried across the process boundary — only this descriptor is.
type buildEngineContext struct {
	Cfg        *spec.Config
	ProjectDir string
	// DistroCfg is the resolved distro: vocabulary the SystemPackagesStep host render
	// (deploykit.RenderHostPackageCommand) needs to look up the format's phase.install.host
	// template. Zero for an Invoke whose plan has no SystemPackagesStep.
	DistroCfg *spec.DistroConfig
}
