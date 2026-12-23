package schema

import "list"
import "github.com/opencharly/spec/schema"

// #Doc — a repository's part of the documentation site.
#Doc: {
	description!:   schema.#Text
	release_repo?:  schema.#RepoSet
	extra_repo?:    schema.#RepoSet
	projection:     *_docProjectionWord | [...or(_docProjectionWord)] & list.UniqueItems()
	hand_authored?: schema.#TextSet
	landing:        *"README.md" | schema.#Text
}

_docProjection:     {recipe: {}, cli: {}, registry: {}, candy: {}, box: {}, plugin: {}, landing: {}}
_docProjectionWord: [for w, _ in _docProjection {w}]
