package schema

import "github.com/opencharly/spec/schema"

// #ParameterType — the row of the capability type `parameter` (D-CAP-2). An entry under `need:` or `use:`
// declares the parameter. The node that references the declaring one gives the value under `provide:`, and for a
// pipeline the one who runs it does.
#ParameterType: {
	key:     schema.#Name
	need:    schema.#ParameterNeed
	use:     schema.#ParameterUse
	provide: #ParameterProvide
}

// #ParameterProvide — the value. A candy's is one of the choices its declaration lists (D-SCH-9).
#ParameterProvide: {
	value!: schema.#Text
}
