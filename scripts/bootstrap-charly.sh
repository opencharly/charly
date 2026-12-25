#!/usr/bin/env bash
# bootstrap-charly.sh — build this worktree's ./bin/charly.
#
# The ONE non-charly entrypoint, by necessity: a `charly task` can only run once a
# charly binary exists, so the build that PRODUCES that binary cannot itself be a
# charly task.
#
#   ./scripts/bootstrap-charly.sh              # build to bin/charly (the default)
#   ./scripts/bootstrap-charly.sh --install    # also install to $HOME/.local/bin
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

install=0
while [ $# -gt 0 ]; do
  case "$1" in
    --install) install=1; shift ;;
    *) echo "bootstrap-charly: unknown argument: $1" >&2; exit 2 ;;
  esac
done

mkdir -p bin

# The wiring of the built-in plugins comes before the build that needs it. GOWORK=off: the generator needs no
# workspace.
echo "bootstrap-charly: generating the wiring of the built-in plugins"
(cd charly && GOWORK=off go run ./internal/pluginsgen -root ..)

# The stamp is the HEAD commit's UTC date, from the shared scripts/calver.sh: the same commit gives the
# same version. -buildvcs=false: nothing reads the VCS stamp, and Go's VCS-status walk breaks in a linked
# worktree outside the main repository. The binary replaces bin/charly only when its build has succeeded.
echo "bootstrap-charly: building bin/charly"
CALVER="$(bash scripts/calver.sh)"
(cd charly && GOWORK="$ROOT/go.work" go build -buildvcs=false \
  -ldflags "-X main.BuildCalVer=${CALVER}" -o ../bin/.charly.next .)

# A build in the workspace can write a go.work.sum when the module cache is cold. No build needs it, and
# TestWorkspaceHasOneMemberAndNoSumFile fails while it exists.
rm -f go.work.sum

# The generated files follow from charly.yml and the pins of go.mod, so a build that changes one shows that
# this checkout contradicts itself. Exit 2: a source export has no git history to compare with.
guard=0
bash scripts/check-generated-clean.sh || guard=$?
[ "$guard" = 0 ] || [ "$guard" = 2 ] || exit "$guard"

mv bin/.charly.next bin/charly
echo "bootstrap-charly: built ./bin/charly ($CALVER)"

# A shared install can shadow a system charly when $HOME/.local/bin precedes /usr/bin in $PATH.
if [ "$install" = 1 ]; then
  install -D -m 0755 bin/charly "$HOME/.local/bin/charly"
  echo "bootstrap-charly: installed to $HOME/.local/bin/charly"
fi
