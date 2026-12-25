# The repository and what a build makes

```
bin/charly                    built by scripts/bootstrap-charly.sh, not committed
charly/                       the Go module
charly/charly.yml             the build vocabulary, for tests and tools/golden-compile
charly.yml                    candies, VMs, check deployments and the maintenance tasks
packaging/charly.yml          the package of charly itself
check/                        check deployments
box/<distro>/                 submodules, each the repository distro-<distro>
scripts/                      the build script, the version stamp and checks
tools/                        Go modules of their own, and the candy generate-packages
PROGRAM/                      records of a finished program of work
templates/                    the header of the supervisord configuration
```

- **`sdk` and `spec` are not submodules.** They come from the Go module proxy at the version in `charly/go.mod`,
  without `replace`. The Go version is the `go` line of the same file.
- **Core imports `spec`, and of `sdk` only what `charly/import_purity_test.go` lists.**

## The build vocabulary

`charly/charly.yml` holds how to build: distributions, builders and init systems. It is not part of the binary.
Tests and `tools/golden-compile` read it.

**An install cell sets up the repositories of a section even when the section names no package.** Such a section
installs nothing and refreshes the package lists: `pacman -Sy --noconfirm` for `pac`, `apt-get update` for `deb`,
nothing for `rpm`. An empty `pacman -Syu` would upgrade the whole system.
`TestPackageInstallRenderWithPackagesIsUnchanged` compares the cells that have packages with
`charly/testdata/package_install_render.golden`. Rewrite that file with `-update-package-install-golden`, and only
for a change you mean.

## Intermediate images

`charly box build` makes intermediate images that hold the layers several boxes share. An existing one is used
again without a build, so a new `bin/charly` may not reach a box; `SKILL.md`, "When it goes wrong", says what to do then.
