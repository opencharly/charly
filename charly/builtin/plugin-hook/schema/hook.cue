package schema

import "github.com/opencharly/spec/schema"

// #Hook — a script a harness runs on an event.
#Hook: {
	// What the script does.
	description!: schema.#Text
	// The path of the script in the repository (D-KIND-6).
	location!: schema.#RelPath
	// When the harness runs the script. For a script with `wire: false`, the event of the hook that calls it.
	event!: or(_hookEventWord)
	// The tool whose calls the script is for, on the two events about tools. Without it, every tool.
	matcher?: schema.#Text
	// A further condition on the call. The script decides what it refuses among the calls that match, in the
	// way its harness expects.
	when?: schema.#Matcher
	// The mode of the file the harness gets, such as "0755".
	mode?: schema.#FileMode
	// Whether the event starts the script. With false the harness gets the file alone, for another hook to call.
	wire: *true | bool
}

_hookEvent: [schema.#Word]: schema.#NativeRow
_hookEvent: {
	// when a session starts
	session_start: {native: "SessionStart"}
	// when the user sends a message, before the agent reads it
	user_prompt_submit: {native: "UserPromptSubmit"}
	// before a tool is called; the script can refuse the call
	pre_tool_use: {native: "PreToolUse"}
	// after a tool was called
	post_tool_use: {native: "PostToolUse"}
	// when the agent wants to end its turn
	stop: {native: "Stop"}
}
_hookEventWord: [for w, _ in _hookEvent {w}]
