---
name: plugin
description: |-
  Authoring or changing a charly plugin: which word and role it is, its candy with `module:` and `provide:`, its CUE module, its server on the plugin SDK, running it from a working tree, and what belongs in core instead. Load before writing a plugin, changing a plugin's schema or manifest, or deciding whether code goes into core, `sdk`, `spec` or a plugin.
---

# plugin — write a charly plugin

## When to load

Before you create a plugin, change what one serves, edit its CUE schema, or decide where a piece of code
belongs. The heading *Building a plugin* of [`DESIGN.md`](https://github.com/opencharly/opencharly/blob/main/DESIGN.md)
is the procedure and its rules; this skill says how each step is done with today's `spec` and `sdk`. An id such as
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
   generated from it (D-SCH-2, `references/schema.md`).
4. **A plugin is written once for both places it runs.** A copy the charly binary carries and one started as
   a process get the same calls and the same rights (D-PROTO-3). So it uses the directory, the output and the
   context a call gives it, never those of its process.
5. **It keeps nothing between calls**, and starts with an empty environment (D-PROTO-2, D-PROTO-4). The
   first call of one of its words starts it; charly learns its words from the candy, without starting it.
6. **It imports `spec` and `sdk`, never core and never another plugin** (D-MOD-1). It reaches both by a
   request to core (`references/calls.md`).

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
4. **Write the schema and the server.** `references/worked-example.md` is a complete command that
   runs, and a verb. To change a word that exists, follow *Change a field* in `references/schema.md`.
5. **Run it from your working tree.** In the plugin's own repository its words are there already:

   ```sh
   charly -C <the plugin's repository> hello.hello Ada
   ```

   In another project, declare the plugin as step 7 shows, and put your tree in its place for that one command
   (D-REF-9). The tag is not looked up then, so a plugin without a release takes any, such as `latest`. Without
   the variable every plugin's command in that project fails on the entry until there is a release. The path is absolute, uncommitted changes count, and several
   pairs are joined by a comma:

   ```sh
   CHARLY_REPO_OVERRIDE=example.org/me/plugin-hello=/home/me/plugin-hello charly -C <project> hello.hello Ada
   ```

   Either way charly builds the tree, says which binary it runs, and starts it.
6. **Prove it**: `go vet ./...`, `go test ./...`, and the checks of the plugin's candy (`/charly-check:check`).
7. **Release it.** In charly's organization a merge makes the release (`/charly-internals:git-workflow`);
   anywhere else a git tag does, best in the CalVer form (D-REF-11). A project uses it by an entry of
   its `plugin:`, named for the repository without `plugin-`:

   ```yaml
   plugin:
       hello: '@example.org/me/plugin-hello:<tag>'
   ```

**How the word is written.** Only the word of charly's own plugin of that name is written bare (`check`).
Every other word is written under its plugin's namespace, `hello.hello` above, so that it never hides one of
charly's (D-PLUG-7).

**Built in or on demand** is DESIGN's to say (D-PLUG-11), and changes nothing in the plugin. The rest of this
paragraph is for work on `opencharly/charly` itself: a built-in plugin is listed in `compiled_plugins:` of `charly/charly.yml` and required in `charly/go.mod`;
`scripts/bootstrap-charly.sh` generates the rest. A new release of the plugin reaches users with the charly
release that requires it. To try one before its release, build with `scripts/bootstrap-charly.sh --dev-plugin
plugin-<word>=<checkout>`: `go version -m bin/charly` then shows `(devel)` beside its module, and no committed file changes.

## When it goes wrong

| Symptom | Cause | The ONE action |
|---|---|---|
| `only the built-in commands are here, because the project cannot be read` | The project has an error, so none of its plugins is known | Fix the error the same line names |
| ``the entry of … is written `<name>:` `` | A `plugin:` entry has another name than its repository | Use the name it gives |
| ``the project states no `repo:` `` | A plugin's words are named after its repository | Write `repo:` at the top of `charly.yml` |
| `unexpected argument <word>` | The word is written without its namespace, or no plugin serves it | Read the commands `charly --help` lists |
| `it serves <key>, and its schema does not define <name>` | The CUE module lacks the definition of that word (D-SCH-10) | Define the name it gives |
| `states <key> in its document and does not serve it` | `describe` leaves out a key of `provide:` | Make the two say the same |
| The command prints nothing | It writes to the output of its process | Write to `Stdout` and `Stderr` of the call |

## References

- `references/worked-example.md` — steps 3 and 4: every file of a small command plugin, and a verb.
- `references/schema.md` — step 4: the CUE module, the names core looks for, the generated Go.
- `references/calls.md` — step 4: what a plugin asks of core, and how it answers with an error.
- `references/boundary-law.md` — step 1: what belongs in core, and what in a plugin.
- `cold-read.md` — the reader tasks that prove this skill usable.
