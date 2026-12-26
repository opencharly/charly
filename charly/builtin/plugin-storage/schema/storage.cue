package schema

import "github.com/opencharly/spec/schema"

// #StorageType — the row of the capability type `storage` (D-CAP-2). Core leases the space that a deployment is
// granted from the host's capacity (D-HW-8).
#StorageType: {
	key:   or(_storageWord)
	need:  schema.#SizeNeed
	use:   schema.#SizeNeed
	lease: true
}

_storage: [schema.#Word]: _
_storage: {root: {}} @vocab(storage)
_storageWord: [for word, _ in _storage {word}]
