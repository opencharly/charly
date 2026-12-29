// What the driver `podman` records of a deployment it realized, in the state root (D-DEP-5).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #Record — the record a realization writes: its revision (D-LAW-7), whether it is only `admitted`, which it
// is until `activate` makes it the active one (D-REAL-6), the longest `stop_timeout` of the
// stack's services where one states it (D-DEP-12), and the `isolation` its driver granted, which no method
// of this driver writes while it serves no `grant`.
#Record: {
	revision!:     schema.#Digest
	admitted?:     bool
	stop_timeout?: schema.#Duration
	isolation?:    schema.#IsolationWord
}
