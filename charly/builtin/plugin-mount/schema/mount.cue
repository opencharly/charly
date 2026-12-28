// The `mount` verb: whether something is mounted on a path, and what. The fields beside it, such as run_as and
// timeout, are spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #MountCheck — what a check writes under `mount`: the path, whether something is mounted on it, the type of
// the file system, whether it can be written, the options it must have and what is mounted.
#MountCheck: {
	path!: schema.#AbsPath
	schema.#PresenceFields...
	fstype?:   schema.#Matcher
	writable?: bool @go(,optional=nillable) // absent: either will do
	opt?:      schema.#TextSet
	source?:   schema.#Text
}
