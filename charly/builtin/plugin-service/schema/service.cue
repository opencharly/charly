// The `service` verb: whether a service runs, whether it starts by itself, and whether any service failed. The
// fields beside it, such as run_as and timeout, are spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #ServiceCheck — what a check writes under `service`: the service, whether it runs, whether it starts by
// itself, and whose service it is. With `none_failed` no other service may have failed either, apart from
// those in `ignore`; `ignore` exists only then, so closedness refuses it without `none_failed: true`
// (D-PAT-4).
#ServiceCheck: {
	name!: schema.#Text
	schema.#PresenceFields...
	enabled?:     bool @go(,optional=nillable) // absent: either will do
	scope?:       *"system" | schema.#ScopeWord
	none_failed: *false | bool
	if none_failed == true {
		ignore?: schema.#TextSet
	}
}
