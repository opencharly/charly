package schema

import "github.com/opencharly/spec/schema"

// The destination directory of a wrapper script: a host path, defaulting to `~/.local/bin`.
#AliasDest: *"~/.local/bin" | schema.#HostPath

// The arguments of `charly alias install`.
#AliasInstallArg: {
	// The deployment whose stack's aliases are installed.
	deployment!: schema.#Name
	// Where the wrapper scripts are written.
	dest: #AliasDest
}

// The command `install`: the aliases the stack of a deployment declares.
#AliasInstallCommand: schema.#CommandRow & {
	deadline: "1m"
	mutates:  true
	argument: #AliasInstallArg
	place: ["deployment"]
}

// The arguments of `charly alias add`.
#AliasAddArg: {
	// The alias name, the command on the host.
	name!: schema.#Name
	// The deployment the alias runs the command in.
	deployment!: schema.#Name
	// The command inside the deployment.
	command!: schema.#Name
	// Where the wrapper script is written.
	dest: #AliasDest
}

// The command `add`: one explicit host alias for a deployment.
#AliasAddCommand: schema.#CommandRow & {
	deadline: "1m"
	mutates:  true
	argument: #AliasAddArg
	place: ["name", "deployment", "command"]
}

// The arguments of `charly alias list`.
#AliasListArg: {
	// Where the wrapper scripts are.
	dest: #AliasDest
}

// The command `list`: the installed aliases.
#AliasListCommand: schema.#CommandRow & {
	deadline: "1m"
	mutates:  false
	argument: #AliasListArg
}

// The arguments of `charly alias remove`.
#AliasRemoveArg: {
	// The alias name to remove.
	name!: schema.#Name
	// Where the wrapper script is.
	dest: #AliasDest
}

// The command `remove`: one installed alias.
#AliasRemoveCommand: schema.#CommandRow & {
	deadline: "1m"
	mutates:  true
	argument: #AliasRemoveArg
	place: ["name"]
}

// The arguments of `charly alias uninstall`.
#AliasUninstallArg: {
	// The deployment whose aliases are removed.
	deployment!: schema.#Name
	// Where the wrapper scripts are.
	dest: #AliasDest
}

// The command `uninstall`: every alias installed for a deployment.
#AliasUninstallCommand: schema.#CommandRow & {
	deadline: "1m"
	mutates:  true
	argument: #AliasUninstallArg
	place: ["deployment"]
}

// Manage the host command aliases a deployment's stack declares (D-CANDY-12).
#AliasSubcommand: schema.#CommandTable & {
	// Install the aliases the stack of a deployment declares: one wrapper for each, running its command through
	// `charly cmd <deployment>`.
	install: #AliasInstallCommand
	// Add one explicit host alias for a deployment: a wrapper that runs the command through
	// `charly cmd <deployment>`.
	add: #AliasAddCommand
	// List the installed aliases.
	list: #AliasListCommand
	// Remove one installed alias.
	remove: #AliasRemoveCommand
	// Remove every alias installed for a deployment.
	uninstall: #AliasUninstallCommand
}
