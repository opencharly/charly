# A shape in CUE, and the Go generated from it

The schema comes before the code, and the code's types are generated from it (D-LAW-4). `AGENTS.md` holds the rule; this
page says what generates what, and what the generator can express. To change a shape, follow
`schema-change-recipe.md`.

## What generates what

| Written by hand | Generator | Generated |
|---|---|---|
| `schema/*.cue` of `opencharly/spec` | `charly task cue-gen` there, which runs its `./schemagen` | `spec/cue_types_gen.go` and `spec/vocab_gen.go` there |
| `schema/*.cue` of a plugin | `go test -run TestTheGoTypeIsGeneratedFromTheSchema . -update` there (`/charly-internals:plugin`, `references/schema.md`) | the plugin's `params/cue_types_gen.go` |
| `protocol/schema/*.cue` of `opencharly/spec` | `charly task wire-gen` there | `proto/plugin.proto`, `proto/plugin.pb.go`, `proto/plugin_grpc.pb.go` there |
| `compiled_plugins:` in `charly/charly.yml` | `scripts/bootstrap-charly.sh` here | `charly/plugins_generated.go`, `charly/builtin/` and `go.work` here |

A generated file is never edited. A test in each repository generates it again and fails when the committed file differs:
`TestGenReproducible` and `TestGeneratedProtocolReproducible` in `spec`, `TestPluginsGenReproducible` here.

Core has no copy of a type. It writes `spec.X` from `github.com/opencharly/spec/spec`, so a renamed or removed field fails
the build where core reads it. `TestZeroAliases_NoAliasFilesInCharlyCore` refuses an alias.

The same schema judges at run time: a document by the schema core composes from `spec` and the CUE modules of the plugins
that serve its words (`loader.md`), and a message by its definition in the method table (D-PROTO-6).

## What the generator makes of a shape

| CUE | Go |
|---|---|
| a struct; `field!:` required, `field?:` optional | a struct; an optional field has `omitempty` |
| `{kind!: "a" \| "b", a?: …, b?: …}` | a struct with every field |
| a field of another definition | a field of its type, by value |
| `nested?: [...#Self]` in `#Self` | `[]*Self` |
| `{[string]: T}` | `map[string]T` |
| `bool @go(On,optional=nillable)` | `*bool`, so that unset differs from `false` |
| a field with `@go(,type=time.Duration)` | that Go type |
| `{a!: …} \| {b!: …}` | `map[string]any`: the fields are lost |
| `{a?: …, b?: …} & ({a?: _\|_} \| {b?: _\|_})` | an empty struct: the fields are lost |
| `{known?: …, ...}` or `{known?: …, [string]: _}` | `map[string]any`: the fields are lost |
| a definition with `@go(NewName)` | the type `NewName`, but a field that refers to it keeps the old name |

So:

- **A message between core and a plugin has a `kind` field and optional fields,** never a disjunction and never an open tail.
- **A disjunction an author writes** gets its Go type by hand, beside `@go(-)` on its definition. In `spec` those are in
  `spec/union_types.go` and `spec/hand_state_types.go`; in a plugin, a file of its own beside the generated one in
  `params/`, and none at all when no Go code reads the fields. Nothing else is written by hand before a run of the generator has
  shown that CUE cannot express it.
- **A field that refers to a renamed definition names the new type itself:** `start!: #ArtifactRef @go(Start,type=WireArtifactRef)`.
  Look at every such field in the generated file, of the request and of the reply: when the old name is a type as well, the
  build is green with the wrong one.

A shape that is in no row of the table is generated once, in a scratch directory, before code relies on it
(`/charly-internals:spike`).
