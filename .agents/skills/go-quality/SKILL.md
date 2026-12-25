---
name: go-quality
description: |-
  Check charly's Go source for AGENTS.md compliance + code quality: golangci-lint v2, gopls, go vet, gofmt, the .go compliance checklist (C4/C5/C6), the legitimate-pattern allowlist. Use before a Go code-quality audit or lint sweep.
---

# go-quality — checking & fixing charly Go source for project-rulebook compliance (`AGENTS.md`)

The `charly/` module has three packages: `main`, `internal/hostsvc` and `internal/pluginsgen`. This skill is the
operational HOW for auditing it against the checkable subset of the project rulebook and driving the
fixes. It owns the *tooling + method*. The rules are defined in `/charly-internals:engineering-rules`
(C4–C7) and `/charly-internals:root-cause-analyzer` (C1). Work on the Go source is in `/charly-internals:go`, and
landing is in `/charly-internals:cutover-policy` and `/charly-internals:git-workflow`.

## When to load

Before running golangci-lint / dupl / a duplication check, auditing charly Go source for
project-rulebook compliance or code quality, planning or landing a compliance fix sweep, or
when a `*.go` change is about to be committed.

## Rules that never bend

1. **The pre-PR formatter gate and the docstring/comment sweep, every time.** `gofmt -l .` and
   `golangci-lint fmt --diff` must both print nothing, and a refactor that MOVES or DELETES a
   function sweeps its textual references (orphaned docstrings, stale comments) — see
   `references/audit-and-fixes.md`. `golangci-lint run` alone catches neither.
2. **Never blanket `--fix`.** `golangci-lint run --fix` corrupts this tree (gocritic); only
   `gofmt -w .` is a safe blanket auto-fix. Detail in `references/audit-and-fixes.md`.
3. **Measure with the configured run, under the module's own Go.** `GOTOOLCHAIN=go$(sed -n
   's/^go //p' go.mod) golangci-lint run ./...`: the module's `go` directive names the Go CI
   installs, so the local gate type-checks what CI type-checks; a local `golangci-lint` built
   with an older Go panics under a newer host Go. `golangci-lint run ./...` deduplicates across
   linters; `--enable-only` surfaces phantom hits the real gate attributes elsewhere. See
   `references/audit-and-fixes.md`.
4. **A mechanical repoint is proven by the compiler, never by the tool.** `gofmt -r` is not safe
   for composite-literal keys or shadowed locals; `go build`/`go vet` on the FULL final diff is
   the acceptance bar. The collision catalog is in `references/audit-and-fixes.md`.
5. **A linter does not prove a runtime change.** `go test` + `golangci-lint run` + bootstrap are
   smoke: a change of what the binary does also owes a disposable bed, `charly check run <bed>` (C11). The pre-commit hook only keeps the lint smoke
   green at commit time. See `references/mutation-and-gates.md`.
6. **Triage before you fix.** Every candidate finding is adversarially verified before a fix,
   and fixes land as large thematic cutovers, not per-finding. See `references/triage-and-cutovers.md`.

## The procedure

1. **Run the audit** from `charly/` (where `go.mod` lives) under the module's own Go:
   `GOTOOLCHAIN=go$(sed -n 's/^go //p' go.mod) golangci-lint run ./...` (the configured,
   uncapped set — the deterministic backbone), `gofmt -l .`, `go vet ./...`, and
   `gopls check $(go list -f '{{.Dir}}/*.go' ./...)` for the analyzer diagnostics the lint gate
   does not read. The toolchain table and the config (`charly/.golangci.yml`) are in
   `references/audit-and-fixes.md`.
2. **Read the per-linter SHAPE, not the total**, then **triage every candidate adversarially**
   before touching it (`references/triage-and-cutovers.md`).
3. **Fix in ~8 thematic cutovers**, each a whole homogeneous category as one atomic, C11-gated
   commit — never blanket `--fix`, never per-finding churn (`references/triage-and-cutovers.md`,
   `references/audit-and-fixes.md`).
4. **Run the pre-PR formatter and docstring gate** and re-run the audit (`references/audit-and-fixes.md`).
5. **For a runtime change, pass the C11 bed gate on the committed tree** (`references/mutation-and-gates.md`).

## When it goes wrong

| Symptom | Cause | The ONE action |
|---|---|---|
| `syntax error: unexpected ...` after `--fix` | gocritic's autofixer writes its `{ ... }` snipped-body marker into the file | `git checkout -- charly/`, `go build ./...`; never `--fix` gocritic (`references/audit-and-fixes.md`) |
| `golangci-lint` panics "file requires newer Go version" and CI is green | the binary was built with an older Go than the host's; the module names its own | run it with `GOTOOLCHAIN=go$(sed -n 's/^go //p' go.mod)` from the module directory |
| A linter reports 3 hits under `--enable-only` and 0 in the real gate | `--enable-only` disables the cross-linter dedup | trust the configured `golangci-lint run ./...` (`references/audit-and-fixes.md`) |
| A repoint compiles yet a field key or a shadowed local is wrong | text/AST rewrite cannot tell a field key or a local from a bare type reference | the proactive collision scan + `go build`/`go vet` on the full final diff (`references/audit-and-fixes.md`) |
| A `gocyclo` count on a flat config switch | complexity scores branching and a cohesive switch alike | `//nolint:gocyclo // <reason>` for the flat case, extract phases only for sequential orchestrators (`references/triage-and-cutovers.md`) |
| A new finding appears after a `//nolint` | the nolint removed one report and unmasked a deduped one | resolve the unmasked finding in the same cutover (`references/triage-and-cutovers.md`) |
| A deletion breaks `go build`/`go test` | the symbol was used transitively, or a closure/comment holds it | restore it, flag it as legitimate-keep (`references/modernize-and-dead-code.md`) |
| A green lint but a red bed | the linter proves compilation, not behaviour | the C11 bed is the gate; the hook is smoke (`references/mutation-and-gates.md`) |
| errcheck reports `Error return value is not checked` on a bare receive (`<-done`, `case <-done:`) | the channel carries an `error`, and the value received is one the code drops | use it: assert the outcome the code expects, or log it where every outcome is correct — never `_ = <-done` and never a `//nolint` |

## References

- `references/audit-and-fixes.md` — the toolchain and config, running the audit, the
  formatter/docstring gate, auto-fix safety, and the type-repoint collision catalog + ladder.
- `references/modernize-and-dead-code.md` — gopls `modernize` (the Go 1.26 idiom set) and the
  `unused` legitimate-keep patterns + the pickaxe RCA.
- `references/checklists.md` — the `.go` compliance checklist and the legitimate-pattern allowlist.
- `references/triage-and-cutovers.md` — adversarial verification and the thematic-cutover plan.
- `references/mutation-and-gates.md` — mutation coverage and the C11 gate by change class.
- `references/source-maps.md` — auditing skill source maps against the code.
- `references/cold-read.md` — the reader tasks that prove this skill usable.
- Cross-references: `/charly-internals:engineering-rules` (C4–C7, the WHAT),
  `/charly-internals:root-cause-analyzer` (C1), `/charly-internals:spike` (C2/RDD),
  `/charly-internals:go` (building and testing), `/charly-internals:guidance` (skill authoring),
  `/charly-internals:cutover-policy` + `/charly-internals:git-workflow` (landing),
  `/charly-check:check` (the C11 bed gate).
