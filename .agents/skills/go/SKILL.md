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
   invoke it through that worktree's `bin/`; never install it as a shared binary. A shared
   binary is not the source under test (C10, this repo's `AGENTS.md`).
2. **Confirm the binary is the source**: `./bin/charly version` matches what you built. Syncing
   source does not rebuild anything, and an old version means the fix under test is not under
   test (C10).
3. **The core gate is `go test ./...` and `go vet ./...` from `charly/`**, then the build above;
   never run bare module-wide Go commands from the superproject.
4. **All logic lives in Go.** The ONE non-charly entrypoint is `scripts/bootstrap-charly.sh`;
   repository maintenance is the `kind: task` entities in `charly.yml`, run via `charly task`.
   A few umbrella-only helper scripts (PR-body generation, dispatcher splicing) are invoked BY
   those tasks.
5. **Core is a plugin host.** No per-kind branch, no kind-word switch, no per-kind map, no
   charly-side re-export alias: authored param types are referenced as `spec.X` directly, and
   the compiler is the field-parity check. A concrete-kind need creates a plugin
   (`/charly-internals:plugin`).
6. **A `charly.yml` schema change is CUE-first**: edit `spec/schema/*.cue`, run `charly task
   cue-gen` in the spec repo, and never hand-edit `spec/spec/cue_types_gen.go` or `vocab_gen.go`;
   `TestGenReproducible` fails when the committed generated files differ from a fresh run (SDD;
   `references/sdd.md`).
7. **A new runtime OS dependency goes into the charly candy's `packaging:` section**
   (`packaging/charly.yml` `packaging.formats.*.depends`, e.g. `nc`, `socat`, `xorriso`,
   `qemu-guest-agent`), the single source the `charly release-package` plugin reads
   (`sdk/packagekit`). A manual install on one host does not survive a fresh install on a synced
   host.
8. **Keep `TMPDIR`/`GOTMPDIR` short, on disk, one per lane.** The system temp dir is often a
   capped or RAM-backed tmpfs, and the failures it produces read as tool bugs
   (`references/environment.md`).
9. **Test files sit beside their source** (`foo.go` → `foo_test.go`).

## The procedure

### Build, test, format

| Action | Command |
|---|---|
| Build | `scripts/bootstrap-charly.sh` (compiles to `bin/charly`, CalVer-stamped; no install) |
| Install for solo use | `scripts/bootstrap-charly.sh --install` (copies to `$HOME/.local/bin/charly`) |
| Package a release | `charly release-package` (nFPM; `packaging/charly.yml` is its source; publishes to the per-distro package repos, which you install from with your own package manager) |
| Run all tests | `cd charly && go test ./...` |
| Run one test | `cd charly && go test -run TestName ./...` |
| Vet | `cd charly && go vet ./...` |
| Format | `cd charly && gofmt -w .` |

In a multi-teammate or multi-worktree setup, no task installs to the host during in-flight
work: each worktree builds its own `bin/charly` with `scripts/bootstrap-charly.sh`. The
charly-dev candy (declared in the repo-root `charly.yml`) copies that repo-root file directly,
so there is no second path to keep in sync.

#### Before every push

Run what the repository's own `go` workflow runs — every module it covers (`charly/` and
`tools/*` alike), not only the module you edited. The one command is `charly task mods-tidy`:
its `run` step adopts the shared pins and tidies each lockstep module, and its `check` step
proves every lockstep module carries them. The org-required check set is only the validator,
so a red repository `go` job is caught no earlier than the push, and a lockstep module left on
a stale pin reddens `main`'s CI after the merge; the sweep is therefore a pre-push control,
run beside `go test ./...` from `charly/`.

### Add a CLI command

1. Define the command struct in the file that owns its area (or a new file).
2. Add it to the `CLI` struct in `charly/main.go`.
3. Implement its `Run()` method.
4. Add `*_test.go` coverage beside it.
5. `cd charly && go test ./... && go build -o ../bin/charly .`

### Add a validation rule

A host-natural check that needs the raw loader goes in
`candy/plugin-box/validate_schema_rules.go`; the per-kind/op/candy/graph rule engine lives in
the compiled-in `command:box` plugin (`candy/plugin-box`) over the resolved-project envelope.
Add per-entity and per-op rules there (`/charly-internals:plugin` for placement).

