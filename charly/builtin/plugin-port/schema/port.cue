// The `port` verb: whether a program listens on a TCP port where the check runs, or answers at an endpoint
// of the check's stack. The fields beside it, such as run_as and timeout, are spec's, not the verb's
// (D-VERB-3).

package schema

import "github.com/opencharly/spec/schema"

// #PortCheckAlt — the two forms of the check (D-VERB-10): a port of the place it runs in, or an endpoint its
// stack provides.
#PortCheckAlt: {
	port: {port!: schema.#Port, schema.#PresenceFields...}
	endpoint: {endpoint!: schema.#Name, schema.#PresenceFields...}
}

// #PortCheck — what a check writes under `port`: exactly one of the forms, and whether it expects a program.
#PortCheck: or([for _, a in #PortCheckAlt {a}])
