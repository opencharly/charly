package schema

import "github.com/opencharly/spec/schema"

// #UdevNoArgs is the argument of a row that takes none: a closed definition, so a field it does not declare is refused.
#UdevNoArgs: {}

// Manage the udev rules that give rootless containers access to the host's GPU devices.
#UdevSubcommand: schema.#CommandTable & {
	// Print the udev rule content to standard output.
	generate: {deadline: "1m", argument: #UdevNoArgs}
	// Write the rules file and reload udev (requires sudo).
	install: {deadline: "1m", mutates: true, argument: #UdevNoArgs}
	// Remove the rules file and reload udev (requires sudo).
	remove: {deadline: "1m", mutates: true, argument: #UdevNoArgs}
	// Report the GPU devices, the user's groups and the rules file's state.
	status: {deadline: "1m", argument: #UdevNoArgs}
}
