package main

// host_build_box_ref_resolve.go — the host-only box-ref resolve helper retained for the
// builder-venue reverse leg (there is no "box-ref-resolve" HostBuild seam: the build:ensure
// word resolves the box ref PLUGIN-SIDE via the K1 loader reverse
// legs, shedding deploykit.ResolveSpecBox from that path; see candy/plugin-build/ensure.go's
// resolveImageRefPlugin / buildableShortNamePlugin).
//
// What STAYS here is resolveImageRefForEnsure: the project-coupled RESOLUTION a short/full image
// identifier needs, kept for the ONE host-internal caller that cannot cross a process boundary:
// plugin_executor_reverse.go's injected ResolveImage closure (the BuilderStep host-step dispatch,
// plugin_executor_reverse.go:161), which closes over the in-process *Config the deploy walk
// already holds. Since charly#968 its (registry, leaf) half is also what the pod-overlay prep
// (build_overlay.go's hostBuildOverlay) uses to name the base image, so an overlay's BaseImage is
// composed by the SAME rule as the box build that produced it. No host-side
// buildableShortNameForEnsure and no hostBuildBoxRefResolve host-builder exists: the plugin owns
// the build-fallback resolve (buildableShortNamePlugin).
//
// #55 coneB-br2: this file SHEDS its deploykit import via the #8 cfg.ResolveBoxRef pattern (the
// SAME byte-identical shed coneK1 #8 BANKED for candy/plugin-build/ensure.go's resolveImageRefPlugin
// — reads ONLY Registry+Name, NOT .Distro; cfg.ResolveBoxRef is pure config-nav, no build
// vocabulary fill needed). The function STAYS host-side (its sole prod caller,
// plugin_executor_reverse.go's BuilderStep ResolveImage closure, is host-internal — coneD's
// separate territory to move the CALLER plugin-side one day); the FILE's deploykit import is gone
// NOW, regardless of that caller move. This REFUTES the prior "this file KEEPS its deploykit
// import; the count drop requires coneD to move the caller" framing — the #8 pattern sheds the
// import while the function stays host-side.

import (
	"fmt"

	"github.com/opencharly/spec/container"
	"github.com/opencharly/spec/spec"
)

// resolveImageRefForEnsure converts a user-authored image identifier into a fully-qualified
// registry ref usable for `LocalImageExists`. Short names need cfg; full refs pass through. A
// remote `@github.com/...` ref never reaches it: the caller (plugin_executor_reverse.go's BuilderStep
// ResolveImage closure) routes those through the "remote-image-resolve" seam. A short name resolves
// through cfg.ResolveBoxRef (namespace descent via SplitNamespaceRef) to the box's leaf name under
// its namespace document's effective default.image_registry, then ResolveShellImageRef.
// projectDir stays in the signature for the host-internal caller; cfg.ResolveBoxRef is pure config
// navigation and needs no build vocabulary fill.
func resolveImageRefForEnsure(image string, cfg *spec.Config, projectDir string) (string, error) {
	_ = projectDir
	if image == "" {
		return "", fmt.Errorf("empty image")
	}
	if container.LooksLikeFullRef(image) {
		return image, nil
	}
	registry, name, err := resolveBoxImageRegistryName(image, cfg)
	if err != nil {
		return "", err
	}
	return container.ResolveShellImageRef(registry, name, ""), nil
}

// resolveBoxImageRegistryName resolves the (registry, repository) pair the BOX BUILD names for a
// box ref: its NAMESPACE document's effective `default.image_registry` (D-CANDY-10 — the local
// document's over the project's, resolved by core's linker, link_defaults.go; a box names no registry
// of its own), and the box's LEAF name — a namespace prefix addresses the box, it is never part of
// the image repo.
//
// This is the ONE naming rule shared by the builder venue (resolveImageRefForEnsure) and the
// pod-overlay prep (hostBuildOverlay): an overlay BaseImage must name exactly the ref
// `charly box build` produced, or a namespaced box hands the engine a short name it cannot
// resolve (`short-name "charly.check-k8s-deploy-app" did not resolve ...`, charly#968).
func resolveBoxImageRegistryName(image string, cfg *spec.Config) (registry, name string, err error) {
	if cfg == nil {
		return "", "", fmt.Errorf("short name %q requires a project directory with charly.yml", image)
	}
	_, nsCfg, ok := cfg.ResolveBoxRef(image)
	if !ok {
		return "", "", fmt.Errorf("resolving %q via charly.yml: not found", image)
	}
	if nsCfg.Default != nil {
		registry = string(nsCfg.Default.ImageRegistry)
	}
	return registry, spec.LeafName(image), nil
}
