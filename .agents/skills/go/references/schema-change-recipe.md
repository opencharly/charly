# Change a shape of `charly.yml` or of the protocol

## Which repository owns it

| The shape is used by | It stands in | Follow |
|---|---|---|
| one plugin only, such as a field of its kind, its verb or its command | `schema/` of that plugin | `/charly-internals:plugin`, *Change a field* in `references/schema.md` |
| several plugins, or core and plugins | `schema/` of `opencharly/spec` | the steps below |

That is D-SCH-11. DESIGN gives the shape itself: where `DESIGN.cue` defines it, write that form
(`/charly-internals:design`). Core needs no change for a new kind, verb, type or driver: the parser and the judge read the
composed schema (`loader.md`).

## In `opencharly/spec`

1. **Work in a worktree of that repository** (`/charly-internals:umbrella`). Here `spec` is a Go module, not a directory.
2. **Edit `schema/*.cue`,** with the comment that documents the field. A definition is closed, which is what finds a
   misspelled field. Two fields that exclude each other are a disjunction joined with `&`:
   `#Box: {…} & ({from?: _|_} | {base?: _|_})`. An embedded `matchN` opens the definition without a word.
3. **Name it for Go where the generated name is not a Go name:** `multi_word?: string @go(MultiWord)`. The key an author
   writes does not change by it. `sdd.md` has the other attributes and what the generator cannot express.
4. **Generate:** `charly task cue-gen`. Never edit a generated file.
5. **Test it:** a value it must take, one it must refuse, and `go test ./...`, which includes `TestGenReproducible`.
6. **Land it** (`/charly-internals:git-workflow`). The merge makes a release.

## In this repository, after that release

1. `cd charly`, then `go get github.com/opencharly/spec@<release>` and `go mod tidy`. The build fails wherever core reads a
   field that is gone.
2. Run what *Before every push* in `SKILL.md` lists, and `bin/charly box validate`.

## What an author already wrote

- **A new optional field** changes no document.
- **A field that is renamed, removed or newly required, or one whose default means something else,** makes old documents
  wrong. The plugin of the kind rewrites them in its `migrate`, which `charly migrate` calls (D-SCH-5, `/charly-build:migrate`).
  The loader never reads the old form: it reports the field and names the nearest declared one.
