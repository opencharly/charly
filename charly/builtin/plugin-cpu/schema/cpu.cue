package schema

import "github.com/opencharly/spec/schema"

// #CpuType — the row of the capability type `cpu` (D-CAP-2). Core leases the cores that a deployment is granted
// from the host's capacity (D-HW-8).
#CpuType: {
	key:   or(_cpuWord)
	need:  schema.#CountNeed
	use:   schema.#CountNeed
	lease: true
}

_cpu: [schema.#Word]: _
_cpu: {core: {}} @vocab(cpu)
_cpuWord: [for word, _ in _cpu {word}]
