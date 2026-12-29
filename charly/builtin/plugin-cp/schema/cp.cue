package schema

import "github.com/opencharly/spec/schema"

// The arguments of `charly cp`.
#CpArg: {
	// The deployment that files are copied to or from.
	deployment!: schema.#Ref
	// What is copied: a file or a directory. A path that starts with a colon is in the deployment.
	from!: schema.#Text
	// Where it goes. Exactly one of the two paths starts with a colon. In the deployment, a path that ends with a slash is the directory to copy into, and any other path is the new name.
	to!: schema.#Text
}

// The command `cp`: copy a file or a directory between here and a deployment.
#CpSubcommand: schema.#CommandRow & {
	deadline: "24h"
	mutates:  false
	argument: #CpArg
	place: ["deployment", "from", "to"]
}
