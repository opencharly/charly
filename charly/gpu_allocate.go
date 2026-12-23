package main

import (
	"github.com/opencharly/spec/spec"
)

// gpu_allocate.go — the core-side GPU-resource PREREQ helpers. The create-time auto-allocation
// pipeline (autoAllocateExclusiveGPUs + vfioGpuToHostdevs + the instance-override persistence)
// is candy/plugin-vm's, with the `charly vm create` handler; this file holds
// bedGPUPrereqMissing/gpuPrereqMissing, the pure resource-vocabulary predicate reached via the
// narrow host_build_check_bed_gpu_prereq.go seam — the ONE piece of check-bed's session that
// stays host-side, GPU host-DETECTION being the project's explicitly keeper-dropped exception,
// fenced from relocation per gpu_shim.go's header (its DetectVFIO leg is the only GPU shim; the
// detect-host-devices/ensure-cdi shims are candy/plugin-deploy-pod's). The live GPU-allocation
// copy the arbiter uses is candy/plugin-vm/gpu_allocate.go.

// gpuPrereqMissing is the pure decision behind bedGPUPrereqMissing: given the
// claimant's resource tokens, the resolved resource vocabulary, and a
// lazily-invoked host VFIO detector, return the first token whose GPU vendor has
// no matching card. detect is called AT MOST ONCE, only when a GPU-selector
// token is actually present (so a non-GPU bed never probes hardware).
func gpuPrereqMissing(tokens []string, resources map[string]*spec.ResolvedResource, detect func() spec.VFIOReport) (token, vendor string, missing bool) {
	detected := false
	var rep spec.VFIOReport
	for _, tok := range tokens {
		rdef := resources[tok]
		if rdef == nil || rdef.Gpu == nil {
			continue // token maps to no GPU-selector resource — not a GPU prereq
		}
		if !detected {
			rep = detect()
			detected = true
		}
		v := spec.NormalizePCIVendor(rdef.Gpu.Vendor)
		if _, found := spec.SelectGPUByVendor(rep, v); !found {
			return tok, v, true
		}
	}
	return "", "", false
}
