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

`DESIGN.md` and its schema `DESIGN.cue`, on the umbrella's `main`, are authoritative for what
must be true here; the umbrella `AGENTS.md` (its authority rule and C3) owns how to follow
them. Where code here, or the `spec` CUE it reads, differs from them, the code or the CUE is
what is wrong, and it is reimplemented to DESIGN (`/charly-internals:design`).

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
  `403 Forbidden`; `ci.yml` declares `GOPROXY: https://goproxy.io,direct`,
  and `release-binary.yml` the pipe form, so `go.sum` and the checksum database verify every
  module's content.

*Detail:* `/charly-internals:go`.

## The pin-currency control

Every pin of this repository — a `box/*` gitlink, a repository reference or a
`plugin-x@<release>` row, a module requirement on an `opencharly` module, a reusable workflow
reference — drifts when nothing advances it. The control that keeps them honest is the
org's D-REF-10 control, `scripts/check-pins.mjs` of the umbrella, which
`.github/workflows/pin-currency.yml` runs on every PR that touches the pin surface.

- **What it asks.** Whether every pin of this repository's tree is at its producer's newest
  release: a submodule at the tip of the branch its `.gitmodules` entry declares, a reference
  or a module requirement at the newest CalVer tag, a reusable workflow reference at a release
  or its producer's default branch. A change that edits this repository owes every pin, so a
  behind pin FAILS whether or not the change moved it; there is no exemption list, no
  neglect bound and no age.
- **It is never copied here.** The workflow checks the umbrella out and runs its script, so
  D-REF-10 has one owner.
- **The remedy is the advance, in the same pull request.** Move each pin the control names to
  its producer's newest release — for a `box/*` gitlink, the tip of the branch its
  `.gitmodules` entry declares. `charly task ff` (the `pins` task with `MODE=ff`) fast-forwards
  EVERY `box/*` gitlink this repository declares, which is the set a change that edits the
  repository owes, and does not commit. Never hand-pin a gitlink, never check
  out a branch to "catch up", never write the SHA into the index by hand: a hand-pin cannot be
  judged and is therefore a failure. Holding a pin below its producer's newest release is
  C5's workaround and D-REF-10's refusal: the failure is fixed at its owner.
- **The control is proved before it judges.** The job runs the control's `--self-test` first:
  a stale pin of each kind must be found and a current one must not.
- **`charly task pins` takes a closed `MODE`** (`status|ff|verify|currency`): `ff`
  fast-forwards EVERY pin this repo declares and does not commit, while `status`, `verify` and
  `currency` only read.

*Detail:* the umbrella `AGENTS.md` U3 (pins follow their branch) and
`/charly-internals:umbrella` (producer-first order and the pin states).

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
