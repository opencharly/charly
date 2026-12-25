# Sandbox temp limits and plugin resolution on a dev host

## The `/tmp` caps

Some dev hosts (a sandboxed runner, a small tmpfs `/tmp`) cap writes to the system temp dir at
a few tens of MB per command, regardless of the free space `df` reports. Go builds and
golangci-lint routinely exceed that, and the failures look like tool bugs ("disk quota
exceeded", "parallel golangci-lint is running") — they are environmental, not code defects.
Beyond the per-command cap, the sandbox also caps TOTAL `/tmp` usage at ~80% of the tmpfs.

## Point `TMPDIR` and `GOTMPDIR` at one short on-disk directory per job

```bash
mkdir -p /var/tmp/g<2 chars>
export TMPDIR=/var/tmp/g<2 chars> GOTMPDIR=/var/tmp/g<2 chars>
```

- **On disk**, because the system temp dir is commonly a RAM-backed tmpfs: Go's build work
  (`GOTMPDIR`), podman's image copies and npm's compile cache (`TMPDIR`) are gigabytes of
  memory there.
- **Short**, because both carry UNIX sockets and `sun_path` caps a socket path at 107 bytes:
  a plugin program of a release serves at `$TMPDIR/plugin<random digits>`, and `t.TempDir()` roots under
  `$GOTMPDIR` when it is set (`$TMPDIR` otherwise), where socket tests bind. The digit count
  varies, so a path near the budget fails intermittently — the same directory passes, then
  fails, unchanged.
- **One directory for each job that runs at the same time**, because golangci-lint's lock lives at
  `$TMPDIR/golangci-lint.lock` and two jobs on one `TMPDIR` collide on it.
- **The one exception to "on disk": a test that binds a unix socket holds a short base of its own**, because `t.TempDir()`
  includes the test's own name: a socket under it can exceed the 107-byte `sun_path` limit even
  with a short `TMPDIR` and `GOTMPDIR`. The test creates a short temporary base
  (`os.MkdirTemp("/tmp", ...)`, removed by `t.Cleanup`) and sets `TMPDIR` to it; skipping on the
  condition hides the behaviour the test proves.

## How each failure presents

- golangci-lint v2 reports a missing `TMPDIR` directory (the lock open fails with ENOENT) as
  "parallel golangci-lint is running" — a false positive, not a real parallel run. Create the
  directory first (`/charly-internals:go-quality`).
- A socket path over budget makes `bind` return `invalid argument`, and a charly that starts plugin servers, such as the umbrella's, reports
  `Unrecognized remote plugin message` / `Failed to read any lines from plugin's stdout`,
  blaming architecture, libraries or permissions — none of which is the cause.
- **The Bash tool's output capture dies at the cumulative cap.** Every command that writes to
  stdout/stderr exits 1 with no output, `python3` exits 120 (Python's "failed to flush stdout
  at shutdown" code), while no-output commands (`true`, `echo x > /dev/null`) still succeed;
  the underlying error is `write error: Disk quota exceeded`. Remove your own temp directories
  from the system temp dir to drop usage below the cap, and keep `TMPDIR`/`GOTMPDIR` on disk so
  they do not accumulate there again. A session restart resets the quota.

## The pre-commit gate's own temp dirs

The umbrella's `.claude/hooks/pre-commit-gate.sh` (the staged-Go-lint discipline backstop) redirects its own
lint temp dirs to `~/.cache/charly-gate-lint/` and creates the TMPDIR/GOTMPDIR subdirs, so it
is unaffected by the cap wherever it runs. Every supported harness that roots in the umbrella
binds it (`/charly-internals:harness`), so the staged-Go-lint smoke runs at commit time; the
rules above still apply for anything the hook does not cover.

## Which program serves a command: `CHARLY_PLUGIN_DIR` and `CHARLY_PLUGIN_ONLY`

A plugin directory holds the programs of plugins. Beside each program lies a `<name>.providers` file with the
words it serves, one `<class>:<word>` on a line. charly searches `$CHARLY_PLUGIN_DIR` first and then
`/usr/lib/charly/plugins`, which the operating system's package fills. A command that no directory names is
unknown: charly does not read the project for one.

The package's directory is searched only by the installed charly. A binary you built leaves it out, so it needs
`CHARLY_PLUGIN_DIR`. The latest release has the programs with their `.providers` files in
`charly-plugins-linux-<arch>.tar.gz`. `CHARLY_PLUGIN_ONLY=1` leaves the package's directory out for the installed
charly too; any other value does nothing.

## A check bed whose guest runs the build under test

A worktree build stamps a version no release tag names, and a nested `charly` in a guest fetches
`github.com/opencharly/charly` at that version. Such a bed delivers the committed checkout into the guest
and writes `CHARLY_REPO_OVERRIDE` where the guest reads it (`check-local-vm`, step
`guest-project-delivered`). The binary of this tree has no `check`, so it runs none.

## A form the change itself teaches is authored after the release

The required `validate / config` check runs `charly box validate` with a released `charly`, the latest
or the one that the repository's variable `CONFIG_CHARLY_VERSION` names, not the pull request's build. An authored form that a change's own schema adds is written into
`charly.yml` by a second pull request, after the release the first one makes.
