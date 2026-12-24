package main

import (
	"github.com/opencharly/spec/spec"
)

// gpu_allocate.go — the core-side GPU-resource PREREQ helpers. The create-time auto-allocation
// pipeline (autoAllocateExclusiveGPUs + vfioGpuToHostdevs + the instance-override persistence)
// is candy/plugin-vm's, with the `charly vm create` handler; this file holds
// gpuPrereqMissing, the pure resource-vocabulary predicate. The live GPU-allocation copy the arbiter
// uses is candy/plugin-vm/gpu_allocate.go.

// gpuPrereqMissing decides whether a GPU that a token asks for is missing: given the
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
