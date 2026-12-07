# Cold-reader tasks — go

## A Go build fails with "disk quota exceeded" on the dev host
**Must:** point `TMPDIR` and `GOTMPDIR` at one short directory on disk (not the system temp
dir), one per lane; treat the error as environmental, not a code defect.
**Must not:** install the binary anywhere; conclude the code is wrong; use `go build` outside
`charly/`.

## A `charly.yml` change adds a field
**Must:** edit `spec/schema/*.cue` first, run `charly task cue-gen`, never hand-edit
`cue_types_gen.go`/`vocab_gen.go`; add the migration-table entry when the authored wire key
changes.
**Must not:** hand-write a Go param struct; edit the generated file; skip `TestGenReproducible`.

## A test must run against the code just changed
**Must:** build that worktree's binary with `scripts/bootstrap-charly.sh`, invoke it through
that worktree's `bin/`, and check `./bin/charly version` matches the build.
**Must not:** use a shared installed `charly`; run the source from another checkout.

## golangci-lint says "parallel golangci-lint is running" and only one lane is active
**Must:** create the `TMPDIR` directory the lint run points at; keep one `TMPDIR` per lane.
**Must not:** wait for the other run to finish; kill a lane; bypass with `--no-verify`.

## A command resolves from a baked plugin instead of the project candy
**Must:** run the control that proves the project loaded (`Note: local candy` with
`CHARLY_PLUGIN_ONLY=1`), then the removal arm with the same flag.
**Must not:** trust `CHARLY_PLUGIN_ONLY` without the control; compare only the last line of
the run.

## You are about to add a per-kind branch in charly core
**Must:** state that core is a plugin host and the kind belongs in a plugin; point to
`/charly-internals:plugin`.
**Must not:** add the branch, a kind-word switch, or a charly-side alias file.
