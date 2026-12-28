// The `file` verb: what a path of the place the check runs in is. The fields beside it, such as run_as and
// timeout, are spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// _fileType is what a check can expect a path to be, and _fileTypeWord its word list.
_fileType: {file: {}, directory: {}, symlink: {}} @vocab(file)
_fileTypeWord: [for w, _ in _fileType {w}]

// #FileCheck — what a check writes under `file`: the path, whether it exists, and what it is. `mode`, `owner`,
// `group_of` and `filetype` are those of the path itself; `content`, `sha256` and `size` are those of the file
// a symlink leads to, and `link_target` is the path it leads to in the end. A path that must not exist has
// nothing to compare (D-PAT-4): the fields exist only when `present` is true, so closedness refuses them by
// name otherwise.
#FileCheck: {
	path!: schema.#AbsPath
	schema.#PresenceFields...
	present: *true | bool // the one field the rule below names
	if present == true {
		content?:     schema.#Matcher
		mode?:        schema.#FileMode
		owner?:       schema.#Text
		group_of?:    schema.#Text
		sha256?:      schema.#Matcher
		size?:        schema.#Matcher
		link_target?: schema.#Matcher
		filetype?:    or(_fileTypeWord)
	}
}
