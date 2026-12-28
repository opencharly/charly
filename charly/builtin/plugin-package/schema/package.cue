// The `package` verb: whether a package is installed, and in which version. The fields beside it, such as run_as
// and timeout, are spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #PackageCheck — what a check writes under `package`: an OS or a manager package, whether it is installed and in
// which version. `package_map` gives the package another name on the operating systems it lists; `revision` and
// `hash` are those of a manager package.
#PackageCheck: {
	name!: schema.#Package
	schema.#PresenceFields...
	version?: schema.#Matcher
	package_map?: {[schema.#Name]: schema.#Package}
	revision?: schema.#Matcher
	hash?:     schema.#Matcher
}
