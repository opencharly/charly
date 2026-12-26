package schema

import "github.com/opencharly/spec/schema"

// #EnvType — the row of the capability type `env` (D-CAP-2). An entry is keyed by the name of the variable. Under
// `need:` or `use:` the node takes the variable, and under `provide:` it sets it.
#EnvType: {
	key:     schema.#EnvName
	need:    {}
	use:     #EnvUse
	provide: #EnvProvide
}

// #EnvUse — a variable that can be set, with the value it has when no node sets it (D-CAP-1).
#EnvUse: {default?: schema.#InitNeutral}

// #EnvProvide — the value. An init system would expand a text such as `%(NAME)s`, so a value has none (D-CANDY-3).
#EnvProvide: {value!: schema.#InitNeutral}
