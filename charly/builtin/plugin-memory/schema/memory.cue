package schema

import "github.com/opencharly/spec/schema"

// #MemoryType — the row of the capability type `memory` (D-CAP-2). Core leases the memory that a deployment is
// granted from the host's capacity (D-HW-8).
#MemoryType: {
	key:   or(_memoryWord)
	need:  schema.#SizeNeed
	use:   schema.#SizeNeed
	lease: true
}

_memory: [schema.#Word]: _
_memory: {ram: {}, shm: {}} @vocab(memory)
_memoryWord: [for word, _ in _memory {word}]
