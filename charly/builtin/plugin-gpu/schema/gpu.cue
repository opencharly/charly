package schema

import "github.com/opencharly/spec/schema"

// #GpuType — the row of the capability type `gpu` (D-CAP-2). Core leases the card that a deployment is
// granted (D-HW-8). An entry `gpu: {}` names no vendor and takes any card (D-HW-9).
#GpuType: {
	key:   or(_gpuWord)
	need:  #GpuNeed
	use:   #GpuNeed
	lease: true
}

// #GpuNeed — what an entry states about the card: the `memory` the deployment needs on it (D-HW-11).
#GpuNeed: {memory?: schema.#Size}

// _gpu — each vendor whose cards a deployment can be given.
_gpu:     {nvidia: {}, amd: {}, intel: {}} @vocab(gpu)
_gpuWord: [for word, _ in _gpu {word}]
