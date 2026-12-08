# mutation-and-gates — mutation coverage and the C11 gate by change class

## Mutation coverage — a kill requires the test's inputs to reach the mutated term

A mutation tool's survivor list names the terms no test distinguishes. A test kills a mutant only
when its inputs reach the mutated expression and its assertion differs from the original term's
value; a test that passes before and after the mutation proves nothing, however green it is.

- **`NOT COVERED` can be position attribution, not a missing input.** Read the coverage profile
  (`file:line.col,line.col count`) before concluding a test is absent: a package-level constant has
  no coverage block, and an operator in an `if` init clause sits in the gap between the init block
  and the body block — a position-based `IsCovered` rejects both while the branch executes.
- **A mutation that does not compile is not a semantic kill.** A string `+` → `-` change fails the
  build, and the tool reports the failed test as KILLED; say so when citing the score.
- **A coverage change's spike-equivalent is the survivor list before and after**, with the tests
  that reach each term; a regression test that fails on the unmodified tree and passes with the fix
  is the same evidence.

## C11 gate by change class (the commit gate)

`go test ./...` + `golangci-lint run` + `scripts/bootstrap-charly.sh` are smoke, not the gate — the gate is `charly check run <bed>` on the bed(s) that exercise the change, disposable-only, fresh-rebuild, zero warnings, pasted proof. The bed-selection matrix (incl. cross-cutting fan-out by owner) is owned by `/charly-check:check` "C11 gate by change class"; see also `/charly-internals:cutover-policy`.

**A mechanical pre-commit backstop is wired in every harness that roots here, and is
separate from the C11 gate.** The `pre-commit-gate.sh` hook (`.claude/hooks/`) runs the
CONFIGURED `golangci-lint run` on every module a commit's `*.go` change touches and blocks
a commit that is not lint-clean (fail-open when golangci-lint is absent). It is wired as a
`PreToolUse(Bash)` hook in the umbrella's `.claude/settings.json`, and every other supported
harness binds the same script. Where it runs, it does NOT replace the bed C11 gate (a green
linter proves compilation, not behaviour); it only guarantees the `golangci-lint` smoke is
green at commit time. Which harness binds which hook: `/charly-internals:harness`.

**The hook's lint temp dirs live on the root fs.** The hook redirects its golangci-lint
run to a per-user cache (`~/.cache/charly-gate-lint/`) and creates the `TMPDIR`/`GOTMPDIR`
subdirs there before running golangci-lint, so the lint never writes into a capped system
temp dir. The constraint that motivates it — the per-command write cap, and the
"parallel golangci-lint is running" message that is really an ENOENT on a missing
`$TMPDIR` directory — is stated once in `/charly-internals:go` "Environment constraints —
sandboxed /tmp + Go temp dirs"; see there for the diagnosis and the fix.
