package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/opencharly/spec/container"
	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/volumeplace"
)

// build_overlay.go — the HOST-SIDE pod-overlay build prep seam (M4 + P11c, SHRUNK further in #55
// step3 3-II, then the #55 coneB-br2 cutover shed its last sdk/deploykit imports). The overlay's
// render-prepped resolved-project envelope now comes from candy/plugin-deploy-pod's OWN
// InvokeProvider("build","generate",sdk.OpResolve,{Boxes:[base],ExtraCandyRefs:overlayCandies}) call
// — the SAME plugin-side resolveBuildEngine pipeline the main build:box/build:generate drive already
// runs (RDD-proven live: InitSystem/InitDef/BakedMetadata populate on this Op, unlike
// build:project's deliberately-lean resolve) — this host seam does not reconstruct a separate
// *Generator. That plugin-side resolveBuildEngine call ALSO
// already stages remote add_candy: candy sources (runHostFSPrep's createRemoteCandyCopies, K3
// host-prep move) and resolves per-candy security (spec.CandyModel.Security is wire-carried; the
// candy computes it itself via candyByName(dg.Candies,name).Security(), no host fetch needed).
// candy/plugin-deploy-pod's buildOverlay ALSO resolves the overlay candies' secret_requires:/
// secret_accepts: env PLUGIN-SIDE (deploykit.SelectCandiesForPlans + ResolveSecretForCandy over
// deploykit.CredentialAccessViaExecutor + InjectSecretsIntoPlans, mirroring
// candy/plugin-fleet/secrets_artifacts.go) — and the HOST resolves none of it: there is no
// resolveCandySecrets, no plan injection, no coreCredentialAccess adapter and no layer_secrets.go
// on this side, which is why this file carries no deploykit import for them.
//
// What GENUINELY remains host-only here: re-attaching the LIVE plans + parent venue that
// ride the ctx (overlayBuildInputs, set by the host's own PrepareVenue dispatch, never serialized —
// a live spec.DeployExecutor cannot cross the wire, one of the three reverse-channel legs) — and
// returning the base image ref, the serialized plans, the parent volumes and the CalVer to the
// caller.
//
// The candy (plugin-deploy-pod podPrepareVenue) calls this shrunk seam via HostBuild("overlay")
// FIRST (to learn reply.Plans, needed to compute the overlay candy set), THEN makes its own
// render-prepped resolve call, constructs its deploykit.Generator via the shared
// deploykit.NewRenderGeneratorFromProject (unchanged, #67/P11c), resolves + injects the overlay
// candies' secrets plugin-side, renders the overlay Containerfile in its own code, and runs
// podman build + the alias tag via the served executor.

// overlayBuilderKind is the F10 hostBuilders key for the pod-overlay build — a generic action noun,
// the pod-substrate sibling of "image"/"containerfiles"/"plugin-binary"/"cli". Deliberately NOT a
// provider WORD (the F11 uniform-API gate forbids one — TestNoSinglePluginAPISurface).
const overlayBuilderKind = "overlay"

// overlayBuildInputs carries the LIVE (non-serializable) inputs for the pod-overlay build across the
// F10 hostBuilders registry seam: the compiled InstallPlans and, for a nested pod-in-pod overlay,
// the parent venue executor + node. They cannot cross a []byte specJSON boundary (a live
// DeployExecutor is not serializable), so they ride the ctx. The externalized pod lifecycle plugin's
// HostBuild("overlay") receives them re-attached host-side by the reverse server (the proxy's
// PrepareVenue set them on the Invoke ctx).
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

// hostBuildOverlay is the F10 "overlay" host-builder (P11c — the overlay-BUILD dissolution;
// SHRUNK FURTHER in #55 step3 3-II). The render-prepped resolved-project envelope no longer comes
// from here — candy/plugin-deploy-pod's podPrepareVenue fetches it itself via
// InvokeProvider("build","generate",sdk.OpResolve,...) BEFORE calling this seam. What remains: the
// base image ref + tag, the base-image metadata a live podman executor must read (BaseUser/
// BaseSecurity/BaseRegistry), and re-attaching the live plans + parent venue from ctx
// (overlayBuildInputs, set host-side by PrepareVenue's own dispatch, never serialized). A build
// FAILURE rides OverlayBuildReply.Error.
// isQualifiedRef reports whether an image reference is already fully qualified — it names
// a registry or repository path, and/or carries a tag — as opposed to a bare box/short
// name. It is a PURE shape test: it looks nothing up and fetches nothing, so it is safe
// to ask before any resolution has been attempted.
//
// Only "/" and ":" qualify: they are the only separators an image ref carries. A DOT alone
// does NOT — a namespace-qualified BOX address (`charly.check-k8s-deploy-app`) is not an
// image repo, and the build names its image by the box's LEAF under the box/namespace
// registry (charly#968). Counting "." here classified a namespaced box address as a
// qualified ref, so the overlay prep handed podman a short name it cannot resolve.
//
// The distinction it draws is the one charly#867 turned on: a qualified ref can be tagged
// as-is (a registry/repo/tag ref needs no local CalVer resolution), while a bare name
// cannot — the local CalVer build is the only ref that names a real image for it.
func isQualifiedRef(ref string) bool {
	if ref == "" {
		return false
	}
	return strings.ContainsAny(ref, "/:")
}

