package schema

import "github.com/opencharly/spec/schema"

// #DeploySubcommand — what `charly deploy` does (D-CLI-8): `add` puts a deployment to work on this machine, `del`
// removes it.
#DeploySubcommand: schema.#CommandTable & {
	// Put a box, a set of candies on a machine that is there, or a deployment already in the local document, to work.
	add: {
		deadline: "10m"
		mutates:  true
		argument: #AddArgument
		place: ["name", "box"]
	}
	// Remove a deployment from this machine.
	del: {
		deadline: "10m"
		mutates:  true
		argument: #DelArgument
		place: ["name"]
	}
}

// #AddArgument — the arguments of `charly deploy add`.
#AddArgument: {
	// The deployment's name.
	name!: schema.#Name
	// The box it starts from.
	box?: string
	// The kind of deployment: a pod unless vm.
	kind: *"pod" | "vm"
	// A machine that is there already, where the candies are put to work.
	connect?: string
	// The candies of that machine.
	require?: [...string]
}

// #DelArgument — the arguments of `charly deploy del`.
#DelArgument: {
	// The deployment's name.
	name!: schema.#Name
}
