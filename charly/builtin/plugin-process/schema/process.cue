// The `process` verb: whether a process with this name runs where the check runs. The fields beside it,
// such as run_as and timeout, are spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #ProcessCheck — what a check writes under `process`: the name of a process, and whether it runs.
#ProcessCheck: {name!: schema.#Text, schema.#PresenceFields...}
