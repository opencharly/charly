package main

import (
	"context"

	"github.com/opencharly/spec/spec"
)

// host_build_check_bed_gpu_prereq.go — the ONE narrow host seam for GPU host-DETECTION
// (gpu_allocate.go's bedGPUPrereqMissing, DetectVFIO) — the project's explicitly keeper-dropped
// exception: no hardware on this host to verify a relocation against, so gpu_shim.go's own
// header fences it from relocation. This seam threads just the claimant's pre-computed
// resource tokens out and the
// GPU-unsatisfiable verdict back, so the fenced core logic (bedGPUPrereqMissing/gpuPrereqMissing/
// DetectVFIO) is reached UNCHANGED — candy/plugin-check/bed_session.go calls this instead of
// self-orchestrating GPU detection itself.
const checkBedGpuPrereqBuilderKind = "check-bed-gpu-prereq"

// hostBuildCheckBedGpuPrereq reconstructs a minimal spec.DeployNode carrying only the
// already-deduped token set bedGPUPrereqMissing reads (via its RequiredExclusive/RequiredShared
// accessors) — the fenced function itself is untouched.
func hostBuildCheckBedGpuPrereq(_ context.Context, req spec.CheckBedGpuPrereqRequest, _ buildEngineContext) (spec.CheckBedGpuPrereqReply, error) {
	node := spec.DeployNode{RequiresExclusive: req.Tokens}
	token, vendor, missing := bedGPUPrereqMissing(node)
	return spec.CheckBedGpuPrereqReply{Missing: missing, Token: token, Vendor: vendor}, nil
}

var _ = func() bool {
	registerHostBuilder(checkBedGpuPrereqBuilderKind, typedHostBuilder(checkBedGpuPrereqBuilderKind, hostBuildCheckBedGpuPrereq))
	return true
}()
