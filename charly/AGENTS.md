# charly/ — signpost (not the rule-set)

You are in the **Go CLI** source for `charly`.

**Load these skills FIRST (C0):**

- `/charly-internals:go` — source structure, building the `charly` binary, running
  tests, adding/modifying commands.
- `/charly-internals:install-plan` — the InstallPlan IR + EmitTarget /
  OCITarget pipeline, and the Go files that implement it (the current file map
  lives in the skill).
- `/charly-internals:capabilities` — the OCI-label capability contract.
- `/charly-internals:generate-source` — what `charly box generate` emits.
- Plus the renderer skills (`/charly-internals:vm-spec`, `cloud-init-renderer`,
  `libvirt-renderer`, `ovmf`) when touching VM/cloud-init code.

**Authoritative rules live in the repo-root `AGENTS.md`** (one level up). C0–C12,
the hard-cutover policy, AI attribution, and the git-workflow are defined
there — this file only signposts and restates no rule. Go changes are C8/C9/C11
gated: `go build`/`go test` are cheap smoke, NOT the acceptance gate; the gate
is a live `charly check run <bed>` on a `disposable: true` target. History is
this repo's `git log`: one squash commit per pull request, at its CalVer tag.
