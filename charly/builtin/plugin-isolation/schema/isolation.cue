package schema

import "github.com/opencharly/spec/schema"

// #IsolationType — the row of the capability type `isolation` (D-CAP-2). Its words are the contract's, because the
// venue of a pod names them too.
#IsolationType: {
	key: schema.#IsolationWord
	need: {}
	use: {}
}
