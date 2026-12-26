// pipeline.cue — the plugin's own schema (SDD single source): the `kind: pipeline` node body and the
// arguments of `charly pipeline`. Core finds both by the word's name (D-SCH-10).
//
// A pipeline is the one workflow kind (D-FLOW-1): a named set of stages run in the host venue,
// ordered by `after:`. A stage's own shape is in stage.cue.
//
// `#Pipeline` is the `pipeline:` node's body: core composes it into the node table from this module
// (D-PAT-2) and validates every authored `pipeline:` node against it at load.
//
// The contract module is served from the spec Go module the binary links, so the import below
// resolves offline on both the serve side and the host side.
package schema

import "github.com/opencharly/spec/schema"

// #Cron — five whitespace-separated fields.
#Cron: =~"^(\\S+\\s+){4}\\S+$"

// #Schedule — when a pipeline is due (D-FLOW-1): a 5-field cron, the grammar a k8s CronJob and a
// GitHub Actions `on.schedule` use.
#Schedule: {
	cron!: #Cron
}

// #Pipeline — the authored `pipeline:` node body (DESIGN.cue `#Pipeline`).
//
// `need:` names the parameters the run MUST be given and `use:` those it CAN be given with a
// default. Core gives both their shape (D-SCH-12). `stage:` is keyed by the stage's name; the map carries no declaration order, so the
// one order is the graph `after:` declares.
#Pipeline: {
	description!: schema.#Text
	need?:        schema.#Need
	use?:         schema.#Use
	input_file?:  schema.#TextSet
	output_file?: schema.#TextSet
	schedule?:    #Schedule
	stage!:       {[schema.#Name]: #Stage}
}

// #PipelineSubcommand — the arguments after the word `pipeline`, as `run` receives them in
// `#RunInput.config`; the first names the operation: run, resume or schedule. `deadline` is no argument:
// it is how long one call may take (D-PROTO-8), a minute, for the command only looks a pipeline up and refuses.
#PipelineSubcommand: {args!: [...string], schema.#CommandDeadline..., deadline: "1m"}
