#!/usr/bin/env bash
# check-generated-clean.sh fails when a build changed a tracked file that pluginsgen or the workspace
# `go build` writes. Each follows from tracked inputs (charly.yml's `compiled_plugins:`, the go.mod pins,
# the committed workspace), so a difference means this checkout contradicts itself: a hand edit, or a change
# that was never regenerated. The file is left as it is, for review and commit.
#
# Run it from the charly repo root (scripts/bootstrap-charly.sh does). `--list` prints the files.
#
# Exit: 0 = clean; 1 = a file is stale; 2 = not inside a git worktree, or a wrong argument.
set -euo pipefail

FILES=(
  go.work
  charly/plugins_generated.go
  charly/builtin
)

if [ "${1:-}" = "--list" ]; then
  printf '%s\n' "${FILES[@]}"
  exit 0
fi
if [ $# -gt 0 ]; then
  echo "check-generated-clean: unknown argument: $1" >&2
  exit 2
fi

if ! git rev-parse --git-dir >/dev/null 2>&1; then
  echo "check-generated-clean: not inside a git worktree — a source export has no lineage to compare against" >&2
  exit 2
fi

status=0
for path in "${FILES[@]}"; do
  # `if` rather than `&& continue`: under `set -e` a bare `git diff --quiet && continue` exits on a difference.
  if git diff --quiet -- "$path"; then
    continue
  fi
  echo "check-generated-clean: $path is STALE. Review and commit it, then re-run scripts/bootstrap-charly.sh." >&2
  git diff -- "$path" >&2
  status=1
done
exit "$status"
