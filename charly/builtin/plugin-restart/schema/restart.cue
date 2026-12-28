package schema

import "github.com/opencharly/spec/schema"

// The arguments of `charly restart`.
#RestartArg: {
	// The deployment to stop and start again.
	deployment!: schema.#Ref
}

// The command `restart`: stop a deployment and start it again, keeping what is on its disk.
#RestartSubcommand: schema.#CommandRow & {
	deadline: "10m"
	mutates:  true
	argument: #RestartArg
	place: ["deployment"]
}
