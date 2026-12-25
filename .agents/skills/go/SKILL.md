---
name: go
description: |-
  Go CLI development: building the charly binary, running tests, source structure, and the SDD operationalization (spec/schema/*.cue -> `charly task cue-gen`). Use before reading/modifying charly Go source or spec/schema/*.cue.
---

# go — Go CLI development in the charly core

## When to load

Before reading or modifying `charly/` Go source, before a change to `spec/schema/*.cue`, and
before the first build or test run of the binary under change.

## Rules that never bend

1. **Build the worktree-local, CalVer-stamped binary** with `scripts/bootstrap-charly.sh` and
   invoke it through that worktree's `bin/`. An installed binary is not the source under test (C10, this
   repo's `AGENTS.md`).
2. **Confirm the binary is the source**: `./bin/charly version` prints the version that the last
   line of `bootstrap-charly.sh` names. Syncing source rebuilds nothing, and an old version means the fix is
   not under test (C10).
3. **Run Go inside `charly/`**, which is the module. While you work, `go test ./...` and `go vet ./...`; before a push,
   the whole list of *Before every push*.
4. **All logic lives in Go**, never in a script. `scripts/` holds `bootstrap-charly.sh`, which builds the
   binary, `calver.sh`, which computes its version stamp, and checks. Repository maintenance is the
   `kind: task` entities in `charly.yml`, run via `charly task`.
5. **Core is a plugin host.** No per-kind branch, no kind-word switch, no per-kind map, no
   charly-side re-export alias: authored param types are referenced as `spec.X` directly, and
   the compiler is the field-parity check. A concrete-kind need creates a plugin
   (`/charly-internals:plugin`).
6. **A schema change is CUE first, in the repository that owns the shape**: the plugin's when only its word uses
   it, `opencharly/spec` otherwise. The Go types are generated and never edited
   (`references/schema.md`).
7. **What the `charly` program itself needs from the operating system goes into its package**
   (the `depend:` lists of `packaging/charly.yml`, one per package format), which every install reads. A tool a
   box needs is a package of that box's candy instead (`/charly-image:layer`).
8. **Keep `TMPDIR`/`GOTMPDIR` short, on disk, one for each job that runs at the same time.** The system temp dir is often a
   capped or RAM-backed tmpfs, and the failures it produces read as tool bugs
   (`references/environment.md`).
9. **Test files sit beside their source** (`foo.go` → `foo_test.go`).

## The procedure

### Build, test, format

| Action | Command |
|---|---|
| Build | `scripts/bootstrap-charly.sh` (compiles to `bin/charly`, CalVer-stamped; no install) |
| Run all tests | `cd charly && go test ./...` |
| Run one test | `cd charly && go test -run TestName ./...` |
| Vet | `cd charly && go vet ./...` |
| Format | `cd charly && gofmt -w .` |

Each worktree builds its own `bin/charly`, and nothing is installed on the host while a change is in work. The
`charly-dev` candy of the root `charly.yml` copies `bin/charly` into a guest.

**What a build serves** is `version`, and the command of every plugin program that lies in a plugin directory
(`/charly-internals:plugin`); `bin/charly --help` lists them. Core has no loader, so it reads no project. For any
other command a text names, such as `charly task`, `charly box` or `charly check`, use the binary of the umbrella checkout,
`<the umbrella>/charly/bin/charly`, which serves them. If its `--help` does not list the
command, run `bash scripts/bootstrap.sh` in `<the umbrella>`, which builds it again. Your own build can also run a
command whose plugin program you give it (`references/environment.md`).

#### Before every push

Run what the job `go` of `.github/workflows/ci.yml` runs. Its steps hold the exact commands: all tests, then
all of them again with `-race`, `gofmt` and `golangci-lint`, and the same for each module under `tools/`, without
`-race`. Then:

```sh
(cd charly && go vet ./... && go mod tidy -diff)
scripts/bootstrap-charly.sh                 # builds bin/charly
node <the umbrella>/scripts/check-pins.mjs  # judges the commit of the repository it is run in: every pin at its newest release
```

A change of what the binary does also owes a run of a disposable bed (C11, `/charly-check:check`).

A pull request with a red `go` job is not merged, so a failure is found here or it costs a review round.

### Add a command or a rule

A command, and a rule about a kind, belong to a plugin (`/charly-internals:plugin`): core's own commands are
the ones in the `CLI` struct of `charly/main.go`, such as `version`, which no plugin serves.

### Change a schema

Follow `references/schema.md`.

### Debug a build (`/charly-build:build`, `/charly-build:generate`)

With the binary of the umbrella checkout:

```bash
charly box generate                 # emit Containerfiles without building
cat .build/<image>/Containerfile        # inspect the generated output
charly box validate                 # validate the configuration
charly box inspect <image>          # inspect the resolved image config
```

Live verification of the deployed binary is `/charly-check:check`; the binary
inside a container is `/charly-tools:charly`, and rebuildable targets are
`/charly-internals:disposable`.

### Where a topic lives elsewhere

- Containerfile generation and the task-emission pipeline (`sdk/deploykit/tasks_emit.go`) —
  `/charly-build:generate`, `/charly-internals:generate-source`.
- The author-facing task verb catalog — `/charly-image:layer`.
- Validation rules and schema errors — `/charly-build:validate`.
- The MCP server and the declarative `mcp:` verb — `/charly-build:charly-mcp-cmd`,
  `/charly-coder:charly-mcp`.
- The out-of-process live-container verbs — `/charly-check:wl`, `/charly-check:cdp`,
  `/charly-check:vnc`, `/charly-check:dbus`.

## When it goes wrong

| Symptom | Cause | The ONE action |
|---|---|---|
| `disk quota exceeded` from a build or lint | `TMPDIR`/`GOTMPDIR` on a capped tmpfs | Point both at one short on-disk directory (`references/environment.md`) |
| `parallel golangci-lint is running` when only one runs | golangci-lint reports a missing `TMPDIR` directory as a lock collision | Create the `TMPDIR` directory first |
| `Unrecognized remote plugin message` / `Failed to read any lines from plugin's stdout` | a socket path over the 107-byte `sun_path` budget under a long `TMPDIR` | Shorten `TMPDIR`/`GOTMPDIR` |
| `duplicate flag --<name>` at every start | the top level and a command declare the same flag; Kong has one namespace for both | Keep the top-level one |
| Bash output capture exits 1 with no output, `python3` exits 120 | cumulative `/tmp` cap reached | Remove your own temp dirs; keep `TMPDIR` on disk |
| An intermediate image reuses a stale binary | podman cache on an existing intermediate tag | `charly clean --invalidate '<name>*'`, then rebuild |
| A timing test reds only on a loaded self-hosted runner | its window measures more than the mechanism bounds — a composite spawn+handshake, or a fixed window asserted against scheduler delay | Size the window to the mechanism and the host: a NAMED margin above the longest measured value, or a window scaled by a measured scheduling overshoot, never a constant raised until green |

## References

- `references/schema.md` — how a schema changes, and which Go the generator makes of it. Load at "Change a schema".
- `references/project-layout.md` — the repository tree, the build vocabulary, intermediate images.
  Load for orientation.
- `references/environment.md` — the sandbox `/tmp` limits, the `TMPDIR`/`GOTMPDIR` discipline
  and which program serves a command. Load at "When it goes wrong".
- `references/cold-read.md` — the reader tasks that prove this skill usable.
