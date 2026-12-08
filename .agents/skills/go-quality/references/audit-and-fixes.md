# audit-and-fixes — running the audit, the gates it misses, auto-fix safety, and repoint sweeps

## Toolchain (all declared in the `dev-tools` candy)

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
false-positive class in `checklists.md`); vulnerability scanning is `govulncheck`'s separate job.

## Running the audit

```bash
cd charly
golangci-lint run ./...                 # full broadest run (uncapped)
golangci-lint run ./... | grep -E '^\* '   # per-linter summary counts
gofmt -l .                              # files needing format
go vet ./...
```

Run it uncapped to get the current baseline, and read the per-linter SHAPE rather than the
total — which linter leads tells you what kind of debt you are looking at. Neither a count
nor a distribution is pasted here: both would be stale before they were read, and a stale
SHAPE misleads more quietly than a stale total.

**A gate that lists only `go build`/`go test` reads no analyzer.** `unusedparams`, `nilness` and
the other gopls diagnostics are invisible until someone runs `gopls check`; run it over every
package — `gopls check $(go list -f '{{.Dir}}/*.go' ./...)` — and name it in the repo's own gate
so the next diagnostic is caught by the gate, not by a review round.

**Measurement gotcha — measure with the configured run, never `--enable-only`.** The
authoritative count is `golangci-lint run ./...` (the configured set), which DEDUPLICATES
across linters: a function flagged `unused` is NOT also reported by `unparam` for its params,
and a complex function shows ONCE (e.g. as `gocyclo`). `golangci-lint run --enable-only unparam`
DISABLES that dedup and surfaces "phantom" hits the configured run attributes elsewhere — so a
category can read 3 under `--enable-only` and 0 in the real gate. Always trust the configured
run; it is what CI and contributors see. (Corollary under "Fixing": a `//nolint` can shift which
linter "wins" the dedup — see `triage-and-cutovers.md`.)

## The pre-PR formatter gate + the docstring/comment C6 sweep (both are review-round risks)

Before opening ANY Go PR, run BOTH of these — `golangci-lint run` alone catches NEITHER,
and each is a review-round risk when skipped:

1. **The formatter gate**: `gofmt -l .` (must print nothing) **AND**
   `golangci-lint fmt --diff` (must print nothing) — the second catches
   formatter-class drift (import grouping, gofumpt-style spacing) that plain
   `golangci-lint run` does NOT report and `gofmt` does not fix.
2. **The docstring/comment sweep (C6, claim-keyed)**: a refactor that MOVES or
   DELETES a function must sweep its textual references, not just its call sites —
   grep for (a) ORPHANED DOCSTRINGS: a doc-comment still describing a function that
   moved elsewhere, and (b) STALE COMMENTS naming deleted/renamed identifiers or
   aliases. The grep self-test is word-boundary (`\b<id>\b`) and every hit is READ —
   a comment hit is as blocking as a code hit. The converse holds too: a comment
   mention is NOT a live caller — verify a "caller" grep hit is a call site before
   treating a symbol as used — a doc-comment reference is not a live caller.

## Auto-fix safety — never blanket `--fix`

