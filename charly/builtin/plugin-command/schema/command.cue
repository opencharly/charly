// The `command` verb: run a shell command where the check runs, and report its exit status, stdout
// and stderr. The fields beside it, such as run_as and timeout, are spec's, not the verb's
// (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #CommandCheck — what a check writes under `command`: the shell command.
#CommandCheck: schema.#Text

// #CommandAccess — the accesses of its venue the verb needs (D-VENUE-2, D-SCH-10): the venue's shell, in
// which the command runs.
#CommandAccess: ["exec"]
