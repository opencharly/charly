# Cold-reader tasks — go

Coverage: rules 1–9 and error rows 1–5 are each exercised by at least one task (task → rules/rows:
1 → 1,2,8 and rows 1,3; 2 → 5,6; 3 → 1,2,3,9; 4 → 8 and row 2; 5 → 5; 6 → 7; 7 → row 4; 8 → 4;
9 → row 5; 10 → 5).

## A Go build fails with "disk quota exceeded" on the dev host, and a test that binds a socket fails with "invalid argument"
**Must:** point `TMPDIR` and `GOTMPDIR` at one short directory on disk (not the system temp
dir), one per lane, because the same long path overflows the 107-byte socket budget; treat both
errors as environmental, not code defects; when the cumulative `/tmp` cap kills output capture,
remove your own temp dirs.
**Must not:** install the binary anywhere; conclude the code is wrong; use `go build` outside
`charly/`.

## A `charly.yml` change adds a field
**Must:** edit `spec/schema/*.cue` first, run `charly task cue-gen`, never hand-edit
`cue_types_gen.go`/`vocab_gen.go`; add the migration-table entry when the authored wire key
changes.
**Must not:** hand-write a Go param struct; edit the generated file; skip `TestGenReproducible`.

## A test must run against the code just changed
**Must:** build that worktree's binary with `scripts/bootstrap-charly.sh`, invoke it through
that worktree's `bin/`, and check `./bin/charly version` matches the build; run
`cd charly && go test ./...` and `go vet ./...` from the module for the Go gate; keep the test
file beside its source (`foo.go` → `foo_test.go`).
**Must not:** use a shared installed `charly`; run the source from another checkout; run bare
module-wide Go commands from the superproject.

## golangci-lint says "parallel golangci-lint is running" and only one lane is active
**Must:** create the `TMPDIR` directory the lint run points at; keep one `TMPDIR` per lane.
**Must not:** wait for the other run to finish; kill a lane; bypass with `--no-verify`.

## You are about to add a per-kind branch in charly core
**Must:** state that core is a plugin host and the kind belongs in a plugin; point to
`/charly-internals:plugin`.
**Must not:** add the branch, a kind-word switch, or a charly-side alias file.

## The image needs a runtime OS tool (e.g. `socat`)
**Must:** add it to the charly candy's `packaging:` section (`packaging/charly.yml`
`packaging.formats.*.depends`), the source the `charly release-package` plugin reads
(`sdk/packagekit`), so a fresh install on any host gets it.
**Must not:** install it by hand on one host; add a per-host step to compensate.

## A rebuilt `bin/charly` does not appear inside the image
**Must:** invalidate the matching intermediate images (`charly clean --invalidate '<name>*'`) and
rebuild; explain that an existing intermediate tag is reused from the podman cache.
**Must not:** edit the Containerfile by hand; rebuild forever without clearing the cache.

## You are about to add a shell script for a piece of charly logic
**Must:** put the logic in Go; keep the ONE non-charly entrypoint `scripts/bootstrap-charly.sh`,
and make repository maintenance a `kind: task` entity in `charly.yml`.
**Must not:** add a second shell entrypoint; move build/deploy logic into a script.

## A timing test reds only on a loaded self-hosted runner
**Must:** size its window to the mechanism and the host — a NAMED margin above the longest measured
value, or a window scaled by a measured scheduling overshoot — and name the measurement behind the
number.
**Must not:** raise a constant until green; assert a fixed window with no measured value behind it.

## A plugin's call must reach the plugin that serves a verb
**Must:** resolve the word in the caller's own scope with `serves`, take the provider from `providerIn`,
and let the first call start the plugin.
**Must not:** keep a map of words to plugins; resolve the word in the project's scope; start a plugin to
find out which words it has.
