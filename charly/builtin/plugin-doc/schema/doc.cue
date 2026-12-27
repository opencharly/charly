package schema

import "list"
import "github.com/opencharly/spec/schema"

// #Doc — a repository's part of the documentation site.
#Doc: {
	// What the site shows of this repository.
	description!: schema.#Text
	// The pages to make, each listed once. Without it, all of them.
	projection: *_docProjectionWord | [...or(_docProjectionWord)] & list.UniqueItems()
	// The parts of the site that people write. The generator never changes them.
	hand_authored?: schema.#TextSet
	// The file the landing page is made from. It counts only when `projection` makes that page.
	landing: *"README.md" | schema.#Text
}

_docProjection: {
	// one page for each skill
	recipe: {}
	// one page for each command
	cli: {}
	// the words that plugins serve, such as the kinds and the check verbs
	registry: {}
	// one page for each candy
	candy: {}
	// one page for each box
	box: {}
	// one page for each plugin
	plugin: {}
	// the landing page
	landing: {}
}
_docProjectionWord: [for w, _ in _docProjection {w}]
