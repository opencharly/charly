// The `dns` verb: whether a name resolves, and to which addresses. The fields beside it, such as run_as
// and timeout, are spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #DnsCheck — what a check writes under `dns`: the name, whether it resolves, the addresses it must have,
// and the name server to ask in place of the resolver of the place the check runs in.
#DnsCheck: {name!: schema.#Hostname, schema.#PresenceFields..., address?: schema.#AddressChecks, server?: schema.#Text}
