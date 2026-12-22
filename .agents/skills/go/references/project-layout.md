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
├── candy/<name>/                  # Layer directories
├── marketplace/                   # Git submodule (opencharly/marketplace)
├── docs/                          # Git submodule (opencharly/docs)
└── templates/                     # supervisord.header.conf (init.supervisord.header_file)
```

`box/<distro>` entries are this repo's submodules, each rooted at its `distro-<distro>` repo.
The contract modules (`github.com/opencharly/sdk`, `github.com/opencharly/spec`) are NOT
submodules: they resolve from the module proxy at the pinned require version in every `go.mod`.
Clone with `--recurse-submodules`, or run `git submodule update --init` after a plain clone.

## The Go module

- `charly/go.mod` states the Go version and the module path.
- `github.com/opencharly/spec` holds the contract and `github.com/opencharly/sdk` what a plugin is built with. Both
  are required at their newest release, with no `replace`.
- Core imports only the permitted contract surfaces (the boundary law in `AGENTS.md`); the
  compiler enforces the import-purity test (`charly/import_purity_test.go`).

## Intermediate images and the build cache

`charly box build` auto-generates intermediate images (e.g.
`ghcr.io/opencharly/charly-fedora-2-dbus-nodejs`) that aggregate the `charly` layer plus
common layers for cache reuse across many downstream images. They are aggressively
podman-cached: updating `bin/charly` invalidates the COPY step inside the intermediate, but an
existing local tag can be reused without re-running the build chain. The ONE action that forces
fresh binary propagation after a rebuild is the entry file's error-table row; this file carries
only the mechanism.
