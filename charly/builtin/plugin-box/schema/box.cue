// The `box` command: what core passes it in the `config` of a `run` request (#RunInput of spec), and what it
// prints as JSON where spec has no shape for it. Where the command was typed is the request's own, not
// the command's (D-PROTO-16).

package schema

// #BoxSubcommand — the arguments after the word `box`; the first names the subcommand.
#BoxSubcommand: {args!: [...string]}

// #BoxCreated — what `box new --format json` prints: the document it wrote.
#BoxCreated: {created!: string}
