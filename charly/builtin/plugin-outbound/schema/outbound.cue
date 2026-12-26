package schema

import "github.com/opencharly/spec/schema"

// #OutboundType — the row of the capability type `outbound` (D-CAP-2). Without it a deployment reaches loopback and
// the networks bound to it, and nothing else (D-HW-15). Its words are the contract's, because a driver names them too.
#OutboundType: {
	key: schema.#OutboundWord
	need: {}
	use: {}
}
