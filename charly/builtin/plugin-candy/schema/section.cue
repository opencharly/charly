package schema

import "github.com/opencharly/spec/schema"

// #CandySection — how this machine builds, in the section `candy` of the local document (D-STORE-15).
#CandySection: {
	action_concurrency?:       schema.#Count | "auto" // how many actions of one build run at once; `auto` is the host's CPU count, at most `action_concurrency_limit`
	action_concurrency_limit?: schema.#Count          // the ceiling `auto` takes
	context_ignore?:           schema.#TextSet        // paths kept out of every build context
	cache?:                    or(_buildCacheWord)    // where the build cache is kept between builds
	daemon?:                   schema.#Opaque         // S10: the build daemon's own settings
}

// _buildCache — `ci` is the CI runner's own cache (D-NAME-3).
_buildCache: {image: {}, registry: {}, ci: {}, none: {}} @vocab(candy)
_buildCacheWord: [for w, _ in _buildCache {w}]
