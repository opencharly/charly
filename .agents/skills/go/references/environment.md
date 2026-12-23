# Sandbox temp limits, and a build under test on a dev host

## The `/tmp` caps

Some dev hosts (a sandboxed runner, a small tmpfs `/tmp`) cap writes to the system temp dir at
a few tens of MB per command, regardless of the free space `df` reports. Go builds and
golangci-lint routinely exceed that, and the failures look like tool bugs ("disk quota
exceeded", "parallel golangci-lint is running") — they are environmental, not code defects.
Beyond the per-command cap, the sandbox also caps TOTAL `/tmp` usage at ~80% of the tmpfs.

## Point `TMPDIR` and `GOTMPDIR` at one short on-disk directory per worktree

```bash
mkdir -p /var/tmp/gab
export TMPDIR=/var/tmp/gab GOTMPDIR=/var/tmp/gab
```

`ab` stands for two characters of your own, a different pair for each worktree.

- **On disk**, because the system temp dir is commonly a RAM-backed tmpfs: Go's build work
  (`GOTMPDIR`), podman's image copies and npm's compile cache (`TMPDIR`) are gigabytes of
  memory there.
- **Short**, because a test binds its UNIX sockets under `t.TempDir()`, which roots under `$GOTMPDIR`
  when it is set (`$TMPDIR` otherwise), and `sun_path` caps a socket path at 107 bytes. A plugin
  needs no path: it inherits its sockets (D-PROTO-2).
- **One directory per worktree**, because golangci-lint's lock lives at
  `$TMPDIR/golangci-lint.lock`, and two runs with one `TMPDIR` collide on it.
- **A test that binds a unix socket holds a short base of its own**, because `t.TempDir()`
  includes the test's own name: a socket under it can exceed the 107-byte `sun_path` limit even
  with a short `TMPDIR` and `GOTMPDIR`. The test creates a short temporary base
  (`os.MkdirTemp("/tmp", ...)`, removed by `t.Cleanup`) and sets `TMPDIR` to it. A socket
  takes no space there. Skipping on the condition hides the behaviour the test proves.

## How each failure presents

- golangci-lint v2 reports a missing `TMPDIR` directory (the lock open fails with ENOENT) as
  "parallel golangci-lint is running" — a false positive, not a real parallel run. Create the
  directory first (`/charly-internals:go-quality`).
- A socket path over budget makes `bind` return `invalid argument`.
- **The Bash tool's output capture dies at the cumulative cap.** Every command that writes to
  stdout/stderr exits 1 with no output, `python3` exits 120 (Python's "failed to flush stdout
  at shutdown" code), while no-output commands (`true`, `echo x > /dev/null`) still succeed;
  the underlying error is `write error: Disk quota exceeded`. Remove your own temp directories
  from the system temp dir to drop usage below the cap, and keep `TMPDIR`/`GOTMPDIR` on disk so
  they do not accumulate there again. A session restart resets the quota.

## The pre-commit gate's own temp dirs

`.claude/hooks/pre-commit-gate.sh` (the staged-Go-lint discipline backstop) redirects its own
lint temp dirs to `~/.cache/charly-gate-lint/` and creates the TMPDIR/GOTMPDIR subdirs, so it
is unaffected by the cap wherever it runs. Every supported harness that roots in the umbrella
binds it (`/charly-internals:harness`), so the staged-Go-lint smoke runs at commit time; the
rules above still apply for anything the hook does not cover.

## A check bed whose guest runs the build under test

A worktree build stamps a version no release tag names, and a nested `charly` in a guest fetches
`github.com/opencharly/charly` at that version. The bed delivers the committed checkout into the guest
and sets `CHARLY_REPO_OVERRIDE=github.com/opencharly/charly=<that checkout>` there (D-REF-9; `check-local-vm`, step
`guest-project-delivered`).

## A form the change itself teaches is authored after the release

The `config` part of the required check runs `charly box validate` with the latest released `charly`,
not the pull request's build. An authored form that a change's own loader adds is written into
`charly.yml` by a second pull request, after the release the first one makes.