### Change the charly.yml schema

Follow `references/schema-change-recipe.md` in full: CUE first, regenerate, bind behavior,
keep the drift gates green, and ship the migration-table entry when an authored wire key
changes.

### Debug a build (`/charly-build:build`, `/charly-build:generate`)

```bash
bin/charly box generate                 # emit Containerfiles without building
cat .build/<image>/Containerfile        # inspect the generated output
bin/charly box validate                 # validate the configuration
bin/charly box inspect <image>          # inspect the resolved image config
```

Live verification of the deployed binary is `/charly-check:check` (Standards 7–9); the binary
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
  `/charly-check:vnc`, `/charly-check:dbus` (served by `candy/plugin-wl`, `candy/plugin-cdp`,
  `candy/plugin-vnc`, `candy/plugin-dbus`).

## When it goes wrong

| Symptom | Cause | The ONE action |
|---|---|---|
| `disk quota exceeded` from a build or lint | `TMPDIR`/`GOTMPDIR` on a capped tmpfs | Point both at one short on-disk directory (`references/environment.md`) |
| `parallel golangci-lint is running` with one lane | golangci-lint reports a missing `TMPDIR` directory as a lock collision | Create the `TMPDIR` directory first |
| `Unrecognized remote plugin message` / `Failed to read any lines from plugin's stdout` | a socket path over the 107-byte `sun_path` budget under a long `TMPDIR` | Shorten `TMPDIR`/`GOTMPDIR` |
| Bash output capture exits 1 with no output, `python3` exits 120 | cumulative `/tmp` cap reached | Remove your own temp dirs; keep `TMPDIR` on disk |
| An intermediate image reuses a stale binary | podman cache on an existing intermediate tag | `charly clean --invalidate '<name>*'`, then rebuild |
| A test that host-builds a plugin takes ~15 s on every run, or a `go build` a test starts compiles the sdk from nothing | the test moved `XDG_CACHE_HOME` to a temp dir and Go's default build cache (`$XDG_CACHE_HOME/go-build`) followed it, so every child `go` starts cold | `TestMain` pins the real cache as `GOCACHE` (`pinGoBuildCache`) before any test runs; a test never unsets `GOCACHE`, and one that moves a cache root checks what else lives under it (`charly/gocache_pin_test.go`) |
| A baked plugin answers instead of the project candy | a baked word short-circuits the project scan | Prove the project loaded (`references/environment.md`) |
| A timing test reds only on a loaded self-hosted runner | its window measures more than the mechanism bounds — a composite spawn+handshake, or a fixed window asserted against scheduler delay | Size the window to the mechanism and the host: a NAMED margin above the longest measured value, or a window scaled by a measured scheduling overshoot, never a constant raised until green (`charly/plugin_connect_deadline_test.go`, `charly/plugin_activity_test.go`) |

## References

- `references/loader.md` — the loader, the import/namespace resolver, the remote-ref seams and
  capabilities. Load before reading `charly/loader_threaded.go` or `sdk/loaderkit`.
- `references/sdd.md` — Schema Driven Design and the `spec/spec` package. Load before any
  CUE or generated-type work.
- `references/subsystems.md` — the external substrates, the InstallPlan IR, the VM path and
  self-exec. Load for deploy/substrate work.
- `references/source-map.md` — the file-by-file source map. Load when locating a file.
- `references/schema-change-recipe.md` — the step-by-step recipe for changing the `charly.yml`
  schema. Load at "Change the charly.yml schema".
- `references/implementation-insights.md` — Go-side design notes not obvious from reading the
  source cold (Kong flag namespace, env-var proxy, `yaml.v3` Node API, path-traversal guard,
  the project-dir resolver). Load when touching those areas.
- `references/project-layout.md` — the repository tree, the submodule convention, module info
  and the intermediate-image cache. Load for orientation or a build-cache question.
- `references/environment.md` — the sandbox `/tmp` limits, the `TMPDIR`/`GOTMPDIR` discipline
  and the baked-vs-project plugin resolution procedure. Load at "When it goes wrong".
- `references/cold-read.md` — the reader tasks that prove this skill usable.