**`golangci-lint run --fix` corrupts this source tree** (golangci-lint v2's gocritic autofixer):
gocritic's autofixer rewrites multi-statement blocks into a one-liner whose body it emits as a
literal `{ ... }` elision placeholder — the `...` is gocritic's snip marker, written verbatim
into the file → `syntax error: unexpected ...` (the build fails in `ssh_client.go` and
`deploy_executor_nested.go`). Recovery: `git checkout -- charly/` then `go build ./...`.

- **`gofmt -w .` is the ONLY safe blanket auto-fix** (pure formatting, AST-identical).
- Fix every linter category **manually / per-finding with review**, or `--fix` scoped to a
  SINGLE proven-safe linter at a time — NEVER gocritic. golangci-lint is for *finding*, not
  auto-*fixing*. (Memory: [[golangci-lint-fix-corrupts-source]].)

## Mechanical type-repoint sweeps — the collision catalog

Repointing a symbol across many files (dropping a package-main alias and qualifying every consumer with its real package — `Symbol` → `pkg.Symbol`) is a distinct hazard class from the lint-finding fixes above: a plain word-boundary text/regex substitution cannot see Go's AST, so it can silently rewrite something that is NOT a bare type reference. Seven collision classes recur often enough to check for before any such rewrite, roughly in order of how often they appear:

1. **A method sharing the type's name.** `func (r Receiver) Symbol(...)` is a distinct AST node from the type `Symbol` — a text rewriter matches both identically. Grep `func.*)\s*Symbol\(` first; a hit means the METHOD NAME stays bare, only its signature's type positions (params/return) get qualified.
2. **Composite-literal FIELD KEYS.** `Struct{Symbol: value}` — Go field names are never package-qualified. Exclude any occurrence of the symbol followed by `:` (modulo whitespace) inside a `{...}` literal; the VALUE side (`Symbol: &Symbol{...}`) still needs its own bare `Symbol` (the type reference) qualified.
3. **Local-variable / parameter shadowing.** If the bare symbol name, or the target PACKAGE's name reused as a local variable (e.g. a local named `spec` shadowing the `spec` package), is ALSO a local identifier in the same function, qualifying a sibling reference inside that scope makes every other bare access in the function ambiguous. Grep `:=\s*Symbol\b` and parameter lists using the target package's own name as a variable before rewriting; rename the shadowing local (not the package reference) when found.
4. **Variadic `...Type` ellipsis vs. the selector-dot exclusion.** A rewrite that excludes "preceded by `.`" (to skip `x.Field` selectors) must NOT also exclude Go's `...Type` ellipsis (three dots, not a selector) — otherwise a real bare-type variadic parameter (`func f(xs ...Symbol)`) is silently skipped and ships un-rewritten.
5. **Tool self-exclusion path-compare mismatches.** A rewrite script that excludes "already hand-fixed" files from a batch pass must compare paths in the SAME form both sides produce — `git grep -l` / `grep -rl` emit a `./`-prefixed path; comparing that against a bare filename tuple never matches, so the script silently re-includes a file it meant to skip.
6. **Field keys vs. bare types, amplified for maximally-generic names.** A short, generic symbol name (a verb/noun any codebase reuses widely — the worst case is a 2-letter type used as a dispatch selector, often an Op/verb-style discriminator) tends to independently collide as a FIELD NAME on multiple UNRELATED structs at once (e.g. five different structs each declaring their own field literally named after the type). Class 2's exclusion rule still covers every instance, but the volume alone means the proactive scan must run against the WHOLE consumer set, not a sample — a symbol this generic can have hundreds of field-key occurrences alongside a handful of genuine type references.
7. **Field DECLARATIONS have no colon.** `type S struct { Symbol string }` is NOT caught by class 2's colon-exclusion (Go's field-declaration syntax has no colon at all) — search separately for the bare symbol as a field name in a struct body (`^\s*Symbol\s+\w`) before rewriting; the field NAME stays bare even when co-located with genuine type references in the same struct.

**The mitigation ladder, in order:**

1. **Proactive collision scan FIRST**, before any rewrite — grep for method declarations, field declarations, composite-literal keys, and local-variable shadowing of the target symbol across the WHOLE consumer set, not a sample.
2. **AST-aware rewrite over regex — but ONLY for selector fields and method names; `gofmt -r` is NOT immune to classes 2/3.** `gofmt -r 'Symbol -> pkg.Symbol'` operates on the parsed AST, so it genuinely cannot touch `x.Symbol` selector expressions or `func (r T) Symbol(...)` method declarations — those are different AST node kinds from a bare type reference. **Verified live (go1.26.5) against a real collision fixture, it is NOT safe for the other two identifier-shaped classes**: `gofmt -r` WILL wrongly rewrite composite-literal field keys (class 2 — `Holder{Symbol: v}` silently becomes the INVALID `Holder{pkg.Symbol: v}`) and shadowed local identifiers (class 3), because both are bare identifiers the rewrite pattern cannot distinguish from a genuine type reference at that AST position. So: prefer `gofmt -r` for a collision surface confined to classes 1/4/5/7, but for classes 2/3 — with EITHER tool, `gofmt -r` or hand edits — the proactive scan (step 1) is the PRIMARY defense, not a suggestion; every class-2/3 hit it finds needs a manual exclusion or fix regardless of which rewrite mechanism you otherwise use. Fall back to per-file hand edits — never blind regex — for anything neither `gofmt -r` nor the scan resolves; add the import separately (`gofmt -r` does not manage imports).
3. **The compiler is the final gate, never a formality — REGARDLESS OF REWRITE TOOL.** `go build` and `go vet` catch every remaining defect precisely — an invalid field name, an ambiguous identifier, an unused import — before a single test runs. This is NOT optional even after an AST-aware rewrite: `gofmt -r` itself can silently emit invalid code for classes 2/3 (step 2), so the compiler — not the choice of tool — is what actually proves a repoint safe. Never ship a repoint the compiler has not actually built against the FULL final diff; a green build/vet on the complete, final tree is the acceptance bar, not a smoke check.

**The per-commit PR-body convention** for a multi-symbol repoint: one row per commit — symbol(s) → file count → collision classes found (by number, from the catalog above) → gate result — so a reviewer can audit commit-by-commit without re-deriving the whole sweep.
