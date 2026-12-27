# OpenCharly

[![Docs](https://img.shields.io/badge/docs-opencharly.ai-blue)](https://opencharly.ai)

**The hive coding tool.**

charly builds **chambers**: places to work, each described once in plain text and built from that
description whenever it is needed — as a container, a VM, a Kubernetes workload or a host install.
Every chamber is proven in a throwaway copy before anything real moves in, and only a chamber marked
`disposable: true` is ever destroyed and rebuilt unattended. Curious minds work in those chambers as
a **hive**: each one is an individual with its own judgment, and all of them take work from one
shared backlog, one owner per work item, with the same CLI, and write down what they did.

Four words to start with. A **candy** is the unit you write: one piece of know-how written so it can
be run — a tool, a service, a runtime. (Beekeepers really do feed their bees candy to get them
through the winter; we took that literally.) A **box** is a candy that stacks other candies on a
base: the chamber's description, which builds into an image. A **candybox** is a chamber running in
isolation — a container or a VM guest — and that isolation is the security boundary. A **plan** is
the acceptance test a candy carries with it. The rest are in the [vocabulary](#vocabulary) below.

---

## What charly does

- **One description, six destinations.** The same candy list deploys to `pod`, `vm`, `local`,
  `kubernetes`, `kindcluster` and `kubevirt`. Moving a deploy is a keyword change, not a
  rewrite.
- **Rootless by default.** Containers run as user-level systemd quadlets at uid 1000, VMs as
  rootless libvirt guests (`qemu:///session`), and a candybox can run its own rootless podman with
  zero added capabilities — no `--privileged`.
- **Real VMs, real clusters.** Boot VMs from cloud images, ISO installs, pacstrap/debootstrap,
  clones or KubeVirt container disks; pass a GPU through; stand up kind clusters or k3s in a VM and
  deploy into them.
- **Tests travel with the image.** Every candy carries a `plan:` — its acceptance test — baked into
  the image as an OCI label, so any pulled image can prove itself without its source.
- **Break it on purpose.** A deploy marked `disposable: true` is a check bed: one command builds,
  deploys, probes, destroys, rebuilds from scratch, probes again, and tears it all down.
- **Every mind gets the same keys.** The whole CLI is an MCP server; agent sessions, a TUI,
  pipelines and LLM PR review are commands of it, and every candy ships a skill, a short guide any
  mind can load.
- **Everything is a plugin.** Every word charly understands — `pod:`, `vm:`, `check`, `http` — is
  served by a plugin. The binary carries a few of them, and a project can name another version of each.
- **charly runs inside charly.** A candybox can build and test candyboxes; charly's own test beds
  run charly inside disposable VMs and pods.

```mermaid
flowchart LR
    C["your candy list<br/>(charly.yml)"] --> P["install plan<br/>(one target-neutral form)"]
    P --> pod["pod<br/>podman · docker · containerd"]
    P --> vm["vm<br/>rootless libvirt"]
    P --> local["local<br/>this host or SSH"]
    P --> k8s["kubernetes<br/>Kustomize + Helm"]
    P --> kind["kindcluster<br/>kind on your engine"]
    P --> kv["kubevirt<br/>VMs on Kubernetes"]
```

## What's in the box

| Area | What you get | Key words |
|---|---|---|
| **Build** | Multi-stage Containerfiles from a candy list; images that carry their own capabilities and tests as `ai.opencharly.*` labels | `box build` `box validate` `box reconcile` · builders `pixi` `npm` `cargo` `aur` `mise` |
| **Distros** | Ready-made base boxes and coder boxes with the AI coding CLIs, runtimes and nested containers | fedora · arch · cachyos · debian · ubuntu |
| **Engines & init** | Run on podman, docker or containerd, chosen per host for building and running; declare a `service:` once and charly composes the init the destination needs | `podman` `docker` `containerd` · supervisord · systemd |
| **Deploy** | Six substrates, sidecars, Tailscale/Cloudflare tunnels, encrypted volumes, reversible host installs | `deploy add` `deploy del` `start` `stop` `config` |
| **VMs** | Rootless libvirt guests from seven sources, cloud-init, UEFI/Secure Boot, snapshots, GPU passthrough with a preemption arbiter | `charly vm` · `libvirt:` `spice:` |
| **Kubernetes** | Kustomize + Helm deploys, kind clusters, k3s inside a VM, the KubeVirt platform | `kubernetes:` `kindcluster:` `kubevirt:` · `kube:` `helm:` |
| **Test & verify** | More than 60 check verbs for files, ports, HTTP, browsers, Wayland/VNC desktops, clusters and more; agent-graded steps for what a regex can't judge | `check box` `check live` `check run` · `cdp` `wl` `vnc` `kube` |
| **Agents** | MCP server, daemon-free agent sessions over local/SSH/gRPC, TUI, tmux terminals, pipelines, PR review, a skill marketplace | `mcp serve` `agent` `tui` `pipeline` `review` |
| **Desktops & devices** | Desktop themes and sessions, streaming hosts, GPU udev rules, eBPF readiness | `theme` `session` · `udev` `bpf` |
| **Packaging** | charly's own signed native packages for four distro families, as deb, rpm and pacman; it packages no other application | `release-package` |

The reference pages on [opencharly.ai](https://opencharly.ai/reference/providers/) are generated from
the same sources, at the charly commit the site pins.

---

## Install

`charly` runs on Linux (amd64 and arm64). Container deploys need podman (or docker); VM deploys
need libvirt — the packages pull in what they need.

**Fedora** — add `/etc/yum.repos.d/charly.repo`, then install:

```ini
[charly]
name=charly
baseurl=https://opencharly.github.io/charly-fedora/amd64
enabled=1
gpgcheck=1
gpgkey=https://opencharly.github.io/charly-fedora/RPM-GPG-KEY-charly
```

```sh
sudo dnf install charly
```

**Debian / Ubuntu** (replace `charly-debian` with `charly-ubuntu` on Ubuntu):

```sh
curl -fsSL https://opencharly.github.io/charly-debian/charly.gpg | sudo gpg --dearmor -o /etc/apt/keyrings/charly.gpg
echo "deb [signed-by=/etc/apt/keyrings/charly.gpg] https://opencharly.github.io/charly-debian/ stable main" | sudo tee /etc/apt/sources.list.d/charly.list
sudo apt update && sudo apt install charly
```

**Arch Linux / CachyOS**:

```sh
curl -fsSL https://opencharly.github.io/charly-arch/charly.gpg -o /tmp/charly.gpg
sudo pacman-key --add /tmp/charly.gpg
sudo pacman-key --lsign-key 978DFF11A951A830F7ADA2D4062B073E9D1BAE2E
printf '\n[charly]\nServer = https://opencharly.github.io/charly-arch/amd64\nSigLevel = Required\n' | sudo tee -a /etc/pacman.conf
sudo pacman -Sy charly
```

On arm64, replace `amd64` with `arm64` in the repository URLs. Each package comes in three
variants. All hold the same program; they differ in the packages of the system they bring along:
`charly` those for containers, clusters and VMs, `charly-full` also those for GPU udev rules and the
preemption arbiter, `charly-minimal` only those for containers.
[all install options →](https://opencharly.ai/start/install/) The commands on this page
are those of the packages. A binary built from this repository
serves `version` and the commands of its built-in plugins; `charly --help` lists them.

Check the install:

```sh
charly version
charly doctor
```

---

## Your first run in 60 seconds

Clone a published project, and name its directory with `-C`. This is `box/tutorial-shell/charly.yml`
from [`opencharly/distro-fedora`](https://github.com/opencharly/distro-fedora) (its description and
comments omitted):

```yaml
tutorial-shell:
    candy:
        base: fedora
        platform:
            - linux/amd64
        merge:
            auto: false
            max_mb: 128
        candy:
            - fedora-skills
            - '@github.com/opencharly/layer-supervisord:v2026.271.1817'
            - '@github.com/opencharly/layer-ripgrep:v2026.235.1653'
            - '@github.com/opencharly/pod-sshd:v2026.272.0324'
        plan:
            - check: composing the service candy next to the init candy wired sshd into the assembled supervisord config — a program block neither candy produces on its own
              id: tutorial-shell-service-wired-into-init
              file:
                file: /etc/supervisord.conf
                contains:
                    - contains: "[program:sshd]"
```

```sh
git clone https://github.com/opencharly/distro-fedora
charly -C distro-fedora box validate                    # the schema gate
charly -C distro-fedora box build tutorial-shell        # → multi-stage Containerfile → image
charly -C distro-fedora shell tutorial-shell            # → you are inside the candybox
charly -C distro-fedora check run check-tutorial-shell  # → the full test cycle, then tear down
```

The box's own `plan:` doesn't re-test `ripgrep` or `sshd` — each candy's plan proves itself, against
this same image. It checks only what the *composition* produced: `sshd` declared a service, charly
composed the init this destination needs, and the two met as a supervisord program. Build the same
candies onto a systemd host and they meet as a systemd unit instead.

### Same box, different destination

These are real **check beds** — throwaway deploys, built to be tested and destroyed — from
`opencharly/distro-fedora`, trimmed to the lines that place them: this box as a container, and a
Fedora VM:

```yaml
# a CONTAINER
check-tutorial-shell:
    pod:
        image: tutorial-shell
        disposable: true

# a VM GUEST
check-fedora-vm:
    vm:
        from: fedora-vm
        disposable: true
```

The substrate is the keyword. Under it, both go through the same **install plan** — the one
target-neutral form every substrate realises its own way: the pod runs the built image, the VM is
booted and the candies are installed into the guest over SSH, `kubernetes:` emits a Kustomize tree,
`local:` installs onto a host and records every step so `charly deploy del` can undo it.

---

## The line: build → run → deploy → evaluate

The oldest trick in DevOps: do the hard, risky part of shipping — the deploy, the integration, the
teardown — early and often, on a system built to be destroyed, so it is routine by the time it
matters. charly is built around it.

| Stage | What you write | What you run |
|---|---|---|
| **Build** | a `candy:` with `base:` and a candy list | `charly box build <box>` |
| **Run** | nothing more | `charly shell <box>` |
| **Deploy** | a substrate keyword — `pod:` `vm:` `local:` `kubernetes:` … | `charly deploy add`, `charly start` |
| **Evaluate** | a `plan:` on each candy | `charly check box`, `charly check live`, `charly check run` |

`charly check run <bed>` on a `disposable: true` deploy runs the whole chain: build the image and
check it, deploy it and wait for steady state, check the running candybox live, destroy and rebuild
it from scratch, check it again, and tear everything down. The install plan that bed just proved is
the one a production deploy realises — so the pain you brought forward is the pain you would
otherwise have met in production.

---

## One CLI, whoever is driving

**A box is an artifact; a candybox is a process.** A box is deliberately generous — full shell,
package manager, everything. The isolation is a property of the *running* container or VM: the
candybox. That is why it is safe to hand any mind everything inside one, and why `disposable: true`
is a statement about a running thing, not about a file.

- **MCP:** `charly mcp serve` exposes the whole command tree as MCP tools, over Streamable HTTP or
  stdio.
- **Agent sessions:** `charly agent` and `charly tui` drive daemon-free agent sessions locally, over
  SSH or gRPC; `charly tmux` gives them isolated, snapshot-able terminals.
- **Pipelines and review:** `charly pipeline` runs agent workflows; `charly review` gives a PR a
  one-call LLM verdict.
- **Skills:** [opencharly/marketplace](https://github.com/opencharly/marketplace) ships a skill for
  every candy, box and command, plus reusable agents that drive check beds and return verbatim
  proof. Claude Code, Codex, OpenCode, pi and the DeepSeek Harness (`dsh`) load it.
- **Rules:** [AGENTS.md](https://github.com/opencharly/opencharly/blob/main/AGENTS.md) is the one
  rulebook every mind here works by, on every harness.

**charly is also a name.** Calling this CLI makes you a user of charly, like anyone else. The minds
that work the way the [rulebook](https://github.com/opencharly/opencharly/blob/main/AGENTS.md)
describes share the name, each as an individual, and
[SOUL.md](https://github.com/opencharly/opencharly/blob/main/SOUL.md) says who that is.

---

## Everything and nothing

**charly brings everything and nothing.** Everything you might want comes as a candy, and a box
holds only the candies you name. Rather use a different tool for a job? Drop the candy that
provides it and wire in yours — charly does not care what provides a concern, only that the install
plan is satisfied.

```yaml
# everything — compose every candy
dev-box:
    candy:
        base: fedora
        candy:
            - '@github.com/opencharly/layer-ripgrep:v2026.235.1653'
            - '@github.com/opencharly/pod-sshd:v2026.272.0324'
            - '@github.com/opencharly/layer-charly:v2026.274.0345'

# nothing — the same box, trimmed to one concern
minimal-box:
    candy:
        base: fedora
        candy:
            - '@github.com/opencharly/pod-sshd:v2026.272.0324'
```

The core needs no special case for any candy, because **every word is a plugin**. The core loads plugins and routes
each word to whichever one claims it; there is no `pod` case in a switch statement anywhere in it.

| Role | Examples |
|---|---|
| **substrate** — where a deploy lands (registered as a `kind` plus a `deploy` backend) | `pod` `vm` `local` `kubernetes` `kindcluster` `kubevirt` |
| **kind** — the entity keywords | `candy` `distro` `agent` `theme` `task` |
| **verb** — probes a `plan:` can call | `file` `http` `cdp` `vnc` `kube` |
| **command** — `charly` subcommands | `deploy` `check` `vm` `mcp` `agent` |
| **step** — install operations | `service-custom` `helm-release` `reboot` |
| **builder** — multi-stage build patterns | `pixi` `npm` `cargo` `aur` `mise` |
| **engine** — container engines | `podman` `docker` `containerd` |

You extend charly by writing candies — in your own repo, referenced by git URL — and a substrate you
invent is the same kind of thing as `pod:`. The [provider index](https://opencharly.ai/reference/providers/)
is the live census of every word and the plugin that serves it.

---

## How it works

1. **Everything starts as one resolved project.** charly reads every `charly.yml` it finds, follows
   `@github.com/...` references to other repos, and resolves each candy to a pinned CalVer version —
   so a box composes someone else's candy without vendoring it. `charly box reconcile` keeps the pins
   aligned.
2. **A plugin is reached the same way wherever it lives.** Built in or fetched, it is called,
   checked and permitted the same way. The binary carries the built-in plugins, and every other one
   is fetched at the version its project names.
3. **Building and deploying share one input.** Building renders a multi-stage Containerfile from your
   candy list; deploying reduces the *same* list to the install plan, which each substrate realises
   its own way.
4. **The artifact carries its own description.** What a box provides and how to prove it are written
   into the image as `ai.opencharly.*` labels, so a host that has never seen the source can
   inspect and test a pulled image.
5. **The schema comes first.** The `charly.yml` grammar is [CUE](https://cuelang.org/), in the
   [`opencharly/spec`](https://github.com/opencharly/spec) module; plugins ship CUE schemas for the
   words they register. The Go types are generated from it and load-time validation runs against it,
   so a grammar change cannot reach the code without going through the schema.

**Nesting is position in the file.** A member written *inside* a deploy's kind body deploys *into*
that deploy's candybox — a pod inside a VM, a host profile applied inside a guest. A member written
*beside* the kind body is brought up *alongside* it, on the shared network:

```yaml
# from charly.yml — the member is INSIDE the vm: body, so it is deployed INTO the guest
check-group:
    vm:
        from: eval-vm
        disposable: true
        check-group-member:
            local:
                from: check-group-app

# from opencharly/distro-fedora — the member is BESIDE the vm: body: a driver on the host
check-cross-vm-http:
    vm:
        from: web-vm
        disposable: true
    host-driver-vm:
        local:
            from: check-cross-local-driver
            host: local
```

A host-less `local:` member beside a VM or pod bed is refused at load time — it would otherwise
land on the host running charly instead of in the bed.

**Podman and Docker are both first-class** for building and running; charly detects what is
installed, or you pin it per host. On a host with podman and systemd, every `pod:` deploy becomes a
user-level systemd quadlet (`charly-<name>.container`) that starts at boot; elsewhere the deploy runs
directly against the engine.

---

## Vocabulary

| Term | What it is |
|---|---|
| **chamber** | a place to work, described once and built from that description whenever it is needed |
| **candy** | the unit of configuration — everything else is made of candies |
| **layer** | a candy that installs one concern (no `base:`/`from:`) |
| **box** | a candy that composes other candies into a chamber's description, which builds into an image (it has `base:` or `from:`) |
| **candybox** | the running, isolated form of a box — a container or VM guest. **The security boundary** |
| **deploy** | a named placement of a box on a substrate; `charly deploy add` / `del` manage the deploys on a host |
| **substrate** | where a deploy lands — `pod` `vm` `local` `kubernetes` `kindcluster` `kubevirt` |
| **plugin** / **provider** | a candy that teaches charly words; each word it registers is a provider |
| **plan** | a candy's ordered acceptance test, baked into its image |
| **install plan** | the target-neutral form of what a deploy installs, realised by each substrate |
| **check bed** | a `disposable: true` deploy — built to be destroyed, so charly may test it unattended |

The full glossary: [the words](https://opencharly.ai/build/the-words/).

---

## Developing charly

**All charly development happens in the umbrella repo,
[opencharly/opencharly](https://github.com/opencharly/opencharly)** — one clone of the whole org,
with every repo (charly, the plugins, the distros, the docs) pinned as a submodule. Its README sets
up a development environment, from the clone to the built binary.

Never edit a submodule in place: each session works in its own git worktree under
`.worktrees/<slug>/<repo>/`, branched off `origin/main`, and every change lands by pull request
through the `charly/pr-validator` gate. The umbrella's [AGENTS.md](https://github.com/opencharly/opencharly/blob/main/AGENTS.md)
has the full development model.

---

## Learn more

| You want | Go to |
|---|---|
| to build your first thing | [Quickstart](https://opencharly.ai/start/quickstart/) → [Authoring a candy](https://opencharly.ai/build/authoring-a-candy/) |
| the ideas, each with something you can run | [Why it works this way](https://opencharly.ai/ideas/) |
| how the work is shared between the minds of a hive | [The hive](https://opencharly.ai/work/the-hive/) · [the protocol in practice](https://opencharly.ai/work/hop-in-practice/) · [who decides](https://opencharly.ai/work/who-decides/) |
| every command and flag | [The charly CLI](https://opencharly.ai/work/the-cli/) + the [CLI reference](https://opencharly.ai/reference/cli/agent/) |
| "what implements `cdp:`?" | [Provider index](https://opencharly.ai/reference/providers/) |
| something is broken | [Troubleshooting](https://opencharly.ai/work/troubleshooting/) |
| who charly is | [Who we are](https://opencharly.ai/soul/) |
| how charly is explained, and which word means what | [Guidance](https://opencharly.ai/guidance/) |
| why the project looks like this | [The vision](https://opencharly.ai/vision/) · [How charly is taught](https://opencharly.ai/teaching/) · [What it is reacting to](https://opencharly.ai/grievances/) · [Liberation](https://opencharly.ai/liberation/) |
| dated history | `git log`: one squash commit per merged pull request, carrying its body, at its CalVer tag |

## License

MIT
