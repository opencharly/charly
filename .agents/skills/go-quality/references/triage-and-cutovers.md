# triage-and-cutovers — adversarial verification and the thematic fix cutovers

## Triage + adversarial verification (mandatory before any fix)

False positives auto-"fixed" become regressions. Every candidate finding is **adversarially
verified** — ≥3 skeptics, each prompted to REFUTE with a distinct lens (coincidence-not-dup /
legitimate-orchestration / no-sync-primitive-exists / idiomatic-ignore / would-break-surrounding-
idiom), **defaulting to refuted when uncertain**. Only majority-confirmed findings are fixed.

## Fixing — a handful of large thematic cutovers (NOT per-finding)

Group ALL confirmed findings into ~8 large cutovers, each fixing a whole homogeneous category
(tens-to-hundreds) as ONE atomic commit, C11-gated as a whole. Order low-risk/high-value →
higher-churn: dead-code → dupl(C4) → staticcheck → errcheck → idiom/quality → gocyclo →
agent-only rules. Cutovers land SEQUENTIALLY (one Go package — no concurrent mega-edits); the
EDITS within a cutover parallelize by file-cluster.

**`gocyclo` is a HEURISTIC — triage refactor-vs-nolint by SHAPE, never blanket-extract.**
Cyclomatic complexity scores a 60-case config `switch` identically to deeply-nested branching,
but the switch is trivially readable and extracting it just relocates the cases. So per function:
- **REFACTOR** a *sequential phase orchestrator / emitter* (a build pipeline, a Containerfile
  generator, a C11-sequence runner) — extract each cohesive phase into a named helper in the
  SAME file (behavior-preserving; byte-identical output for emitters). Genuinely clarifies.
- **`//nolint:gocyclo // <reason>`** a *flat cohesive* function — a config-key switch, a verb-set
  enumeration, a protocol decoder/state-machine, a sequential peer-validator, a diagnostic
  narrative — where artificial extraction HARMS readability. Each nolint carries a specific reason.
- When in doubt, nolint (zero-risk) over a risky extraction; a huge function (139) that can't
  reach the threshold by extraction alone gets the major phases extracted AND a residual nolint.

**`//nolint` shifts the cross-linter dedup — watch for unmasked findings (C1).** Adding
`//nolint:gocyclo` to a function that is also (silently) an `unparam`/`unusedparams` hit removes
the gocyclo report, so the configured run now surfaces the finding the dedup had hidden. Resolve
the unmasked finding in the SAME cutover (e.g. remove an always-constant param, or `//nolint:
unparam` a uniform-handler signature) — don't nolint-stack blindly.
