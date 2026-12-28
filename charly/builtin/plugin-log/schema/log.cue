package schema

import "github.com/opencharly/spec/schema"

// The arguments of `charly log`.
#LogArg: {
	// The deployment whose log output is read.
	deployment!: schema.#Ref
	// Keep printing what the deployment logs until the command is ended.
	follow: *false | bool
}

// The command `log`: print the log output of a deployment.
#LogSubcommand: schema.#CommandRow & {
	deadline: "24h"
	mutates:  false
	argument: #LogArg
	place: ["deployment"]
}
