package schema

import "github.com/opencharly/spec/schema"

// The arguments of `charly console`.
#ConsoleArg: {
	// The deployment whose console the terminal is held on.
	deployment!: schema.#Ref
}

// The command `console`: hold a terminal on the console of a deployment.
#ConsoleSubcommand: schema.#CommandRow & {
	deadline:    "24h"
	mutates:     false
	interactive: true
	argument:    #ConsoleArg
	place: ["deployment"]
}
