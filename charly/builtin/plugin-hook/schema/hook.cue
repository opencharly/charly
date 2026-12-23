package schema

import "github.com/opencharly/spec/schema"

// #Hook — a script a harness runs on an event.
#Hook: {
	description!: schema.#Text
	location!:    schema.#RelPath  // D-KIND-6: the repository-relative path of the hook's script
	event!:       or(_hookEventWord)
	matcher?:     schema.#Text
	when?:        schema.#Matcher  // the extra settings.json condition the emitted hook carries
	mode?:        schema.#FileMode // the mode of the file the hook is emitted as
	wire:         *true | bool     // false emits the script without wiring it into the harness's settings: an auxiliary script
}

_hookEvent: [schema.#Word]: schema.#NativeRow
_hookEvent: {
	session_start:      {native: "SessionStart"}
	user_prompt_submit: {native: "UserPromptSubmit"}
	pre_tool_use:       {native: "PreToolUse"}
	post_tool_use:      {native: "PostToolUse"}
	stop:               {native: "Stop"}
}
_hookEventWord: [for w, _ in _hookEvent {w}]
