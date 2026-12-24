# Changing a schema

A shape is defined once, in CUE, in the repository that owns it, before any code (D-LAW-4). The Go types are
generated from it.

| Shape | Its source | Command | Generated files |
|---|---|---|---|
| a word's own fields | `schema/` of that word's plugin | the generator below, in the plugin's repository | what `-out` names |
| what more than one word or core uses, such as `#Box` | `schema/` of `opencharly/spec` | `charly task cue-gen` there | `spec/cue_types_gen.go`, `spec/vocab_gen.go` |
| the messages between charly and a plugin | `protocol/schema/` of `opencharly/spec` | `charly task wire-gen` there | `proto/` |

The generator is the program `schemagen` of `spec`:

```sh
go run github.com/opencharly/spec/schemagen@<release> -mode=params -schema=<dir> -pkg=<package> -out=<file>
```

## The steps

1. **Find the shape in `DESIGN.md` and `DESIGN.cue`** and write what they say (`/charly-internals:design`).
2. **Change the CUE file.** Keep each definition closed, so a misspelled field is refused. Two fields that
   exclude each other stay plain optional fields of the generated struct; the rule that forbids both is Go code
   of the plugin that validates the word.
3. **Try a shape the table below does not hold** on a small file first, and read the Go it gives.
4. **Generate, and never edit a generated file.** In `spec`, `TestGenReproducible` fails when the committed files
   differ from a fresh run.
5. **A changed name in what people write owes a row of `charly migrate`**, in the plugin of the word or, for a
   shape of `spec`, in `plugin-migrate` (`/charly-build:migrate`).
6. **Release the owner first.** Core takes the new `spec` with `go get` in `charly/`, then `go mod tidy`, and uses
   the types as `spec.X`. Core has no alias for one (`TestZeroAliases_NoAliasFilesInCharlyCore`).

## What the generator makes of a shape

| CUE | Go |
|---|---|
| a struct, also one with a required word that says which fields count (`kind!: "a" \| "b"`) | a struct with every field |
| a field that refers to another definition | that struct by value |
| a list of the definition itself | a slice of pointers |
| `[string]: T` | `map[string]T` |
| `[int]: string` | `map[string]string` |
| `two_words?: string @go(TwoWords)` | the field `TwoWords`; the name in the document stays |
| `flag?: bool @go(Flag,optional=nillable)` | a pointer, so an absent field differs from `false` |
| `lbl?: #Lbl @go(Lbl,type=string)` | a plain `string` |
| `hid?: string @go(-)` | no field |
| a disjunction of structs | `map[string]any`: use a struct with a required word instead |
| a struct joined by `&` with a disjunction | an empty struct, without a warning |
| known fields beside `[string]: _` | `map[string]any`: put the open part into a field of its own |
| `@go(NewName)` on a whole definition | the type is renamed, but fields that refer to it keep the old name, and the package does not build |
