# modernize-and-dead-code — the Go 1.26 idiom set and the `unused` keep-patterns

## gopls `modernize` — the Go 1.26 idiom set (auto-fix IS safe, with a compile gate)

The modernize idioms (`interface{}`→`any`, `strings.Cut`, `slices.Contains`, `maps.Copy`,
`CutPrefix`/`CutSuffix`, range-over-int, `slices.Backward`, `WaitGroup.Go`, `slices.Sort`,
`errors.AsType`, `new(expr)`) are NOT in the golangci-lint backbone — they are gopls analyzers.
Run + fix tree-wide from `charly/`:

```bash
go run golang.org/x/tools/gopls/internal/analysis/modernize/cmd/modernize@latest ./...        # findings (STDERR, not stdout)
go run golang.org/x/tools/gopls/internal/analysis/modernize/cmd/modernize@latest -fix ./...    # apply (re-run; overlapping fixes need >1 pass)
```

Unlike gocritic's `--fix`, the OFFICIAL modernize `-fix` is SAFE — but still gate it on `go build`:
- Findings print to **STDERR** (redirect `2>file`, not `>file`).
- It applies in passes ("applied N of M; re-run to apply more") — re-run until 0.
- Disable a risky category with `-<name>=false` (e.g. RDD a category first).
- **`omitzero`** removes the no-op `,omitempty` from **JSON tags only** (struct-typed fields),
  preserving the yaml tag — behavior-neutral; it explicitly SKIPS the behavior-CHANGING
  `omitempty`→`omitzero` alternative. Safe to apply.
- **`newexpr`** rewrites `boolPtr(x)`/`intPtr(x)`/`ptrBool(x)` call sites to `new(x)` but does
  NOT touch test-file calls or delete the now-dead wrapper helpers → CASCADE: after `-fix`, the
  wrappers are `unused` (delete them) and any remaining test calls must be rewritten too;
  `uintPtr(0)`→`new(uint)` (zero-value form — modernize can't infer the type). Needs `go 1.26`
  in go.mod. The `errorsastype` fix can leave a dangling bound var (`if x, ok := …AsType[…]`
  where the body never uses `x`) → `go build` catches it; change to `_, ok`.

## Dead-code (`unused`) — legitimate-keep patterns (do NOT delete)

golangci-lint `unused` is reliable for `package main`, but some flagged symbols are
intentionally retained — deleting them is wrong. Flag (don't delete) a symbol that:
- carries an explicit **retention doc-comment** ("kept for …", "retained because …");
- is referenced by a closure that is itself assigned-but-not-called (`check := func(){…}; _ = check`)
  — deleting the symbol breaks `go build` even though `unused` flags it;
- is named only in **comments / cross-references** (incl. comments in OTHER files / tests) —
  deleting orphans the reference;
- is deliberately-unwired scaffolding for a not-yet-shipped path.
Always confirm with `go build ./...` + `go test ./...` after deletions: a deletion that breaks
either means the symbol WAS used (transitively) — restore + flag it. A stale retention comment
whose named consumer no longer exists is its own C1 incident (fix the comment, then re-evaluate).

**RCA each dead symbol — removable vs missing-caller bug.** An unused exported symbol the
`unused` linter CANNOT see (it skips exported) is found by grepping call sites repo-wide; an
unused UNEXPORTED one may be a *latent bug* (a caller accidentally dropped) rather than obsolete
code. To find WHEN/WHY a symbol lost its caller, use the pickaxe — but **`git log -S 'sym(' --
charly/` is a TRAP**: a directory rename (the historical `ov/`→`charly/` move) makes EVERY
symbol's token count go 0→N under the new path, so the rename masquerades as the add/remove
commit. Run `git log --all -S 'sym('` WITHOUT the pathspec to find the true caller-removal
commit, then read its message: a deliberate relocation ("behavior moved to X") → delete the
orphan; an accidental drop → it may be a bug to re-wire (escalate if the disposition is a design
call). Verdict A (genuinely dead) only after the behavior is confirmed relocated or never-built.
