package schema

import "github.com/opencharly/spec/schema"

// Work with the named volumes of this machine.
#VolumeSubcommand: schema.#CommandTable & {
	// Remove the storage of a volume that no deployment mounts.
	remove: {
		deadline: "10m"
		mutates:  true
		argument: #RemoveArgument
		place: ["name"]
	}
}

// #RemoveArgument — the arguments of `charly volume remove`.
#RemoveArgument: {
	// The volume's name.
	name!: schema.#Ref @ref(volume)
}
