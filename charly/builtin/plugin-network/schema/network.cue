package schema

import "github.com/opencharly/spec/schema"

// #NetworkType — the row of the capability type `network` (D-CAP-2). The node that provides a network makes it, and
// those that need or use it join it (D-CAP-9).
#NetworkType: {
	key: schema.#Name
	need: {}
	use: {}
	provide: {}
}
