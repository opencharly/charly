package main

import (
	"context"
	"fmt"

	"strings"

	"github.com/opencharly/spec/container"

	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/volumeplace"
)

// build_overlay.go — how the image under a deployment's own image is named.

// overlayBuildInputs carries the live inputs of a deployment's image build in the context, because a venue
// cannot be serialized.
type overlayBuildInputs struct {
	plans      []*spec.InstallPlan
	parentExec spec.DeployExecutor
	parentNode *spec.DeployNode
}

type overlayBuildInputsKey struct{}

// withOverlayBuildInputs attaches the live overlay-build inputs to ctx.
func withOverlayBuildInputs(ctx context.Context, in *overlayBuildInputs) context.Context {
	return context.WithValue(ctx, overlayBuildInputsKey{}, in)
}

// overlayBuildInputsFrom reads the live overlay-build inputs from ctx (nil when absent).
func overlayBuildInputsFrom(ctx context.Context) *overlayBuildInputs {
	in, _ := ctx.Value(overlayBuildInputsKey{}).(*overlayBuildInputs)
	return in
}

// isQualifiedRef reports whether an image reference names a registry, a repository path or a tag. A dot
// alone does not qualify it: a box address such as `charly.web` is no image reference.
func isQualifiedRef(ref string) bool {
	if ref == "" {
		return false
	}
	return strings.ContainsAny(ref, "/:")
}

// overlayBaseRefFromResolution picks the image reference for an overlay without a tag: the resolved one, else
// base when it is qualified, else the resolver's error. It never returns an empty reference without an error.
func overlayBaseRefFromResolution(base, resolved string, rerr error) (string, error) {
	if rerr == nil && resolved != "" {
		return resolved, nil
	}
	if isQualifiedRef(base) {
		return base, nil
	}
	if rerr == nil {
		// The resolver answered `("", nil)`. Returning that pair unchanged is the defect this
		// arm must not reintroduce: a nil error says "built", and the caller would tag an
		// empty ref. A refusal was still owed, so synthesize one that names what failed.
		return "", fmt.Errorf("overlay build: no local image resolves the bare name %q (the local CalVer resolver returned no ref and no error)", base)
	}
	return "", rerr
}

// overlayBaseRef composes the BaseImage an overlay build tags against: the ref the box build
// produced, from the box's (registry, repository) identity and the run's tag.
//
// The tagged arm asks the SAME helper the build path uses (container.ResolveShellImageRef), so
// the ref is composed by one naming rule rather than string concatenation. For an unqualified
// box the old `box + ":" + tag` coincided with that ref; for a namespaced box it did not
// (charly#968).
//
// The untagged arm asks the local-CalVer resolver about `imageName` — the build's REPOSITORY
// name, never a namespace-qualified box address — and defers the election to
// overlayBaseRefFromResolution (charly#867). resolveLocal is a parameter so both arms are
// exercisable without a container engine; production passes the host engine's resolver.
func overlayBaseRef(registry, imageName, tag string, resolveLocal func(string) (string, error)) (string, error) {
	if tag != "" {
		return container.ResolveShellImageRef(registry, imageName, tag), nil
	}
	resolved, rerr := resolveLocal(imageName)
	return overlayBaseRefFromResolution(imageName, resolved, rerr)
}

// The two engine lookups the projection makes are seams so a test can drive the SUCCESSFUL
// mapping (a fixed image ref + its label) without an engine; they default to the real container
// helpers, so the production path is unchanged.
var (
	resolveNewestLocalCalVer = container.ResolveNewestLocalCalVer
	extractMetadata          = container.ExtractMetadata
)

// resolveParentVolumes maps a nested parent deployment's host-side bind volumes to the
// (host path, container path) pairs the overlay build needs to translate the project tree into
// the parent venue. The container path comes from the parent IMAGE's label — the layer owns it
// (D-VOL-1) — and the host path from the parent's local placement (D-VOL-2). Only a placement
// with an explicit host: is translatable: a default bind path is derived from the parent's own
// deploy key, which this prep does not receive, and a named volume has no host path at all.
//
// The parent's image is the locally built/tagged one; when it cannot be resolved or inspected,
// the reply carries no parent volumes and the candy's translation reports its actionable error
// rather than translating against a guess.
func resolveParentVolumes(node *spec.DeployNode) []spec.ParentVolume {
	if node == nil || node.Image == "" {
		return nil
	}
	if len(node.Volume) == 0 {
		return nil
	}
	ref, err := resolveNewestLocalCalVer(hostEngineBinary(), node.Image)
	if err != nil {
		return nil
	}
	meta, err := extractMetadata(hostEngineBinary(), ref)
	if err != nil || meta == nil {
		return nil
	}
	// The projection itself is spec/volumeplace's, the ONE implementation of the pairing and
	// the explicit-host policy (D-VOL-2), shared with sdk/deploykit's resolver. The image label
	// is written with the authored (bare) name, which is the policy this caller passes.
	return volumeplace.ParentVolumesFrom(meta.Volume, node.Volume, meta.Box)
}
