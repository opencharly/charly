# Change a shape of `charly.yml` or of the protocol

## Which repository owns it

| The shape is used by | It stands in | Follow |
|---|---|---|
| one plugin only, such as a field of its kind, its verb or its command | `schema/` of that plugin | `/charly-internals:plugin`, *Change a field* in its `schema.md` |
| several plugins, or core and plugins | `schema/` of `opencharly/spec` | the steps below |

That is D-SCH-11. A box is a candy with `from:`, so a setting of a box or a candy is `opencharly/plugin-candy`'s, unless
`spec` already defines its shape. DESIGN gives the shape itself: where `DESIGN.cue` defines it, write that form
(`/charly-internals:design`). Core needs no change for a new kind, verb, type or driver: the parser and the judge read the
composed schema (`loader.md`).

## In `opencharly/spec`

1. **Work in a worktree of that repository** (`/charly-internals:umbrella`). Here `spec` is a Go module, not a directory.
2. **Edit `schema/*.cue`,** with the comment that documents the field. A definition is closed, which is what finds a
   misspelled field; never embed a `matchN` in one, because that opens it and nothing says so. Where an author writes
   exactly one of several fields, use the key-tagged union, S4 in DESIGN's *The schema patterns*. This is `plugin-source`'s:

   ```cue
   #Source: or([for _, a in #SourceAlt {a}])
   #SourceAlt: {
   	oci:  {oci!: #ImageRef, #SourceFields...}
   	disk: {disk!: schema.#Download, #SourceFields...}
   }
   ```

   The generator gives it no fields; *What the generator makes of a shape* in `sdd.md` says what to do about its Go type.
3. **Name it for Go where the generated name is not a Go name:** `multi_word?: string @go(MultiWord)`. The key an author
   writes does not change by it. `sdd.md` has the other attributes and what the generator cannot express.
4. **Generate:** `charly task cue-gen`. Never edit a generated file.
5. **Test it:** a value it must take, one it must refuse, and `go test ./...`, which includes `TestGenReproducible`.
6. **Land it** (`/charly-internals:git-workflow`). The merge makes a release.

## After that release

For a shape in one plugin the plugin's release is the end of it, except for a built-in plugin: users have its new release only
after this repository requires it (step 3) and makes a release of its own. Prove it by using the new field with that build.

For a shape in `spec`, each repository takes the release of the one before it, in this order
(`/charly-internals:git-workflow`, *cross-repo*):

1. **`opencharly/sdk`,** when it uses the shape.
2. **Each plugin that uses it:** `go get github.com/opencharly/spec@<release>`, `go mod tidy`, the same release in
   `cue.mod/module.cue`, the code, and its `migrate` when old documents become wrong (below).
3. **This repository:** in `charly/`, `go get` the releases of `spec`, `sdk` and those plugins that are built in, then
   `go mod tidy` and `scripts/bootstrap-charly.sh`. The build fails wherever core reads a field that is gone. Then run what
   *Before every push* in `SKILL.md` lists.
4. **Documents here that use a new form** follow in a second pull request, after the release of the first: the required check
   reads them with the release the variable `CONFIG_CHARLY_VERSION` names, or else the latest full release.

## What an author already wrote

- **A new optional field, or one more allowed value,** changes no document.
- **A field that is renamed, removed or newly required, or one whose default means something else,** makes old documents
  wrong. The plugin of the kind rewrites them in its `migrate`, which `charly migrate` calls (D-SCH-5, `/charly-build:migrate`).
  The loader never reads the old form: it reports the field and names the nearest declared one.
