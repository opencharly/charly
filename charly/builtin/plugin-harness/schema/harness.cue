package schema

import "github.com/opencharly/spec/schema"

// #Harness — an AI command-line tool, which a `harness_run` or a `harness_check` step names. It runs on the host, so
// `working_dir` is a host path (D-STORE-13).
#Harness: {
	description!:     schema.#Text
	argv!:            [...schema.#Text]
	model?:           schema.#Text
	need?:            schema.#Need
	use?:             schema.#Use
	tool?:            [...schema.#Text]                    // the tools it may call by default; a step's own `tool` narrows them
	permission:       *"standard" | schema.#PermissionWord // what it may do to the surface it drives; `standard` only observes
	prompt_via:       *"argv" | "file"                     // how the prompt reaches the tool: on its argv, or in a file it reads
	version_command?: [...schema.#Text]                    // how the tool reports its own version
	timeout?:         schema.#Duration
	env?:             {[schema.#EnvName]: schema.#Text}
	working_dir?:     schema.#HostPath
	output_format?:   schema.#Text                         // the form of the tool's own output
	progress?:        #HarnessProgress
}

// #HarnessProgress — how often progress is sampled, and how long with none ends the run.
#HarnessProgress: {interval?: schema.#Duration, no_improvement?: schema.#Duration}

// #HarnessType — the row of the capability type `harness` (D-CAP-2): a node names the harnesses it works with, each by
// the reference of its node.
#HarnessType: {
	key: schema.#Ref
	need: {}
	use: {}
	ref: ["harness"]
}
