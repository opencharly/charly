# Cold-reader tasks — go

Coverage: rules 1–9 and error rows 1–5 are each exercised by at least one task (task → rules/rows:
1 → 1,2,8 and rows 1,3; 2 → 5,6; 3 → 1,2,3,9; 4 → 8 and row 2; 5 → 5; 6 → 7; 7 → row 4; 8 → 4;
9 → row 5; 10 → 5; 11 and 12 → *A repository is asked for once* in `implementation-insights.md`).

## A Go build fails with "disk quota exceeded" on the dev host, and a test that binds a socket fails with "invalid argument"
**Must:** point `TMPDIR` and `GOTMPDIR` at one short directory on disk (not the system temp
dir), one per lane, because the same long path overflows the 107-byte socket budget; treat both
errors as environmental, not code defects; when the cumulative `/tmp` cap kills output capture,
remove your own temp dirs.
**Must not:** install the binary anywhere; conclude the code is wrong; use `go build` outside
`charly/`.

## A `charly.yml` change adds a field
**Must:** name the repository that owns the shape, the plugin's or `opencharly/spec`; edit its CUE first and generate the
Go; for a shape in `spec`, take the releases in order: `spec`, `sdk`, the plugins, this repository; have the kind's `migrate`
rewrite a document that becomes wrong.
**Must not:** write a Go type the generator can make; edit a generated file; add an alias; add parser code to core.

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

## A command needs a tool of the operating system, such as `gocryptfs`
**Must:** declare it where it is run: the `package:` of the plugin's own candy when a plugin runs it, and
`packaging.depend.<format>` in `packaging/charly.yml` only when core itself does.
**Must not:** add a plugin's tool to `packaging/charly.yml`; install it by hand on one host; add a per-host step to
compensate.

## A test that builds a plugin compiles everything on every run
**Must:** see that the test moved `XDG_CACHE_HOME`, and Go's build cache with it; keep the `GOCACHE` that `TestMain` sets.
**Must not:** raise the test's time limit; unset `GOCACHE`.

## You are about to add a shell script for a piece of charly logic
**Must:** put the logic in Go; keep the ONE non-charly entrypoint `scripts/bootstrap-charly.sh`,
and make repository maintenance a `task:` node of `charly.yml`.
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

## `charly box validate` stops at a damaged file of the store, or at its `index.json`
**Must:** run `charly --refresh box validate` when the error names `--refresh`, also for a CalVer tag; for `index.json`,
move the directory `store` out of the cache and keep it until it is known what else it has.
**Must not:** change a file in the store or in the directory of a repository; expect a plain run to see a damaged file of a
repository.

## New code in core stores content and then an entry for it
**Must:** hold `Store.Writing` from before the content until after the entry, and end it when storing failed too.
**Must not:** store the content first and take the hold afterwards.
