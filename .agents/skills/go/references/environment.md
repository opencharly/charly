# Sandbox temp limits and plugin resolution on a dev host

## The `/tmp` caps

Some dev hosts (a sandboxed runner, a small tmpfs `/tmp`) cap writes to the system temp dir at
a few tens of MB per command, regardless of the free space `df` reports. Go builds and
golangci-lint routinely exceed that, and the failures look like tool bugs ("disk quota
exceeded", "parallel golangci-lint is running") — they are environmental, not code defects.
Beyond the per-command cap, the sandbox also caps TOTAL `/tmp` usage at ~80% of the tmpfs.

## Point `TMPDIR` and `GOTMPDIR` at one short on-disk directory per lane

```bash
mkdir -p /var/tmp/g<2 chars>
export TMPDIR=/var/tmp/g<2 chars> GOTMPDIR=/var/tmp/g<2 chars>
```

- **On disk**, because the system temp dir is commonly a RAM-backed tmpfs: Go's build work
  (`GOTMPDIR`), podman's image copies and npm's compile cache (`TMPDIR`) are gigabytes of
  memory there.
- **Short**, because both carry UNIX sockets and `sun_path` caps a socket path at 107 bytes:
  go-plugin serves each plugin at `$TMPDIR/plugin<random digits>`, and `t.TempDir()` roots under
  `$GOTMPDIR` when it is set (`$TMPDIR` otherwise), where socket tests bind. The digit count
  varies, so a path near the budget fails intermittently — the same directory passes, then
  fails, unchanged.
- **One directory per lane**, because golangci-lint's lock lives at
  `$TMPDIR/golangci-lint.lock` and parallel lanes on one `TMPDIR` collide on it.
- **A test that binds a unix socket holds a short base of its own**, because `t.TempDir()`
  includes the test's own name: a socket under it can exceed the 107-byte `sun_path` limit even
  with a short `TMPDIR` and `GOTMPDIR`. The test creates a short temporary base
  (`os.MkdirTemp("/tmp", ...)`, removed by `t.Cleanup`) and sets `TMPDIR` to it; skipping on the
  condition hides the behaviour the test proves.

## How each failure presents

- golangci-lint v2 reports a missing `TMPDIR` directory (the lock open fails with ENOENT) as
  "parallel golangci-lint is running" — a false positive, not a real parallel run. Create the
  directory first (`/charly-internals:go-quality`).
- A socket path over budget makes `bind` return `invalid argument`, and the loader reports
  `Unrecognized remote plugin message` / `Failed to read any lines from plugin's stdout`,
  blaming architecture, libraries or permissions — none of which is the cause. The visible
  failure is a downstream assertion, e.g. `TestExternalStructKind_StructuralDecode` reporting
  `structural plugin kind not folded into uf.Deploy; have deploy keys []`.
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

## Baked plugins versus the project: `CHARLY_PLUGIN_ONLY`

**`CHARLY_PLUGIN_DIR` prepends; `CHARLY_PLUGIN_ONLY=1` is what excludes.** A word is **BAKED**
when a provider binary for it sits in `/usr/lib/charly/plugins/` beside a `<name>.providers`
manifest naming that word — put there by the OS package, or by a candy's `bake_plugin:` step at
image-build time. Baked-ness is per WORD, not per machine: `cat
/usr/lib/charly/plugins/*.providers` lists exactly which words are baked on the host you are
standing on.

`bakedPluginDirs()` returns `$CHARLY_PLUGIN_DIR` when set and then appends the FHS
`/usr/lib/charly/plugins`, so pointing the dir at an empty directory masks nothing.
`CHARLY_PLUGIN_ONLY=1` drops the FHS path, making the search exactly `$CHARLY_PLUGIN_DIR` (or
empty when that is unset). It is an EXACT `1` match, so a typo leaves the FHS path in place.
That is safe for a deployed container — it keeps finding its own baked plugins — but it is NOT
safe for the test below, where the same typo produces a silently ineffective flag. The
procedure therefore leads with a control rather than trusting the variable was read.

**Baked lookup is keyed by WORD and short-circuits the project scan.**
`resolveCommandPluginBinary` returns on a baked hit before the project loads: a baked word
resolves to the baked binary and its project declaration is never consulted, while an unbaked
word falls through to the project scan normally. So `charly examplecommand hello world` prints
`hello world` from the project candy even where the charly package is installed —
`examplecommand` is not baked.

To exercise a BAKED word's project declaration, drop the FHS path. Worked with
`release-package`. **Check the two preconditions first** — the procedure is only meaningful
for a word that is both baked and declared:

```
$ cat /usr/lib/charly/plugins/*.providers | grep -c '^command:release-package$'
1
$ ls candy/generate-packages/charly.yml | wc -l
1
```

Then run the two arms. **The `Note: local candy … shadows …` preamble is the signal, not
noise** — it appears because the flag made charly load the PROJECT. Check for it with a
predicate rather than by counting; the preamble is two identical lines per shadowed candy (the
project loads twice); the set varies by host and the ordering varies from run to run:

```
$ CHARLY_PLUGIN_ONLY=1 ./bin/charly release-package 2>&1 \
    | grep -q '^Note: local candy' && echo "project loaded" || echo "baked short-circuit"
project loaded

$ ./bin/charly release-package 2>&1 \
    | grep -q '^Note: local candy' && echo "project loaded" || echo "baked short-circuit"
baked short-circuit
```

**Run that control first.** Without it you cannot tell a working flag from a silently
ineffective one: `CHARLY_PLUGIN_ONLY` is an EXACT `1` match, so a typo leaves the FHS path in
place — and the last line of the run is BYTE-IDENTICAL with and without the flag. A `tail -1`
alone therefore cannot distinguish the two sources.

With the control passing, the arms read the resolution itself:

```
$ CHARLY_PLUGIN_ONLY=1 ./bin/charly release-package 2>&1 | tail -1
release-package: missing flags: --arch=STRING, --binary=STRING, --candy=STRING, --out=STRING, --plugins=STRING, --version=STRING

$ mv candy/generate-packages /tmp/gp-aside
$ CHARLY_PLUGIN_ONLY=1 ./bin/charly release-package 2>&1 | tail -1
charly: error: unexpected argument release-package
$ mv /tmp/gp-aside candy/generate-packages
```

**What each step licenses.** The control establishes that the flag took effect and the project
was loaded. Given that, arm 1 succeeding shows a PROJECT candy served the word — with
`CHARLY_PLUGIN_DIR` unset the baked search is empty, so nothing else could have. Arm 2
attributes it to `candy/generate-packages` specifically, by removing that one candy and
watching the word stop resolving.

Both arms need the flag. Without it, arm 2 still succeeds — the baked binary answers once the
project candy is gone — so the removal would tell you nothing.

## A check bed whose guest runs the build under test

A worktree build stamps a version no release tag names, and a nested `charly` in a guest fetches
`github.com/opencharly/charly` at that version. The bed delivers the committed checkout into the guest
and writes `CHARLY_REPO_OVERRIDE` where the guest reads it (`check-local-vm`, step
`guest-project-delivered`).

## A form the change itself teaches is authored after the release

The required `validate / config` check runs `charly box validate` with the latest released `charly`,
not the pull request's build. An authored form that a change's own loader adds is written into
`charly.yml` by a second pull request, after the release the first one makes.