// overlayBaseRefFromResolution elects the ref an untagged overlay build tags against, given
// what the local-CalVer resolver said about `base`.
//
// It is the WHOLE decision, split out of hostBuildOverlay so the decision can be exercised
// directly: the reply `hostBuildOverlay` builds is a contract the caller reads, and the one
// outcome that must never leave here is "no ref, no error" — an empty reply with a nil error
// reads downstream as a SUCCESSFUL build of nothing.
//
// Three outcomes, one per input shape:
//   - the resolver elected a ref: use it;
//   - the resolver refused and `base` is already fully qualified (a registry/repo/tag ref):
//     the refusal is the expected answer, and `base` is itself taggable, so use it;
//   - the resolver refused and `base` is a bare box name: the ONLY usable ref was the one the
//     resolver would have returned, so the refusal is the answer. Propagating it is what
//     stops an untaggable bare name reaching the deploy-name alias tag and surfacing to the
//     user as `command exited 125` instead of a named resolution failure (charly#867).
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

func hostBuildOverlay(ctx context.Context, req spec.OverlayBuildRequest, _ buildEngineContext) (spec.OverlayBuildReply, error) {
	dir := req.Dir
	if dir == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return spec.OverlayBuildReply{}, err
		}
		dir = cwd
	}

	// The LIVE plans + parent venue (a non-serializable DeployExecutor for a nested pod-in-pod)
	// ride the ctx, re-attached host-side by the reverse server. The candy never sees the live
	// executor directly: the plans are serialized into the envelope (Plans), the parent venue
	// drives the candy's served executor (the host already threads it onto the candy's Invoke ctx),
	// and the parent node's bind-mount volumes are carried as ParentVolumes so the candy's
	// translateHostPathToVenue maps host paths → venue paths for the nested podman build.
	var plans []*spec.InstallPlan
	var parentExec spec.DeployExecutor
	var parentNode *spec.DeployNode
	if in := overlayBuildInputsFrom(ctx); in != nil {
		plans = in.plans
		parentExec = in.parentExec
		parentNode = in.parentNode
	}
	_ = parentExec
	parentVolumes := resolveParentVolumes(parentNode)

	base := req.Image
	if base == "" {
		base = req.DeployName
	}
	tag := req.Version

	// BaseImage must name the IMAGE the build produced, not the box ADDRESS: a namespaced box
	// is named by its LEAF under the box/namespace registry, so concatenating the box name with
	// the tag hands the engine a short name it cannot resolve (charly#968).
	registry, imageName := "", base
	if !isQualifiedRef(base) {
		cfg, lerr := LoadConfig(dir)
		if lerr != nil {
			return spec.OverlayBuildReply{}, lerr
		}
		var ierr error
		registry, imageName, ierr = resolveBoxImageRegistryName(base, cfg)
		if ierr != nil {
			return spec.OverlayBuildReply{}, ierr
		}
	}

	baseRef, berr := overlayBaseRef(registry, imageName, tag, func(short string) (string, error) {
		return container.ResolveNewestLocalCalVer(hostEngineBinary(), short)
	})
	if berr != nil {
		return spec.OverlayBuildReply{}, berr
	}

	deployName := req.DeployName
	if strings.Contains(deployName, ".") {
		deployName = specexec.NestedContainerName(deployName)
	}

	// Base-image metadata (User/Security/Registry) is NO LONGER read here (K3-W2): a sdk-only
	// candy can call container.ExtractMetadata itself (re-exported as deploykit.ExtractMetadata /
	// kit.ExtractMetadata) — this file's former "a sdk-only candy cannot exec podman inspect
	// itself" claim was refuted (spec/container is already the shared fabric every plugin
	// imports). candy/plugin-deploy-pod's podPrepareVenue now extracts it plugin-side from
	// reply.BaseImage below. readImageRegistry (the standalone registry-label read) is deleted —
	// ExtractMetadata's single inspect call already returns the Registry field.

	// Serialize the live plans as InstallPlanViews — the candy decodes them via
	// spec.PlanFromView + walks the overlay candies' steps. The live InstallPlan carries
	// concrete steps; the InstallPlanView is the wire form (R3 — the same step-IR round-trip the
	// external deploy walk uses).
	plansView := make([]spec.InstallPlanView, 0, len(plans))
	for _, p := range plans {
		if p == nil {
			continue
		}
		plansView = append(plansView, spec.WireView(p))
	}

	return spec.OverlayBuildReply{
		BaseImage:     baseRef,
		DeployName:    deployName,
		Plans:         plansView,
		CalVer:        ComputeCalVer(),
		ParentVolumes: parentVolumes,
	}, nil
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

// Register the overlay host-builder on the F10 HostBuild seam at package-var init.
var _ = func() bool {
	registerHostBuilder(overlayBuilderKind, typedHostBuilder(overlayBuilderKind, hostBuildOverlay))
	return true
}()
