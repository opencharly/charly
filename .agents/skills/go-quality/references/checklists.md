# checklists — the `.go` compliance checklist and the legitimate-pattern allowlist

## The `.go` compliance checklist

**Linter-covered (deterministic — let golangci-lint find these, agents only triage + dedup):**
dead code/`unused`, `ineffassign`, `unconvert`, `staticcheck` correctness, `gocritic` idiom,
`misspell`, `gocyclo` complexity, `errcheck` unchecked errors, `errorlint` wrapping, `unparam`,
`prealloc`, and `dupl` cross-file/in-file duplication (C4).

**Agent-only (linters cannot express — grep + judgment):**
- **C5 workarounds**: `time.Sleep` poll/retry loops lacking a sync primitive; unnamed magic
  numbers/durations; retry-on-flake; environment-specific shims; ad-hoc
  `podman`/`docker`/`virsh`/`systemctl` that BYPASS charly (see the allowlist below for the
  legitimate ones).
- **C6 stale paths**: `deprecated`/`DEPRECATED`/`TODO` markers with un-swept old code paths;
  references to deleted identifiers (grep the identifier — nothing should remain; history is `git log`).
- **Repo invariants**: YAML-tag ↔ Go-identifier plural/singular symmetry; mode purity
  (`LoadConfig` must NOT read the deploy overlay / `charly.yml`); InstallPlan IR sync points;
  the "charly CLI is the only operational interface" rule.

## Legitimate-pattern allowlist — do NOT flag these (the #1 noise source)

- `exec.Command("podman"|"virsh"|"systemctl"|"pacman"…)` where **charly IS the orchestrator**
  — these are the operational interface, not ad-hoc bypasses. Forbidden is an ad-hoc such call
  against a charly-managed resource OUTSIDE the orchestration path.
- Idiomatic `errcheck` ignores: `defer x.Close()`, `fmt.Fprint*` to stderr/stdout, `os.Setenv`
  in tests — the fix is an explicit `_ = …` (makes intent visible), not handling.
- Named, justified `time.Sleep` polls in device/container/mount liveness (gocryptfs) where
  no event/sync primitive is exposed by the underlying tool.
- Standard mode bits (`0o755`/`0o644`/`0o600`), well-known ports/IDs documented in domain code.
