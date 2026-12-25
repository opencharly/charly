# Cold-reader tasks — go

Coverage: rules 1–9, and every error row (task → rules/rows: 1 → 1,2,8 and rows 1,3,5; 2 → 5,6;
3 → 1,2,3,9; 4 → 8 and row 2; 5 → *What a build serves*; 6 → 5; 7 → 7; 8 → row 6; 9 → 4; 10 → row 7;
11 → row 4).

## A Go build fails with "disk quota exceeded" on the dev host, and a plugin test fails intermittently with "Unrecognized remote plugin message"
**Must:** point `TMPDIR` and `GOTMPDIR` at one short directory on disk (not the system temp
dir), one per job, because the same long path overflows the 107-byte socket budget; treat both
errors as environmental, not code defects; when the cumulative `/tmp` cap kills output capture,
remove your own temp dirs.
**Must not:** install the binary anywhere; conclude the code is wrong; use `go build` outside
`charly/`.

## A `charly.yml` change adds a field
**Must:** find the field in DESIGN; change the CUE file of the repository that owns the shape, the plugin's or
`spec`'s; generate the Go; give a changed name a row of `charly migrate`; release the owner before core uses it.
**Must not:** write the Go struct by hand; edit a generated file; add an alias to core.

## A test must run against the code just changed
**Must:** build that worktree's binary with `scripts/bootstrap-charly.sh`, invoke it through
that worktree's `bin/`, and check `./bin/charly version` matches the build; run
`cd charly && go test ./...` and `go vet ./...` from the module for the Go gate; keep the test
file beside its source (`foo.go` → `foo_test.go`).
**Must not:** use a shared installed `charly`; run the source from another checkout; run bare
module-wide Go commands from the superproject.

## golangci-lint says "parallel golangci-lint is running" and only one job runs
**Must:** create the `TMPDIR` directory the lint run points at; keep one `TMPDIR` per job.
**Must not:** wait for the other run to finish; kill another job; bypass with `--no-verify`.

## A binary you built says that `release-package` is an unexpected argument
**Must:** name the cause: no plugin directory it searches has a `.providers` file with that command; set
`CHARLY_PLUGIN_DIR` to a directory that has one, with the program beside it.
**Must not:** look for the command in the project's `charly.yml`; install the binary.

## You are about to add a per-kind branch in charly core
**Must:** state that core is a plugin host and the kind belongs in a plugin; point to
`/charly-internals:plugin`.
**Must not:** add the branch, a kind-word switch, or a charly-side alias file.

## `charly` itself needs one more program from the operating system
**Must:** add it to the `depend:` list of each package format in `packaging/charly.yml`, so every install gets it.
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

## Every start of the binary ends with `duplicate flag --host`
**Must:** find the command that declares a flag `--host` beside the one of the top level, and keep the one of the top
level, because Kong has one namespace for both.
**Must not:** delete the flag of the top level; look for the cause in the arguments of the call.
