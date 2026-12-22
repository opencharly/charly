# What belongs in core, and what in a plugin

DESIGN decides it: core is a plugin host (D-LAW-3), a function is core's when no word names it and plugins of
different words need it done once for all of them (D-CORE-5), and core has no plugin's word and no domain
data (D-CORE-2). This page says how to apply that to a change.

## The decision

Ask in this order; the first yes decides.

1. **Does a word name it** — a kind, a verb, a command, a capability type, a driver? It is that word's
   plugin's, end to end: schema, migration, validation, behaviour, steps and documentation (D-PLUG-1).
2. **Is it data** — an operating system, an init system, a builder, a table of versions? It is a node or a
   row in the repository that owns the domain (D-PLUG-2, D-REPO-2).
3. **Is it a shape two modules use?** It is a definition in `spec`, and its Go type is generated (D-SCH-11).
4. **Is it code several plugins need, that no request to core carries?** It is in `sdk`.
5. **Do plugins of different words need it done once for all of them?** It is core's: reading and linking a
   project, resolving a word, starting and calling plugins, solving capabilities, the store, the stage order.

How hard a move is decides nothing. Neither does "it needs the host": a plugin runs on the same host, and
reaches what core holds through the host service (D-PROTO-13).

## What gives a leak away

| In core | Why it is one | What to do |
|---|---|---|
| A branch, a `switch` or a map on a kind, a verb or a driver | Core has no plugin's word | Send the row to the key's owner, or read the fact from the composed schema |
| A read of a field only one kind has | That kind's shape is its plugin's | Let the kind's `resolve` or `validate` answer |
| A table of which plugin serves which word | A plugin's own candy says it | `serving` or `serves` (`/charly-internals:go`, `references/loader.md`) |
| `type X = spec.X`, or a variable that only renames one | A second name for one thing (D-LAW-1) | Use the name of the module that owns it |
| An import of a plugin, outside the generated registration | Core imports no plugin (D-MOD-1) | Send its key a request |
| An import of an `sdk` package `import_purity_test.go` does not list | Core builds on the parts of `sdk` a host needs, such as the store; the rest is what plugins are built with | Move the caller to its plugin |
| A default written in code | A default stands in the schema (D-LAW-5) | Declare it there, and read it |

A comment that says code must stay in core is a claim to check, not a reason.

## When a plugin needs something core has

A plugin asks core by one row of the method table, under one key (D-ROLE-3). Look there for the row first: a
`host` row for the project, the store, a secret, the closure or a step; the kind's key for a method of a
node; an api for what another plugin offers. A need no row serves is a change to DESIGN (D-LAW-8), and
lands there first.

The tests that hold these boundaries are listed in `/charly-internals:go`, `references/source-map.md`.
