---
name: plugin
description: |-
  Authoring or changing a charly plugin: which word and role it is, its candy with `module:` and `provide:`, its CUE module, its server on the plugin SDK, and what belongs in core instead. Load before writing a plugin, changing a plugin's schema or manifest, or deciding whether code goes into core, `sdk`, `spec` or a plugin.
---

# plugin — write a charly plugin

## When to load

Before you create a plugin, change what one serves, edit its CUE schema, or decide where a piece of code
belongs. The heading *Building a plugin* of [`DESIGN.md`](https://github.com/opencharly/opencharly/blob/main/DESIGN.md)
is the procedure and its rules; this skill says how each step is done. An id such as
D-PLUG-1 is a row of that file.

A **word** is a name an author or a user writes and a plugin gives its meaning: a kind, a verb, a command, a capability
type or a driver. The **candy** is the node of `charly.yml` that says what the plugin serves; it is a candy because it has
`module:` and `provide:`, and no key says `candy`. A **key** is a role and a word,
such as `verb:port`. A **row** is one method of DESIGN's method table, which core or a plugin answers for a key.

## Rules that never bend

1. **One word, one plugin, one repository** (D-LAW-10, D-PLUG-1). The repository is `plugin-<word>`, and the
   plugin's candy, its Go module and its CUE module stand at the root of it.
2. **The manifest is the only declaration.** What a plugin serves is `provide:` in its candy. `describe`
   answers the same keys, or the plugin does not load (D-PROTO-5).
3. **Schema first.** A word's shape is a CUE definition in the plugin's own module, and its Go type is
   generated from it (D-SCH-2).
4. **A plugin is written once for both places it runs.** A copy the charly binary carries and one started as
   a process get the same calls and the same rights (D-PROTO-3). So it uses the directory, the output and the
   context a call gives it, never those of its process.
5. **It keeps nothing between calls**, and starts with an empty environment (D-PROTO-2, D-PROTO-4). The
   first call of one of its words starts it; charly learns its words from the candy, without starting it.
6. **It imports `spec` and `sdk`, never core and never another plugin** (D-MOD-1). It reaches both by a
   request to core (D-ROLE-3).

## The procedure

1. **Decide that it is a new word.** What an existing kind can state as a node needs no plugin: an operating system is a
   node of the kind `os`. A new engine is a word, a driver; a new resource is a word, a capability type.
   `references/boundary-law.md` decides between a plugin, core, `sdk` and `spec`.
2. **Choose the role** from DESIGN's table under *Building a plugin*: `kind`, `driver`, `verb`, `subcommand`,
   `type` or `api`. A command is a `subcommand`, and an observation a check makes is a `verb`. A behaviour that
   fits none is a gap in DESIGN and is settled there first.
3. **Write the candy**, `charly.yml` at the root of the repository:

   ```yaml
   repo: example.org/me/plugin-hello
   hello:
       description: Greets whom you name.
       module: example.org/me/plugin-hello
       provide:
           subcommand: {hello: {}}
   ```

   The value after a word is `{}`; what the word means stands in the schema.
   `need:` lists what the plugin cannot work without, `use:` what it takes when it is there, and `package:` what the operating
   system must have (D-CAP-5, D-CANDY-6).
4. **Write the schema and the server.** Start from a released plugin of the same role that has its candy at
   the root of its repository, such as `opencharly/plugin-parameter`: `schema/` holds the CUE package, with the definition
   that core finds by its name (D-SCH-10): `#`, the capitalized word and the suffix of the role, so `#HelloSubcommand` here;
   `cmd/serve/main.go` starts the server, and the Go package at the root answers the rows. The function
   `Generate` of `github.com/opencharly/spec/schemaparams` writes the Go types of `schema/`. To change a word later, change
   its definition in `schema/` first and generate again.
5. **Prove it**: `go vet ./...`, `go test ./...`, and the checks of the plugin's candy (`/charly-check:check`). The tests
   hold a value that each field takes and one that it refuses.
6. **Release it.** In charly's organization a merge makes the release (`/charly-internals:git-workflow`);
   anywhere else a git tag does, best in the CalVer form (D-REF-11). A project uses it by an entry of
   its `plugin:`, named for the repository without `plugin-`:

   ```yaml
   plugin:
       hello: '@example.org/me/plugin-hello:<tag>'
   ```

**How a call fails.** Return `callerror.Errorf(code, …)` of `github.com/opencharly/spec/callerror` (D-PROTO-7):

| What happened | Code |
|---|---|
| the request is malformed | `invalid` |
| the object it names does not exist | `not_found` |
| a service the plugin needs does not answer | `unavailable` |
| anything the plugin does not recognize | `internal` |

`callerror` has the words for the other cases. Recognize a failure by an error value of your own package, with
`errors.Is`, never by the status that another program reports: an unknown error that calls itself unavailable is
`internal`. Write the message yourself, because the text of a service can hold a path or a secret of the host. Test it with the
generated client and server, so that the code is read where a caller reads it.

**How the word is written.** Only the word of charly's own plugin of that name is written bare (`check`).
Every other word is written under its plugin's namespace, `hello.hello` for the example above, so that it never hides one of
charly's (D-PLUG-7).

**What the binary of this repository runs.** It reads no `plugin:` entry and calls no plugin's server, so
a plugin written as above does not run on it. It runs a program that has a command line of its own, as the
released `plugin-review` has: put the program into a directory, beside a text file with the program's name and
`.providers` that holds one line, `subcommand:<word>`. `charly <word>` then runs it, and the word is the one on that
line, without a namespace. `CHARLY_PLUGIN_DIR` names the directory; an installed charly also reads
`/usr/lib/charly/plugins`. This way is for trying a command out. Users of the plugin above type `hello.hello`, with a charly
that reads `plugin:` entries. Core has no loader that reads them, so tell a user who has only this binary that it cannot
run the plugin.

## When it goes wrong

| Symptom | Cause | The ONE action |
|---|---|---|
| `unexpected argument <word>` | No plugin directory has a program for the word | Read what `charly --help` lists, then the line in the `.providers` file |
| A command's text does not reach the caller | The plugin writes to the output of its process | Write to `Stdout` and `Stderr` of the call |

## References

- `references/boundary-law.md` — step 1: what belongs in core, and what in a plugin.
- `cold-read.md` — the reader tasks that prove this skill usable.
