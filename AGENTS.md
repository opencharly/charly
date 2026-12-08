# OpenCharly charly core — agent rules

**The org-wide rulebook comes first and applies here in full.** It is the umbrella
`AGENTS.md` in [opencharly/opencharly](https://github.com/opencharly/opencharly/blob/main/AGENTS.md):
C0 Skills first and its Skill Dispatcher, Candyboxing, RDD, ADE, SDD, C1–C12,
Disposable-Only Autonomy, Hard Cutover, the Acceptance checklist, landing, and AI
attribution. Read it before acting. This file adds only the rules specific to the charly
core — the Go kernel / plugin host in this repository — and does not restate the umbrella's.
History is the default branch's `git log`: one squash commit per pull request, carrying its
title and body, at its CalVer tag.

## C0 for the core

Load these skills, in addition to every row the umbrella dispatcher selects, before
touching the matching code:

| Trigger | Skill(s) to load |
|---|---|
| Go source work (adding/modifying `charly` commands) | `/charly-internals:go` |
| Go code quality / `golangci-lint` / `dupl` / `.golangci.yml` | `/charly-internals:go-quality`, `/charly-internals:engineering-rules` |
| `spec/schema/*.cue` / `charly task cue-gen` / `cue_types_gen.go` / SDD | `/charly-internals:go`, `/charly-internals:plugin` |
| Plugin authoring / the plugin SDK / `compiled_plugins:` / host seams | `/charly-internals:plugin` |
| IR / InstallPlan / EmitTarget / OCITarget | `/charly-internals:install-plan` |
| `charly box build` / `charly box generate` / Containerfile | `/charly-build:build`, `/charly-build:generate`, `/charly-internals:generate-source` |
| `charly box validate` / schema error | `/charly-build:validate` |
| `charly migrate` / CalVer schema version | `/charly-build:migrate` |
| Egress config validation | `/charly-internals:egress` |
| OCI labels / capabilities contract | `/charly-internals:capabilities` |
| VmSpec / libvirt / cloud-init / OVMF internals | `/charly-internals:vm-spec` |

## DESIGN.md is the contract's subject

The umbrella rulebook says how to work; `DESIGN.md` says what must be true when the work is
done — the contract's requirements, its invariants, and the data shapes every repo shares.
Read it before designing anything here: before adding a field, a shape or a mechanism, grep
the contract for it and read the row that governs the area. **Conformance to the rulebook
with a violation of `DESIGN.md` is not a pass.** When the two disagree, the disagreement is
a defect in one of them: fix the one that is wrong, in the open, and say so.
`spec/schema/*.cue` is the machine-readable projection of `DESIGN.md`, and `DESIGN.cue` is
its schema; where the prose and the CUE differ, the CUE is what the tooling enforces and the
difference is a defect to resolve — never a licence to pick whichever is convenient.

For this core the consequence is concrete: `charly` is a generic plugin host, so **core
never grows a per-kind branch that `DESIGN.md` places in a plugin.** The boundary law below
states the placement in principle; `DESIGN.md` is where each kind's placement is written
down, and a branch added here that the contract assigns to a plugin is a contract violation
whatever the boundary law's shorthand suggests.

## The kernel/plugin boundary law

Core is a generic plugin host. It owns only plugin loading, prescan/dispatch (including the
per-node kind-decode registry resolve + provider invoke a plugin's Materializer seam calls
back into — the fold/not-found POLICY itself is a plugin), provider transport, and the
reverse-channel broker. Concrete kinds, schemas, validation, resolution, build, deploy, and
check behavior belong in plugin candies or SDK kits. A concrete-kind need creates a plugin;
a cross-plugin need creates a generic host seam.

Core imports only permitted contract surfaces, gains no kind-word switches or per-kind
maps, and never adds or grows alias files. *Detail (placement, transport, concurrency,
generated artifacts, egress):* `/charly-internals:plugin` — mandatory when dispatched.

## SDD in the core

The CUE schema (`spec/schema/*.cue`) is the single source for authored and wire types. Go
types are generated with `charly task cue-gen` (`cue exp gengotypes` →
`cue_types_gen.go`); never hand-transcribe a schema-shaped wire struct. Clean regeneration
is a no-op; any generation exception requires RCA and a live schema spike. *Detail:*
`/charly-internals:go`.

`charly/plugins_refs_generated.go` is generated as well, from the corpus at each plugin
repo's default-branch HEAD. That corpus is a source this checkout does not pin, so
`scripts/check-generated-clean.sh` RESTORES the file when a build regenerates it
differently — a stale committed index therefore changes only by a commit that carries the
generator's own output, never by a build.

## C10 and the core Go gate

- Build the CalVer-stamped, worktree-local binary with `scripts/bootstrap-charly.sh`, invoke
  it through that worktree's `bin/`, confirm `bin/charly version` and dependency/gitlink
  consistency, and never install it as a shared binary.
- The core gate is `go test ./...` and `go vet ./...` from `charly/`, then the C10 build
  above. Never run bare module-wide Go commands from the superproject.
- Runtime OS dependencies belong in the charly candy's `packaging:` section
  (`packaging/charly.yml`). Repository maintenance is the `kind: task` surface in
  `charly.yml`, run via `charly task <name>`.
- A workflow that runs `go` on the fleet declares the fleet's `GOPROXY`. The fleet's egress
  cannot reach `proxy.golang.org`, so a host with a cold module cache fails the build with
  `403 Forbidden`; `ci.yml` and `pin-currency.yml` declare `GOPROXY: https://goproxy.io,direct`,
  and `release-binary.yml` the pipe form, so `go.sum` and the checksum database verify every
  module's content.

*Detail:* `/charly-internals:go`.

## The pin-currency control

This repo's `box/*` gitlinks are pins, and a pin that is never advanced drifts. The
control that keeps them honest is `charly task pin-current`, run by
`.github/workflows/pin-currency.yml` on every PR that touches the pin surface.

- **What it asks.** Whether every `box/*` gitlink is at the **tip of the branch** its
  own `.gitmodules` entry declares — the branch each path's intent names — and it
  FAILS on a pin that is behind. There is no neglect bound and no age: a pin behind its
  branch fails whether it has been behind for a minute or a month.
- **It consults no tag.** Currency is a branch question: the served tip of the
  declared branch, never a release tag. A tag marks a merge; it says nothing about the
  branch tip a consumer's gitlink should record.
- **The only sanctioned advance is `charly task ff`** (the `pins` task with
  `MODE=ff`). It fast-forwards every pin this repo declares to the tip the remote
  serves for that branch — it rolls the checkouts that exist and stages their
  gitlinks, and it does not commit. Never hand-pin a gitlink, never check out a branch
  to "catch up", never write the SHA into the index by hand; a hand-pin cannot be
  judged and is therefore a failure.
- **A pin that is behind and REPORTED is a failure.** The control's message IS the
  answer: it names the pins that are not at their branch's tip, and a behind pin turns
  the control red. `charly task ff` is the remedy.
- **The verb's MODE is a closed set, and only one mode writes.** `charly task pins`
  takes `MODE` (`status|ff|verify|currency`): `ff` fast-forwards EVERY pin this repo
  declares and does not commit, while `status`, `verify` and `currency` only read.
  `pin-current` is the thin wrapper that selects `MODE=currency`, and `ff` selects
  `MODE=ff`; both exist so the mode choice is made once.
- **The control is proved in-repo AND at the producer.** `scripts/check-pin-current.sh`
  (run by the `pin-current-proof` task, by a step of the `check-task` bed and by the
  `pin-currency` workflow) proves THIS repo's SHIPPED wiring: it EXTRACTS the
  `pins`/`pin-current` entities from `charly.yml`, asserts the wrapper carries
  `MODE=currency` and NO `STALE_AFTER`, then shows a behind pin FAILING with the remedy
  named and the same pin at the served tip passing. The MECHANISM — `MODE=ff`
  fast-forwards, `currency` fails on a behind pin — is proved by the `git-submodules`
  verb's own tests in `opencharly/plugin-task`, which owns the verb.

*Detail:* the umbrella `AGENTS.md` Part II #3 (pins are gitlinks; producer-first; a pin's
state is `cur`/`behind`/`blocked-by`/`not-on-the-served-line`).

## Core key rules

- One `charly.yml` generic kind-container uses lowercase hyphenated names and shape-based
  routing; top-level names are unique within a document.
- `candy:` is the sole image/layer kind; `base:` or `from:` makes an image.
- Runtime plugins stamp only usable committed source provenance; failures remain errors at
  their source.
- Strict CLI commands and idempotent internal reconciliation are separate contracts.

## Where things are documented

- The map of the documents in the umbrella `README.md` — every org-level document, what it is
  for and what it owns: the rulebook, the architecture, the hive spec, the words, the why.
- `README.md` and current subsystem docs — present behavior and user guidance.
- The opencharly/marketplace repo — every skill and the full skill index.
- [opencharly.ai](https://opencharly.ai) — generated from these sources by
  `charly docs generate` at the charly commit the docs repo pins; never hand-edit a
  generated page.
- `git log` — history: each squash commit carries its pull request's body, at its CalVer tag.
