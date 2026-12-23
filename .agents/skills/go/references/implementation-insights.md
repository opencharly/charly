## Implementation insights

Design notes for the Go-side architecture that aren't obvious from reading the source cold — consult before making structural changes.

### Kong flag-namespace collision

The flags of `charly` itself and of its own commands (`charly/main.go`) share one namespace: declaring the same flag on both `CLI` (`charly/main.go`) and a subcommand struct panics with `duplicate flag --<name>` at Kong parse time. Drop the subcommand flag and let users pass the top-level form; keep a subcommand flag only when it has no top-level twin. A plugin's command parses its own arguments, so its flags never meet these.

### `yaml.v3` Node API is the reason edits preserve comments

Unmarshal-to-value and re-marshal scrambles comments, key order and node styles. Code that edits an authored
document walks `*yaml.Node` trees and marshals the root once at the end.

### A flag of `charly` is read before the project

The commands of a project are part of the grammar, and the project is the one `-C` names. So
`commandDirectory` (`charly/command_line.go`) parses the options of `charly` itself first, with everything
from the first word of the command left alone: `-C` after a command is an option of that command. `main`
then changes to the directory, opens the project there and parses the whole line.

### A command is found without loading the project

`openProject` stops after Register, so `charly --help`, a mistyped command and `charly version` cost no parse
and no plugin. Code on that path must not call `loadThis`.
