package schema

import "github.com/opencharly/spec/schema"

// #PodKind — a pod is always created where it is written, and holds and stands beside other deployments
// (D-NEST-2). Its fields are the ones a virtual machine has too (D-DEP-1), and inside another deployment it
// needs what a container engine needs there (D-NEST-7).
#PodKind: {
	create: {schema.#MachineFields...}
	top: ["create"]
	admit: ["pod", "vm", "local", "kubernetes", "agent", "volume"]
	beside: ["pod", "vm", "local"]
	host: schema.#EngineHost
}
