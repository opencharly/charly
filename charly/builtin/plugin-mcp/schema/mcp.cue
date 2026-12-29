// The `mcp` verb: observe an MCP server through the endpoint its stack provides. The fields beside it, such as
// stdout, are spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #McpCheck — what a check writes under `mcp`: the operation `ping`, `tool` or `call`.
#McpCheck: or([for _, a in #McpCheckAlt {a}])
#McpCheckAlt: {
	ping: {ping!: #McpCheckEndpoint}
	tool: {tool!: #McpCheckTool}
	call: {call!: #McpCheckCall}
}

// #McpAccess — what the verb needs of the venue the check runs in: the server listens on a port there, which
// core forwards to the plugin (D-SCH-10, D-VENUE-2).
#McpAccess: ["forward"]

// The server is named by the endpoint the stack provides for it (D-CAP-8). Without a `name` the check sees the
// server's tools; with one, whether the server has that tool.
#McpCheckEndpoint: {endpoint!: schema.#Name}
#McpCheckTool:     {endpoint!: schema.#Name, name?: schema.#Text}
#McpCheckCall:     {endpoint!: schema.#Name, tool!: schema.#Text, config?: schema.#Opaque} // S10 — the tool's own input, whose shape only the server knows

// Offer charly's commands to a program that speaks MCP, such as a coding agent.
#McpSubcommand: schema.#CommandTable & {
	// Run an MCP server whose tools are the commands of charly and of the project it is started in.
	// A tool runs its command there, or in the directory that the caller names as in_directory.
	// It asks for nobody's permission: whoever reaches it can run every command. A tool that changes a deployment
	// is marked destructive. The server ends when it is stopped, or, with --stdio, when its client leaves.
	serve: {
		deadline: "8760h" // a server ends with its client or its operator; a call has a deadline (D-PROTO-8)
		argument: #McpServeArgument
	}
}
#McpServeArgument: {
	// Speak MCP on stdin and stdout, for a client that starts the server itself, instead of HTTP.
	stdio: *false | bool
	// The address the server listens on. The default is reached from this machine alone.
	listen: *"127.0.0.1:18765" | schema.#Text
	// The path of the server's URL.
	path: *"/mcp" | schema.#AbsPath
}
