// The `kernel_param` verb: whether the kernel has a parameter, and its value. The fields beside it, such as
// run_as and timeout, are spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #KernelParamCheck — what a check writes under `kernel_param`: the parameter's name as sysctl takes it,
// whether the kernel has it, and its value.
#KernelParamCheck: {name!: schema.#Text, schema.#PresenceFields..., value?: schema.#Matcher}
