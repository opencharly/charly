# Project layout, module and build artifacts

## The repository tree

```
project/
├── bin/charly                     # Built by `scripts/bootstrap-charly.sh` (gitignored)
├── charly/                        # Go module (Kong CLI, go-containerregistry)
│   ├── charly.yml                 # The plugins a build puts into the binary
│   └── builtin/                   # Generated: what the binary carries of each of them
├── .build/                        # Generated Containerfiles (gitignored)
├── charly.yml                     # Image definitions + the kind:task maintenance surface
├── scripts/bootstrap-charly.sh    # The ONE non-charly entrypoint (builds bin/charly)
├── go.work                        # Generated: the workspace with its one member, charly/
├── packaging/charly.yml           # What the package of each distribution is built from
├── box/<distro>/                  # Git submodules, each the repository distro-<distro>
├── check/                         # Projects the checks use
└── templates/                     # supervisord.header.conf (init.supervisord.header_file)
```

The contract modules (`github.com/opencharly/sdk`, `github.com/opencharly/spec`) are NOT
submodules: they resolve from the module proxy at the pinned require version in every `go.mod`.
Clone with `--recurse-submodules`, or run `git submodule update --init` after a plain clone.

## The Go module

- `charly/go.mod` states the Go version and the module path.
- `github.com/opencharly/spec` holds the contract and `github.com/opencharly/sdk` what a plugin is built with. Both
  are required at their newest release, with no `replace`.
- Core imports only the permitted contract surfaces (the boundary law in `AGENTS.md`), which
  `charly/import_purity_test.go` holds.

## Intermediate images and the build cache

`charly box build` auto-generates intermediate images (e.g.
`ghcr.io/opencharly/charly-fedora-2-dbus-nodejs`) that aggregate the `charly` layer plus
common layers for cache reuse across many downstream images. They are aggressively
podman-cached: updating `bin/charly` invalidates the COPY step inside the intermediate, but an
existing local tag can be reused without re-running the build chain. The ONE action that forces
a fresh binary into them is in the table *When it goes wrong* of `SKILL.md`. `podman images` lists them, and the
`FROM` line of `.build/<box>/Containerfile` names the one a box starts from.
