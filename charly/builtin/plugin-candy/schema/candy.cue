// The kind `candy`: the body of a candy and of a box, which is a candy with `from:` (D-CANDY-1). What another
// module uses too is spec's; the rest is defined here (D-SCH-11).

package schema

import "list"
import "github.com/opencharly/spec/schema"

// #Candy — a candy, or a box when it says what it starts from. It is closed: a runtime setting or an unknown
// field is an error (D-HW-5, D-SCH-5).
#Candy: {
	#CandyFields...
	from?: schema.#Ref @ref(source, box, pod, vm)
	if from != _|_ {#BoxFields...} // D-CANDY-1
	[schema.#InnerCandyName]: #InnerCandy
}

// #InnerCandy — a candy inside a candy. It has no `from`: an inner candy never starts a stack (D-CANDY-2).
#InnerCandy: {
	#CandyFields...
	[schema.#InnerCandyName]: #InnerCandy
}

#CandyFields: {
	description!: schema.#Text                                          // D-KIND-3
	step?:        [...schema.#Step]
	on?:          [...schema.#CheckOn] & list.UniqueItems()             // D-CHK-1: the deployments its checks run on, each realized as a check instance (D-CHK-2)
	require?:     schema.#RefSet @ref(candy)                            // D-CANDY-2: candies only, by reference
	need?:        #CandyNeed
	use?:         #CandyUse
	provide?:     schema.#Provide
	#Content...
	os_override?: {[schema.#Name]: #Content}      // per `os` family or node; the most specific key wins
	alias?:       {[schema.#Name]: schema.#Alias} // D-CANDY-12: host names for commands of a deployment of the box
	module?:      schema.#Module                  // a plugin candy
	packaging?:   schema.#Packaging
	default?:     schema.#NodeDefault             // what applies to the deployments made from a box that composes it (D-DEF-2)
}

// #BoxFields — the settings of a box's build. Only a candy with `from:` has them.
#BoxFields: {
	platform?:   [...or(_platformWord)] & list.UniqueItems()
	build_with?: {[schema.#BuildManager]: schema.#Ref} @ref(builder) // D-IR-7: only a build-time manager has a builder
	entrypoint?: [...schema.#Text]
	tag?:        #ImageTag
	capture?:    schema.#CaptureWord                                 // D-CAPTURE-4: what a capture takes
}

_platform: [schema.#Word]: schema.#NativeRow
_platform:     {amd64: {native: "linux/amd64"}, arm64: {native: "linux/arm64"}}
_platformWord: [for w, _ in _platform {w}]

#ImageTag: =~"^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$"

// D-SCH-9: a candy's parameter is a bounded choice, so its entry carries `one_of`.
#CandyNeed:          {schema.#Need..., parameter?: {[schema.#Name]: #CandyParameterNeed}}
#CandyUse:           {schema.#Use..., parameter?: {[schema.#Name]: #CandyParameterUse}}
#CandyParameterNeed: {schema.#ParameterNeed..., one_of!: schema.#TextSet}
#CandyParameterUse:  {schema.#ParameterUse..., one_of!: schema.#TextSet}

// #ContentFields — content dependency fields shared with local.
#ContentFields: {require?: schema.#RefSet @ref(candy)} // D-DEP-2
