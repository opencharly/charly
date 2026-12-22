### How to change the charly.yml schema (CUE is the single source of truth)

CUE (`spec/schema/*.cue` — the spec contract module, `github.com/opencharly/spec`) is the SOLE author-of-record
for the `charly.yml` ingress schema; the Go param structs in `spec/spec` and the
reserved-word vocabulary are GENERATED / DERIVED from it (see "CUE is the single
source of truth"). The recipe:

1. **Edit CUE only.** Add or change the field, kind, verb, or method enum in
   `spec/schema/*.cue`. A param-struct field is just a CUE field; a new KIND is a new
   `#Node` arm + a per-kind `#Def`; a new VERB is a field on `#Op` (+ a
   `#*Method` enum if it carries methods). Keep the `#Def` CLOSED (closed by
   DEFAULT — that is what catches a misspelled field); for two mutually-exclusive
   fields use a disjunction applied with `&` (`#Box: {…} & ({from?: _|_} |
   {base?: _|_})`), NEVER an embedded `matchN`, which silently disables
   closedness (the comments in `box.cue` / `candy.cue` / `vm.cue` document this).
2. **Annotate for Go with `@go()`.** A multi-word field → `@go(GoName)` (wire key
   preserved); a named scalar you want as a plain Go `string`/`map` →
   `@go(,type=string)` merged as `@go(GoName,type=string)`; a pointer / tri-state
   field → `@go(GoName,optional=nillable)` (→ `*T`) or `@go(GoName,type=*int|*bool)`;
   a disjunction field → `@go(GoName,type=YourUnionType)` and hand-write that
   union in `spec/spec/union_types.go`; a never-authored field → `@go(-)`.
   NOTE: def-level `@go(CharlyName)` is BROKEN in cue v0.16.1 (it dangles the
   referencing fields) — expose a charly type NAME via a Go alias in
   `spec/spec/charly_names.go` (`type BoxConfig = Box`) instead.
3. **Regenerate: `charly task cue-gen`** in the spec repo (the base schema's own
   `kind:task`). It runs `cue exp gengotypes` into `spec/spec/cue_types_gen.go`, the companion
   `spec/internal/schemagen` into `spec/spec/vocab_gen.go`, and the
   principled yaml-tag retag transform (both over the `spec/schemaconcat`
   concatenation). NEVER hand-edit the generated files (they carry the
   `Code generated … DO NOT EDIT` banner).
   `TestGenReproducible` (`spec/spec/gen_repro_test.go`) fails if committed ≠ fresh.
4. **Behaviour is the owner's.** Core needs no change for a new kind, verb, type or driver: its plugin
   serves it, its rows enter the composed schema from the plugin's CUE module, and the parser and the
   judge read them there (`references/loader.md`).
5. **Two gates hold it.** The compiler fails where core reads a field the schema no longer has, and
   `TestGenReproducible` in `spec` fails where the generated files are not the generator's output.
6. **A schema change ships its migration-table entry.** Only if the change alters an authored
   WIRE key (the YAML users write) is it a FORMAT change: then it is CROSS-REPO — land + tag
   the spec repo, then in the superproject bump the `github.com/opencharly/spec` require
   version in `charly/go.mod`, run
   `go mod tidy` there) and append the matching
   entry to the declarative migration table (`migrations.cue` of `plugin-migrate`) per `/charly-build:migrate`.
   There is no `#SchemaVersion` / `version:` to bump: the table is an ordered, version-free
   list, and each entry is idempotent. A pure Go-identifier change via `@go()` is NOT a
   format change (wire key preserved) — no entry is needed.
7. **Guards (all must pass):** `cd charly && go test ./...`, `charly box validate` on the repo and
   every `box/<distro>` submodule, and the C11 gate.

Do NOT reintroduce a hand-maintained vocab list, a per-verb dispatch switch, or
a hand-written param struct — they are generated / derived from CUE now. Do NOT
use `cue get go` (that is the Go→CUE direction; CUE is the source here). The
ingress validation recipe is owned by `/charly-build:validate`; the egress
analog is the "Adding a new egress schema" recipe in `/charly-internals:egress`.
