# Project layout, module and build artifacts

## The repository tree

```
project/
├── bin/charly                     # Built by `scripts/bootstrap-charly.sh` (gitignored)
├── charly/                        # Go module (Kong CLI, go-containerregistry)
│   └── charly.yml                 # The binary's embedded default config (//go:embed,
│                                  # embed_defaults.go): distro/builder/init/resource
│                                  # build vocabulary + the sidecar: template library,
│                                  # parsed by the SAME unified loader as a project
│                                  # charly.yml; a project ships none of it.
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

- Go version: 1.26.8 (the `go` directive of `charly/go.mod`)
- Module path: `charly/go.mod`
- Key dependencies: `kong` (CLI), `go-containerregistry` (OCI), `github.com/opencharly/sdk` and
  `github.com/opencharly/spec` (the contract modules, at the shared pinned versions; no
  `replace`). `go-keyring` is NOT a core dependency: it links only into the out-of-process
  `candy/plugin-secrets` plugin.
- Core imports only the permitted contract surfaces (the boundary law in `AGENTS.md`); the
  compiler enforces the import-purity test (`charly/import_purity_test.go`).

## The embedded default config

`charly/charly.yml` is `//go:embed`ded and parsed by the same unified loader as a project
`charly.yml`; it supplies the distro/builder/init/resource build vocabulary and the sidecar
template library. It is schema-validated at load time against the spec schema
(`TestEmbeddedDefaults_SchemaConformance`), and `TestEmbeddedDefaults_SameLoaderPath` proves
the embed flows through the identical loader core.

## Intermediate images and the build cache

`charly box build` auto-generates intermediate images (e.g.
`ghcr.io/opencharly/charly-fedora-2-dbus-nodejs`) that aggregate the `charly` layer plus
common layers for cache reuse across many downstream images. They are aggressively
podman-cached: updating `bin/charly` invalidates the COPY step inside the intermediate, but an
existing local tag can be reused without re-running the build chain. The ONE action that forces
fresh binary propagation after a rebuild is the entry file's error-table row; this file carries
only the mechanism.
