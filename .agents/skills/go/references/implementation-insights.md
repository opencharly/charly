## Implementation insights

Design notes for the Go-side architecture that aren't obvious from reading the source cold — consult before making structural changes.

### Kong flag-namespace collision

The flags of `charly` itself and of its own commands (`charly/main.go`) share one namespace: declaring the same flag on both `CLI` (`charly/main.go`) and a subcommand struct panics with `duplicate flag --<name>` at Kong parse time. Drop the subcommand flag and let users pass the top-level form; keep a subcommand flag only when it has no top-level twin. A plugin's command parses its own arguments, so its flags never meet these.

### The YAML node tree keeps comments

Unmarshal-to-value and re-marshal scrambles comments, key order and node styles. Code that edits an authored
document walks `*yaml.Node` trees and marshals the root once at the end.

### A flag of `charly` is read before the project

The commands of a project are part of the grammar, and the project is the one `-C` names. So
`earlyOptions` (`charly/command_line.go`) parses the options of `charly` itself first, with everything
from the first word of the command left alone: `-C` or `--refresh` after a command is an option of that
command. `main` then changes to the directory, opens the project there and parses the whole line.

### A repository is asked for once

`internal/repository` keeps two entries in the content store: a tag and the rev it is, and a rev and its files
(D-STORE-3, D-STORE-5). A run reaches the network only for an entry the store does not have. `--refresh` asks
again for every tag the run names, except a CalVer tag, and a host that does not answer is then an error. The
directory a plugin is built from is a view: read-only hard links into the store, which charly makes again when
they are gone. Code that needs several repositories names them all to `prepare` first, which gets them at the
same time.

### A command is found without loading the project

`openProject` stops after Register, so `charly --help`, a mistyped command and `charly version` cost no parse
and no plugin. Code on that path must not call `loadThis`.
