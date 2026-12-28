// The `user` verb: whether an account exists, and what it is. The fields beside it, such as run_as and
// timeout, are spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #UserCheck — what a check writes under `user`: the account, whether it exists, its numbers, the groups it
// must and must not be in, its home, its shell, and whether its services run without a session. An account
// that must not exist has nothing to compare (D-PAT-4): the fields exist only when `present` is true, so
// closedness refuses them by name otherwise.
#UserCheck: {
	name!: schema.#Text
	schema.#PresenceFields...
	present: *true | bool // the one field the rule below names
	if present == true {
		uid?:       schema.#AccountNumber @go(,optional=nillable) // 0 is root
		gid?:       schema.#AccountNumber @go(,optional=nillable)
		group?:     schema.#TextSet
		not_group?: schema.#TextSet
		home?:      schema.#AbsPath
		shell?:     schema.#AbsPath
		linger?:    bool @go(,optional=nillable) // absent: either will do
	}
}
