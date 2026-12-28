// The `group` verb: whether a group exists, its number, and who is in it. The fields beside it, such as run_as
// and timeout, are spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #GroupCheck — what a check writes under `group`: the group, whether it exists, its number, and accounts that
// must be in it.
#GroupCheck: {name!: schema.#Text, schema.#PresenceFields..., gid?: schema.#AccountNumber @go(,optional=nillable), user?: schema.#TextSet}
