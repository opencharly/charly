package schema

import "github.com/opencharly/spec/schema"

_serviceFormat: {systemd: {}, supervisord: {}} @vocab(init)
_serviceFormatWord: [for w, _ in _serviceFormat {w}]

// #Init — an init system, which an `os` names for its containers or for its machines (D-CANDY-3). `format` is
// the form of the units it reads, `unit_dir` the directory it reads them from, and `entrypoint` the command
// that starts it.
#Init: {
	description!: schema.#Text
	format!:      or(_serviceFormatWord)
	unit_dir?:    schema.#AbsPath
	entrypoint?: [...schema.#Text]
}
