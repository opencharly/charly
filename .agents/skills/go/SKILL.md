---
name: go
description: |-
  Go CLI development: building the charly binary, running tests, source structure, and the SDD operationalization (spec/schema/*.cue -> `charly task cue-gen`). Use before reading/modifying charly Go source or spec/schema/*.cue.
---

# go — Go CLI development in the charly core

## When to load

Before reading or modifying `charly/` Go source, before a change to a schema in `opencharly/spec`, and
before the first build or test run of the binary under change.

## Rules that never bend

1. **Build the worktree-local, CalVer-stamped binary** with `scripts/bootstrap-charly.sh` and
   invoke it through that worktree's `bin/`. An installed binary is not the source under test (C10, this
   repo's `AGENTS.md`).
2. **Confirm the binary is the source**: `./bin/charly version` prints the version that the last
   line of `bootstrap-charly.sh` names. Syncing source does not rebuild anything, and an old version means the fix under test is not under
   test (C10).
3. **Run Go inside `charly/`**, which is the module. While you work, `go test ./...` and `go vet ./...`; before a push,
   the whole list of *Before every push*.
4. **All logic lives in Go**, never in a script. `scripts/` holds `bootstrap-charly.sh`, which builds the
   binary, `calver.sh`, which computes its version stamp, and checks with their data. Repository maintenance is the
   `task:` nodes of `charly.yml`, run via `charly task`.
5. **Core is a plugin host.** No per-kind branch, no kind-word switch, no per-kind map, no
   charly-side re-export alias: authored param types are referenced as `spec.X` directly, and
   the compiler is the field-parity check. A concrete-kind need creates a plugin
   (`/charly-internals:plugin`).
6. **A schema change is CUE first, in the repository that owns the shape**: the plugin's when only its word uses
   it, `opencharly/spec` otherwise. The Go types are generated and never edited
   (`references/schema-change-recipe.md`).
7. **A package of the operating system is declared by what runs it.** What core itself needs stands in
   `packaging/charly.yml` (`packaging.depend.<format>`); what a plugin runs is a `package:` of that plugin's own
   candy (`/charly-internals:plugin`), such as `gocryptfs`; a tool a box needs is a package of that box's candy
   (`/charly-image:layer`).
8. **Keep `TMPDIR`/`GOTMPDIR` short, on disk, one per worktree.** The system temp dir is often a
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

**What a build serves** is `version` and the commands of its built-in plugins; `bin/charly --help` lists them.
`charly task`, and any other command a text names, runs with a released `charly` that serves it;
`charly --help` of a release lists what it serves.

#### Before every push

Run what the job `go` of `.github/workflows/ci.yml` runs. Its steps hold the exact commands: all tests, all
of them again with `-race`, `gofmt` and `golangci-lint`. Then, on the built binary:

```sh
cd charly && go vet ./... && go mod tidy -diff && cd ..
bash scripts/check-generated-clean.sh       # a build changes no committed generated file
bash scripts/check-release.sh bin/charly    # the binary alone accepts a right project and refuses broken ones
node <the umbrella>/scripts/check-pins.mjs  # judges the repository it is run in: every pin at its newest release
```

A change of what the binary does also owes a run of a disposable bed (C11, `/charly-check:check`).

A pull request with a red `go` job is not merged, so a failure is found here or it costs a review round.

### Add a command or a rule

A command, and a rule about a kind, belong to a plugin (`/charly-internals:plugin`): core's own commands are
the ones in the `CLI` struct of `charly/main.go`, such as `version`, which no plugin serves. A rule over a whole load that DESIGN
gives core stands in `charly/project_rules.go`. `charly/project_load.go` runs it beside each kind's `validate`.

### Change the charly.yml schema

Follow `references/schema-change-recipe.md`, which starts with the repository that owns the shape.

### Verify a running charly

Live verification of the deployed binary is `/charly-check:check`; the binary
inside a container is `/charly-tools:charly`, and rebuildable targets are
`/charly-internals:disposable`.

### Where a topic lives elsewhere

- Building an image and debugging one — `/charly-build:build`, `/charly-build:generate`. `charly box generate` shows
  a Containerfile without building the image, and the package `deploykit` of `opencharly/sdk` writes it. An image that
  keeps an old binary — `/charly-core:clean`.
- The author-facing task verb catalog — `/charly-image:layer`.
- Validation rules and schema errors — `/charly-build:validate`.
- The MCP server and the declarative `mcp:` verb — `/charly-build:charly-mcp-cmd`,
  `/charly-coder:charly-mcp`.
- The out-of-process live-container verbs — `/charly-check:wl`, `/charly-check:cdp`,
  `/charly-check:vnc`, `/charly-check:dbus`, each served by the plugin of its word.

## When it goes wrong

| Symptom | Cause | The ONE action |
|---|---|---|
| `disk quota exceeded` from a build or lint | `TMPDIR`/`GOTMPDIR` on a capped tmpfs | Point both at one short on-disk directory (`references/environment.md`) |
| `parallel golangci-lint is running` with one lane | golangci-lint reports a missing `TMPDIR` directory as a lock collision | Create the `TMPDIR` directory first |
| Bash output capture exits 1 with no output, `python3` exits 120 | cumulative `/tmp` cap reached | Remove your own temp dirs; keep `TMPDIR` on disk |
| A test that host-builds a plugin compiles everything on every run, or a `go build` a test starts compiles the sdk from nothing | the test moved `XDG_CACHE_HOME` to a temp dir and Go's default build cache (`$XDG_CACHE_HOME/go-build`) followed it, so every child `go` starts cold | `TestMain` pins the real cache as `GOCACHE` (`pinGoBuildCache`) before any test runs; a test never unsets `GOCACHE`, and one that moves a cache root checks what else lives under it (`charly/gocache_pin_test.go`) |
| A timing test reds only on a loaded self-hosted runner | its window measures more than the mechanism bounds — a composite spawn+handshake, or a fixed window asserted against scheduler delay | Size the window to the mechanism and the host: a NAMED margin above the longest measured value, or one scaled by how late a timer of the same length fires on that host, measured in the test itself; never a constant raised until green |

## References

- `references/loader.md` — the stages of a load, their files, and how a word finds its plugin. Load before
  reading or changing any of them.
- `references/sdd.md` — what is generated from which schema, and what the generator makes of a shape. Load
  before writing a CUE definition.
- `references/source-map.md` — core's files outside the loader, and the tests that hold its structure. Load
  when locating a file.
- `references/schema-change-recipe.md` — which repository owns a shape, and the steps to change it. Load at
  "Change the charly.yml schema".
- `references/implementation-insights.md` — what the source does not show on a cold read: the flag
  namespace, the order of parsing, and how an authored document is edited. Load when touching those areas.
- `references/project-layout.md` — the repository tree, its submodules, the Go module.
  Load for orientation.
- `references/environment.md` — the sandbox `/tmp` limits, the `TMPDIR`/`GOTMPDIR` discipline
  and a bed whose guest runs the build under test. Load at "When it goes wrong".
- `references/cold-read.md` — the reader tasks that prove this skill usable.
