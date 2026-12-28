// The `interface` verb: whether a network interface is up, its addresses and its MTU. The fields beside it,
// such as run_as and timeout, are spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #InterfaceCheck — what a check writes under `interface`: the interface, whether it is up, the addresses it
// must have and the largest packet it sends.
#InterfaceCheck: {name!: schema.#Text, schema.#PresenceFields..., address?: schema.#AddressChecks, mtu?: schema.#Matcher}
