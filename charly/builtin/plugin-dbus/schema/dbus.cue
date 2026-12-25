// The `dbus` verb: observe a D-Bus bus of the place the check runs in. The fields beside it, such as
// run_as and stdout, are spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #DbusCheck — what a check writes under `dbus`: one operation, `name` or `property` (D-VERB-4).
#DbusCheck: or([for _, a in #DbusCheckAlt {a}])
#DbusCheckAlt: {
	name:     {name!: #DbusCheckName}
	property: {property!: #DbusCheckProperty}
}

// #DbusAccess — what the verb needs of the venue the check runs in: the bus is a socket there, so core runs a
// command for it (D-SCH-10, D-VENUE-2).
#DbusAccess: ["exec"]

// #DbusCheckName — without a `name` the names on the bus; with one, whether a program owns it. The bus is the one
// of the session unless the check says otherwise (D-LAW-5).
#DbusCheckName: {bus: *"session" | or(_busWord), name?: schema.#Text}

// #DbusCheckProperty — one property of a service, on the bus of the session unless the check says otherwise (D-LAW-5).
#DbusCheckProperty: {bus: *"session" | or(_busWord), service!: schema.#Text, path!: schema.#AbsPath, interface!: schema.#Text, name!: schema.#Text}

// The bus of the user's session, or the one of the machine.
_bus:     {session: {}, system: {}} @vocab(dbus)
_busWord: [for w, _ in _bus {w}]
