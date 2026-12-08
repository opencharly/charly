---
name: go-quality
description: |-
  Check charly's Go source for AGENTS.md compliance + code quality: golangci-lint v2, gopls, go vet, gofmt, the .go compliance checklist (C4/C5/C6), the legitimate-pattern allowlist. Use before a Go code-quality audit or lint sweep.
---

# go-quality — checking & fixing charly Go source for project-rulebook compliance (`AGENTS.md`)

The `charly/` CLI is one large `package main` (~570 files, ~169K LOC). This skill is the
operational HOW for auditing it against the checkable subset of the project rulebook and driving the
fixes. It owns the *tooling + method*; the rule definitions live in `/charly-internals:engineering-rules`
(C4–C7) and `/charly-internals:root-cause-analyzer` (C1), the source map in `/charly-internals:go`, and landing in `/charly-internals:cutover-policy`
+ `/charly-internals:git-workflow`.

## When to load

Before running golangci-lint / dupl / a duplication check, auditing charly Go source for
project-rulebook compliance or code quality, planning or landing a compliance fix sweep, or
when a `*.go` change is about to be committed.

## Quick reference — the toolchain (all declared in the `dev-tools` candy)

| Tool | Role | Invocation (from `charly/`, where `go.mod` lives) |
|---|---|---|
| `golangci-lint` v2 | the deterministic backbone — bundles staticcheck/unused/errcheck/ineffassign/dupl/gocritic/misspell/revive/gocyclo/… | `golangci-lint run ./...` |
| `gopls` | references / call-sites / rename — confirm a symbol is truly unused before deleting | `gopls references`, `gopls call_hierarchy` |
| `go vet` | compiler-adjacent correctness | `go vet ./...` |
| `gofmt` | formatting drift | `gofmt -l .` |
| `go test ./...` | unit smoke (NOT the C11 gate) | `go test ./...` |

`golangci-lint` is **v2** — the config schema is `version: "2"` (not v1). `dupl` is a BUNDLED
linter, NOT a standalone tool (it is absent from the AUR — do not try to install it). There is
no `deadcode`/`staticcheck`/`misspell` standalone install either; all are bundled. No
`go install` of any linter (that would be a C5 workaround).

## The config — `charly/.golangci.yml`

Lives next to `charly/go.mod` (the module root), NOT the repo root. It enables the standard
set + the broadest curated quality/idiom/duplication linters, uncapped (`max-issues-per-linter:
0`) so an audit sees EVERY issue. **`gosec` is deliberately excluded**: on a subprocess-
orchestrating CLI its findings are dominated by the legitimate `exec.Command` pattern (the exact
false-positive class below); vulnerability scanning is `govulncheck`'s separate job.

## Rules that never bend

1. **The pre-PR formatter gate and the docstring/comment sweep, every time.** `gofmt -l .` and
   `golangci-lint fmt --diff` must both print nothing, and a refactor that MOVES or DELETES a
   function sweeps its textual references (orphaned docstrings, stale comments) — see
   `references/audit-and-fixes.md`. `golangci-lint run` alone catches neither.
2. **Never blanket `--fix`.** `golangci-lint run --fix` corrupts this tree (gocritic); only
   `gofmt -w .` is a safe blanket auto-fix. Detail in `references/audit-and-fixes.md`.
3. **Measure with the configured run.** `golangci-lint run ./...` deduplicates across linters;
   `--enable-only` surfaces phantom hits the real gate attributes elsewhere. See
   `references/audit-and-fixes.md`.
4. **A mechanical repoint is proven by the compiler, never by the tool.** `gofmt -r` is not safe
   for composite-literal keys or shadowed locals; `go build`/`go vet` on the FULL final diff is
   the acceptance bar. The collision catalog is in `references/audit-and-fixes.md`.
5. **C11 is a disposable bed, not a linter.** `go test` + `golangci-lint run` + bootstrap are
   smoke; the gate is `charly check run <bed>`. The pre-commit hook only keeps the lint smoke
   green at commit time. See `references/mutation-and-gates.md`.
6. **Triage before you fix.** Every candidate finding is adversarially verified before a fix,
   and fixes land as large thematic cutovers, not per-finding. See `references/triage-and-cutovers.md`.

## References

- `references/audit-and-fixes.md` — running the audit, the formatter/docstring gate, auto-fix
  safety, and the mechanical type-repoint collision catalog + mitigation ladder.
- `references/modernize-and-dead-code.md` — gopls `modernize` (the Go 1.26 idiom set) and the
  `unused` legitimate-keep patterns + the pickaxe RCA.
- `references/checklists.md` — the `.go` compliance checklist (linter-covered vs agent-only) and
  the legitimate-pattern allowlist.
- `references/triage-and-cutovers.md` — adversarial verification and the thematic-cutover plan
  (gocyclo triage, nolint dedup).
- `references/mutation-and-gates.md` — mutation coverage and the C11 gate by change class.
- `references/source-maps.md` — auditing skill source maps against the code.

## Cross-References

- `/charly-internals:engineering-rules` — C4–C7 and the forbidden patterns (the WHAT);
  `/charly-internals:root-cause-analyzer` (C1) and `/charly-internals:spike` (C2, RDD).
- `/charly-internals:go` — the Go source map (file → responsibility).
- `/charly-internals:guidance` — how a skill is written and kept true.
- `/charly-internals:cutover-policy` + `/charly-internals:git-workflow` — landing the fixes.
- `/charly-check:check` — the C11 bed gate every code cutover passes.
